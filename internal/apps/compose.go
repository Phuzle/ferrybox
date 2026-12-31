package apps

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// ferrybox's copy of a compose file.
//
// The user's file is first read by docker compose itself on the host
// (ComposeConfigScript: docker compose config --no-interpolate
// --no-env-resolution --format json), so that ferrybox works on compose's own
// model and never parses YAML. Copy then writes two files from that model,
// both as JSON (which compose reads as YAML):
//
//   - versions/<n>/compose.yaml: the web, worker and job services, project
//     <app>_<env>_v<n>, containers named <app>_<env>_<service>_v<n>;
//   - data/compose.yaml: the data services, project <app>_<env>_data,
//     containers <app>_<env>_<service>.
//
// In both, images are pinned to their digest; the file's container_name,
// ports, networks and env_file are left out; named volumes are external
// (ferrybox makes them, labelled, before the first start); every service is
// on the environment's network under its own name, so a web service still
// finds "db"; depends_on on a data service is left out (the helper waits for
// the data services' health instead). What could reach the host itself is
// refused, as internal/docker's compose check refuses it (rule 6): Docker's
// socket, the host's network or other namespaces, privileged, devices, added
// capabilities, host folders. In this round nothing of rule 6 can be
// allowed: each is refused with the service and the line that asks for it.

// ComposeInput is what Copy needs.
type ComposeInput struct {
	App, Environment string
	Version          int
	// Model is docker compose's JSON model of the user's file.
	Model []byte
	// Services are the app's services as they are set (kinds, ports). A
	// service of the file that is not here gets a suggested kind.
	Services []Service
	// Images are the pinned images, by service. A service without one is
	// refused.
	Images map[string]ImagePin
}

// ComposeCopy is ferrybox's copy.
type ComposeCopy struct {
	// Version and Data are the two files; Data is "" when there is no data
	// service.
	Version, Data string
	// Changed says what ferrybox changed in the user's file, to show.
	Changed []string
	// Refused says why it can't run; then the files are not to be used.
	Refused  []string
	Warnings []string
	// Services are the file's services with their kinds (as set, or
	// suggested), ports, volumes and, for data services, nothing else.
	Services []Service
	// Volumes are the named volumes' short names, to make before the start
	// (VolumeName gives the Docker name).
	Volumes []string
	// Variables are the ${NAME}s the files read; Required those written as
	// ${NAME:?…} or ${NAME?…}.
	Variables, Required []string
}

// ComposeConfigScript reads the compose file on stdin with the host's docker
// compose and prints its JSON model. It changes nothing on the host; the
// project folder is the environment's, so relative paths are seen as there.
func ComposeConfigScript(app, env string) (string, error) {
	qa, qe, err := scriptNames(app, env)
	if err != nil {
		return "", err
	}
	return "set -u\ncd /\nt=$(mktemp) || exit 1\nif ! j=$(" + composeEnv + " docker compose -p " + fmt.Sprintf(DataProject, qa, qe) + "_check --project-directory " +
		EnvDir(qa, qe) + " -f - config --no-interpolate --no-env-resolution --format json 2>\"$t\"); then\n" +
		"\tsed 's|^|docker compose: |' \"$t\" | tail -n 3; rm -f \"$t\"; exit 1\nfi\nrm -f \"$t\"\nprintf '%s\\n' \"$j\"\n", nil
}

// composeEnv runs docker compose with a clean environment, and with what it
// could fetch from git or an OCI registry (include, extends) turned off.
const composeEnv = "env -i PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin HOME=/root " +
	"COMPOSE_EXPERIMENTAL_GIT_REMOTE=0 COMPOSE_EXPERIMENTAL_OCI_REMOTE=0"

var (
	includeRef = regexp.MustCompile(`(^|[\s{,])["']?(include|extends)["']?\s*:`)
	// explicitKey is YAML's "? key" form, which lets a key run over lines
	// and carry comments: no compose file needs it. It is looked for in the
	// file without comments, strings and block text (yamlBare): there "?"
	// starts a key only at a line's start (after "- ") or after { [ ,.
	explicitKey = regexp.MustCompile(`(?m)(^[ \t]*(-[ \t]+)*|[{,\[][ \t]*)\?([ \t]|$)`)
	blockStart  = regexp.MustCompile(`(^|[ \t])[|>][-+1-9]{0,2}$`)
	aliasKey    = regexp.MustCompile(`(^|[\s{,?])\*[^\s,\[\]{}]+\s*:`)
)

