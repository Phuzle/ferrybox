package main

import (
	"flag"
	"fmt"
	"io"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/Phuzle/ferrybox/internal/ns"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

// Shell completion: `ferrybox completion bash|zsh|fish` prints a script that
// completes every command, subcommand and flag, for both names, ferrybox and
// fbx. The scripts are built from the CLI's own tables (commands,
// keysCommands, ...) and flag sets, so they cannot drift from it: each
// command is run with -h while flagSetHook watches the flag sets it makes.
// Host, group, key, forward, tenant, profile and SSO session names come from the
// hidden `ferrybox __complete <kind>` (completion_dynamic.go), run by the
// script with the same binary it is completing, so a development build
// completes from its own namespace.

func init() {
	for i := range commands {
		if commands[i].name == "completion" {
			commands[i].run = runCompletion
		}
	}
}

// compShells are the shells `ferrybox completion` writes scripts for.
var compShells = []string{"bash", "zsh", "fish"}

func runCompletion(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("completion", stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: "+prog+" completion bash|zsh|fish")
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "Prints a completion script for ferrybox and fbx. Homebrew installs them; to load one yourself:")
		fmt.Fprintln(stderr, "  bash:  source <("+prog+" completion bash)            (in ~/.bashrc)")
		fmt.Fprintln(stderr, "  zsh:   "+prog+" completion zsh > \"${fpath[1]}/_ferrybox\"  (then start a new shell)")
		fmt.Fprintln(stderr, "  fish:  "+prog+" completion fish > ~/.config/fish/completions/ferrybox.fish")
	}
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() != 1 || !slices.Contains(compShells, fs.Arg(0)) {
		fs.Usage()
		return exitUsage
	}
	tree := completionTree()
	switch fs.Arg(0) {
	case "bash":
		io.WriteString(stdout, bashCompletion(tree))
	case "zsh":
		io.WriteString(stdout, zshCompletion(tree))
	case "fish":
		io.WriteString(stdout, fishCompletion(tree))
	}
	return exitOK
}

// compNode is one command in the completion tree.
type compNode struct {
	path    string // "ferrybox keys new"
	name    string // "new"
	summary string
	flags   []compFlag
	subs    []*compNode
	// args are the kinds of the positional arguments, in order; a kind
	// ending in "..." repeats for the rest.
	args []string
}

type compFlag struct {
	name  string // without the dash
	usage string
	kind  string // "" for a bool flag; else the kind of value it takes
}

// Kinds of values. Names come from `ferrybox __complete <kind>`; "=a,b"
// offers the words a and b; kindValue takes a value with nothing to offer.
const (
	kindFile  = "file"
	kindDir   = "dir"
	kindValue = "-"
)

// compSubs are subcommands dispatched by a switch rather than a table.
// TestCompletionCoversFlagSets fails when one is missing.
var compSubs = map[string][]command{
	"aws profiles": {
		{"ls", "list profiles: yours and ferrybox's", nil},
		{"show", "show one profile", nil},
		{"add", "add profiles for an SSO session's accounts and roles", nil},
	},
	"aws sso": {
		{"ls", "list SSO sessions", nil},
		{"add", "add an SSO session", nil},
		{"delete", "delete an SSO session and its profiles", nil},
	},
	"aws keys": {
		{"move", "move a profile's access keys into the Keychain", nil},
		{"restore", "put them back into the file", nil},
		{"forget", "delete a profile's keys from the Keychain", nil},
	},
	"aws eks": {
		{"ls", "list a profile's EKS clusters", nil},
		{"add", "add a cluster to the kubeconfig", nil},
	},
	"docker rules":     dockerRulesCommands,
	"sync connections": syncConnectionsCommands,
	"sync apps":        syncAppsCommands,
	"sync jobs":        syncJobsCommands,
	"sync runs":        syncRunsCommands,
	"sync schedule":    syncScheduleCommands,
	"sync tests":       syncTestsCommands,
	"docker alerts":    dockerAlertCommands,
	"docker cleanup":   dockerCleanupCommands,
	"docker colima":    dockerColimaCommands,
	"docker servers":   dockerServersCommands,
	"alerts rules":     alertsRulesCommands,
	"alerts channels":  alertsChannelsCommands,
	"docker compose":   dockerComposeCommands,
	"aws db": {
		{"ls", "list a profile's RDS and Aurora databases", nil},
		{"tunnels", "list a database's tunnels", nil},
		{"tunnel", "save a tunnel to a database through SSM", nil},
		{"token", "print an IAM sign-in token for a database", nil},
		{"url", "print a database's connection URL through its tunnel", nil},
	},
}

