package ops

import (
	"bufio"
	"bytes"
	"encoding/json"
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
	for _, c := range cs {
		if c.App != e.App || c.Environment != e.Name {
			continue
		}
		out.Containers = append(out.Containers, Usage{Name: c.Name, Service: c.Service, Kind: c.Kind, Version: c.Version, State: c.State})
		if c.State == "running" {
			running = append(running, c.Name)
		}
	}
	if len(running) > 0 {
		b, err := h.Run(ctx, append([]string{"docker", "stats", "--no-stream", "--format", "{{json .}}"}, running...), nil)
		if err != nil {
			return err
		}
		stats := parseStats(b)
		for i := range out.Containers {
			if st, ok := stats[out.Containers[i].Name]; ok {
				u := &out.Containers[i]
				u.Memory, u.MemoryLimit, u.CPU = st.Memory, st.MemoryLimit, st.CPU
			}
		}
	}
	api.WriteJSON(w, http.StatusOK, out)
	return nil
}

// parseStats reads `docker stats --format '{{json .}}'`: one object a line.
func parseStats(b []byte) map[string]Usage {
	out := map[string]Usage{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		var st struct {
			Name     string `json:"Name"`
			CPUPerc  string `json:"CPUPerc"`
			MemUsage string `json:"MemUsage"`
		}
		if json.Unmarshal(sc.Bytes(), &st) != nil || st.Name == "" {
			continue
		}
		u := Usage{}
		u.CPU, _ = strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(st.CPUPerc), "%"), 64)
		used, limit, _ := strings.Cut(st.MemUsage, "/")
		u.Memory, u.MemoryLimit = bytesOf(used), bytesOf(limit)
		out[st.Name] = u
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

// Restarted is the body of POST …/restart.
type Restarted struct {
	Restarted []string `json:"restarted"`
}

// serveRestart restarts one service's containers of the live version (or,
// before there is one, of the newest), or the data container of a data
// service.
func (s *Service) serveRestart(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	service := r.PathValue("service")
	e, host, err := s.environment(r)
	if err != nil {
		return err
	}
	h, err := s.link(ctx, host)
	if err != nil {
		return err
	}
	cs, err := s.ofService(ctx, h, e, service)
	if err != nil {
		return err
	}
	want := cs[0].Version // newest
	if e.Current > 0 && cs[0].Kind != apps.KindData {
		want = e.Current
	}
	var names []string
	for _, c := range cs {
		if c.Version == want {
			names = append(names, c.Name)
		}
	}
	if len(names) == 0 {
		return refuse(http.StatusNotFound, "not_found", "No container of %s's version %d runs.", service, want)
	}
	if _, err := h.Run(ctx, append([]string{"docker", "restart"}, names...), nil); err != nil {
		return err
	}
	s.logger().Info("restarted a service", "app", e.App, "environment", e.Name, "service", service)
	s.record(history.Event{Kind: history.Change, Object: e.App + "/" + e.Name, Result: history.Info,
		Text: "Restarted " + service, Detail: fmt.Sprintf("on %s", host), Link: appLink(e.App, e.Name)})
	s.changed(apps.ChangeApps, 0)
	api.WriteJSON(w, http.StatusOK, Restarted{names})
	return nil
}