// CheckComposeText refuses, before docker compose reads it as root, a file
// that reads other files: include and extends (from the host, git or an OCI
// registry). ferrybox has only this one file. Keys are looked at as YAML
// reads them: quoted keys with their escapes undone ("incl\x75de"), tags
// and explicit keys; an alias used as a key is refused, as it could be
// anything. A value that only looks like one is refused too; that is rare.
func CheckComposeText(text string) error {
	// YAML's other line ends, a byte order mark, a lone CR or another
	// control character, anywhere (strings too): each reads differently in
	// one YAML reader or another, and none is needed.
	if err := oddCharacter(text); err != nil {
		return err
	}
	bare := yamlBare(text)
	for _, t := range []string{text, unquoteYAML(text)} {
		if m := includeRef.FindStringSubmatch(t); m != nil {
			return fmt.Errorf("The file uses %s, which reads other files. ferrybox takes one file: put everything in it.", m[2])
		}
	}
	if explicitKey.MatchString(bare) {
		return errors.New("The file uses a \"? key\" (an explicit key). Write the key out on its line, as key: value.")
	}
	if aliasKey.MatchString(text) {
		return errors.New("The file uses an alias (*name) as a key. Write the key out.")
	}
	return nil
}

// oddCharacter refuses what lets a file read one way here and another in
// compose: line ends other than LF and CRLF, a byte order mark, and control
// characters but tab. It says the line.
func oddCharacter(text string) error {
	line := 1
	for i, r := range text {
		var what string
		switch {
		case r == '\n':
			line++
			continue
		case r == '\t':
			continue
		case r == '\r':
			if strings.HasPrefix(text[i+1:], "\n") {
				continue
			}
			what = "a carriage return without a line feed"
		case r == '\ufeff':
			what = "a byte order mark"
		case r == '\u2028' || r == '\u2029' || r == '\u0085':
			what = fmt.Sprintf("an unusual line end (U+%04X)", r)
		case r < 0x20 || r >= 0x7f && r <= 0x9f:
			what = fmt.Sprintf("a control character (U+%04X)", r)
		default:
			continue
		}
		return fmt.Errorf("Line %d of the file has %s. Save it as plain UTF-8 with ordinary line ends.", line, what)
	}
	return nil
}

// yamlBare is text with what YAML reads as data or as nothing blanked out
// (comments, quoted strings and the text of block scalars, | and >), so
// only the file's structure is left. Line ends stay where they are.
func yamlBare(text string) string {
	b := []byte(text)
	blank := func(i int) {
		if b[i] != '\n' {
			b[i] = ' '
		}
	}
	n, block := len(b), -1 // block: indent of the line that opened a block scalar
	for i := 0; i < n; {
		j := i
		for j < n && b[j] == ' ' {
			j++
		}
		end := j
		for end < n && b[end] != '\n' {
			end++
		}
		if block >= 0 {
			if strings.TrimSpace(string(b[i:end])) == "" || j-i > block {
				for k := i; k < end; k++ {
					blank(k)
				}
				i = end + 1
				continue
			}
			block = -1
		}
		k := j
		for k < n && b[k] != '\n' {
			c, prev := b[k], byte('\n')
			if k > 0 {
				prev = text[k-1]
			}
			switch {
			case c == '#' && (prev == ' ' || prev == '\t' || prev == '\n'):
				for ; k < n && b[k] != '\n'; k++ {
					blank(k)
				}
				continue
			case (c == '"' || c == '\'') && valueStart(b[i:k]):
				for k++; k < n; k++ {
					if c == '"' && b[k] == '\\' && k+1 < n {
						blank(k)
						k++
					} else if b[k] == c && !(c == '\'' && k+1 < n && b[k+1] == '\'') {
						break
					} else if c == '\'' && b[k] == '\'' {
						blank(k)
						k++
					}
					blank(k)
				}
			}
			k++
		}
		if k > n {
			k = n
		}
		if blockStart.MatchString(strings.TrimRight(string(b[i:k]), " \t")) {
			block = j - i
		}
		i = k + 1
	}
	return string(b)
}

