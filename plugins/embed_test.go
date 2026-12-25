package plugins

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

func TestAll(t *testing.T) {
	all, err := loadAll(files, order)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	hashes := map[string]bool{}
	for _, p := range all {
		ids = append(ids, p.ID)
		if len(p.Hash()) != 64 || hashes[p.Hash()] {
			t.Errorf("%s: bad hash %q", p.ID, p.Hash())
		}
		hashes[p.Hash()] = true
		if want := p.ID == "firewall" || p.ID == "sshd"; p.Guarded != want {
			t.Errorf("%s: guarded is %t", p.ID, p.Guarded)
		}
		if on := slices.Index(order, p.ID) < slices.Index(order, "swap"); p.Optional == on {
			t.Errorf("%s: optional is %t", p.ID, p.Optional)
		}
		for _, in := range p.Inputs {
			used := false
			for _, f := range p.Files() {
				used = used || strings.Contains(string(p.File(f)), "${"+in.Env()+":-}")
			}
			if !used {
				t.Errorf("%s: no script reads %s", p.ID, in.Env())
			}
		}
		b, err := json.Marshal(p)
		if err != nil || strings.Contains(string(b), "null") {
			t.Errorf("%s as JSON: %v %s", p.ID, err, b)
		}
		if got, ok := Get(p.ID); !ok || got.Hash() != p.Hash() {
			t.Errorf("Get(%s) is another one", p.ID)
		}
	}
	if !slices.Equal(ids, order) || len(All()) != len(order) {
		t.Errorf("order: %v", ids)
	}
	if _, ok := Get("lib"); ok {
		t.Error("lib is no plugin")
	}
	sshd, _ := Get("sshd")
	if want := []string{"check.sh", "install.sh", "lib/common.sh", "lib/guard.sh", "lib/ssh.sh", "plugin.json", "settings.sh"}; !slices.Equal(sshd.Files(), want) {
		t.Errorf("sshd's files: %v", sshd.Files())
	}
	sshd.File("check.sh")[0] = 'x'
	if sshd.File("check.sh")[0] != '#' || sshd.File("nothing") != nil {
		t.Error("File")
	}
}

// fake is a set of two plugins to break.
func fake() fstest.MapFS {
	meta := func(id string) *fstest.MapFile {
		return &fstest.MapFile{Data: []byte(`{"id":"` + id + `","name":"A","version":"1","summary":"Does it","os":["debian"],"needs":[],"conflicts":[],
			"ports":[],"inputs":[{"id":"size","label":"Size","kind":"text","required":false,"default":"","options":[],"help":""}],"trusts":"","notes":[],"base":false,"optional":true,"guarded":false}`)}
	}
	text := func(s string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(s)} }
	return fstest.MapFS{
		"a/plugin.json": meta("a"), "a/check.sh": text(`. "$here/lib/common.sh"`), "a/install.sh": text("true"),
		"b/plugin.json": meta("b"), "b/check.sh": text("true"), "b/install.sh": text("true"),
		"lib/common.sh": text("one"), "lib/other.sh": text("two"),
	}
}

func TestHash(t *testing.T) {
	hash := func(change func(fstest.MapFS)) string {
		f := fake()
		change(f)
		all, err := loadAll(f, []string{"a", "b"})
		if err != nil {
			t.Fatal(err)
		}
		return all[0].Hash()
	}
	was := hash(func(fstest.MapFS) {})
	if hash(func(fstest.MapFS) {}) != was {
		t.Error("not stable")
	}
	for name, change := range map[string]func(fstest.MapFS){
		"plugin.json": func(f fstest.MapFS) { f["a/plugin.json"].Data = append(f["a/plugin.json"].Data, ' ') },
		"a script":    func(f fstest.MapFS) { f["a/install.sh"].Data = []byte("false") },
		"a shared one": func(f fstest.MapFS) {
			f["lib/common.sh"].Data = []byte("changed")
		},
		"a new file": func(f fstest.MapFS) { f["a/more.sh"] = &fstest.MapFile{Data: []byte("x")} },
	} {
		if hash(change) == was {
			t.Errorf("%s changed and the hash did not", name)
		}
	}
	if hash(func(f fstest.MapFS) { f["lib/other.sh"].Data = nil; f["b/check.sh"].Data = []byte("x") }) != was {
		t.Error("what a does not use changed its hash")
	}
}

