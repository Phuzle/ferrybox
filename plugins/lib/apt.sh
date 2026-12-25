# shellcheck shell=sh
# Installing packages, after lib/common.sh.

# apt never asks, waits up to five minutes for another apt (a new server
# updates itself at its first start), and keeps config files that were
# changed. needrestart is told to stay out: it would restart the unit that
# this script itself runs in.
apt_run() {
	DEBIAN_FRONTEND=noninteractive DEBCONF_NONINTERACTIVE_SEEN=true APT_LISTCHANGES_FRONTEND=none NEEDRESTART_SUSPEND=1 \
		apt-get -q -y -o DPkg::Lock::Timeout=300 -o Dpkg::Use-Pty=0 \
		-o Dpkg::Options::=--force-confdef -o Dpkg::Options::=--force-confold \
		-o Acquire::Retries=3 "$@" </dev/null
}

# apt_update [OPTION...] reads the package lists. A list that can't be read is
# an error (apt alone only warns). The lock on the lists has no timeout of
# its own, so this waits for it.
apt_update() {
	tries=0
	while ! out=$(apt_run -o APT::Update::Error-Mode=any "$@" update 2>&1); do
		tries=$((tries + 1))
		case $out in
		*"Could not get lock"* | *"Unable to lock"*)
			[ "$tries" -lt 60 ] || fail "Another program has been using apt for five minutes. Try again later."
			[ "$tries" -ne 1 ] || say "Waiting for another program that uses apt."
			sleep 5
			;;
		*)
			printf '%s\n' "$out" >&2
			fail "The package lists could not be updated (see above)."
			;;
		esac
	done
}

# apt_install PACKAGE...: never removes a package to make room.
apt_install() { apt_run --no-remove --no-install-recommends install "$@"; }

# need PACKAGE...: installs those that are missing.
need() {
	missing=
	for package in "$@"; do installed "$package" || missing="$missing $package"; done
	[ -n "$missing" ] || return 0
	say "Installing$missing"
	apt_update
	# shellcheck disable=SC2086  # a list of names
	apt_install $missing
}

# apt_repo NAME KEY_URL FINGERPRINT "URL SUITE COMPONENT": adds a repository that only
# its own key may sign. The key must be exactly the one with this fingerprint.
apt_repo() {
	repo_key=/etc/apt/keyrings/ferrybox-$1.asc
	repo_list=/etc/apt/sources.list.d/ferrybox-$1.list
	need ca-certificates curl gpg
	work=$(mktemp -d)
	trap 'rm -rf "$work"' EXIT
	say "Getting the key of $1's packages from $2"
	curl -fsS --proto '=https' --proto-redir '=https' -L --max-time 60 --retry 3 -o "$work/key" "$2" ||
		fail "The key could not be read from $2."
	# --show-keys reads both forms, text and binary, and imports nothing.
	found=$(GNUPGHOME=$work gpg --batch --no-tty --with-colons --show-keys "$work/key" 2>/dev/null |
		awk -F: '$1 == "pub" { p = 1; next } $1 == "fpr" && p { print $10; p = 0 }') || found=
	[ "$found" = "$3" ] ||
		fail "The key at $2 is not the one ferrybox knows (expected $3, found ${found:-none}). Nothing was installed."
	mkdir -p "$work/ring" && chmod 700 "$work/ring"
	GNUPGHOME=$work/ring gpg --batch --no-tty --quiet --import "$work/key" 2>/dev/null &&
		GNUPGHOME=$work/ring gpg --batch --no-tty --armor --export "$3" > "$work/key.asc" && [ -s "$work/key.asc" ] ||
		fail "The key from $2 could not be read."
	install -d -m 0755 /etc/apt/keyrings
	put_file "$work/key.asc" "$repo_key"
	printf '# Written by ferrybox (server setup)\ndeb [arch=%s signed-by=%s] %s\n' "$(dpkg --print-architecture)" "$repo_key" "$4" > "$work/list"
	put_file "$work/list" "$repo_list"
	rm -rf "$work"
	trap - EXIT
	apt_update -o Dir::Etc::sourcelist="$repo_list" -o Dir::Etc::sourceparts=- -o APT::Get::List-Cleanup=0
}

# put_file FROM TO: TO gets the content, mode 0644, unless it has it already.
put_file() {
	cmp -s "$1" "$2" || install -m 0644 "$1" "$2"
}

# pending_updates prints how many packages an upgrade would touch, from the
# lists that are there, and writes nothing (no cache files either).
pending_updates() {
	plan=$(apt-get -s -q --with-new-pkgs --no-remove -o Dir::Cache::pkgcache= -o Dir::Cache::srcpkgcache= upgrade 2>&1) || {
		printf '%s\n' "$plan" >&2
		fail "apt can't say which updates there are (see above)."
	}
	printf '%s\n' "$plan" | awk '/^Inst / { n++ } END { print n + 0 }'
}
