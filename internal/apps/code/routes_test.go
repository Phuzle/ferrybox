//go:build unix

package code

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/apps"
)

// Naming code takes an unlocked page, whatever way it is reached.
func TestCodeRoutesLocked(t *testing.T) {
	h := newHome(t)
	r := newRig(t)
	r.svc.src.git.tool = h.source().git.tool
	dir := h.repo("shop", map[string]string{"compose.yaml": composeText})
	_, err := r.apps.Store().CreateApp(context.Background(), apps.App{Name: "shop", Source: apps.SourceRef{Kind: apps.SourceCompose, Compose: composeText}}, "app-1")
	if err != nil {
		t.Fatal(err)
	}
	r.open = false
	newApp := map[string]any{"name": "other", "host": "app-1"}
	for _, ref := range []apps.SourceRef{folder(dir), gitURL("https://git.example.test/a"), {Via: apps.ViaGH, Repo: "ana/shop"}, {Via: apps.ViaApp, Repo: "ana/shop"}} {
		ref.Kind = apps.SourceCode
		newApp["source"] = ref
		r.want(423, "POST", "/v1/apps/code/check", ref, `"locked"`)
		r.want(423, "PUT", "/v1/apps/shop/source", ref, `"locked"`)
		r.want(423, "POST", "/v1/apps/check", newApp, `"locked"`)
	}
	r.open = true
	out := r.want(200, "POST", "/v1/apps/code/check", folder(dir), `"branch":"main"`, `"file":"compose.yaml"`, `"subject":"change something"`)
	if !strings.Contains(out, h.git(dir, "rev-parse", "HEAD")) {
		t.Errorf("no commit: %s", out)
	}
	r.want(400, "POST", "/v1/apps/code/check", gitURL("ext::sh -c x"), `"code":"source"`)
	r.want(400, "POST", "/v1/apps/code/check", folder(filepath.Join(h.dir, "nothing")), `"code":"source"`)
}

// The source of an app changes only to what can be read, and only that of
// an app from code or a compose file.
func TestSetSource(t *testing.T) {
	h := newHome(t)
	r := newRig(t)
	r.svc.src.git.tool = h.source().git.tool
	ctx := context.Background()
	dir := h.repo("shop", map[string]string{"compose.yaml": composeText})
	for name, ref := range map[string]apps.SourceRef{"shop": {Kind: apps.SourceCompose, Compose: composeText}, "wiki": {Kind: apps.SourceImage, Image: "x"}} {
		if _, err := r.apps.Store().CreateApp(ctx, apps.App{Name: name, Source: ref}, "app-1"); err != nil {
			t.Fatal(err)
		}
	}
	bad := folder(dir)
	bad.Branch = "nothing"
	r.want(400, "PUT", "/v1/apps/shop/source", bad, "There is no branch nothing.")
	r.want(409, "PUT", "/v1/apps/wiki/source", folder(dir), `"wrong_kind"`)
	r.want(404, "PUT", "/v1/apps/none/source", folder(dir), `"not_found"`)
	good := folder(dir)
	good.URL, good.Compose = "https://ana:made-up@git.example.test/a", "left over"
	r.want(200, "PUT", "/v1/apps/shop/source", good)
	a, err := r.apps.Store().App(ctx, "shop")
	want := folder(dir)
	want.Branch = "main"
	if err != nil || a.Source.Branch != "main" || a.Source.Folder != dir || a.Source.URL != "" || a.Source.Compose != "" || a.Source.Via != want.Via {
		t.Errorf("%+v %v", a.Source, err)
	}
}
