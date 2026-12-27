package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// What a project needs to know of the place it is on: whose it is, what its
// paths mean there, and what is known when the connection breaks.

// foreign says whether a project is somebody else's, and where from. ferrybox
// then changes nothing of it: its file can take the versions of its images
// from variables that only its own script sets, so starting it from here could
// put other images in.
func (x *Compose) foreign(s composeSeen, project string) (from string, other bool) {
	mine := x.has(project)
	for _, b := range s.of(project) {
		dir := b.Labels[labelFolder]
		// Without the files here, the same folder is another computer's.
		if mine && dir != "" && samePath(realPath(dir), realPath(x.home(project))) {
			continue
		}
		if other = true; dir != "" {
			return ", in " + dir, true
		}
	}
	return "", other
}

// ours is an error when the project is not ferrybox's.
func (x *Compose) ours(project string, now composeBefore) error {
	if from, other := x.foreign(composeSeen{boxes: now.boxes}, project); other {
		return errElsewhere(project, from)
	}
	return nil
}

// projects are the names of those that ferrybox has the files of.
func (x *Compose) projects() []string {
	out := []string{}
	entries, _ := os.ReadDir(x.root()) // sorted; none yet is no error
	for _, e := range entries {
		if x.has(e.Name()) {
			out = append(out, e.Name())
		}
	}
	return out
}

// ---- paths

// asWritten reads the paths as the file has them. docker compose runs on this
// computer, so it makes ./data a folder of this computer, which means nothing
// on a server.
func (k *composeCheck) asWritten(ctx context.Context) error {
	k.wrote = map[string]string{}
	if k.x.Server == "" {
		return nil
	}
	out, err := k.config(ctx, []string{"*"}, "--no-env-resolution", "--no-path-resolution", "--format", "json")
	if err != nil {
		return err
	}
	var m struct {
		Services map[string]struct {
			Volumes []struct{ Source, Target string }
		}
		Volumes map[string]struct {
			DriverOpts map[string]string `json:"driver_opts"`
		}
		Configs, Secrets map[string]struct{ File string }
	}
	if err := json.Unmarshal(out, &m); err != nil {
		return ctlRefuse(http.StatusBadGateway, "no_compose", "ferrybox does not understand what docker compose makes of this file.")
	}
	for name, s := range m.Services {
		for _, v := range s.Volumes {
			k.wrote["mount "+name+" "+v.Target] = v.Source
		}
	}
	for name, v := range m.Volumes {
		k.wrote["volumes "+name] = v.DriverOpts["device"]
	}
	for name, f := range m.Configs {
		k.wrote["configs "+name] = f.File
	}
	for name, f := range m.Secrets {
		k.wrote["secrets "+name] = f.File
	}
	return nil
}

// real is a path of the file on the computer that Docker runs on.
func (k *composeCheck) real(what, resolved string) string {
	if k.x.Server == "" {
		return resolved
	}
	return k.wrote[what]
}

// notThere says that a path is one of this computer, and what to write.
func (k *composeCheck) notThere(service string, line int, source string) {
	rel := path.Clean(source)
	like := path.Join("/srv", k.plan.Name, strings.TrimLeft(rel, "./~"))
	m := ComposeMissing{Path: rel, For: "folder", Services: []string{service}, Line: line,
		Text: fmt.Sprintf("%s wants to see %s. That would be on this computer, and Docker is on %s. Write the whole path there, such as %s, or use a volume.", service, source, k.x.Server, like)}
	if _, have := k.files[rel]; have {
		m.For = "file"
		m.Text = fmt.Sprintf("%s wants to see the file %s, which is here and not on %s. Write its whole path there, such as %s, or write what is in it under configs: with content:.", service, rel, k.x.Server, like)
	}
	k.plan.Missing = append(k.plan.Missing, m)
}

// ---- a connection that breaks

// lostWait is how long a job waits for a Docker that stopped answering. ssh
// connects again by itself, which takes a moment.
var lostWait = 45 * time.Second

// lost says whether nobody answered: then it is not known what was done.
func lost(err error) bool {
	var said *APIError
	var mine *ctlError
	var no *composeError
	return err != nil && !errors.As(err, &said) && !errors.As(err, &mine) && !errors.As(err, &no)
}

// gone is what happened, in words that start a sentence.
func (x *Compose) gone(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "Docker" + onHost(x.Server) + " did not answer in time"
	case x.Server != "":
		return "The connection to Docker on " + x.Server + " broke"
	}
	return "Docker stopped answering"
}

// surely does ask again when nobody answered and Docker comes back. ask has
// to be one that can be done twice.
func (x *Compose) surely(j *composeJob, cl *Client, ask func() error) error {
	var err error
	for range 3 {
		if err = ask(); !lost(err) || !x.back(j, cl, err) {
			return err
		}
	}
	return err
}

