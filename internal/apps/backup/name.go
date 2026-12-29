package backup

import (
	"context"
	"regexp"
	"slices"
	"strings"
)

// Which database of a server an app uses is asked of its container: the
// variables of its own image first, then the server's list. A name in
// ferrybox's record alone could be wrong (in the compose file, a secret,
// another name), and a backup of the wrong, empty database would look fine.

// envNames are the variables, in order, that name the app's database in the
// official images.
var envNames = map[string][]string{
	Postgres: {"POSTGRES_DB", "POSTGRES_USER"},
	MySQL:    {"MARIADB_DATABASE", "MYSQL_DATABASE"},
	MongoDB:  {"MONGO_INITDB_DATABASE"},
}

// restoreNameRE: names restores make, never the app's.
var restoreNameRE = regexp.MustCompile(`_(restore|before)_[0-9a-f]{8}$`)

// Databases lists the user databases of t's server (none for Redis).
func (e *Engine) Databases(ctx context.Context, t Target) ([]string, error) {
	if t.Kind == Redis {
		return nil, nil
	}
	if err := t.checkPlace(); err != nil {
		return nil, err
	}
	all, err := e.driver(t).list(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, n := range all {
		if !restoreNameRE.MatchString(n) {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out, nil
}

// FindDatabase says which database of t's server the app uses: picked (the
// user's choice, kept with the link) if it is there; else the one its
// container's variables name; else the only one. None, or several and no
// choice, is refused with the list.
func (e *Engine) FindDatabase(ctx context.Context, t Target, picked string) (string, error) {
	if t.Kind == Redis {
		return "", nil
	}
	list, err := e.Databases(ctx, t)
	if err != nil {
		return "", err
	}
	if picked != "" {
		if !slices.Contains(list, picked) {
			return "", refuse("%s has no database %q; it has %s", t.Container, picked, listText(list))
		}
		return picked, nil
	}
	env, _ := e.containerEnv(ctx, t.Container)
	for _, n := range envNames[t.Kind] {
		if v := env[n]; v != "" && slices.Contains(list, v) {
			return v, nil
		}
	}
	switch len(list) {
	case 1:
		return list[0], nil
	case 0:
		return "", refuse("%s has no database of its own yet", t.Container)
	}
	return "", refuse("%s has several databases (%s): pick the one to back up", t.Container, listText(list))
}

// containerEnv reads the variables envNames lists from a container's
// settings; no other value is kept.
func (e *Engine) containerEnv(ctx context.Context, container string) (map[string]string, error) {
	out, err := output(ctx, e.Run, []string{"docker", "inspect", "-f", "{{range .Config.Env}}{{println .}}{{end}}", container}, nil)
	if err != nil {
		return nil, err
	}
	want := map[string]bool{}
	for _, l := range envNames {
		for _, n := range l {
			want[n] = true
		}
	}
	m := map[string]string{}
	for _, l := range strings.Split(out, "\n") {
		if k, v, ok := strings.Cut(l, "="); ok && want[k] {
			m[k] = v
		}
	}
	return m, nil
}

func listText(l []string) string {
	if len(l) == 0 {
		return "none"
	}
	return strings.Join(l, ", ")
}
