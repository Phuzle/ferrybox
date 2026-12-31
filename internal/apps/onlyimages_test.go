package apps

import (
	"fmt"
	"strings"
	"testing"
)

// OnlyImages does not rely on Copy to refuse what it refuses today: a
// version that has more than the live one, however it got there, waits for a
// person.
func TestOnlyImages(t *testing.T) {
	version := func(n int, tag, service, top string) *Version {
		compose := fmt.Sprintf(`{"name": %q, "services": {"web": {"image": "ghcr.io/example/shop:%s@sha256:%d", "container_name": %q,
			"labels": {"com.phuzle.ferrybox.version": "%d"}%s}}, "networks": {"env": {"external": true}}%s}`,
			fmt.Sprintf(ProjectName, "shop", "production", n), tag, n, fmt.Sprintf(ContainerName, "shop", "production", "web", n), n, service, top)
		return &Version{App: "shop", Environment: "production", Number: n, Compose: compose, Images: []ImagePin{{Service: "web", Ref: "ghcr.io/example/shop:" + tag}},
			Services: []Service{{Name: "web", Kind: KindWeb, Port: 80}}, Changed: []string{"a"}, Variables: 3,
			From: VersionFrom{Source: SourceRef{Kind: SourceCode, Via: ViaGH, Repo: "example/shop", Branch: "main"}, Revision: fmt.Sprint(n)}}
	}
	old := version(1, "1", "", "")
	if why := OnlyImages(old, version(2, "2", "", "")); why != "" {
		t.Fatalf("a newer image: %s", why)
	}
	for name, c := range map[string]*Version{
		"a host folder": version(2, "2", `, "volumes": [{"type": "bind", "source": "/etc", "target": "/x"}]`, ""),
		"privileged":    version(2, "2", `, "privileged": true`, ""),
		"host network":  version(2, "2", `, "network_mode": "host"`, ""),
		"a port":        version(2, "2", `, "ports": ["2222:22"]`, ""),
		"a label":       strip(version(2, "2", "", ""), `"labels": {`, `"labels": {"site": "other.example.test", `),
		"a volume":      version(2, "2", "", `, "volumes": {"v": {}}`),
		"another name":  strip(version(2, "2", "", ""), `"container_name": "`, `"container_name": "x`),
		"no sense":      {App: "shop", Compose: "{", From: old.From, Images: old.Images, Services: old.Services, Changed: old.Changed, Variables: 3},
		"none":          nil,
	} {
		if why := OnlyImages(old, c); why == "" {
			t.Errorf("%s went through", name)
		}
	}
	for name, change := range map[string]func(v *Version){
		"the service's port":  func(v *Version) { v.Services[0].Port = 81 },
		"another service":     func(v *Version) { v.Services = append(v.Services, Service{Name: "x"}) },
		"a service less":      func(v *Version) { v.Services = nil },
		"another registry":    func(v *Version) { v.Images[0].Ref = "other.example.test/example/shop:2" },
		"another repository":  func(v *Version) { v.Images[0].Ref = "ghcr.io/example/shop2:2" },
		"an image less":       func(v *Version) { v.Images = nil },
		"what was left out":   func(v *Version) { v.Changed = []string{"a", "web: its ports on the host (2222:22) are left out"} },
		"the variables":       func(v *Version) { v.Variables = 4 },
		"a data service":      func(v *Version) { v.Written = []WrittenFile{{Path: DataFile, Content: "{}"}} },
		"another repo":        func(v *Version) { v.From.Source.Repo = "someone/shop" },
		"another branch":      func(v *Version) { v.From.Source.Branch = "next" },
		"another kind of app": func(v *Version) { v.From.Source = SourceRef{Kind: SourceCompose} },
	} {
		v := version(2, "2", "", "")
		change(v)
		if why := OnlyImages(old, v); why == "" {
			t.Errorf("%s went through", name)
		}
	}
	if OnlyImages(nil, old) == "" {
		t.Error("the first version went through")
	}
}

func strip(v *Version, old, new string) *Version {
	v.Compose = strings.Replace(v.Compose, old, new, 1)
	return v
}
