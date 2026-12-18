// Package remotesh runs a POSIX sh script on an SSH server, whatever the
// user's login shell is.
//
// sshd hands the remote command to the user's login shell (sh, bash, zsh,
// fish, csh, tcsh...), and they read quotes, backslashes, ! and newlines
// differently. So ferrybox sends one fixed line, Bootstrap, that they all
// read the same way, followed by the real script as one word of digits
// (every byte as three decimal digits). sh decodes it with awk in the C
// locale, so bytes stay bytes, and runs it. The script can then be ordinary
// POSIX sh. stdin is left alone for the script.
package remotesh

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Bootstrap is the fixed part of the remote command. Within its single
// quotes there is no ', \, !, newline or other character a login shell
// would read differently (TestBootstrapQuoting); the awk program is a
// BEGIN block, so awk does not read stdin.
const Bootstrap = `exec sh -c 's=$(LC_ALL=C awk -v s="$1" -v f=%c "BEGIN{for(i=1;i<=length(s);i+=3)printf(f,substr(s,i,3)+0)}") && eval "$s"' ferrybox`

// MaxScript caps the script (it travels on the command line, three bytes
// for each).
const MaxScript = 32 << 10

// Command returns the remote command that runs script with sh on the
// server. The script must not contain NUL.
func Command(script string) (string, error) {
	if strings.ContainsRune(script, 0) {
		return "", errors.New("remotesh: the script has a NUL byte")
	}
	if len(script) > MaxScript {
		return "", fmt.Errorf("remotesh: the script is %d bytes; the most is %d", len(script), MaxScript)
	}
	return Bootstrap + " " + Encode(script), nil
}

// Encode writes every byte of s as three decimal digits.
func Encode(s string) string {
	var b strings.Builder
	b.Grow(3 * len(s))
	for i := 0; i < len(s); i++ {
		n := s[i]
		b.WriteByte('0' + n/100)
		b.WriteByte('0' + n/10%10)
		b.WriteByte('0' + n%10)
	}
	return b.String()
}

// Decode undoes Encode.
func Decode(d string) (string, error) {
	if len(d)%3 != 0 {
		return "", errors.New("remotesh: not a multiple of 3 digits")
	}
	out := make([]byte, 0, len(d)/3)
	for i := 0; i < len(d); i += 3 {
		n, err := strconv.Atoi(d[i : i+3])
		if err != nil || n > 255 || d[i] == '-' || d[i] == '+' {
			return "", fmt.Errorf("remotesh: bad digits %q", d[i:i+3])
		}
		out = append(out, byte(n))
	}
	return string(out), nil
}

// Quote writes s as one word for sh: bare when it is only safe characters,
// else in single quotes.
func Quote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-./@:+,=") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