// back waits for a Docker that stopped answering.
func (x *Compose) back(j *composeJob, cl *Client, why error) bool {
	defer x.waits(j, nil)
	for end := time.Now().Add(lostWait); ; {
		ctx, cancel := context.WithTimeout(context.Background(), serverPing)
		_, err := cl.ping(ctx)
		cancel()
		if err == nil {
			return true
		}
		if x.ctx.Err() != nil || time.Now().After(end) {
			return false
		}
		x.waits(j, why)
		select {
		case <-time.After(composeStep):
		case <-x.ctx.Done():
		}
	}
}

// waits says in the job that nothing is heard now; nil: that is over.
func (x *Compose) waits(j *composeJob, why error) {
	text := ""
	if why != nil {
		text = x.gone(why) + ". ferrybox tries again."
	}
	x.set(j, func(j *ComposeJob) { j.Waits = text })
}

// unknown ends a job of which nobody can tell how it went.
func (x *Compose) unknown(j *composeJob, err error, what string) {
	x.set(j, func(j *ComposeJob) {
		for i := range j.Services {
			if s := &j.Services[i]; s.State != SvcFailed {
				s.State = SvcUnknown
			}
		}
	})
	x.finish(j, ComposeUnknown, ctlRefuse(http.StatusServiceUnavailable, "unknown", "%s %s", x.gone(err), what))
}

// ---- values that are nobody's business

// composeSaid is an error with words of docker compose or of a registry in
// it: they can quote a value of the .env file.
type composeSaid struct{ *ctlError }

func (e composeSaid) Unwrap() error { return e.ctlError }

func (x *Compose) said(err error) error {
	if err == nil || lost(err) {
		return err
	}
	return composeSaid{x.Control.explain(err)}
}

// hiding gives what leaves the values of the project's variables out of a
// text: secret those that look secret, for a page, and every all of them, for
// the log and the lists of what was done.
func (k *composeCheck) hiding() (secret, every func(string) string) {
	var some, all []string
	add := func(name, v string) {
		for _, one := range append(strings.Split(v, "\n"), v) {
			if one = strings.TrimSpace(one); one == "" {
				continue
			}
			forms := []string{one}
			if q := strconv.Quote(one); q[1:len(q)-1] != one {
				forms = append(forms, q[1:len(q)-1])
			}
			all = append(all, forms...)
			if SecretName(name) || HideText(one) != one {
				some = append(some, forms...)
			}
		}
	}
	for name, v := range k.have {
		if !composeOwn[name] {
			add(name, v)
		}
	}
	for name, v := range k.req.Values {
		add(name, v)
	}
	for name, text := range k.files {
		if name != composeDotenv && !isEnvFile(name) {
			continue
		}
		for l := range strings.SplitSeq(text, "\n") {
			if m := dotenvLine.FindStringSubmatch(l); m != nil {
				add(m[2], strings.Trim(strings.TrimSpace(m[3]), `"'`))
			}
		}
	}
	return hider(some), hider(all)
}

// composeOwn are the variables of composeEnv: ferrybox's, not the project's.
var composeOwn = map[string]bool{"PATH": true, "HOME": true, "DOCKER_HOST": true, "DOCKER_CONFIG": true, "SystemRoot": true, "USERPROFILE": true, "TEMP": true,
	"COMPOSE_EXPERIMENTAL_GIT_REMOTE": true, "COMPOSE_EXPERIMENTAL_OCI_REMOTE": true, "COMPOSE_MENU": true, "COMPOSE_ANSI": true}

var wordEnds = regexp.MustCompile(`^\w.*\w$|^\w$`)

func hider(values []string) func(string) string {
	if len(values) == 0 {
		return func(s string) string { return s }
	}
	// The longest first: one value can be a part of another.
	slices.SortFunc(values, func(a, b string) int {
		if len(a) != len(b) {
			return len(b) - len(a)
		}
		return strings.Compare(a, b)
	})
	parts := make([]string, 0, len(values))
	for _, v := range slices.Compact(values) {
		p := regexp.QuoteMeta(v)
		if len(v) < 4 && wordEnds.MatchString(v) { // 1 is not the 1 in 1234
			p = `\b` + p + `\b`
		}
		parts = append(parts, p)
	}
	re, err := regexp.Compile(strings.Join(parts, "|"))
	if err != nil { // too much of it: then nothing is shown
		return func(string) string { return Hidden }
	}
	return func(s string) string { return re.ReplaceAllLiteralString(s, Hidden) }
}

// ---- a server that is taken away

// composeFolder has the compose files of a place.
func composeFolder(workspace, id string) string {
	if id == "" {
		id = "local"
	}
	return filepath.Join(workspace, "docker", "compose", id)
}