// compArgs are the positional arguments worth completing, by command.
var compArgs = map[string][]string{
	"completion":        {"=bash,zsh,fish"},
	"ssh":               {"hosts"},
	"drop":              {"hosts", "file..."},
	"setup-server":      {"hosts"},
	"plugins show":      {"plugins"},
	"keys show":         {"keys"},
	"keys pub":          {"keys"},
	"keys export":       {"keys"},
	"keys rm":           {"keys..."},
	"keys import":       {"file..."},
	"keys install":      {"keys", "hosts"},
	"keys uninstall":    {"keys", "hosts"},
	"keys rotate":       {"keys"},
	"keys hide":         {"keys..."},
	"keys unhide":       {"keys..."},
	"hosts show":        {"hosts"},
	"hosts edit":        {"hosts"},
	"hosts rm":          {"hosts..."},
	"hosts check":       {"hosts"},
	"hosts login":       {"hosts"},
	"hosts move":        {"hosts"},
	"hosts keepalive":   {"=on,off", "hosts..."},
	"hosts password":    {"=set,rm,ls", "hosts"},
	"hosts monitor":     {"hosts", "=on,off,status"},
	"hosts usage":       {"hosts"},
	"hosts groups":      {"=ls,add,rename,rm", "groups"},
	"knownhosts ls":     {"hosts"},
	"knownhosts rm":     {"hosts"},
	"knownhosts check":  {"hosts"},
	"forwards add":      {"hosts"},
	"forwards rm":       {"forwards"},
	"forwards on":       {"forwards"},
	"forwards off":      {"forwards"},
	"forwards profile":  {"forwards", "profiles"},
	"forwards log":      {"forwards"},
	"tenants token":     {"tenants"},
	"tenants disable":   {"tenants"},
	"tenants enable":    {"tenants"},
	"tenants keys":      {"=ls,rotate,rm"},
	"snapshots ls":      {"tenants"},
	"sync apps rm":      {"tenants"},
	"sync check":        {"tenants"},
	"sync test":         {"tenants"},
	"sync tests ls":     {"tenants"},
	"aws profiles show": {"profiles"},
	"aws login":         {"sessions"},
	"aws accounts":      {"sessions"},
	"aws sso delete":    {"sessions"},
	"aws status":        {"profiles"},
	"aws default":       {"profiles"},
	"aws db ls":         {"profiles"},
	"aws keys move":     {"profiles"},
	"aws keys restore":  {"profiles"},
	"aws keys forget":   {"profiles"},
	"aws credentials":   {"profiles"},
	"aws db tunnels":    {"profiles"},
	"aws db tunnel":     {"profiles"},
	"aws db token":      {"profiles"},
	"aws db url":        {"profiles"},
	"aws eks ls":        {"profiles"},
	"aws eks add":       {"profiles"},
	"docker history":    {"containers"},
	"docker logs":       {"containers"},
	"docker start":      {"containers"},
	"docker stop":       {"containers"},
	"docker restart":    {"containers"},
	"docker rm":         {"containers"},
	"docker limits":     {"containers"},
	"docker protect":    {"containers..."},
	"docker unprotect":  {"containers..."},
	"docker rules add":  {"=schedule,threshold,idle"},
	"docker compose up": {"file"},

	"docker servers add":    {"hosts"},
	"docker servers remove": {"servers"},

	"sync tests schedule": {"tenants", "=off,each,week,month"},

	"alerts show":         {"alerts"},
	"alerts snooze":       {"alerts", "=1h,8h,1d,7d,always"},
	"alerts wake":         {"alerts"},
	"alerts test":         {"channels"},
	"alerts rules add":    {"=disk,disk_soon,memory,cpu,oom,restart,container,health,down,backup,docker"},
	"alerts rules set":    {"rules"},
	"alerts rules on":     {"rules"},
	"alerts rules off":    {"rules"},
	"alerts rules rm":     {"rules"},
	"alerts channels add": {"=relay,slack,discord,ntfy,email,webhook"},
	"alerts channels rm":  {"channels"},
}

