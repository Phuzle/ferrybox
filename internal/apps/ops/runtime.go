package ops

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/history"
)

// Usage is memory and processor of one container.
type Usage struct {
	Name    string    `json:"name"`
	Service string    `json:"service"`
	Kind    apps.Kind `json:"kind"`
	Version int       `json:"version,omitempty"`
	State   string    `json:"state"`
	// Memory is what it uses now, in bytes; MemoryLimit what Docker lets it
	// use (the host's memory when it has no limit of its own).
	Memory      int64 `json:"memory"`
	MemoryLimit int64 `json:"memory_limit,omitempty"`
	// CPU is the share of one processor in percent (200 = two processors);
	// left out for a container that does not run.
	CPU float64 `json:"cpu,omitempty"`
}

// Resources is the body of GET …/resources.
type Resources struct {
	Containers []Usage `json:"containers"`
}

// serveResources answers memory and processor per container of the
// environment, running or not (a stopped one uses nothing).
func (s *Service) serveResources(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	e, host, err := s.environment(r)
	if err != nil {
		return err
	}
	h, err := s.link(ctx, host)
	if err != nil {
		return err
	}
	cs, err := containers(ctx, h, newLooked(s.Record))
	if err != nil {
		return err
	}
	out := Resources{Containers: []Usage{}}
	var running []string
	byID := map[string]int{}
	for _, c := range cs {
		if c.App != e.App || c.Environment != e.Name {
			continue
		}
		out.Containers = append(out.Containers, Usage{Name: c.Name, Service: c.Service, Kind: c.Kind, Version: c.Version, State: c.State})
		if c.State == "running" {
			running = append(running, c.ID)
			byID[c.ID] = len(out.Containers) - 1
		}
	}
	if len(running) > 0 {
		// A container that stopped meanwhile is left without numbers.
		b, _ := h.Run(ctx, append([]string{"docker", "stats", "--no-stream", "--no-trunc", "--format", "{{json .}}"}, running...), nil)
		for id, st := range parseStats(b) {
			if i, ok := byID[id]; ok {
				u := &out.Containers[i]
				u.Memory, u.MemoryLimit, u.CPU = st.Memory, st.MemoryLimit, st.CPU
			}
		}
	}
	api.WriteJSON(w, http.StatusOK, out)
	return nil
}

// parseStats reads `docker stats --no-trunc --format '{{json .}}'`: one
// object a line, by container id.
func parseStats(b []byte) map[string]Usage {
	out := map[string]Usage{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		var st struct {
			ID       string `json:"ID"`
			CPUPerc  string `json:"CPUPerc"`
			MemUsage string `json:"MemUsage"`
		}
		if json.Unmarshal(sc.Bytes(), &st) != nil || st.ID == "" {
			continue
		}
		u := Usage{}
		u.CPU, _ = strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(st.CPUPerc), "%"), 64)
		used, limit, _ := strings.Cut(st.MemUsage, "/")
		u.Memory, u.MemoryLimit = bytesOf(used), bytesOf(limit)
		out[st.ID] = u
	}
	return out
}

// bytesOf reads Docker's sizes: "12.5MiB", "1.94GiB", "512kB", "0B".
func bytesOf(s string) int64 {
	s = strings.TrimSpace(s)
	units := []struct {
		suffix string
		size   float64
	}{{"KiB", 1 << 10}, {"MiB", 1 << 20}, {"GiB", 1 << 30}, {"TiB", 1 << 40},
		{"kB", 1e3}, {"KB", 1e3}, {"MB", 1e6}, {"GB", 1e9}, {"TB", 1e12}, {"B", 1}}
	for _, u := range units {
		if n, ok := strings.CutSuffix(s, u.suffix); ok {
			f, err := strconv.ParseFloat(strings.TrimSpace(n), 64)
			if err != nil || f < 0 {
				return 0
			}
			return int64(f * u.size)
		}
	}
	return 0
}