func TestStrict(t *testing.T) {
	replace := func(old, new string) func(fstest.MapFS) {
		return func(f fstest.MapFS) {
			s := string(f["b/plugin.json"].Data)
			if !strings.Contains(s, old) {
				panic(old)
			}
			f["b/plugin.json"].Data = []byte(strings.Replace(s, old, new, 1))
		}
	}
	for want, change := range map[string]func(fstest.MapFS){
		`unknown field "nice"`:           replace(`"base"`, `"nice":1,"base"`),
		"notes is missing":               replace(`"notes":[],`, ``),
		"needs is missing":               replace(`"needs":[]`, `"needs":null`),
		"something after the end":        func(f fstest.MapFS) { f["b/plugin.json"].Data = append(f["b/plugin.json"].Data, '1') },
		"guarded is missing":             replace(`,"guarded":false`, ``),
		"an addon must be optional":      replace(`"optional":true`, `"optional":false`),
		`the id is "c"`:                  replace(`"id":"b"`, `"id":"c"`),
		"bad id":                         replace(`"id":"b"`, `"id":"../b"`),
		"bad version":                    replace(`"version":"1"`, `"version":"new"`),
		"summary must be one plain line": replace("Does it", `Does\nit`),
		"bad os":                         replace(`"debian"`, `"alpine"`),
		"bad port":                       replace(`"ports":[]`, `"ports":[{"port":0,"proto":"tcp","why":"x"}]`),
		"bad kind":                       replace(`"kind":"text"`, `"kind":"password"`),
		"a select needs options":         replace(`"kind":"text"`, `"kind":"select"`),
		"only a select has options":      replace(`"options":[]`, `"options":["x"]`),
		"ferrybox uses this name itself": replace(`"id":"size"`, `"id":"login_user"`),
		`input "Size"`:                   replace(`"id":"size"`, `"id":"Size"`),
		"needs c, which does not":        replace(`"needs":[]`, `"needs":["c"]`),
		"a bad conflict b":               replace(`"conflicts":[]`, `"conflicts":["b"]`),
		"comes after an addon":           replace(`"base":false`, `"base":true`),
		"guarded is true":                replace(`"guarded":false`, `"guarded":true`),
		"no check.sh":                    func(f fstest.MapFS) { delete(f, "b/check.sh") },
		"c is not in the order":          func(f fstest.MapFS) { f["c/plugin.json"] = f["b/plugin.json"] },
		"guarded is false, but a script": func(f fstest.MapFS) {
			f["b/install.sh"].Data = []byte("lib/guard.sh")
			f["lib/guard.sh"] = f["lib/other.sh"]
		},
		"open b/plugin.json: file does n": func(f fstest.MapFS) { delete(f, "b/plugin.json") },
	} {
		f := fake()
		change(f)
		if _, err := loadAll(f, []string{"a", "b"}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q, got %v", want, err)
		}
	}
}

// TestScripts checks the texts themselves: they parse, stay inside POSIX sh,
// and keep the rules that no container test would notice.
func TestScripts(t *testing.T) {
	scripts, _ := filepath.Glob("*/*.sh")
	if len(scripts) < 2*len(order) {
		t.Fatalf("only %v", scripts)
	}
	pipe := regexp.MustCompile(`(curl|wget)[^\n]*\|\s*(sudo\s+)?(ba|da)?sh\b`)
	for _, name := range scripts {
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		text := string(b)
		if pipe.MatchString(text) {
			t.Errorf("%s pipes a download into a shell", name)
		}
		base := filepath.Base(name)
		if base == "check.sh" && !strings.Contains(text, "\nchecking\n") {
			t.Errorf("%s does not say checking: a failing command would mean \"not done\"", name)
		}
		if base == "check.sh" || base == "install.sh" {
			if !strings.HasPrefix(text, "#!/bin/sh\n") || !strings.Contains(text, `. "$here/lib/common.sh"`) {
				t.Errorf("%s does not start like the others", name)
			}
		}
	}
	for _, shell := range []string{"sh", "dash"} {
		if _, err := exec.LookPath(shell); err != nil {
			continue
		}
		for _, name := range scripts {
			if out, err := exec.Command(shell, "-n", name).CombinedOutput(); err != nil {
				t.Errorf("%s -n %s: %v\n%s", shell, name, err, out)
			}
		}
	}
	if _, err := exec.LookPath("shellcheck"); err != nil {
		t.Log("no shellcheck here: the scripts were not checked with it")
		return
	}
	// Each file alone: what another file sets or reads is not known (SC1091, SC2034,
	// SC2154). SC2015 is about "a && b || c", used here only where c ends the script or the round of a loop.
	if out, err := exec.Command("shellcheck", append([]string{"-s", "sh", "-e", "SC1091,SC2015,SC2034,SC2154"}, scripts...)...).CombinedOutput(); err != nil {
		t.Errorf("shellcheck: %v\n%s", err, out)
	}
}
