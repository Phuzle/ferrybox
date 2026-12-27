package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/probe/judge"
	"github.com/Phuzle/ferrybox/internal/probe/store"
)

// HealthFile is the health part's answer, in its run folder.
const HealthFile = "health"

// AskDocker is the optional part, which runs as root once a minute and ends:
// it asks Docker's socket which containers run, and writes their names and
// whether their health checks fail to a file. It asks nothing else, takes no
// input, and has no network.
func AskDocker(ctx context.Context, socket, dir string, now time.Time) error {
	c := http.Client{Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, "unix", socket)
		},
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker/containers/json", nil)
	if err != nil {
		return err
	}
	res, err := c.Do(req)
	if err != nil {
		return errors.New("Docker does not answer")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("Docker answered with %d", res.StatusCode)
	}
	var list []struct {
		ID     string `json:"Id"`
		Names  []string
		Status string
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(&list); err != nil {
		return errors.New("Docker's answer cannot be read")
	}
	out := healthy{At: now.UTC().Truncate(time.Second), Containers: map[string]judge.Health{}}
	for _, c := range list {
		if len(c.ID) < 12 {
			continue
		}
		h := judge.Health{Healthy: !strings.Contains(c.Status, "(unhealthy)")}
		if len(c.Names) > 0 {
			h.Name = strings.TrimPrefix(c.Names[0], "/")
		}
		out.Containers[c.ID[:12]] = h
	}
	b, err := json.Marshal(out)
	if err != nil {
		return err
	}
	return store.WriteWhole(filepath.Join(dir, HealthFile), b, 0o640, false)
}
