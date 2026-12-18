# Sync test vectors

Expected results for the ferrybox Sync protocol, so the Go daemon and the TypeScript client (`clients/js`) agree
byte for byte. The format of each file, and how a client uses it, is in [`docs/protocol.md`](../../docs/protocol.md),
section 9.

| File | Pins |
| --- | --- |
| `chunk.json` | `fastcdc-v1` chunk boundaries and blob ids for generated inputs |
| `canonical-json.json` | canonical JSON encoding, and which bytes count as canonical |
| `manifest.json` | a valid manifest (bytes and digest) and manifests a daemon must refuse |
| `receipt.json` | receipt signing with a throwaway test key, and bodies that must verify or fail |

Inputs are not committed: they are generated from seeds with `sha256-ctr-v1` (section 9.1).

The Go reference code writes and checks these files:

```
go test ./internal/sync/chunk ./internal/sync/protocol                            # check
go test ./internal/sync/chunk ./internal/sync/protocol -run TestVectors -update   # rewrite
```

Never edit a vector in place to make a test pass. A changed vector is a protocol change: it needs a new chunker id,
manifest schema version or receipt type (section 10).
