package apps

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestParseRef(t *testing.T) {
	cases := map[string][4]string{
		"nginx":                          {"docker.io", "library/nginx", "latest", ""},
		"louislam/uptime-kuma:2":         {"docker.io", "louislam/uptime-kuma", "2", ""},
		"ghcr.io/example/shop:1.4":       {"ghcr.io", "example/shop", "1.4", ""},
		"localhost:5000/shop@" + digestA: {"localhost:5000", "shop", "", digestA},
		"n8nio/n8n:1.80@" + digestA:      {"docker.io", "n8nio/n8n", "1.80", digestA},
	}
	for ref, want := range cases {
		r, repo, tag, d, err := ParseRef(ref)
		if err != nil || [4]string{r, repo, tag, d} != want {
			t.Errorf("%s: %v %v %v %v %v", ref, r, repo, tag, d, err)
		}
	}
	for _, bad := range []string{"", "-x", "Nginx", "a b", "x:tag:tag", "x@sha256:123", "$(reboot)"} {
		if _, _, _, _, err := ParseRef(bad); err == nil {
			t.Errorf("%q went through", bad)
		}
	}
}

// fakeRegistry serves one public image (an index for two processors) and
// one private image, with tokens as Docker Hub and ghcr.io give them.
func fakeRegistry(t *testing.T) (*httptest.Server, string) {
	blobs := map[string]string{}
	put := func(s string) string {
		sum := sha256.Sum256([]byte(s))
		d := "sha256:" + hex.EncodeToString(sum[:])
		blobs[d] = s
		return d
	}
	cfgAMD := put(`{"os":"linux","architecture":"amd64","config":{"ExposedPorts":{"3001/tcp":{}},"Volumes":{"/app/data":{}},"Healthcheck":{"Test":["CMD","true"]}}}`)
	cfgARM := put(`{"os":"linux","architecture":"arm64","config":{"ExposedPorts":{"3001/tcp":{}},"Volumes":{"/app/data":{}}}}`)
	mAMD := put(fmt.Sprintf(`{"mediaType":%q,"config":{"digest":%q},"layers":[{"size":100},{"size":50}]}`, mediaManifest, cfgAMD))
	mARM := put(fmt.Sprintf(`{"mediaType":%q,"config":{"digest":%q},"layers":[{"size":90}]}`, mediaManifest, cfgARM))
	index := put(fmt.Sprintf(`{"mediaType":%q,"manifests":[{"digest":%q,"platform":{"os":"linux","architecture":"amd64"}},
		{"digest":%q,"platform":{"os":"linux","architecture":"arm64","variant":"v8"}},{"digest":"sha256:00","platform":{"os":"windows","architecture":"amd64"}}]}`,
		mediaIndex, mAMD, mARM))
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			if r.URL.Query().Get("scope") == "repository:example/kuma:pull" && r.Header.Get("Authorization") == "" {
				fmt.Fprint(w, `{"token":"t0k"}`)
				return
			}
			http.Error(w, "denied", http.StatusUnauthorized)
			return
		}
		if r.Header.Get("Authorization") != "Bearer t0k" {
			w.Header().Set("WWW-Authenticate", `Bearer realm="`+srv.URL+`/token",service="fake"`)
			http.Error(w, "auth", http.StatusUnauthorized)
			return
		}
		rest, ok := strings.CutPrefix(r.URL.Path, "/v2/example/kuma/")
		if !ok {
			http.Error(w, "no", http.StatusNotFound)
			return
		}
		kind, ref, _ := strings.Cut(rest, "/")
		if kind == "manifests" && ref == "2" {
			ref = index
		}
		body, ok := blobs[ref]
		if !ok {
			http.Error(w, "no", http.StatusNotFound)
			return
		}
		w.Header().Set("Docker-Content-Digest", ref)
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv, index
}

func TestRegistryInspect(t *testing.T) {
	srv, index := fakeRegistry(t)
	r := &Registry{HTTP: srv.Client(), Base: map[string]string{"registry.example.com": srv.URL}}
	info, err := r.Inspect(context.Background(), "registry.example.com/example/kuma:2")
	if err != nil {
		t.Fatal(err)
	}
	if info.Digest != index || len(info.Platforms) != 2 {
		t.Fatalf("%+v", info)
	}
	amd := info.Platforms[AMD64]
	if amd.Size != 150 || !slices.Equal(amd.Ports, []int{3001}) || !slices.Equal(amd.Volumes, []string{"/app/data"}) || !amd.Health {
		t.Fatalf("amd64: %+v", amd)
	}
	if info.Platforms[ARM64].Size != 90 || info.Platforms[ARM64].Health {
		t.Fatalf("arm64: %+v", info.Platforms[ARM64])
	}
	// By digest, checked.
	if _, err := r.Inspect(context.Background(), "registry.example.com/example/kuma@"+index); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Inspect(context.Background(), "registry.example.com/example/kuma@"+digestB); !errors.Is(err, ErrNoImage) {
		t.Fatalf("an unknown digest: %v", err)
	}
	if _, err := r.Inspect(context.Background(), "registry.example.com/example/private:1"); !errors.Is(err, ErrNeedsLogin) {
		t.Fatalf("a private image: %v", err)
	}

	src := ImageSource{Registry: r}
	in, err := src.Fetch(context.Background(), SourceRef{Kind: SourceImage, Image: "registry.example.com/example/kuma:2"})
	if err != nil {
		t.Fatal(err)
	}
	s := in.Services[0]
	if s.Name != "web" || s.Kind != KindWeb || s.Port != 3001 || s.Parallel || !slices.Equal(s.Volumes, []string{"data"}) {
		t.Fatalf("service %+v", s)
	}
	if !strings.Contains(in.Compose, `"data:/app/data"`) || in.Images[0].Digest != index || in.Revision != index {
		t.Fatalf("inputs %+v", in)
	}
	model := []byte(`{"services": {"web": {"image": "registry.example.com/example/kuma:2", "volumes": [{"type": "volume", "source": "data", "target": "/app/data"}]},
		"side": {"image": "registry.example.com/example/kuma:2"}}}`)
	pins, size, warnings, err := PinImages(context.Background(), r, model, ARM64)
	if err != nil || pins["web"].Digest != index || pins["side"].Platform != ARM64 || size != 90 {
		t.Fatalf("pins %+v size %d err %v", pins, size, err)
	}
	if len(warnings) != 1 || !strings.HasPrefix(warnings[0], "side:") {
		t.Fatalf("warnings %v", warnings)
	}
}
