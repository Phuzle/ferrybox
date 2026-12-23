# Writes the file $2 in the folder $1 to stdout as a tar archive.
fail() { echo "ferrybox: $1" >&2; exit 3; }
d=$1
case $d in "~" | "~/"*) d=$HOME${d#?} ;; esac
[ -f "$d/$2" ] || fail "$d/$2 is not a file"
command -v tar >/dev/null 2>&1 || fail "tar is not installed there"
CDPATH= cd -- "$d" || fail "cannot open the folder $d"
export COPYFILE_DISABLE=1
case $(tar --version 2>/dev/null </dev/null) in
*"GNU tar"*) # status 1: the file changed while it was read
	tar -chf - "./$2"
	c=$?
	[ $c = 1 ] && c=0
	exit $c
	;;
*bsdtar*) exec tar --format gnutar -chf - "./$2" ;;
esac
exec tar -chf - "./$2"