// compFlagKinds are the kinds of flag values, by flag name; compFlagPaths
// overrides them for one command ("keys new -t").
var (
	compFlagKinds = map[string]string{
		"workspace":   kindDir,
		"jump":        "hosts",
		"group":       "groups",
		"aws-profile": "profiles",
		"profile":     "profiles",
		"session":     "sessions",
		"i":           kindFile,
	}
	compFlagPaths = map[string]string{
		"keys new -t":         "=ed25519,rsa,ecdsa,ed25519-sk,ecdsa-sk",
		"keys rotate -type":   "=ed25519,rsa,ecdsa",
		"keys rotate -to":     "keys",
		"keys rotate -on":     "hosts",
		"keys rotate -skip":   "hosts",
		"keys rotate -undo":   "hosts",
		"ssh -key":            "keys", // elsewhere -key is a receipt key
		"hosts add -key":      "keys",
		"setup-server -key":   "keys",
		"hosts edit -key":     "keys",
		"knownhosts ls -host": "hosts",

		"docker history -range":       "=1h,24h,7d,30d,1y",
		"hosts usage -range":          "=1h,24h,7d,30d,1y",
		"docker compose up -env-file": kindFile,

		"docker rules add -container":     "containers",
		"docker rules add -days":          "=daily,weekdays,weekends",
		"docker rules add -of":            "=memory,cpu",
		"docker rules add -do":            "=tell,restart,stop,limit",
		"docker rules preview -container": "containers",
		"docker rules preview -days":      "=daily,weekdays,weekends",
		"docker rules preview -of":        "=memory,cpu",
		"docker rules preview -do":        "=tell,restart,stop,limit",

		"alerts rules add -hosts":    "hosts",
		"alerts rules add -channels": "channels",
		"alerts rules add -urgent":   "=yes,no",
		"alerts rules set -hosts":    "hosts",
		"alerts rules set -channels": "channels",
		"alerts rules set -urgent":   "=yes,no",
		"alerts settings -silent":    "=yes,no",
		"alerts settings -peers":     "=yes,no",
	}
)

func init() {
	var names []string
	for _, t := range sshm.Terminals {
		names = append(names, string(t))
	}
	compFlagPaths["ssh -in"] = "=" + strings.Join(names, ",")
}

// compGroups are the commands whose subcommands are in a table.
func compGroups() map[string][]command {
	return map[string][]command{
		"keys":       keysCommands,
		"hosts":      hostsCommands,
		"knownhosts": knownHostsCommands,
		"forwards":   forwardsCommands,
		"prompts":    promptsCommands,
		"plugins":    pluginsCommands,
		"activity":   activityCommands,
		"tenants":    tenantsCommands,
		"snapshots":  snapshotsCommands,
		"sync":       syncCommands,
		"aws":        awsCommands,
		"kube":       kubeCommands,
		"docker":     dockerCommands,
		"alerts":     alertsCommands,
	}
}

// completionTree describes every command, subcommand and flag.
func completionTree() *compNode {
	root := &compNode{path: "ferrybox", name: "ferrybox", flags: []compFlag{
		{name: "h", usage: "show help"},
		{name: "version", usage: "print the version"},
	}}
	groups := compGroups()
	var walk func(n *compNode, key string, subs []command)
	walk = func(n *compNode, key string, subs []command) {
		for _, c := range subs {
			k := strings.TrimSpace(key + " " + c.name)
			child := &compNode{path: "ferrybox " + k, name: c.name, summary: c.summary, args: compArgs[k]}
			child.flags = commandFlags(k)
			n.subs = append(n.subs, child)
			if g, ok := groups[k]; ok {
				walk(child, k, g)
			} else if g, ok := compSubs[k]; ok {
				walk(child, k, g)
			}
		}
	}
	walk(root, "", commands)
	return root
}

