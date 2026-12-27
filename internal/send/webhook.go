package send

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"
	"time"
)

// SignatureHeader is on every call of a webhook:
//
//	Ferrybox-Signature: t=1767225600,v1=5257a8…
//
// v1 is the HMAC-SHA256, in hex, of the time, a dot and the body as it came,
// with the channel's secret as the key. A receiver works it out anew,
// compares both without giving away where they differ, and refuses a time
// that is more than 5 minutes off, so that an old call cannot be sent again.
const SignatureHeader = "Ferrybox-Signature"

// Call is the body of a webhook's call. Fields are only added.
type Call struct {
	// ID is the same for every try. Take it once.
	ID string `json:"id"`
	// Key is the same for the beginning and the end of an alert.
	Key    string    `json:"key"`
	Tone   string    `json:"tone"` // bad, warn, ok (it is over, or a test)
	Urgent bool      `json:"urgent"`
	Host   string    `json:"host"` // "" is the computer that ferrybox is on
	Title  string    `json:"title"`
	Body   string    `json:"body"`
	At     time.Time `json:"at"`
}

// Sign is the value of SignatureHeader.
func Sign(secret string, at time.Time, body []byte) string {
	t := strconv.FormatInt(at.Unix(), 10)
	h := hmac.New(sha256.New, []byte(secret))
	h.Write([]byte(t + "."))
	h.Write(body)
	return "t=" + t + ",v1=" + hex.EncodeToString(h.Sum(nil))
}

func sendWebhook(ctx context.Context, c Channel, m Message) error {
	body := asJSON(Call{m.ID, m.Key, m.Tone, m.Urgent, m.Host, m.Title, m.Body, m.At.UTC()})
	header := http.Header{}
	header.Set(SignatureHeader, Sign(c.Secret, time.Now(), body))
	status, answer, _, err := call(ctx, http.MethodPost, c.URL, header, body, answerMost)
	if err != nil || status >= 200 && status < 300 {
		return err
	}
	// Only "gone" is for good: a program that is being replaced says all kinds
	// of things.
	return refused("Your program", status, answer, "", status == http.StatusGone)
}
