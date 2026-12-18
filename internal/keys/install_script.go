package keys

import "strings"

// remoteScript runs on the server under `sh -c`, with $1 = install,
// uninstall or uninstall-force and the public key (one authorized_keys line)
// on stdin. The key never appears in argv or in the script.
//
// It prints one result line, "ferrybox:<word>", and exits 0 (added, present,
// removed, absent), 3 (badkey: stdin is not a public key line) or 4 (last:
// uninstall would leave authorized_keys with no key; uninstall-force
// overrides).
//
// The script must survive the user's login shell, which parses the
// remote command before sh sees it (bash, zsh, fish, csh, tcsh): it is one
// line in single quotes, so it holds no single quote, no backslash, no
// newline and no "!" (csh and tcsh expand history even there)
// (TestRemoteScriptQuoting checks). A key is matched by its type
// and base64 blob ("ssh-ed25519 AAAA…"), whatever its comment or options.
var remoteScript = strings.Join([]string{
	`m=$1; umask 077; set -f;`,
	`k=; IFS= read -r k; set -- $k;`,
	`if [ $# -lt 2 ]; then echo ferrybox:badkey; exit 3; fi;`,
	`t=$1; b=$2;`,
	`if [ -z "$t" ] || [ -n "$(printf "%s" "$t" | tr -d a-z0-9@.-)" ]; then echo ferrybox:badkey; exit 3; fi;`,
	`if [ -z "$b" ] || [ -n "$(printf "%s" "$b" | tr -d A-Za-z0-9+/=)" ]; then echo ferrybox:badkey; exit 3; fi;`,
	`cd || exit 1;`,
	`f=.ssh/authorized_keys;`,
	`if [ "$m" = install ]; then`,
	`[ -d .ssh ] || { mkdir .ssh && chmod 700 .ssh; } || exit 1;`,
	`[ -f "$f" ] || { : > "$f" && chmod 600 "$f"; } || exit 1;`,
	`if grep -q -F -e "$t $b" "$f"; then echo ferrybox:present; exit 0; fi;`,
	`if [ -s "$f" ] && [ -n "$(tail -c 1 "$f")" ]; then echo >> "$f" || exit 1; fi;`,
	`{ printf "%s" "$k" && echo; } >> "$f" || exit 1;`,
	`if command -v restorecon >/dev/null 2>&1; then restorecon -F .ssh "$f" >/dev/null 2>&1; fi;`,
	`echo ferrybox:added; exit 0;`,
	`fi;`,
	`[ -f "$f" ] && grep -q -F -e "$t $b" "$f" || { echo ferrybox:absent; exit 0; };`,
	`r=$f.ferrybox-tmp;`,
	`grep -v -F -e "$t $b" "$f" > "$r";`,
	`n=$(grep -v -e "^[[:space:]]*#" "$r" | grep -c "[^[:space:]]");`,
	`if [ "$n" = 0 ] && [ "$m" = uninstall ]; then rm -f "$r"; echo ferrybox:last; exit 4; fi;`,
	`cat "$r" > "$f" || { rm -f "$r"; exit 1; };`,
	`rm -f "$r"; echo ferrybox:removed`,
}, " ")

// remoteCommand is the command line given to ssh for mode. Only fixed text
// goes in it.
func remoteCommand(mode string) string {
	return "exec sh -c '" + remoteScript + "' ferrybox " + mode
}