// valueStart says whether a value begins after before (the line up to
// here): at the line's start, after "key:", "- ", "? " or a flow's [ { ,.
func valueStart(before []byte) bool {
	t := strings.TrimRight(string(before), " \t")
	if strings.TrimSpace(t) == "" {
		return true
	}
	switch t[len(t)-1] {
	case ':', '[', '{', ',':
		return true
	case '-', '?':
		return len(t) < len(before) // followed by a space
	}
	return false
}

// unquoteYAML undoes the escapes of every double-quoted string in text (as
// YAML and JSON read them) and leaves the rest as it is.
func unquoteYAML(text string) string {
	var b strings.Builder
	for i := 0; i < len(text); i++ {
		c := text[i]
		if c != '"' {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('"')
		for i++; i < len(text) && text[i] != '"'; i++ {
			if text[i] != '\\' || i+1 >= len(text) {
				b.WriteByte(text[i])
				continue
			}
			i++
			n := map[byte]int{'x': 2, 'u': 4, 'U': 8}[text[i]]
			if n > 0 && i+n < len(text) {
				if r, err := strconv.ParseUint(text[i+1:i+1+n], 16, 32); err == nil {
					b.WriteRune(rune(r))
					i += n
					continue
				}
			}
			if r, ok := map[byte]byte{'n': '\n', 't': '\t', 'r': '\r', '0': 0, ' ': ' ', '/': '/', '"': '"', '\\': '\\'}[text[i]]; ok {
				b.WriteByte(r)
			}
		}
		b.WriteByte('"')
	}
	return b.String()
}

// EnvDir is an environment's folder on the host.
func EnvDir(app, env string) string { return AppsDir + "/" + app + "/" + env }

type composeModel struct {
	Name     string                    `json:"name"`
	Services map[string]map[string]any `json:"services"`
	Volumes  map[string]map[string]any `json:"volumes"`
	Networks map[string]map[string]any `json:"networks"`
	Configs  map[string]map[string]any `json:"configs"`
	Secrets  map[string]map[string]any `json:"secrets"`
}

// composeServiceKeys are the keys of a service that do nothing to the host,
// or that Copy handles. Anything else is refused: something new in docker
// compose could reach the host.
var composeServiceKeys = map[string]bool{}

func init() {
	for _, k := range strings.Fields(`annotations attach blkio_config build cap_add cap_drop command configs container_name cpu_count
		cpu_percent cpu_period cpu_quota cpu_shares cpus depends_on deploy dns dns_opt dns_search domainname entrypoint env_file
		environment expose extra_hosts group_add healthcheck hostname image init labels links logging mem_limit mem_reservation
		mem_swappiness memswap_limit networks oom_score_adj pids_limit platform ports profiles pull_policy read_only restart scale
		secrets security_opt shm_size stdin_open stop_grace_period stop_signal sysctls tmpfs tty ulimits user volumes working_dir
		cgroup ipc pid uts userns_mode network_mode privileged devices device_cgroup_rules volumes_from cgroup_parent runtime
		credential_spec use_api_socket provider post_start pre_stop`) {
		composeServiceKeys[k] = true
	}
}

// defaultCaps are what every container has anyway (internal/docker's list).
var defaultCaps = strings.Fields(`CHOWN DAC_OVERRIDE FSETID FOWNER MKNOD NET_RAW SETGID SETUID SETFCAP SETPCAP NET_BIND_SERVICE SYS_CHROOT KILL AUDIT_WRITE`)

// dataImages are images that hold data: a service running one is suggested
// as a data service.
var dataImages = strings.Fields(`postgres postgis/postgis pgvector/pgvector timescale/timescaledb mysql mariadb mongo redis valkey/valkey
	memcached rabbitmq elasticsearch opensearchproject/opensearch clickhouse/clickhouse-server minio/minio bitnami/postgresql
	bitnami/mysql bitnami/redis bitnami/mongodb couchdb cassandra influxdb nats`)

var serviceNamePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,62}$`)

// Copy makes ferrybox's copy of a compose file.
func Copy(in ComposeInput) (*ComposeCopy, error) {
	var m composeModel
	if err := json.Unmarshal(in.Model, &m); err != nil {
		return nil, fmt.Errorf("docker compose's model makes no sense: %w", err)
	}
	var top map[string]json.RawMessage
	_ = json.Unmarshal(in.Model, &top)
	c := &ComposeCopy{}
	for _, k := range slices.Sorted(maps.Keys(top)) {
		switch {
		case k == "name" || k == "services" || k == "volumes" || k == "networks":
		case k == "configs" || k == "secrets":
			// Their definitions are not carried into ferrybox's copy yet.
			c.refuse("The file has %s. ferrybox can't carry them yet: put such values in the app's variables, or files in the image.", k)
		case strings.HasPrefix(k, "x-"):
			c.change("%s is left out: ferrybox's copy has no extensions.", k)
		default:
			c.refuse("ferrybox does not know the part %s of a compose file, so it can't say what it does to the host.", k)
		}
	}
	if len(m.Services) == 0 {
		c.refuse("The file has no services.")
		return c, nil
	}
	set := map[string]Service{}
	for _, s := range in.Services {
		set[s.Name] = s
	}
	network := fmt.Sprintf(NetworkName, in.App, in.Environment)
	kinds := map[string]Kind{}
	for _, name := range slices.Sorted(maps.Keys(m.Services)) {
		s := set[name]
		if s.Kind == "" {
			s.Kind = suggestKind(m.Services[name])
		}
		kinds[name] = s.Kind
	}
	volumes := map[string]bool{}
	app, data := map[string]any{}, map[string]any{}
	vars := map[string]bool{}
	required := map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(m.Services)) {
		svc := m.Services[name]
		if !serviceNamePattern.MatchString(name) {
			c.refuse("The service name %q can't be used: letters, digits, _, . and - only, up to 63.", name)
			continue
		}
		setS := set[name]
		setS.Name, setS.Kind = name, kinds[name]
		out := c.service(in, name, svc, setS, kinds, volumes)
		if out == nil {
			continue
		}
		findVariables(out, vars, required)
		out["networks"] = map[string]any{"env": map[string]any{"aliases": []any{name}}}
		if setS.Kind == KindData {
			out["container_name"] = fmt.Sprintf(DataContainer, in.App, in.Environment, name)
			data[name] = out
		} else {
			out["container_name"] = fmt.Sprintf(ContainerName, in.App, in.Environment, name, in.Version)
			app[name] = out
		}
		setS.Volumes = nil
		for _, v := range serviceVolumes(svc) {
			setS.Volumes = append(setS.Volumes, v)
		}
		if setS.Kind == KindWeb && setS.Port == 0 {
			setS.Port = firstPort(svc)
		}
		if setS.Kind == KindWeb && setS.Port == 0 {
			c.warn("%s is a web service with no port: give it the port it listens on.", name)
		}
		if set[name].Name == "" {
			// A new service: web services may run beside their old copy
			// unless they write to a named volume.
			setS.Parallel = setS.Kind == KindWeb && len(setS.Volumes) == 0
		}
		c.Services = append(c.Services, setS)
	}
	for _, name := range slices.Sorted(maps.Keys(m.Networks)) {
		if name != "default" {
			c.change("The networks of the file are left out: every service is on the environment's own network, %s.", network)
			break
		}
	}
	if len(app) == 0 && len(c.Refused) == 0 {
		c.change("The file has only data services: a deployment starts them and waits for their health check.")
	}
	topVolumes := map[string]any{}
	for _, v := range slices.Sorted(maps.Keys(volumes)) {
		decl := m.Volumes[v]
		for _, k := range slices.Sorted(maps.Keys(decl)) {
			switch k {
			case "name", "labels":
			case "external":
				if !literalFalse(decl[k]) {
					c.refuse("The volume %s has external: %s: it belongs to something else on the host. ferrybox uses volumes it made itself.", v, asWritten(decl[k]))
				}
			default:
				c.refuse("The volume %s has %s: such a volume can hold a folder of the host. ferrybox makes plain volumes only.", v, k)
			}
		}
		topVolumes[v] = map[string]any{"name": fmt.Sprintf(VolumeName, in.App, in.Environment, v), "external": true}
		c.Volumes = append(c.Volumes, v)
	}
	if len(volumes) > 0 {
		c.change("Named volumes are made by ferrybox, called %s, and used from every version.", fmt.Sprintf(VolumeName, in.App, in.Environment, "<volume>"))
	}
	topNetworks := map[string]any{"env": map[string]any{"name": network, "external": true}}
	file := func(services map[string]any, project string) string {
		f := map[string]any{"name": project, "services": services, "networks": topNetworks}
		// Only the volumes this file's services use: none is no key at all
		// (compose refuses "volumes": null), as for web services beside a
		// data service that holds the volume.
		if used := usedVolumes(services, topVolumes); len(used) > 0 {
			f["volumes"] = used
		}
		var b bytes.Buffer
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		_ = enc.Encode(f)
		return b.String()
	}
	// Always a version file, also one with no services (an app of only
	// data services): the helper then starts no version (onlyData).
	c.Version = file(app, fmt.Sprintf(ProjectName, in.App, in.Environment, in.Version))
	if len(data) > 0 {
		c.Data = file(data, fmt.Sprintf(DataProject, in.App, in.Environment))
	}
	c.Variables = slices.Sorted(maps.Keys(vars))
	c.Required = slices.Sorted(maps.Keys(required))
	return c, nil
}

// hostPorts names a service's published ports, so that a new one shows.
func hostPorts(v any) string {
	var out []string
	for _, p := range anySlice(v) {
		m, _ := p.(map[string]any)
		s := asWritten(p)
		if m != nil {
			s = strings.TrimPrefix(fmt.Sprintf("%s:%s:%s", text(m["host_ip"]), text(m["published"]), text(m["target"])), ":")
			if proto := text(m["protocol"]); proto != "" && proto != "tcp" {
				s += "/" + proto
			}
		}
		out = append(out, s)
	}
	return strings.Join(out, ", ")
}

func text(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

func (c *ComposeCopy) refuse(format string, a ...any) {
	c.Refused = append(c.Refused, fmt.Sprintf(format, a...))
}

func (c *ComposeCopy) warn(format string, a ...any) {
	c.Warnings = append(c.Warnings, fmt.Sprintf(format, a...))
}

func (c *ComposeCopy) change(format string, a ...any) {
	s := fmt.Sprintf(format, a...)
	if !slices.Contains(c.Changed, s) {
		c.Changed = append(c.Changed, s)
	}
}

// service checks one service and gives what goes into ferrybox's copy, or
// nil when it is refused.
func (c *ComposeCopy) service(in ComposeInput, name string, svc map[string]any, set Service, kinds map[string]Kind,
	volumes map[string]bool) map[string]any {
	refused := len(c.Refused)
	str := func(key string) string { s, _ := svc[key].(string); return s }
	const takesOver = "it could take over the host"
	out := map[string]any{}
	for _, key := range slices.Sorted(maps.Keys(svc)) {
		v := svc[key]
		if isEmpty(v) {
			continue
		}
		if strings.HasPrefix(key, "x-") || key == "develop" {
			// Extensions, and develop (only for compose watch), do nothing
			// on the host.
			c.change("%s: %s is left out.", name, key)
			continue
		}
		if !composeServiceKeys[key] {
			c.refuse("%s: ferrybox does not know %s, so it can't say what it does to the host.", name, key)
			continue
		}
		switch key {
		case "privileged":
			// Only absent or a plain false: "true", or a variable, is
			// decided by docker compose later, out of ferrybox's sight.
			if !literalFalse(v) {
				c.refuse("%s: privileged: %s: ferrybox never runs a container privileged: %s.", name, asWritten(v), takesOver)
				continue
			}
		case "devices", "device_cgroup_rules", "volumes_from", "cgroup_parent", "runtime", "credential_spec":
			c.refuse("%s: %s: %s: ferrybox never runs a container with that: %s.", name, key, asWritten(v), takesOver)
			continue
		case "use_api_socket":
			if !literalFalse(v) {
				c.refuse("%s: use_api_socket: %s gives the container Docker itself, and with it the host. ferrybox does not do that.", name, asWritten(v))
				continue
			}
		case "oom_score_adj":
			// Below 0 the kernel kills other processes first, ferrybox's own
			// and sshd among them, when memory runs out.
			if n, ok := v.(float64); !ok || n < 0 {
				c.refuse("%s: oom_score_adj: %s: ferrybox runs containers at 0 or more, so the host stays alive when memory runs out.", name, asWritten(v))
				continue
			}
		case "logging":
			l, _ := v.(map[string]any)
			if d, ok := l["driver"]; ok && d != "json-file" && d != "local" {
				c.refuse("%s: logging driver %s: ferrybox keeps logs on the host with json-file or local only.", name, asWritten(d))
				continue
			}
		case "configs", "secrets":
			c.refuse("%s: %s: ferrybox can't carry them yet: put such values in the app's variables, or files in the image.", name, key)
			continue
		case "provider":
			c.refuse("%s: provider runs a program on the host, not a container. ferrybox does not do that.", name)
			continue
		case "pid", "ipc", "uts", "userns_mode", "cgroup":
			if m := str(key); m != "private" && m != "shareable" && m != "none" {
				c.refuse("%s: ferrybox does not run a container with %s: %s: %s.", name, key, m, takesOver)
				continue
			}
		case "network_mode":
			if m := str(key); m == "host" {
				c.refuse("%s: network_mode: host: ferrybox does not run a container on the host's own network. Visitors reach web services through Caddy.", name)
			} else if m != "bridge" {
				c.refuse("%s: ferrybox does not run a container in the network of another one (network_mode %s).", name, m)
			}
			continue // the environment's network is set below
		case "cap_add":
			for _, cp := range anyStrings(v) {
				if !slices.Contains(defaultCaps, strings.TrimPrefix(strings.ToUpper(cp), "CAP_")) {
					c.refuse("%s: ferrybox never runs a container with cap_add %s: %s.", name, cp, takesOver)
				}
			}
		case "security_opt":
			for _, o := range anyStrings(v) {
				if o != "no-new-privileges" && o != "no-new-privileges:true" && o != "no-new-privileges=true" {
					c.refuse("%s: security_opt %s takes away what keeps a container apart from the host. ferrybox does not do that.", name, o)
				}
			}
		case "post_start", "pre_stop":
			for _, h := range anySlice(v) {
				hook, _ := h.(map[string]any)
				if p, ok := hook["privileged"]; ok && !literalFalse(p) {
					c.refuse("%s: %s with privileged: %s: ferrybox never runs a command privileged: %s.", name, key, asWritten(p), takesOver)
				}
			}
		case "build":
			if str("image") == "" {
				c.refuse("%s is built from its source code. Builds come later: give the service a ready image.", name)
				continue
			}
			c.change("%s: build is left out; the image %s is used.", name, str("image"))
			continue
		case "container_name":
			c.change("%s: container_name %s is left out; ferrybox names containers by app, service and version.", name, str(key))
			continue
		case "ports":
			c.change("%s: its ports on the host (%s) are left out; visitors come through Caddy, and services reach each other on the environment's network.", name, hostPorts(v))
			continue
		case "env_file":
			c.refuse("%s: env_file reads a file that ferrybox does not have. Put the values in the app's variables and write them as ${NAME}.", name)
			continue
		case "networks", "links", "external_links":
			continue
		case "profiles":
			c.change("%s: profiles are left out; the service always runs.", name)
			continue
		case "depends_on":
			deps, _ := v.(map[string]any)
			kept := map[string]any{}
			for dep, cond := range deps {
				if kinds[dep] == KindData || kinds[name] == KindData && kinds[dep] != KindData {
					if kinds[name] != KindData {
						c.change("%s: depends_on %s is left out; data services start first and the helper waits for them to be healthy.", name, dep)
					}
					continue
				}
				kept[dep] = cond
			}
			if len(kept) > 0 {
				out[key] = kept
			}
			continue
		case "deploy":
			d, _ := v.(map[string]any)
			if r, ok := d["replicas"]; ok {
				if n, isNum := r.(float64); !isNum || n > 1 {
					c.refuse("%s: deploy replicas: %s: one container per service for now.", name, asWritten(r))
					continue
				}
			}
			res, _ := d["resources"].(map[string]any)
			for _, part := range []string{"reservations", "limits"} {
				p, _ := res[part].(map[string]any)
				if devs, ok := p["devices"]; ok && !isEmpty(devs) {
					c.refuse("%s: deploy resources %s devices: %s: ferrybox never gives a container the host's devices: %s.", name, part, asWritten(devs), takesOver)
				}
			}
			if len(c.Refused) > refused {
				continue
			}
		case "scale":
			if n, isNum := v.(float64); !isNum || n > 1 {
				c.refuse("%s: scale: %s: one container per service for now.", name, asWritten(v))
				continue
			}
		case "labels":
			labels, _ := v.(map[string]any)
			for l := range labels {
				if strings.HasPrefix(l, "com.phuzle.ferrybox.") {
					c.refuse("%s: the label %s is ferrybox's own.", name, l)
				}
			}
		case "volumes":
			var kept []any
			for _, raw := range anySlice(v) {
				vol, _ := raw.(map[string]any)
				typ, _ := vol["type"].(string)
				src, _ := vol["source"].(string)
				target, _ := vol["target"].(string)
				switch typ {
				case "volume":
					if strings.Contains(src, "$") || !serviceNamePattern.MatchString(src) && src != "" {
						c.refuse("%s: the volume %q: a volume's name is written out, never a variable, so ferrybox knows which volume it is.", name, src)
						continue
					}
					if src == "" {
						c.warn("%s: %s is a volume without a name: its data goes when the container goes, at every update. Give it a name.", name, target)
					} else {
						volumes[src] = true
					}
					kept = append(kept, vol)
				case "tmpfs":
					kept = append(kept, vol)
				case "bind":
					if isDockerSocket(src) {
						c.refuse("%s: %s is Docker's socket. With it the container controls Docker, and with it the host. ferrybox does not do that.", name, src)
					} else {
						c.refuse("%s: %s is a folder of the host. ferrybox gives containers no host folders: use a named volume.", name, src)
					}
					continue
				default:
					c.refuse("%s: ferrybox does not know mounts of the kind %s.", name, typ)
				}
			}
			if len(kept) > 0 {
				out[key] = kept
			}
			continue
		}
		out[key] = v
	}
	if len(c.Refused) > refused {
		return nil
	}
	pin, ok := in.Images[name]
	if !ok || pin.Digest == "" {
		if str("image") == "" {
			c.refuse("%s has no image.", name)
		} else {
			c.refuse("%s: ferrybox could not find the digest of %s.", name, str("image"))
		}
		return nil
	}
	out["image"] = PinnedRef(pin)
	labels, _ := out["labels"].(map[string]any)
	labels = maps.Clone(labels)
	if labels == nil {
		labels = map[string]any{}
	}
	labels[LabelApp] = in.App
	labels[LabelEnvironment] = in.Environment
	labels[LabelService] = name
	if set.Kind != KindData {
		labels[LabelVersion] = strconv.Itoa(in.Version)
	}
	out["labels"] = labels
	if _, ok := out["restart"]; !ok && set.Kind != KindJob {
		out["restart"] = "unless-stopped"
		c.change("%s: restart unless-stopped is added, so it comes back after the host restarts.", name)
	}
	return out
}

// PinnedRef is an image with its digest, as compose and docker pull read it:
// ghcr.io/example/shop:1.4@sha256:… (the tag stays to be read).
func PinnedRef(p ImagePin) string {
	ref := p.Ref
	if i := strings.Index(ref, "@"); i >= 0 {
		ref = ref[:i]
	}
	return ref + "@" + p.Digest
}

func isDockerSocket(p string) bool {
	p = path.Clean(p)
	return p == "/var/run/docker.sock" || p == "/run/docker.sock" || p == "/var/run" || p == "/run" ||
		strings.HasSuffix(p, "/docker.sock") || strings.HasPrefix(p, "/run/docker") || strings.HasPrefix(p, "/var/run/docker") ||
		p == "/run/containerd" || strings.HasPrefix(p, "/run/containerd/") || p == "/var/lib/docker" || strings.HasPrefix(p, "/var/lib/docker/") ||
		p == "/"
}

func suggestKind(svc map[string]any) Kind {
	img, _ := svc["image"].(string)
	repo := img
	if i := strings.LastIndex(repo, "@"); i >= 0 {
		repo = repo[:i]
	}
	if i := strings.LastIndex(repo, ":"); i > strings.LastIndex(repo, "/") {
		repo = repo[:i]
	}
	repo = strings.TrimPrefix(strings.TrimPrefix(repo, "docker.io/"), "library/")
	for _, d := range dataImages {
		if repo == d || strings.HasSuffix(repo, "/"+d) {
			return KindData
		}
	}
	if r, _ := svc["restart"].(string); r == "no" {
		if _, hasPorts := svc["ports"]; !hasPorts {
			return KindJob
		}
	}
	if firstPort(svc) > 0 {
		return KindWeb
	}
	return KindWorker
}

func firstPort(svc map[string]any) int {
	for _, p := range anySlice(svc["ports"]) {
		pm, _ := p.(map[string]any)
		if t, ok := pm["target"].(float64); ok && t > 0 {
			return int(t)
		}
	}
	for _, e := range anySlice(svc["expose"]) {
		s := fmt.Sprint(e)
		s, _, _ = strings.Cut(s, "/")
		s, _, _ = strings.Cut(s, "-")
		if n, err := strconv.Atoi(s); err == nil && n > 0 {
			return n
		}
	}
	return 0
}

func serviceVolumes(svc map[string]any) []string {
	var out []string
	for _, raw := range anySlice(svc["volumes"]) {
		vol, _ := raw.(map[string]any)
		if t, _ := vol["type"].(string); t == "volume" {
			if src, _ := vol["source"].(string); src != "" && !slices.Contains(out, src) {
				out = append(out, src)
			}
		}
	}
	slices.Sort(out)
	return out
}

func usedVolumes(services map[string]any, all map[string]any) map[string]any {
	used := map[string]any{}
	for _, s := range services {
		for _, raw := range anySlice(s.(map[string]any)["volumes"]) {
			vol, _ := raw.(map[string]any)
			if src, _ := vol["source"].(string); src != "" && all[src] != nil {
				used[src] = all[src]
			}
		}
	}
	if len(used) == 0 {
		return nil
	}
	return used
}

// literalFalse: v is a plain false. A yes/no field that ferrybox checks
// passes only absent or so: "true", or a ${VARIABLE}, would be decided by
// docker compose later, out of ferrybox's sight.
func literalFalse(v any) bool {
	b, ok := v.(bool)
	return ok && !b
}

// asWritten is v as the compose file has it, for a refusal.
func asWritten(v any) string {
	if s, ok := v.(string); ok {
		return strconv.Quote(s)
	}
	b, _ := json.Marshal(v)
	if len(b) > 120 {
		b = append(b[:117], "..."...)
	}
	return string(b)
}

var varRef = regexp.MustCompile(`\$(\$|\{[^}]*\}|[A-Za-z_][A-Za-z0-9_]*)`)
var varName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*`)