// commandFlags runs `ferrybox <key> -h` with its output thrown away and
// returns the flags of the flag set named for key, if it made one.
func commandFlags(key string) []compFlag {
	want := prog + " " + key
	var fs *flag.FlagSet
	flagSetHook = func(f *flag.FlagSet) {
		if f.Name() == want {
			fs = f
		}
	}
	defer func() { flagSetHook = nil }()
	run(append(strings.Fields(key), "-h"), io.Discard, io.Discard)
	if fs == nil {
		return []compFlag{{name: "h", usage: "show help"}}
	}
	out := []compFlag{{name: "h", usage: "show help"}}
	fs.VisitAll(func(f *flag.Flag) {
		valueName, usage := flag.UnquoteUsage(f)
		cf := compFlag{name: f.Name, usage: usage}
		if b, ok := f.Value.(interface{ IsBoolFlag() bool }); !ok || !b.IsBoolFlag() {
			cf.kind = kindValue
			switch {
			case compFlagPaths[key+" -"+f.Name] != "":
				cf.kind = compFlagPaths[key+" -"+f.Name]
			case f.Name == "on" && strings.HasPrefix(key+" ", "docker ") && key != "docker alerts settings":
				cf.kind = "servers"
			case compFlagKinds[f.Name] != "":
				cf.kind = compFlagKinds[f.Name]
			case valueName == "dir":
				cf.kind = kindDir
			case valueName == "file":
				cf.kind = kindFile
			}
		}
		out = append(out, cf)
	})
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out
}

// nodes returns n and everything below it, parents first.
func (n *compNode) nodes() []*compNode {
	out := []*compNode{n}
	for _, s := range n.subs {
		out = append(out, s.nodes()...)
	}
	return out
}

func (n *compNode) subNames() []string {
	var out []string
	for _, s := range n.subs {
		out = append(out, s.name)
	}
	return out
}

// valueFlags are "-name=kind" for each flag that takes a value.
func (n *compNode) valueFlags() []string {
	var out []string
	for _, f := range n.flags {
		if f.kind != "" {
			out = append(out, "-"+f.name+"="+f.kind)
		}
	}
	return out
}

// compDefault matches a "(default ...)" note in a flag's usage.
var compDefault = regexp.MustCompile(`\s*\(default[^()]*\)`)

// compDesc shortens a summary or flag usage to one line for a menu. The
// namespace becomes plain "ferrybox" and defaults are dropped, so every
// build prints the same script (a release script is generated by a
// development build).
func compDesc(s string) string {
	if n := ns.Name(); n != "ferrybox" {
		s = strings.ReplaceAll(s, n, "ferrybox")
	}
	s = compDefault.ReplaceAllString(s, "")
	s = strings.Join(strings.Fields(s), " ")
	if i := strings.Index(s, "; "); i > 0 {
		s = s[:i]
	}
	const max = 70
	if utf8.RuneCountInString(s) > max {
		r := []rune(s)[:max-1]
		s = strings.TrimRight(string(r), " ,(") + "…"
	}
	return s
}

// scriptQuote always quotes s, for bash and zsh.
func scriptQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// fishQuote quotes s for fish.
func fishQuote(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
}

// shWords quotes words joined by spaces as one bash or zsh word.
func shWords(words []string) string { return scriptQuote(strings.Join(words, " ")) }

func bashCompletion(root *compNode) string {
	var b strings.Builder
	b.WriteString(bashHead)
	b.WriteString("_ferrybox_node() {\n  _fb_subs= _fb_flags= _fb_vflags= _fb_args=\n  case \"$1\" in\n")
	for _, n := range root.nodes() {
		var flags []string
		for _, f := range n.flags {
			flags = append(flags, "-"+f.name)
		}
		fmt.Fprintf(&b, "  %s)\n    _fb_subs=%s\n    _fb_flags=%s\n    _fb_vflags=%s\n    _fb_args=%s ;;\n",
			scriptQuote(n.path), shWords(n.subNames()), shWords(flags), shWords(n.valueFlags()), shWords(n.args))
	}
	b.WriteString("  esac\n}\n")
	b.WriteString(bashTail)
	return b.String()
}

func zshCompletion(root *compNode) string {
	var b strings.Builder
	b.WriteString(zshHead)
	b.WriteString("_ferrybox_node() {\n  _fb_subs=() _fb_subnames=() _fb_flags=() _fb_vflags=() _fb_args=()\n  case $1 in\n")
	for _, n := range root.nodes() {
		var subs, flags []string
		for _, s := range n.subs {
			subs = append(subs, scriptQuote(s.name+":"+compDesc(s.summary)))
		}
		for _, f := range n.flags {
			flags = append(flags, scriptQuote("-"+f.name+":"+compDesc(f.usage)))
		}
		fmt.Fprintf(&b, "  (%s)\n    _fb_subs=(%s)\n    _fb_subnames=(%s)\n    _fb_flags=(%s)\n    _fb_vflags=(%s)\n    _fb_args=(%s) ;;\n",
			scriptQuote(n.path), strings.Join(subs, " "), quoteEach(n.subNames(), scriptQuote), strings.Join(flags, " "),
			quoteEach(n.valueFlags(), scriptQuote), quoteEach(n.args, scriptQuote))
	}
	b.WriteString("  esac\n}\n")
	b.WriteString(zshTail)
	return b.String()
}

