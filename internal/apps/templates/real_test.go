package templates

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// TestRealTemplates starts every template twice side by side on a test
// server, one template after the other, and waits until all is healthy.
// The server is a local container with Docker inside it (as part 4's
// TestRealHelper uses), named by FERRYBOX_TEMPLATES_TEST_SERVER. It removes
// everything it made on it.
func TestRealTemplates(t *testing.T) {
	server := os.Getenv("FERRYBOX_TEMPLATES_TEST_SERVER")
	if server == "" {
		t.Skip("set FERRYBOX_TEMPLATES_TEST_SERVER to a test server container with Docker inside")
	}
	sh := func(script string, stdin []byte) (string, error) {
		cmd := exec.Command("docker", "exec", "-i", server, "bash", "-ec", script)
		cmd.Stdin = bytes.NewReader(stdin)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	put := func(path string, data []byte) {
		t.Helper()
		if out, err := sh("install -m 0600 /dev/stdin "+path, data); err != nil {
			t.Fatalf("writing %s: %v\n%s", path, err, out)
		}
	}
	if out, err := sh("docker compose version", nil); err != nil {
		t.Fatalf("no docker compose on %s: %v\n%s", server, err, out)
	}

	// Answers with quotes, line breaks and ${…} arrive unchanged in the
	// server's docker compose too.
	t.Run("answers", func(t *testing.T) {
		tp, _ := Get("postgresql")
		v := strings.Join(nasty, " | ")
		f, err := tp.Fill(map[string]string{"POSTGRES_USER": v}, nil)
		if err != nil {
			t.Fatal(err)
		}
		sh("mkdir -p /root/fbx-templates/answers", nil)
		put("/root/fbx-templates/answers/compose.yaml", []byte(f.Inputs.Compose))
		put("/root/fbx-templates/answers/.env", []byte(envFile(f.Variables)))
		out, err := sh("cd /root/fbx-templates/answers && docker compose config --format json 2>/dev/null; rm -rf /root/fbx-templates/answers", nil)
		var m struct {
			Services map[string]struct {
				Environment map[string]string `json:"environment"`
			} `json:"services"`
		}
		if err != nil || json.Unmarshal([]byte(out), &m) != nil {
			t.Fatalf("docker compose config: %v\n%s", err, out)
		}
		if got := strings.ReplaceAll(m.Services["db"].Environment["POSTGRES_USER"], "$$", "$"); got != v {
			t.Fatalf("read back %q", got)
		}
	})

	for _, tp := range All() {
		t.Run(tp.Name, func(t *testing.T) {
			began := time.Now()
			var projects []string
			for i := 1; i <= 2; i++ {
				f, err := tp.Fill(nil, nil)
				if err != nil {
					t.Fatal(err)
				}
				project := fmt.Sprintf("fbxt_%s_%d", strings.ReplaceAll(tp.Name, "-", ""), i)
				dir := "/root/fbx-templates/" + project
				sh("mkdir -p "+dir, nil)
				put(dir+"/compose.yaml", []byte(f.Inputs.Compose))
				put(dir+"/.env", []byte(envFile(f.Variables)))
				projects = append(projects, project)
				t.Cleanup(func() { sh("cd "+dir+" && docker compose -p "+project+" down -v --remove-orphans; rm -rf "+dir, nil) })
			}
			// Both copies at once, side by side.
			errs := make(chan string, 2)
			for _, p := range projects {
				go func() {
					out, err := sh("cd /root/fbx-templates/"+p+" && docker compose -p "+p+" up -d --quiet-pull --wait --wait-timeout 420 2>&1", nil)
					if err != nil {
						out += "\n" + err.Error()
						logs, _ := sh("cd /root/fbx-templates/"+p+" && docker compose -p "+p+" ps -a; docker compose -p "+p+" logs --tail 40", nil)
						out += "\n" + logs
					} else {
						out = ""
					}
					errs <- out
				}()
			}
			for range projects {
				if e := <-errs; e != "" {
					t.Fatalf("not healthy:\n%s", e)
				}
			}
			for _, p := range projects {
				out, _ := sh("docker ps --filter label=com.docker.compose.project="+p+" --format '{{.Names}} {{.Status}}'", nil)
				lines := strings.Split(strings.TrimSpace(out), "\n")
				if len(lines) != len(tp.Services) {
					t.Fatalf("%s runs %q", p, out)
				}
				for _, l := range lines {
					if !strings.Contains(l, "(healthy)") {
						t.Fatalf("%s: %s", p, l)
					}
				}
				t.Logf("%s", strings.TrimSpace(out))
			}
			t.Logf("%s: both healthy in %s", tp.Name, time.Since(began).Round(time.Second))
		})
	}
}