// findVariables collects the ${NAME}s in every string of v.
func findVariables(v any, vars, required map[string]bool) {
	switch t := v.(type) {
	case string:
		for _, m := range varRef.FindAllStringSubmatch(t, -1) {
			ref := m[1]
			if ref == "$" {
				continue
			}
			inner := strings.TrimSuffix(strings.TrimPrefix(ref, "{"), "}")
			name := varName.FindString(inner)
			if name == "" {
				continue
			}
			vars[name] = true
			rest := inner[len(name):]
			if strings.HasPrefix(rest, ":?") || strings.HasPrefix(rest, "?") {
				required[name] = true
			}
		}
	case map[string]any:
		for k, x := range t {
			findVariables(k, vars, required)
			findVariables(x, vars, required)
		}
	case []any:
		for _, x := range t {
			findVariables(x, vars, required)
		}
	}
}

func isEmpty(v any) bool {
	switch t := v.(type) {
	case nil:
		return true
	case string:
		return t == ""
	case bool:
		return !t
	case []any:
		return len(t) == 0
	case map[string]any:
		return len(t) == 0
	}
	return false
}

func anySlice(v any) []any { s, _ := v.([]any); return s }

func anyStrings(v any) []string {
	var out []string
	for _, x := range anySlice(v) {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}