func fishCompletion(root *compNode) string {
	var b strings.Builder
	b.WriteString(fishHead)
	b.WriteString("function __ferrybox_node --argument-names p\n    set -g __fb_subs\n    set -g __fb_subnames\n    set -g __fb_flags\n    set -g __fb_vflags\n    set -g __fb_args\n    switch $p\n")
	for _, n := range root.nodes() {
		fmt.Fprintf(&b, "        case %s\n", fishQuote(n.path))
		var subs, flags []string
		for _, s := range n.subs {
			subs = append(subs, fishQuote(s.name)+`\t`+fishQuote(compDesc(s.summary)))
		}
		for _, f := range n.flags {
			flags = append(flags, fishQuote("-"+f.name)+`\t`+fishQuote(compDesc(f.usage)))
		}
		for _, l := range []struct {
			name  string
			items []string
		}{
			{"__fb_subs", subs},
			{"__fb_subnames", quoteList(n.subNames(), fishQuote)},
			{"__fb_flags", flags},
			{"__fb_vflags", quoteList(n.valueFlags(), fishQuote)},
			{"__fb_args", quoteList(n.args, fishQuote)},
		} {
			if len(l.items) > 0 {
				fmt.Fprintf(&b, "            set -g %s %s\n", l.name, strings.Join(l.items, " "))
			}
		}
	}
	b.WriteString("    end\nend\n")
	b.WriteString(fishTail)
	return b.String()
}

func quoteList(words []string, q func(string) string) []string {
	out := make([]string, len(words))
	for i, w := range words {
		out[i] = q(w)
	}
	return out
}

func quoteEach(words []string, q func(string) string) string {
	return strings.Join(quoteList(words, q), " ")
}

// The scripts below share one walk: skip the program name, follow
// subcommand names while no positional argument has been seen, skip each
// flag (and its value, for a flag that takes one), and count the positional
// arguments. A flag spelled --name is read as -name, as Go's flag package
// does. After "--" nothing is completed (ssh's remote command).

const bashHead = `# bash completion for ferrybox and fbx. Generated by "ferrybox completion bash";
# works with bash 3.2 and later, with or without the bash-completion package.
#
#   source <(ferrybox completion bash)

`

