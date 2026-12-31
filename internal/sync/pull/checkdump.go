package pull

import "io"

// CheckedDump passes a dump of a database kind (KindPostgres, KindMySQL,
// KindMongoDB, KindRedis) through and checks it as a backup does: its start,
// its end and the version of the tool that made it. It gives the dump's own
// bytes (the end mark redis-cli adds is taken off) and, in place of its last
// bytes, an error if it is not whole, so a dump that is cut off is never
// read to its end. A hook for restores (internal/apps/backup).
func CheckedDump(kind string, r io.Reader) io.Reader {
	return &dumpReader{r: r, kind: kind}
}

// IsDumpKind says whether kind is a database whose dumps CheckedDump knows.
func IsDumpKind(kind string) bool { return isDatabase(kind) }
