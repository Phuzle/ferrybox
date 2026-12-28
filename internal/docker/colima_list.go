package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// What starts a container again after its virtual machine was off.
const (
	BackDocker   = "docker"   // Docker itself: its restart rule says so
	BackFerrybox = "ferrybox" // ferrybox does, as it ran before
	BackGone     = "gone"     // nothing: Docker removes it when it stops (--rm)
)

// ColimaContainer is a container that stops with its virtual machine.
type ColimaContainer struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Project string `json:"project,omitempty"`
	Back    string `json:"back"`
	Paused  bool   `json:"paused,omitempty"`
	// Needs are the names of the containers that go first.
	Needs []string `json:"needs,omitempty"`
}

// colimaBox is what is read of a container, from Docker or `docker inspect`.
type colimaBox struct {
	ID    string `json:"Id"`
	Name  string
	State struct {
		Status   string
		ExitCode int
		Health   *struct{ Status string }
	}
	Config     struct{ Labels map[string]string }
	HostConfig struct {
		AutoRemove                    bool
		RestartPolicy                 struct{ Name string }
		NetworkMode, PidMode, IpcMode string
	}
}

func (b *colimaBox) name() string { return strings.TrimPrefix(b.Name, "/") }

// up says whether it runs, in whatever way.
func (b *colimaBox) up() bool {
	return slices.Contains([]string{"running", "paused", "restarting"}, b.State.Status)
}

var containerID = regexp.MustCompile(`^[0-9a-f]{12,64}$`)

// colimaRunning are the containers that run in p, in the order in which they
// start. It asks Docker here, and where that does not answer, in the machine.
func (s *system) colimaRunning(ctx context.Context, p place) ([]ColimaContainer, error) {
	boxes, err := boxesHere(ctx, p.socket)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		here := err
		if boxes, err = s.boxesInside(ctx, p); err != nil {
			return nil, fmt.Errorf("Docker does not answer here (%s), nor inside the virtual machine (%w)", pingProblem(here), err)
		}
	}
	return colimaOrder(boxes), nil
}

func boxesHere(ctx context.Context, socket string) ([]colimaBox, error) {
	pctx, cancel := context.WithTimeout(ctx, pingLimit)
	defer cancel()
	cl := NewClient(socket)
	defer cl.Close()
	if err := cl.Ping(pctx); err != nil {
		return nil, err
	}
	ctx, cancel = context.WithTimeout(ctx, askFor)
	defer cancel()
	var list []struct {
		ID string `json:"Id"`
	}
	if err := cl.Get(ctx, "/containers/json", nil, &list); err != nil {
		return nil, err
	}
	boxes, errs := make([]colimaBox, len(list)), make([]error, len(list))
	each(len(list), func(i int) { errs[i] = readColimaBox(ctx, cl, list[i].ID, &boxes[i]) })
	out := boxes[:0]
	for i, b := range boxes {
		switch {
		case IsNotFound(errs[i]): // it ended just now
		case errs[i] != nil:
			return nil, errs[i]
		case b.up():
			out = append(out, b)
		}
	}
	return out, nil
}

func readColimaBox(ctx context.Context, cl *Client, id string, b *colimaBox) error {
	return cl.Get(ctx, "/containers/"+url.PathEscape(id)+"/json", nil, b)
}

func (s *system) boxesInside(ctx context.Context, p place) ([]colimaBox, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*insideLimit)
	defer cancel()
	out, err := s.inside(ctx, p, "docker", "ps", "--no-trunc", "--quiet")
	if err != nil {
		return nil, err
	}
	ids := strings.Fields(string(out))
	if len(ids) == 0 {
		return nil, nil
	}
	for _, id := range ids {
		if !containerID.MatchString(id) {
			return nil, errors.New("it said something odd instead of its containers")
		}
	}
	// One that ended since makes it fail, and then it is asked for again.
	if out, err = s.inside(ctx, p, append([]string{"docker", "inspect"}, ids...)...); err != nil {
		return nil, err
	}
	var boxes []colimaBox
	if err := json.Unmarshal(out, &boxes); err != nil {
		return nil, fmt.Errorf("reading its containers: %w", err)
	}
	return slices.DeleteFunc(boxes, func(b colimaBox) bool { return !b.up() }), nil
}

// colimaOrder sorts what runs into the order in which it starts.
func colimaOrder(boxes []colimaBox) []ColimaContainer {
	slices.SortFunc(boxes, func(a, b colimaBox) int { return strings.Compare(a.name(), b.name()) })
	list := make([]Container, 0, len(boxes))
	by := map[string]ColimaContainer{}
	for _, b := range boxes {
		c := ColimaContainer{ID: b.ID, Name: b.name(), Project: b.Config.Labels[labelProject], Back: BackFerrybox, Paused: b.State.Status == "paused"}
		switch rule := b.HostConfig.RestartPolicy.Name; {
		case b.HostConfig.AutoRemove:
			c.Back = BackGone
		case rule == "always" || rule == "unless-stopped":
			c.Back = BackDocker
		}
		for need := range strings.SplitSeq(b.Config.Labels[labelNeeds], ",") {
			service, _, _ := strings.Cut(need, ":")
			for _, o := range boxes {
				if service != "" && c.Project != "" && o.Config.Labels[labelProject] == c.Project && o.Config.Labels[labelService] == service {
					c.Needs = append(c.Needs, o.name())
				}
			}
		}
		for _, mode := range []string{b.HostConfig.NetworkMode, b.HostConfig.PidMode, b.HostConfig.IpcMode} {
			ref, ok := strings.CutPrefix(mode, "container:")
			for _, o := range boxes {
				if ok && ref != "" && (o.name() == ref || strings.HasPrefix(o.ID, ref)) {
					c.Needs = append(c.Needs, o.name())
				}
			}
		}
		slices.Sort(c.Needs)
		c.Needs = slices.Compact(c.Needs)
		by[c.Name] = c
		list = append(list, Container{Name: c.Name, DependsOn: c.Needs})
	}
	out := []ColimaContainer{}
	for _, wave := range waves(list) {
		for _, c := range wave {
			out = append(out, by[c.Name])
		}
	}
	return out
}

// colimaWaves puts containers into groups that can start together.
func colimaWaves(list []ColimaJobContainer) [][]int {
	all := make([]Container, len(list))
	at := map[string]int{}
	for i, c := range list {
		all[i], at[c.Name] = Container{Name: c.Name, DependsOn: c.Needs}, i
	}
	var out [][]int
	for _, wave := range waves(all) {
		var w []int
		for _, c := range wave {
			w = append(w, at[c.Name])
		}
		out = append(out, w)
	}
	return out
}

// startBox starts a container. One that runs already is fine.
func startBox(ctx context.Context, cl *Client, id string) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	return cl.Do(ctx, http.MethodPost, "/containers/"+id+"/start", nil, nil, nil)
}