const bashTail = `
# _ferrybox_walk WORD... sets _fb_path, _fb_pos (positional arguments seen),
# _fb_valkind (set when the next word is a flag's value) and _fb_argkind
# (the kind of the next positional argument). Returns 1 after "--".
_ferrybox_walk() {
  _fb_path=ferrybox _fb_pos=0 _fb_valkind= _fb_argkind=
  _ferrybox_node ferrybox
  shift
  local w n a
  while [ $# -gt 0 ]; do
    w=$1
    shift
    case "$w" in
    --) return 1 ;;
    =) [ $# -gt 0 ] && shift ;; # bash splits -flag=value into three words
    -*)
      case "$w" in *=*) continue ;; esac
      n=${w#-}
      n=-${n#-}
      case " $_fb_vflags " in
      *" $n="*)
        a=${_fb_vflags#*"$n="}
        a=${a%% *}
        [ "$1" = = ] && shift
        if [ $# -eq 0 ]; then
          _fb_valkind=$a
          return 0
        fi
        shift ;;
      esac ;;
    *)
      if [ $_fb_pos -eq 0 ] && case " $_fb_subs " in *" $w "*) true ;; *) false ;; esac; then
        _fb_path="$_fb_path $w"
        _ferrybox_node "$_fb_path"
      else
        _fb_pos=$((_fb_pos + 1))
      fi ;;
    esac
  done
  n=0
  for a in $_fb_args; do
    if [ $n -eq $_fb_pos ]; then
      _fb_argkind=$a
      break
    fi
    case "$a" in *...) _fb_argkind=$a ;; *) _fb_argkind= ;; esac
    n=$((n + 1))
  done
  _fb_argkind=${_fb_argkind%...}
  return 0
}

# _ferrybox_values KIND PROGRAM CURRENT fills COMPREPLY.
_ferrybox_values() {
  local IFS=$'\n'
  case "$1" in
  '' | -) ;;
  file)
    compopt -o filenames 2>/dev/null
    COMPREPLY=($(compgen -f -- "$3")) ;;
  dir)
    compopt -o filenames 2>/dev/null
    COMPREPLY=($(compgen -d -- "$3")) ;;
  =*)
    COMPREPLY=($(compgen -W "$(echo "${1#=}" | tr , '\n')" -- "$3")) ;;
  *)
    COMPREPLY=($(compgen -W "$(command "$2" __complete "$1" 2>/dev/null | cut -f1)" -- "$3")) ;;
  esac
}

_ferrybox() {
  local cur=${COMP_WORDS[COMP_CWORD]} _fb_path _fb_pos _fb_valkind _fb_argkind
  local _fb_subs _fb_flags _fb_vflags _fb_args
  COMPREPLY=()
  _ferrybox_walk "${COMP_WORDS[@]:0:COMP_CWORD}" || return 0
  if [ "$cur" = = ]; then
    cur= # -flag=<tab>: the value of the flag before the "="
  fi
  if [ -n "$_fb_valkind" ]; then
    _ferrybox_values "$_fb_valkind" "${COMP_WORDS[0]}" "$cur"
  elif [ "${cur#-}" != "$cur" ]; then
    COMPREPLY=($(compgen -W "$_fb_flags" -- "$cur"))
  elif [ $_fb_pos -eq 0 ] && [ -n "$_fb_subs" ]; then
    COMPREPLY=($(compgen -W "$_fb_subs" -- "$cur"))
  else
    _ferrybox_values "$_fb_argkind" "${COMP_WORDS[0]}" "$cur"
  fi
  return 0
}

complete -F _ferrybox ferrybox fbx
`

const zshHead = `#compdef ferrybox fbx
# zsh completion for ferrybox and fbx. Generated by "ferrybox completion zsh".
#
# Save it as _ferrybox in a folder on $fpath (Homebrew does), or load it now
# with: source <(ferrybox completion zsh)

`

const zshTail = `
# _ferrybox_walk WORD... sets _fb_path, _fb_pos (positional arguments seen),
# _fb_valkind (set when the next word is a flag's value) and _fb_argkind
# (the kind of the next positional argument). Returns 1 after "--".
_ferrybox_walk() {
  local w n a
  integer i
  _fb_path=ferrybox _fb_pos=0 _fb_valkind= _fb_argkind=
  _ferrybox_node ferrybox
  shift
  while (( $# )); do
    w=$1
    shift
    case $w in
    (--) return 1 ;;
    (-*=*) ;;
    (-*)
      n=${w#-}
      n=-${n#-}
      for a in $_fb_vflags; do
        if [[ ${a%%=*} == "$n" ]]; then
          if (( ! $# )); then
            _fb_valkind=${a#*=}
            return 0
          fi
          shift
          break
        fi
      done ;;
    (*)
      if (( _fb_pos == 0 && ${_fb_subnames[(Ie)$w]} )); then
        _fb_path="$_fb_path $w"
        _ferrybox_node $_fb_path
      else
        (( _fb_pos++ ))
      fi ;;
    esac
  done
  for (( i = 1; i <= $#_fb_args; i++ )); do
    a=$_fb_args[i]
    if (( i - 1 == _fb_pos )); then
      _fb_argkind=$a
      break
    fi
    [[ $a == *... ]] && _fb_argkind=$a || _fb_argkind=
  done
  _fb_argkind=${_fb_argkind%...}
  return 0
}

# _ferrybox_values KIND PROGRAM adds the matches for a value of KIND.
_ferrybox_values() {
  local line
  local -a vals
  case $1 in
  ('') return 1 ;;
  (-) _message value ;;
  (file) _files ;;
  (dir) _files -/ ;;
  (\=*) vals=(${(s:,:)${1#=}}); compadd -a vals ;;
  (*)
    for line in ${(f)"$(command $2 __complete $1 2>/dev/null)"}; do
      if [[ $line == *$'\t'* ]]; then
        vals+=("${${line%%$'\t'*}//:/\\:}:${line#*$'\t'}")
      else
        vals+=("${line//:/\\:}")
      fi
    done
    _describe -t $1 ${1%s} vals ;;
  esac
}

_ferrybox() {
  local _fb_path _fb_valkind _fb_argkind
  integer _fb_pos
  local -a _fb_subs _fb_subnames _fb_flags _fb_vflags _fb_args
  local cur=$words[CURRENT]
  _ferrybox_walk "${(@)words[1,CURRENT-1]}" || return 1
  if [[ -n $_fb_valkind ]]; then
    _ferrybox_values $_fb_valkind $words[1]
  elif [[ $cur == -* ]]; then
    _describe -t flags flag _fb_flags
  elif (( _fb_pos == 0 && $#_fb_subs )); then
    _describe -t commands command _fb_subs
  else
    _ferrybox_values "$_fb_argkind" $words[1]
  fi
}

if [[ $funcstack[1] == _ferrybox ]]; then
  _ferrybox "$@" # autoloaded from $fpath
elif (( $+functions[compdef] )); then
  compdef _ferrybox ferrybox fbx
fi
`

