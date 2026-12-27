package send

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// ---- Slack

// slackText: these three are all that Slack reads in a text with "verbatim":
// without them there is no <!channel> and no <address|name>. The others only
// make text bold and the like.
var slackText = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "*", "∗", "`", "'", "~", "∼")

type slackBlock struct {
	Type     string     `json:"type"`
	Text     *slackPart `json:"text,omitempty"`
	Elements []any      `json:"elements,omitempty"`
}

type slackPart struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	Verbatim bool   `json:"verbatim"`
}

func sendSlack(ctx context.Context, c Channel, m Message) error {
	mark := map[string]string{Bad: ":red_circle: ", Warn: ":large_yellow_circle: ", OK: ":white_check_mark: "}[m.Tone]
	title := mark + "*" + slackText.Replace(m.Title) + "*"
	if m.Body != "" {
		title += "\n" + slackText.Replace(m.Body)
	}
	body := asJSON(map[string]any{
		// What a notification shows.
		"text":  slackText.Replace(m.Title + ". " + m.from()),
		"parse": "none", "link_names": false, "unfurl_links": false, "unfurl_media": false,
		"blocks": []slackBlock{
			{Type: "section", Text: &slackPart{"mrkdwn", title, true}},
			{Type: "context", Elements: []any{slackPart{"mrkdwn", slackText.Replace(m.from()), true}}},
		},
	})
	status, header, answer, err := call(ctx, http.MethodPost, c.URL, nil, body, answerMost)
	if err != nil || status == http.StatusOK {
		return err
	}
	said := line(string(answer), 60)
	why := ""
	switch said {
	case "no_service", "no_active_hooks", "no_team", "invalid_token", "team_disabled":
		why = "Slack answers \"" + said + "\": this webhook was removed or switched off"
	case "channel_not_found", "channel_is_archived":
		why = "Slack answers \"" + said + "\": the channel of this webhook is gone"
	case "action_prohibited", "posting_to_general_channel_denied", "user_not_found":
		why = "Slack answers \"" + said + "\": this webhook may not write there"
	}
	return refused("Slack", status, header, why, true)
}

// ---- Discord

// discordText puts a backslash before what Discord reads as formatting, a
// link or a mention.
func discordText(s string) string {
	var b strings.Builder
	for _, r := range s {
		if strings.ContainsRune("\\*_~`|>#-[]()<@:", r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

func sendDiscord(ctx context.Context, c Channel, m Message) error {
	type embed struct {
		Title       string            `json:"title"`
		Description string            `json:"description,omitempty"`
		Color       int               `json:"color"`
		Footer      map[string]string `json:"footer"`
	}
	color := map[string]int{Bad: 0xe5484d, Warn: 0xf5a623, OK: 0x30a46c}[m.Tone]
	body := asJSON(map[string]any{
		"username":         "ferrybox",
		"allowed_mentions": map[string]any{"parse": []string{}},
		"embeds":           []embed{{cut(discordText(cut(m.Title, 120)), 250), discordText(m.Body), color, map[string]string{"text": m.from()}}},
	})
	u, err := url.Parse(c.URL)
	if err != nil {
		return never("Its address is not one that can be called")
	}
	q := u.Query()
	q.Set("wait", "true") // else it says yes before it looked
	u.RawQuery = q.Encode()
	status, header, answer, err := call(ctx, http.MethodPost, u.String(), nil, body, answerMost)
	if err != nil || status == http.StatusOK || status == http.StatusNoContent {
		return err
	}
	why := ""
	switch status {
	case http.StatusNotFound, http.StatusUnauthorized, http.StatusForbidden:
		why = "Discord does not know this webhook any more. It was removed"
	case http.StatusTooManyRequests:
		var a struct {
			After json.Number `json:"retry_after"`
		}
		if header.Get("Retry-After") == "" && json.Unmarshal(answer, &a) == nil {
			header.Set("Retry-After", a.After.String())
		}
	}
	return refused("Discord", status, header, why, true)
}

// ---- ntfy

var topicName = regexp.MustCompile(`^[-_A-Za-z0-9]{1,64}$`)

// ntfyTopic takes a topic's address apart: the server's, and its name.
func ntfyTopic(address string) (server, topic string, ok bool) {
	u, err := url.Parse(address)
	if err != nil {
		return "", "", false
	}
	path := strings.TrimSuffix(u.Path, "/")
	i := strings.LastIndexByte(path, '/')
	if i < 0 {
		return "", "", false
	}
	topic = path[i+1:]
	u.Path, u.RawPath, u.RawQuery = path[:i+1], "", ""
	return u.String(), topic, true
}

func sendNtfy(ctx context.Context, c Channel, m Message) error {
	server, topic, ok := ntfyTopic(c.URL)
	if !ok {
		return never("Its address has no topic")
	}
	priority, tag := 3, "warning"
	switch {
	case m.Tone == OK:
		tag = "white_check_mark"
	case m.Urgent:
		priority, tag = 5, "rotating_light"
	case m.Tone == Bad:
		priority, tag = 4, "red_circle"
	}
	in := map[string]any{"topic": topic, "title": m.Title, "message": m.Body, "priority": priority, "tags": []string{tag}}
	if m.Body == "" {
		in["message"] = m.from()
	} else {
		in["message"] = m.Body + "\n" + m.from()
	}
	if m.Key != "" {
		in["sequence_id"] = token(m.Key) // the end takes the place of the beginning
	}
	header := http.Header{}
	if c.Secret != "" {
		header.Set("Authorization", "Bearer "+c.Secret)
	}
	status, answer, _, err := call(ctx, http.MethodPost, server, header, asJSON(in), answerMost)
	if err != nil || status == http.StatusOK {
		return err
	}
	why := ""
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		why = "ntfy does not let ferrybox write to this topic. It needs a token that may"
		if c.Secret != "" {
			why = "ntfy refuses the token, or it may not write to this topic"
		}
	case http.StatusNotFound:
		why = "There is no ntfy at this address"
	}
	return refused("ntfy", status, answer, why, true)
}
