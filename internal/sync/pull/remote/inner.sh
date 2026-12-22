# Runs "$@" in a container, where HOME and TMPDIR may be the app user's while
# this is root: what is in the first is not to be obeyed then, and in the
# second that user could swap what root makes.
if [ "$(id -u 2>/dev/null)" = 0 ]; then
	[ -O "$HOME" ] || export HOME=/root
	[ -O "$TMPDIR" ] || unset TMPDIR
fi
exec "$@"
