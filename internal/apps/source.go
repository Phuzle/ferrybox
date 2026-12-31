package apps

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// ImageSource gives versions of an app that is one image from a registry.
type ImageSource struct{ Registry *Registry }

func (ImageSource) Kind() SourceKind { return SourceImage }

// Fetch reads the image's manifest: its digest is the revision. The service
// is "web" when the image says it listens on a port, else "app"; each
// VOLUME of the image gets a named volume, so its data outlives updates.
func (s ImageSource) Fetch(ctx context.Context, ref SourceRef) (Inputs, error) {
	if ref.Image == "" {
		return Inputs{}, errors.New("no image given")
	}
	info, err := s.Registry.Inspect(ctx, ref.Image)
	if err != nil {
		return Inputs{}, err
	}
	pi := anyPlatform(info)
	svc := Service{Name: "app", Kind: KindWorker, Runtime: RuntimeImage}
	if len(pi.Ports) > 0 {
		svc.Name, svc.Kind, svc.Port = "web", KindWeb, pi.Ports[0]
	}
	mounts := map[string]string{}
	for i, v := range pi.Volumes {
		name := "data"
		if i > 0 {
			name = fmt.Sprintf("data-%d", i+1)
		}
		mounts[name] = v
		svc.Volumes = append(svc.Volumes, name)
	}
	svc.Parallel = svc.Kind == KindWeb && len(svc.Volumes) == 0
	return Inputs{
		Compose:  ImageCompose(svc, ref.Image, mounts),
		Images:   []ImagePin{{Service: svc.Name, Ref: ref.Image, Digest: info.Digest}},
		Services: []Service{svc},
		Revision: info.Digest,
	}, nil
}

// Latest is the image's digest now.
func (s ImageSource) Latest(ctx context.Context, ref SourceRef) (string, error) {
	info, err := s.Registry.Inspect(ctx, ref.Image)
	return info.Digest, err
}

func anyPlatform(info ImageInfo) PlatformInfo {
	for _, p := range []Platform{AMD64, ARM64} {
		if pi, ok := info.Platforms[p]; ok {
			return pi
		}
	}
	for _, pi := range info.Platforms {
		return pi
	}
	return PlatformInfo{}
}

// ImageCompose is the compose file ferrybox writes for one image: the
// service, its named volumes (name: folder) and its variables, each read
// from .env (Service.Env). docker compose reads JSON as YAML.
func ImageCompose(svc Service, image string, mounts map[string]string) string {
	s := map[string]any{"image": image}
	if len(svc.Env) > 0 {
		env := map[string]any{}
		for _, n := range svc.Env {
			env[n] = "${" + n + "}"
		}
		s["environment"] = env
	}
	if svc.Kind == KindWeb && svc.Port > 0 {
		s["expose"] = []any{fmt.Sprint(svc.Port)}
	}
	f := map[string]any{"services": map[string]any{svc.Name: s}}
	if len(mounts) > 0 {
		var vols []any
		top := map[string]any{}
		for _, name := range slices.Sorted(maps.Keys(mounts)) {
			vols = append(vols, name+":"+mounts[name])
			top[name] = map[string]any{}
		}
		s["volumes"] = vols
		f["volumes"] = top
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	_ = enc.Encode(f)
	return b.String()
}

// ComposeSource gives versions of an app from the compose file the user
// gave, stored with the app. Its images are pinned by the engine, once the
// host's docker compose has read the file.
type ComposeSource struct{}

func (ComposeSource) Kind() SourceKind { return SourceCompose }

func (ComposeSource) Fetch(_ context.Context, ref SourceRef) (Inputs, error) {
	if strings.TrimSpace(ref.Compose) == "" {
		return Inputs{}, errors.New("no compose file given")
	}
	if len(ref.Compose) > 200<<10 {
		return Inputs{}, errors.New("the compose file is longer than 200 KB")
	}
	return Inputs{Compose: ref.Compose, Revision: textSum(ref.Compose)}, nil
}

// Latest is the file's own sum: it changes only when the user changes it.
func (ComposeSource) Latest(_ context.Context, ref SourceRef) (string, error) {
	return textSum(ref.Compose), nil
}

func textSum(s string) string {
	sum := sha256.Sum256([]byte(s))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// PinImages finds the digest of every service's image in docker compose's
// model, for the host's processor. An image already pinned by digest is
// checked. The sizes are added up, for the room check.
func PinImages(ctx context.Context, r *Registry, model []byte, platform Platform) (map[string]ImagePin, int64, []string, error) {
	var m struct {
		Services map[string]struct {
			Image   string `json:"image"`
			Volumes []struct {
				Type   string `json:"type"`
				Target string `json:"target"`
			} `json:"volumes"`
		} `json:"services"`
	}
	if err := json.Unmarshal(model, &m); err != nil {
		return nil, 0, nil, fmt.Errorf("docker compose's model makes no sense: %w", err)
	}
	pins := map[string]ImagePin{}
	var size int64
	var warnings []string
	seen := map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(m.Services)) {
		img := m.Services[name].Image
		if img == "" {
			continue
		}
		info, err := r.Inspect(ctx, img)
		if err != nil {
			return nil, 0, nil, err
		}
		pi, ok := info.Platforms[platform]
		if !ok && platform != "" {
			return nil, 0, nil, fmt.Errorf("%s is not made for this host's processor (%s)", img, platform)
		}
		if !seen[info.Digest] {
			size += pi.Size
			seen[info.Digest] = true
		}
		var bare []string
		for _, v := range pi.Volumes {
			if !slices.ContainsFunc(m.Services[name].Volumes, func(x struct {
				Type   string `json:"type"`
				Target string `json:"target"`
			}) bool {
				return x.Type == "volume" && strings.TrimRight(x.Target, "/") == strings.TrimRight(v, "/")
			}) {
				bare = append(bare, v)
			}
		}
		if len(bare) > 0 {
			warnings = append(warnings, fmt.Sprintf("%s: the image keeps data in %s. Without a named volume there, that data goes at every update.",
				name, strings.Join(bare, ", ")))
		}
		pins[name] = ImagePin{Service: name, Ref: img, Digest: info.Digest, Platform: platform}
	}
	return pins, size, warnings, nil
}
