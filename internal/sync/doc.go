// Package sync moves backups: the content-addressed store, the wire protocol,
// the chunker, the scheduler, the SSH puller, retention and scrubbing.
//
// Its name matches the standard library's sync package; files that need both
// import this one under another name, such as fbsync.
package sync
