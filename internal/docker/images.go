package docker

import (
	"context"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Image is an image on Docker's machine, by one of its names.
type Image struct {
	Name    string    `json:"name"` // postgres:17
	ID      string    `json:"id"`
	Size    int64     `json:"size"`
	Created time.Time `json:"created"`
	// Ports are those it says it listens on; Host is never set.
	Ports []Port `json:"ports"`
}

// Images is the body of GET /v1/docker/images, by name.
type Images struct {
	Images []Image `json:"images"`
}

// images lists the images that have a name.
func (c *Control) images(ctx context.Context) (Images, error) {
	out := Images{Images: []Image{}}
	cl, err := c.client()
	if err != nil {
		return out, err
	}
	ctx, cancel := context.WithTimeout(ctx, askFor)
	defer cancel()
	var list []struct {
		ID       string `json:"Id"`
		RepoTags []string
		Size     int64
		Created  int64
	}
	if err := cl.Get(ctx, "/images/json", nil, &list); err != nil {
		return out, err
	}
	// The list does not have the ports. An ID never changes what it means,
	// so each image is asked about once.
	var wg sync.WaitGroup
	few := make(chan struct{}, 6)
	here := map[string]bool{}
	for _, m := range list {
		here[m.ID] = true
		c.mu.Lock()
		_, known := c.exposes[m.ID]
		c.mu.Unlock()
		if known || len(m.RepoTags) == 0 {
			continue
		}
		few <- struct{}{}
		wg.Go(func() {
			defer func() { <-few }()
			if ports, err := imagePorts(ctx, cl, m.ID); err == nil {
				c.mu.Lock()
				c.exposes[m.ID] = ports
				c.mu.Unlock()
			}
		})
	}
	wg.Wait()
	c.mu.Lock()
	defer c.mu.Unlock()
	for id := range c.exposes {
		if !here[id] {
			delete(c.exposes, id)
		}
	}
	for _, m := range list {
		for _, name := range m.RepoTags {
			if strings.Contains(name, "<none>") {
				continue
			}
			ports := c.exposes[m.ID]
			if ports == nil {
				ports = []Port{}
			}
			out.Images = append(out.Images, Image{Name: name, ID: m.ID, Size: m.Size, Created: time.Unix(m.Created, 0).UTC(), Ports: ports})
		}
	}
	slices.SortFunc(out.Images, func(a, b Image) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

func imagePorts(ctx context.Context, cl *Client, id string) ([]Port, error) {
	var m struct {
		Config *struct{ ExposedPorts map[string]struct{} }
	}
	if err := cl.Get(ctx, "/images/"+url.PathEscape(id)+"/json", nil, &m); err != nil {
		return nil, err
	}
	out := []Port{}
	if m.Config == nil {
		return out, nil
	}
	for p := range m.Config.ExposedPorts {
		n, proto, _ := strings.Cut(p, "/")
		if port, err := strconv.Atoi(n); err == nil && port > 0 {
			if proto == "" {
				proto = "tcp"
			}
			out = append(out, Port{Container: port, Protocol: proto})
		}
	}
	slices.SortFunc(out, func(a, b Port) int {
		if a.Container != b.Container {
			return a.Container - b.Container
		}
		return strings.Compare(a.Protocol, b.Protocol)
	})
	return out, nil
}
