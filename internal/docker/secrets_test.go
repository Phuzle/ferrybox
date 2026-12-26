package docker

import (
	"slices"
	"strings"
	"testing"
)

// Put together here, so that no scanner takes them for real ones.
var (
	fakeHex   = strings.Repeat("9f3a", 10)
	fakeMixed = "aB3" + "xZ9qL2mN8pR4tV6wY1"
	fakeJWT   = "eyJ" + "hbGciOiJIUzI1NiJ9" + ".eyJzdWIiOiIxIn0" + ".c2lnbmF0dXJl"
)

func TestHideEnv(t *testing.T) {
	hidden := []string{
		"POSTGRES_PASSWORD=x", "db_passwd=x", "API_KEY=1", "GITHUB_TOKEN=abc", "CLIENT_SECRET=abc", "AUTH=x", "SESSION_COOKIE=x", "SENTRY_DSN=x",
		"DATABASE=postgres://app:hunter2@db:5432/app", "CACHE=redis://:hunter2@cache", "URL=https://tok@host/x",
		"SETTING=" + fakeHex, "SETTING=" + fakeMixed, "SETTING=" + fakeJWT, "AWS_ID=AKIA" + "ABCDEFGHIJKLMNOP", "SETTING=ghp_" + fakeMixed,
		`CONFIG={"user":"a","password":"b"}`, "OPTS=--requirepass=x --port=1", "CERT=-----BEGIN PRIVATE KEY-----\nabc", "SETTING=qwertyuiopasdfghjklzxcvbnm",
	}
	for _, e := range hidden {
		v := HideEnv([]string{e})[0]
		if !v.Hidden || v.Value != "" || v.Name != strings.SplitN(e, "=", 2)[0] {
			t.Errorf("%s is shown: %+v", e, v)
		}
	}
	shown := []string{
		"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin", "PWD=/srv/app", "LANG=C.UTF-8", "NODE_ENV=production", "PORT=8080", "PASSWORD=",
		"DATABASE_HOST=db.internal.example.com", "URL=http://api:8080/v1", "PGDATA=/var/lib/postgresql/18/docker", "TZ=Europe/Berlin", "NODE_VERSION=24.11.1",
		"JAVA_OPTS=-Xmx512m -XX:MaxRAMPercentage=75", "BUILT=2026-06-01T10:00:00Z", "EMPTY", "IMAGE=registry.example.com/team/service-name:1.2.3",
	}
	for _, e := range shown {
		name, value, _ := strings.Cut(e, "=")
		if v := HideEnv([]string{e})[0]; v.Hidden || v.Name != name || v.Value != value {
			t.Errorf("%s is hidden: %+v", e, v)
		}
	}
}

func TestHideArgs(t *testing.T) {
	for in, want := range map[string]string{
		"redis-server --requirepass hunter2 --port 6379": "redis-server --requirepass • --port 6379",
		"app --api-key=abc -v serve":                     "app --api-key=• -v serve",
		"mysqladmin -phunter2 ping":                      "mysqladmin -p• ping",
		"mongod --port 27017 -p hunter2":                 "mongod --port 27017 -p •",
		"redis-cli -a hunter2 ping":                      "redis-cli -a • ping",
		"nginx -g daemon-off":                            "nginx -g daemon-off",
		"app -port=80 --config /etc/app/config.yaml":     "app -port=80 --config /etc/app/config.yaml",
		"node " + fakeMixed:                              "node •",
	} {
		got := HideArgs(strings.Fields(in))
		if want := strings.Fields(strings.ReplaceAll(want, "•", Hidden)); !slices.Equal(got, want) {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	got := HideArgs([]string{"sh", "-c", "export DB_PASSWORD=hunter2 && mysql -u root -phunter2 && curl -u me:hunter2 http://x && redis-cli -a hunter2 ping"})
	if strings.Contains(strings.Join(got, " "), "hunter2") || !strings.Contains(got[2], "curl -u me:") {
		t.Errorf("%q", got)
	}
}

func TestHideText(t *testing.T) {
	for _, line := range []string{
		"GET /v1/items/42 200 12ms", "2026-06-01T10:00:00.123456Z INFO listening on 0.0.0.0:8080", "java.lang.IllegalStateException at com.example.AbstractBeanFactory.create(AbstractBeanFactory.java:42)",
		"open /var/lib/app/data-2026/file.db: no such file", "connected to postgres://db:5432/app",
	} {
		if got := HideText(line); got != line {
			t.Errorf("%q became %q", line, got)
		}
	}
	for _, line := range []string{
		"login with password=hunter2 failed", `{"level":"info","token":"hunter2"}`, "Authorization: Bearer hunter2hunter2", "postgres://app:hunter2@db/x is down",
		"api_key: 'hunter2 and more'",
	} {
		if got := HideText(line); strings.Contains(got, "hunter2") || !strings.Contains(got, Hidden) {
			t.Errorf("%q became %q", line, got)
		}
	}
	if got := HideText("see postgres://app:pw@db/x now"); got != "see postgres://"+Hidden+"@db/x now" {
		t.Errorf("%q", got)
	}
}
