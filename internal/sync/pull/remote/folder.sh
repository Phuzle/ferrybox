# Writes the folder $1 to stdout as a tar archive.
fail() { echo "ferrybox: $1" >&2; exit 3; }
f=$1
case $f in "~/"*) f=$HOME/${f#??} ;; esac
[ -d "$f" ] || fail "$f is not a folder"
command -v tar >/dev/null 2>&1 || fail "tar is not installed there"
CDPATH= cd -- "$f" || fail "cannot open the folder $f"
export COPYFILE_DISABLE=1
case $(tar --version 2>/dev/null </dev/null) in
# A file that cannot be read is a warning, as in the client.
*"GNU tar"*) exec tar --ignore-failed-read -cf - . ;;
# macOS and BSD: this format writes sparse files out in full.
*bsdtar*) exec tar --format gnutar -cf - . ;;
esac
exec tar -cf - .
