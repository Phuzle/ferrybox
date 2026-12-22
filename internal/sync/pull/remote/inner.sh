# Runs "$@" in a container, where HOME may be the app user's while this is
# root: what is in it is not to be obeyed then.
if [ "$(id -u 2>/dev/null)" = 0 ] && ! [ -O "$HOME" ]; then export HOME=/root; fi
exec "$@"