const fishHead = `# fish completion for ferrybox and fbx. Generated by "ferrybox completion fish".
#
#   ferrybox completion fish > ~/.config/fish/completions/ferrybox.fish

# Loaded once, though fish reads this file for ferrybox and for fbx.
if not functions -q __ferrybox_complete

`

const fishTail = `
# __ferrybox_walk WORD... sets __fb_path, __fb_pos (positional arguments
# seen), __fb_valkind (set when the next word is a flag's value) and
# __fb_argkind (the kind of the next positional argument). Fails after "--".
function __ferrybox_walk
    set -g __fb_path ferrybox
    set -g __fb_pos 0
    set -g __fb_valkind ''
    set -g __fb_argkind ''
    __ferrybox_node ferrybox
    set -e argv[1]
    set -l words $argv
    while set -q words[1]
        set -l w $words[1]
        set -e words[1]
        if test "$w" = --
            return 1
        else if string match -q -- '-*=*' $w
            continue
        else if string match -q -- '-*' $w
            set -l n -(string replace -r '^-+' '' -- $w)
            for a in $__fb_vflags
                if test (string split -m1 = -- $a)[1] = $n
                    if not set -q words[1]
                        set -g __fb_valkind (string split -m1 = -- $a)[2]
                        return 0
                    end
                    set -e words[1]
                    break
                end
            end
        else if test $__fb_pos -eq 0; and contains -- $w $__fb_subnames
            set -g __fb_path "$__fb_path $w"
            __ferrybox_node $__fb_path
        else
            set -g __fb_pos (math $__fb_pos + 1)
        end
    end
    set -l i 0
    for a in $__fb_args
        if test $i -eq $__fb_pos
            set -g __fb_argkind $a
            break
        end
        if string match -q -- '*...' $a
            set -g __fb_argkind $a
        else
            set -g __fb_argkind ''
        end
        set i (math $i + 1)
    end
    set -g __fb_argkind (string replace -r '\.\.\.$' '' -- $__fb_argkind)
    return 0
end

# __ferrybox_values KIND PROGRAM CURRENT prints the matches for a value of KIND.
function __ferrybox_values --argument-names kind prog cur
    if test -z "$kind"; or test "$kind" = -
        return
    end
    switch $kind
        case file
            __fish_complete_path $cur
        case dir
            __fish_complete_directories $cur
        case '=*'
            string split , -- (string sub -s 2 -- $kind)
        case '*'
            command $prog __complete $kind 2>/dev/null
    end
end

function __ferrybox_complete
    set -l words (commandline -opc)
    set -l cur (commandline -ct)
    __ferrybox_walk $words; or return
    if test -n "$__fb_valkind"
        __ferrybox_values $__fb_valkind $words[1] $cur
    else if string match -q -- '-*' $cur
        printf '%s\n' $__fb_flags
    else if test $__fb_pos -eq 0; and set -q __fb_subs[1]
        printf '%s\n' $__fb_subs
    else
        __ferrybox_values "$__fb_argkind" $words[1] $cur
    end
end

complete -c ferrybox -f -a '(__ferrybox_complete)'
complete -c fbx -f -a '(__ferrybox_complete)'

end
`