// Restarted is the body of POST …/restart: how many containers.
type Restarted struct {
	Restarted int `json:"restarted"`
}

// restartScript restarts containers by id under the host's lock, as the
// engine's stop, start and delete do (envops.go) and every deployment does:
// root, this installation's owner file, then fd 9 on apps/.lock. It does
// not wait for the lock: a deployment there means 409. The answer is one
// line, ferrybox:<word>.
const restartScript = `set -u
ans() { printf 'ferrybox:%s\n' "$*"; exit 0; }
[ "$(id -u)" = 0 ] || ans noroot
top=` + apps.ServerRoot + `
o=$1; shift
grep -q "\"id\" *: *\"$o\"" "$top/owner" 2>/dev/null || ans owner
exec 9>"$top/apps/.lock"
flock -n 9 || ans busy
docker restart "$@" >/dev/null || ans failed
ans ok`

// busy says whether the environment's newest deployment may still be
// changing its containers: not ended, unknown, or broken.
func busy(e apps.Environment) bool {
	if e.Deployment == nil {
		return false
	}
	switch e.Deployment.State {
	case apps.StateLive, apps.StateWentBack, apps.StateStopped:
		return false
	}
	return true
}

var errDeploying = refuse(http.StatusConflict, "deploying", "A deployment of this environment is running or needs a look. Restart when it is over.")

// serveRestart restarts one service's running containers of the live
// version (or, before there is one, of the newest), or the data container
// of a data service. Never a job: that would run it again. Not while a
// deployment may be changing the containers; it holds the host's lock and
// does not wait for it.
func (s *Service) serveRestart(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	service := r.PathValue("service")
	e, host, err := s.environment(r)
	if err != nil {
		return err
	}
	if busy(e) {
		return errDeploying
	}
	h, err := s.link(ctx, host)
	if err != nil {
		return err
	}
	cs, err := s.ofService(ctx, h, e, service)
	if err != nil {
		return err
	}
	if cs[0].Kind == apps.KindJob {
		return refuse(http.StatusConflict, "job", "%s runs once with each deployment. Restarting it would run it again.", service)
	}
	want := cs[0].Version // newest
	if e.Current > 0 && cs[0].Kind != apps.KindData {
		want = e.Current
	}
	var ids []string
	for _, c := range cs {
		if c.Version == want && c.State == "running" {
			ids = append(ids, c.ID)
		}
	}
	if len(ids) == 0 {
		return refuse(http.StatusConflict, "not_running", "%s is not running, so there is nothing to restart.", service)
	}
	owner, err := s.Record.Installation(ctx)
	if err != nil {
		return err
	}
	if !hexID(owner) {
		return errors.New("apps: the installation id is not one ferrybox makes")
	}
	out, err := h.Run(ctx, append([]string{"sh", "-c", restartScript, "sh", owner}, ids...), nil)
	if err != nil {
		return err
	}
	switch strings.TrimSpace(string(out)) {
	case "ferrybox:ok":
	case "ferrybox:busy":
		return errDeploying
	case "ferrybox:owner":
		return refuse(http.StatusConflict, "other_owner", "Another ferrybox manages this host, or none: nothing was restarted.")
	case "ferrybox:noroot":
		return refuse(http.StatusBadGateway, "no_root", "ferrybox is not root on this host, so it can't restart containers there.")
	default:
		return refuse(http.StatusBadGateway, "failed", "The restart did not work. Look at the host, then try again.")
	}
	s.logger().Info("restarted a service", "app", e.App, "environment", e.Name, "service", service)
	s.record(history.Event{Kind: history.Change, Object: e.App + "/" + e.Name, Result: history.Info,
		Text: "Restarted " + service, Detail: fmt.Sprintf("on %s", host), Link: appLink(e.App, e.Name)})
	s.changed(apps.ChangeApps, 0)
	api.WriteJSON(w, http.StatusOK, Restarted{len(ids)})
	return nil
}
