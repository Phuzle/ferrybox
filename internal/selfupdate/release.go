package selfupdate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// LatestURL is GitHub's answer for the newest release (never a draft or a
// pre-release).
const LatestURL = "https://api.github.com/repos/Phuzle/ferrybox/releases/latest"

// ReleasesURL is the releases page, for installs ferrybox cannot upgrade.
const ReleasesURL = "https://github.com/Phuzle/ferrybox/releases"

// Release is the part of GitHub's release answer ferrybox reads.
type Release struct {
	Tag string `json:"tag_name"`
	URL string `json:"html_url"`
	// Assets are the files of the release.
	Assets []Asset `json:"assets"`
}

// Asset is one file of a release.
type Asset struct {
	Name string `json:"name"`
	URL  string `json:"browser_download_url"`
	Size int64  `json:"size"`
}

// archive is the release's archive for this computer, the one the formula
// downloads; a zero Asset when there is none.
func (r Release) archive(goos, goarch string) Asset {
	for _, a := range r.Assets {
		if strings.HasSuffix(a.Name, "_"+goos+"_"+goarch+".tar.gz") {
			return a
		}
	}
	return Asset{}
}

// Checker asks GitHub for the latest release. It sends nothing about the
// user: an unauthenticated GET with User-Agent ferrybox/<version>, and the
// ETag of the last answer so an unchanged one costs no rate limit.
type Checker struct {
	// URL defaults to LatestURL; tests point it at an httptest server.
	URL string
	// Version is the running ferrybox's, for the User-Agent.
	Version string
	// Client defaults to one with a 15 s timeout.
	Client *http.Client

	mu   sync.Mutex
	etag string
	last Release
}

// Latest returns the newest release. A 304 answers the last one again.
func (c *Checker) Latest(ctx context.Context) (Release, error) {
	url := c.URL
	if url == "" {
		url = LatestURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return Release{}, err
	}
	req.Header.Set("User-Agent", "ferrybox/"+c.Version)
	req.Header.Set("Accept", "application/vnd.github+json")
	c.mu.Lock()
	if c.etag != "" {
		req.Header.Set("If-None-Match", c.etag)
	}
	c.mu.Unlock()
	client := c.Client
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return Release{}, err
	}
	defer resp.Body.Close()
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case resp.StatusCode == http.StatusNotModified && c.last.Tag != "":
		return c.last, nil
	case resp.StatusCode != http.StatusOK:
		io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return Release{}, fmt.Errorf("github answered %s", resp.Status)
	}
	var r Release
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&r); err != nil {
		return Release{}, fmt.Errorf("github's answer: %w", err)
	}
	if _, ok := parseVersion(r.Tag); !ok {
		return Release{}, errors.New("github's latest release has no version tag")
	}
	c.etag, c.last = resp.Header.Get("ETag"), r
	return r, nil
}
