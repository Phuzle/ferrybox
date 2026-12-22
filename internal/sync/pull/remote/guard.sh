# Runs "$@" and ends it when stdin ends, which is what the server sees when
# the ssh or `docker exec` that carries the command dies: a command that
# reads no stdin and writes little would otherwise run on. Its exit status
# is the command's. The command gets no stdin.
exec 3<&0
"$@" 3<&- </dev/null &
p=$!
(cat <&3 >/dev/null 2>&1; kill "$p") >/dev/null 2>&1 &
w=$!
exec 3<&-
wait "$p"
r=$?
kill "$w" 2>/dev/null
exit "$r"
