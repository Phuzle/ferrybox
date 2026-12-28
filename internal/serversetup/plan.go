package serversetup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/mail"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/keys/rotate"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

const maxSteps = 40

// staleLook is when a plan says how old its look is. The run looks again
// before it changes anything.
const staleLook = 24 * time.Hour

var hostInput = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*$`)

// way is how ssh reaches a host now.
type way struct {
	address string // host:port, and the way there
	user    string
	keys    []string // IdentityFile values
}

func (s *Service) way(ctx context.Context, host string) (way, error) {
	set, err := rotate.ReadSettings(ctx, s.Remote, host)
	if err != nil {
		return way{}, fmt.Errorf("ssh cannot read the settings of %s", host)
	}
	w := way{user: set.Get("user"), keys: set.All("identityfile"),
		address: net.JoinHostPort(strings.ToLower(set.Get("hostname")), set.Get("port"))}
	if j := set.Get("proxyjump"); j != "" {
		w.address += " via " + j
	} else if c := set.Get("proxycommand"); c != "" {
		w.address += " via " + c
	}
	return w, nil
}

// currentKey is the ferrybox key that the host logs in with now, if it is one.
func (s *Service) currentKey(w way) (keys.Key, bool) {
	list, err := s.m.List()
	if err != nil {
		return keys.Key{}, false
	}
	for _, f := range w.keys {
		if rest, ok := strings.CutPrefix(f, "~/"); ok {
			f = filepath.Join(s.Paths.Home, rest)
		}
		b, err := readSmall(strings.TrimSuffix(f, ".pub") + ".pub")
		if err != nil {
			continue
		}
		pub, _, err := keys.ParsePublic(b)
		if err != nil {
			continue
		}
		for _, k := range list {
			if kp, _, err := keys.ParsePublic([]byte(k.PublicKey)); err == nil && string(kp.Marshal()) == string(pub.Marshal()) {
				return k, true
			}
		}
	}
	return keys.Key{}, false
}

func readSmall(path string) ([]byte, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > 64<<10 {
		return nil, errors.New("not a public key file")
	}
	return os.ReadFile(path)
}

// usable says why a login cannot be proved with k, "" if it can.
func (s *Service) usable(k keys.Key) string {
	switch k.Location {
	case keys.PublicOnly:
		return fmt.Sprintf("ferrybox has only the public half of the key %q, so it cannot prove a login with it", k.Name)
	case keys.OnSecurityKey:
		return fmt.Sprintf("the key %q is on a security key, which has to be touched for each login; pick another key for the setup", k.Name)
	}
	sg, err := s.m.Signer(k)
	if err == nil {
		_, err = sg.Sign(randReader, []byte("ferrybox"))
	}
	if err != nil {
		return fmt.Sprintf("ferrybox cannot sign with the key %q: %s", k.Name, cleanError(err))
	}
	if other, err := s.m.Repo.Rotating(k.ID); err != nil || other != "" {
		return fmt.Sprintf("the key %q is being rotated; finish that first, or pick another key", k.Name)
	}
	return ""
}

// plan says what req would do on host. It logs in nowhere: it stands on the
// last look. An error is a request that makes no sense at all; everything the
// user can put right is in Problems.
func (s *Service) plan(ctx context.Context, host string, req PlanRequest) (Plan, error) {
	h, err := s.host(host)
	if err != nil {
		return Plan{}, err
	}
	if len(req.Steps) > maxSteps {
		return Plan{}, fmt.Errorf("%w: too many steps", errBad)
	}
	for i, st := range req.Steps {
		p, ok := s.catalog.get(st.ID)
		if !ok {
			return Plan{}, fmt.Errorf("%w: there is no step %q", errBad, cleanLine(st.ID, 60))
		}
		if slices.ContainsFunc(req.Steps[:i], func(o StepRequest) bool { return o.ID == st.ID }) {
			return Plan{}, fmt.Errorf("%w: %s is there twice", errBad, st.ID)
		}
		if _, ok := st.Inputs[inputPublicKey]; ok && p.ID == pluginUser {
			return Plan{}, fmt.Errorf("%w: ferrybox fills in the public key itself: name the key in \"key\"", errBad)
		}
		for id := range st.Inputs {
			if !slices.ContainsFunc(p.Inputs, func(i Input) bool { return i.ID == id }) {
				return Plan{}, fmt.Errorf("%w: %s takes no value %q", errBad, st.ID, cleanLine(id, 60))
			}
		}
	}
	p := Plan{Host: host, GuardSeconds: int(s.guardTime().Seconds()), Steps: []PlanStep{}, Warnings: []string{}, Problems: []string{}}
	problem := func(format string, args ...any) { p.Problems = append(p.Problems, fmt.Sprintf(format, args...)) }
	warn := func(format string, args ...any) { p.Warnings = append(p.Warnings, fmt.Sprintf(format, args...)) }

	w, err := s.way(ctx, host)
	if err != nil {
		return Plan{}, err
	}
	look, err := s.repo.look(ctx, host)
	if err != nil {
		return Plan{}, err
	}
	looked := look != nil && look.kept.Address == w.address
	if !looked {
		look = &Look{Steps: map[string]string{}}
		problem("look at the server first")
	}
	p.basis = basis{Host: host, Address: w.address, Login: w.user, Machine: look.kept.Machine, OS: look.OS.ID + " " + look.OS.Version,
		Root: look.Root, Ports: look.SSH.Ports, Firewall: look.Firewall, Listening: ids(look.Listening), Closes: []string{}}
	if looked {
		s.lookProblems(look, problem)
		if age := s.Now().Sub(look.At); age > staleLook {
			warn("ferrybox looked at this server %d hours ago; it looks again before it changes anything, and stops if the server is not the same", int(age.Hours()))
		}
	}

	picked := map[string]map[string]string{}
	for _, st := range req.Steps {
		picked[st.ID] = st.Inputs
	}
	has := func(id string) bool { _, ok := picked[id]; return ok }
	if len(picked) == 0 {
		problem("pick at least one step")
	}

	// Who logs in after the setup, and with which key.
	b := &p.basis
	if has(pluginUser) || has(pluginFirewall) || has(pluginSSHD) {
		s.planLogin(b, &p, look, w, req.Key, picked, problem)
	} else if req.Key != "" {
		if _, err := s.m.Resolve(req.Key); err != nil {
			problem("the key %q: %s", cleanLine(req.Key, 80), cleanError(err))
		}
	}

	var plugins []Plugin
	for _, pl := range s.catalog {
		if !has(pl.ID) {
			continue
		}
		plugins = append(plugins, pl)
		if looked && look.OS.Supported && !slices.Contains(pl.OS, look.OS.ID) {
			problem("%s does not work on %s", pl.Name, look.OS.Name)
		}
		for _, n := range pl.Needs {
			if !has(n) && look.Steps[n] != "done" {
				problem("%s needs %s: add it", pl.Name, s.nameOf(n))
			}
		}
		for _, o := range s.catalog {
			if o.ID == pl.ID || !slices.Contains(pl.Conflicts, o.ID) && !slices.Contains(o.Conflicts, pl.ID) {
				continue
			}
			if has(o.ID) && o.ID > pl.ID {
				problem("%s and %s do not go together: pick one", pl.Name, o.Name)
			} else if !has(o.ID) && look.Steps[o.ID] == "done" {
				problem("%s does not go together with %s, which is on the server", pl.Name, o.Name)
			}
		}
		inputs := map[string]string{}
		own := false // the user asks for something of their own
		for _, in := range pl.Inputs {
			v := strings.TrimSpace(picked[pl.ID][in.ID])
			own = own || v != "" && v != in.Default
			if v == "" {
				v = in.Default
			}
			if pl.ID == pluginUser && in.ID == inputPublicKey {
				v = b.Public
				if v == "" {
					continue // said already
				}
			}
			if why := inputProblem(pl, in, v); why != "" {
				problem("%s, %s: %s", pl.Name, in.Label, why)
			}
			inputs[in.ID] = v
		}
		state := "todo"
		if look.Steps[pl.ID] == "done" && !own {
			state = "done"
		}
		if pl.ID == pluginFirewall && (look.Firewall == "firewalld" || look.Firewall == "nftables") {
			problem("%s manages this server's firewall, which ferrybox leaves alone: take the firewall out of the setup", look.Firewall)
		}
		if looked {
			for _, why := range look.paasProblems(pl) {
				problem("%s %s", pl.Name, why)
			}
			look.paasWarnings(pl, inputs, b.login(), has, warn)
		}
		p.Steps = append(p.Steps, PlanStep{ID: pl.ID, Name: pl.Name, Version: pl.Version, State: state, Guarded: pl.Guarded,
			Summary: pl.Summary, Ports: append([]Port{}, pl.Ports...), Trusts: pl.Trusts, Notes: append([]string{}, pl.Notes...)})
		b.Steps = append(b.Steps, basisStep{ID: pl.ID, Version: pl.Version, Hash: pl.Hash, Guarded: pl.Guarded, Inputs: inputs})
	}
	b.Scripts = s.catalog.scriptsHash(b.Steps)

	if b.User != "" && (has(pluginUser) || has(pluginSSHD)) {
		if k, err := s.m.Resolve(b.Key); err == nil {
			if p.After, err = s.after(h, b.User, k); err != nil {
				problem("%s", cleanError(err))
			}
		}
		b.Entry = p.After.HostEntry
		if p.After.HostEntry == EntryShown && has(pluginSSHD) && (b.User != w.user || !slices.ContainsFunc(w.keys, func(f string) bool { return strings.Contains(f, b.Key) })) {
			warn("%s is in your own ssh config (%s:%d), which ferrybox does not edit. After the setup, ssh %s works only once it has the lines shown", host, h.File, h.Line, host)
		}
	}
	if looked && has(pluginFirewall) && look.Steps[pluginFirewall] != "done" {
		closed, _ := look.closes(plugins)
		b.Closes = ids(closed)
		s.warnClosed(look, plugins, warn)
	}
	if looked && has(pluginSSHD) && look.Steps[pluginSSHD] != "done" && look.SSH.RootLogin != "no" && look.Steps[pluginCoolify] == "done" {
		warn("Coolify is on this server, and may log in to it as root, which the SSH step turns off. Set another user for the server \"localhost\" in Coolify first")
	}
	if looked && look.RebootNeeded {
		warn("the server waits for a restart after updates; ferrybox does not restart it")
	}
	if has(pluginSSHD) && !has(pluginFirewall) && look.Firewall == "none" {
		warn("the server will have no firewall")
	}
	if len(p.Problems) == 0 {
		if other, err := s.repo.active(ctx, host, w.address); err != nil {
			return Plan{}, err
		} else if other != "" {
			problem("a setup of this server is running already")
		}
	}
	p.Hash = planHash(p)
	return p, nil
}

func (s *Service) nameOf(id string) string {
	if p, ok := s.catalog.get(id); ok {
		return p.Name
	}
	return id
}

func (s *Service) lookProblems(l *Look, problem func(string, ...any)) {
	if !l.OS.Supported {
		problem("%s", l.OS.Why)
	}
	if !loginPattern.MatchString(l.User) {
		problem("the server did not say who logged in")
	}
	switch {
	case l.Root || l.Sudo == "free":
	case l.Sudo == "password":
		problem("sudo asks %s for a password, and ferrybox never sends one. Log in as root for the setup, or let %s use sudo without a password: "+
			"run \"sudo visudo -f /etc/sudoers.d/%s\" there and add the line \"%s ALL=(ALL) NOPASSWD:ALL\". Then look again", l.User, l.User, l.User, l.User)
	default:
		problem("%s may not use sudo there: log in as root for the setup, or as a user who can use sudo without a password. Then look again", l.User)
	}
	if l.OS.Supported && !l.kept.Systemd {
		problem("the server does not run systemd, which ferrybox needs for a setup (is it a container?)")
	}
}

// planLogin fills in who logs in after the setup.
func (s *Service) planLogin(b *basis, p *Plan, look *Look, w way, key string, picked map[string]map[string]string, problem func(string, ...any)) {
	_, sshd := picked[pluginSSHD]
	if in, ok := picked[pluginUser]; ok {
		b.User = strings.TrimSpace(in[inputName])
		if b.User == "" {
			if u, ok := s.catalog.get(pluginUser); ok {
				for _, i := range u.Inputs {
					if i.ID == inputName {
						b.User = i.Default
					}
				}
			}
		}
	} else {
		// What ssh logs in as, not what the server calls it.
		b.User = w.user
		if !loginPattern.MatchString(b.User) {
			problem("ferrybox cannot use the user name %q", cleanLine(b.User, 80))
			b.User = ""
			return
		}
		if sshd && look.Root {
			problem("the SSH step turns root's login off, and you log in as root: add the user step too, or log in as another user who can use sudo")
		}
	}
	var k keys.Key
	if key == "" {
		var ok bool
		if k, ok = s.currentKey(w); !ok {
			problem("pick a ferrybox key: ferrybox proves a new login with it before it lets a change stay")
			return
		}
	} else {
		var err error
		if k, err = s.m.Resolve(key); err != nil {
			problem("the key %q: %s", cleanLine(key, 80), cleanError(err))
			return
		}
	}
	if why := s.usable(k); why != "" {
		problem("%s", why)
		return
	}
	pub, _, err := keys.ParsePublic([]byte(k.PublicKey))
	if err != nil {
		problem("the key %q: %s", k.Name, cleanError(err))
		return
	}
	// Without its comment, which can say who and where the user is.
	b.Key, b.Public = k.ID, strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub)))
}

// inputProblem says why v cannot be the value of in, "" if it can. The
// scripts check again.
func inputProblem(p Plugin, in Input, v string) string {
	if v == "" {
		if in.Required {
			return "fill this in"
		}
		return ""
	}
	if !valuePattern.MatchString(v) || p.ID != pluginUser && len(v) > 255 {
		return "use letters, digits, spaces and . _ : / @ + , = % - only"
	}
	switch in.Kind {
	case "host":
		if len(v) > 253 || !hostInput.MatchString(v) {
			return "that is not a host name such as app.example.com"
		}
	case "email":
		if a, err := mail.ParseAddress(v); err != nil || a.Address != v {
			return "that is not an email address"
		}
	case "select":
		if !slices.Contains(in.Options, v) {
			return "pick one of " + strings.Join(in.Options, ", ")
		}
	case "bool":
		if v != "true" && v != "false" {
			return "use true or false"
		}
	}
	if p.ID == pluginUser && in.ID == inputName {
		if v == "root" {
			return "pick a name other than root"
		}
		if !userPattern.MatchString(v) {
			return "use small letters, digits, - and _ only, at most 31, starting with a letter"
		}
	}
	return ""
}

// planHash is the same for plans that do the same on the same server.
func planHash(p Plan) string {
	b, err := json.Marshal(struct {
		Basis basis
		Steps []PlanStep
		After After
	}{p.basis, p.Steps, p.After})
	if err != nil {
		panic(err) // plain data
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// after says what becomes of the host in the ssh configuration.
func (s *Service) after(h sshm.Host, user string, k keys.Key) (After, error) {
	set, err := s.entry(user, k)
	if err != nil {
		return After{}, err
	}
	var lines []string
	for _, o := range set {
		lines = append(lines, o.String())
	}
	a := After{HostEntry: EntryShown, Lines: strings.Join(lines, "\n")}
	if h.Source == sshm.FromFerrybox {
		a.HostEntry = EntryChanged
	}
	return a, nil
}

// entry are the lines of a host that logs in as user with k.
func (s *Service) entry(user string, k keys.Key) ([]sshm.Option, error) {
	if !loginPattern.MatchString(user) {
		return nil, fmt.Errorf("%q is no user name", user)
	}
	file, err := keys.IdentityFile(s.Paths.Home, k)
	if err != nil {
		return nil, err
	}
	opts, err := sshm.IdentityOptions(file, s.AgentSocket)
	if err != nil {
		return nil, err
	}
	return append([]sshm.Option{{Keyword: "User", Args: []string{user}}}, opts...), nil
}
