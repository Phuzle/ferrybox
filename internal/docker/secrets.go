package docker

import (
	"regexp"
	"strings"
)

// Hidden stands where a secret was.
const Hidden = "•••"

// What a container is told (its environment, its command) and what it says
// (its log) can hold passwords. They are taken out before anything leaves
// the daemon. This guesses, and guesses for hiding: a harmless value that is
// left out costs a look with docker inspect, a password that is shown is out.

// EnvVar is a variable of a container's environment.
type EnvVar struct {
	Name  string `json:"name"`
	Value string `json:"value"` // "" when hidden
	// Hidden: the value looks secret and was left out.
	Hidden bool `json:"hidden,omitempty"`
}

const secretWords = `pass(?:wd|word|phrase|code)?|pwd|secret|token|key|cred(?:s|ential)?|auth|private|cert|salt|cookie|session|dsn|signature|signing|jwt|bearer|webhook|license|connection_?string`

var (
	secretNameRE = regexp.MustCompile(`(?i)` + secretWords)
	// A name with a secret word in it, and its value: password=x, "token": "x".
	pairRE = regexp.MustCompile(`(?i)([\w.-]*(?:` + secretWords + `)[\w.-]*["']?\s*(?:=>|[:=])\s*)("[^"]*"|'[^']*'|[^\s"',;&]+)`)
	// scheme://user:password@host, and a token alone before the @.
	urlRE = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://)([^\s/@"']+)@`)
	// Authorization: Bearer x, Basic x.
	schemeRE = regexp.MustCompile(`(?i)\b(bearer|basic|digest)(\s+)([A-Za-z0-9._~+/=-]{8,})`)
	// Tokens that say what they are.
	knownRE = regexp.MustCompile(`\b(?:sk|pk|rk|whsec)[-_][A-Za-z0-9_-]{8,}|\bgh[opsur]_[A-Za-z0-9]{16,}|\bgithub_pat_\w{16,}|\bgl[a-z]{2,6}-[\w-]{16,}|\bxox[a-z]-[\w-]{8,}|\b(?:AKIA|ASIA)[A-Z0-9]{12,}|\bAIza[\w-]{20,}|\bnpm_[A-Za-z0-9]{20,}|\beyJ[\w-]{8,}\.[\w-]+(?:\.[\w-]*)?`)
	// Options of programs that say nothing in their name, inside a script:
	// mysql -pPASSWORD, redis-cli -a PASSWORD, curl -u user:PASSWORD.
	optionRE = regexp.MustCompile(`(\b(?:mysql|maria|mongo)[\w-]*\s(?:[^|;&\n]*\s)?-p|\bredis-cli\s(?:[^|;&\n]*\s)?-a\s+|\s(?:-u|--user)[\s=]+[^\s:]+:)([^\s"']+)`)
	pemRE    = regexp.MustCompile(`(?s)-----BEGIN [^-]+-----.*?(?:-----END [^-]+-----|$)`)
	wordRE   = regexp.MustCompile(`[A-Za-z0-9+/_=.~-]{20,}`)
	flagRE   = regexp.MustCompile(`^--?[A-Za-z]`)
)

// SecretName says whether a variable or option of this name holds a secret.
func SecretName(name string) bool {
	switch strings.ToUpper(name) {
	case "PWD", "OLDPWD": // folders
		return false
	}
	return secretNameRE.MatchString(name)
}

// HideEnv reads NAME=value lines, and leaves out the values that look
// secret.
func HideEnv(env []string) []EnvVar {
	out := make([]EnvVar, 0, len(env))
	for _, e := range env {
		name, value, _ := strings.Cut(e, "=")
		v := EnvVar{Name: name, Value: value}
		if value != "" && (SecretName(name) || HideText(value) != value) {
			v.Value, v.Hidden = "", true
		}
		out = append(out, v)
	}
	return out
}

// HideArgs hides what looks secret in a command.
func HideArgs(args []string) []string {
	out := make([]string, len(args))
	next := false // the last one was an option whose value is a secret
	database := false
	for i, a := range args {
		name, _, joined := strings.Cut(a, "=")
		option := flagRE.MatchString(a)
		switch {
		case next && !option:
			out[i] = Hidden
		case option && joined && SecretName(name):
			out[i] = name + "=" + Hidden
		case database && len(a) > 2 && strings.HasPrefix(a, "-p"): // mysql -pPASSWORD
			out[i] = "-p" + Hidden
		default:
			out[i] = HideText(a)
		}
		next = option && !joined && (SecretName(a) || a == "-u" || a == "-a" || database && a == "-p")
		if !option {
			base := a[strings.LastIndexByte(a, '/')+1:]
			database = database || strings.HasPrefix(base, "mysql") || strings.HasPrefix(base, "maria") || strings.HasPrefix(base, "mongo")
		}
	}
	return out
}

// HideText hides what looks secret in a line of text, such as a log's.
func HideText(s string) string {
	if strings.Contains(s, "-----BEGIN ") {
		s = pemRE.ReplaceAllString(s, Hidden)
	}
	if strings.Contains(s, "://") {
		s = urlRE.ReplaceAllString(s, "${1}"+Hidden+"@")
	}
	s = schemeRE.ReplaceAllString(s, "${1}${2}"+Hidden)
	s = optionRE.ReplaceAllString(s, "${1}"+Hidden)
	s = pairRE.ReplaceAllString(s, "${1}"+Hidden)
	s = knownRE.ReplaceAllString(s, Hidden)
	return wordRE.ReplaceAllStringFunc(s, func(w string) string {
		if random(w) {
			return Hidden
		}
		return w
	})
}

// random says whether a long word looks made by a machine: letters and
// digits, or upper and lower case, change places all the time. Words, paths,
// versions and host names do not do that.
func random(w string) bool {
	if strings.HasPrefix(w, "/") || strings.HasPrefix(w, "./") || strings.HasPrefix(w, "~/") {
		// A path is judged by its parts, as one can be a token.
		for part := range strings.SplitSeq(strings.TrimLeft(w, ".~/"), "/") {
			if len(part) >= 20 && random(part) {
				return true
			}
		}
		return false
	}
	const lower, upper, digit = 1, 2, 3
	var changes, letters, digits, run, longest int
	last := 0
	for i := range len(w) {
		kind := 0
		switch c := w[i]; {
		case c >= 'a' && c <= 'z':
			kind = lower
			letters++
		case c >= 'A' && c <= 'Z':
			kind = upper
			letters++
		case c >= '0' && c <= '9':
			kind = digit
			digits++
		}
		if kind != 0 && last != 0 && kind != last {
			changes++
		}
		if kind == lower || kind == upper {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
		last = kind
	}
	n := len(w)
	switch {
	case letters == 0:
		return false // a number, a date
	case digits > 0 && changes*5 >= n:
		return true
	case changes*5 >= n*2:
		return true
	}
	// No word is this long.
	return longest >= 24 && changes == 0
}
