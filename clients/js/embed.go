// Package clientjs holds the build output of the pull client (src/pull.ts),
// embedded into the ferrybox binary, which sends it to servers over ssh.
package clientjs

import "embed"

// pull holds pull/README.md and pull/dumps.json always, and pull/client.cjs once
// `bun run build:pull` has run in this folder.
//
//go:embed pull
var pull embed.FS

// Dumps is pull/dumps.json: the guard and the database dump scripts, made
// from the TypeScript by scripts/gen-dumps.mjs.
//
//go:embed pull/dumps.json
var Dumps []byte

// PullClient returns the built pull client, or nil if this binary was built
// without it.
func PullClient() []byte {
	b, err := pull.ReadFile("pull/client.cjs")
	if err != nil {
		return nil
	}
	return b
}
