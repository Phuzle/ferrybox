# ferrybox Sync protocol, version 1

This is the wire format of ferrybox **Sync**: how a client cuts data into blobs, describes a snapshot in a manifest,
uploads both to the daemon, and gets a signed receipt back. The Go daemon (`internal/sync`) and the TypeScript client
(`@phuzle/ferrybox`, `clients/js`) both implement it, so it pins every constant: given the same input, both must produce
the same chunk boundaries, the same blob ids and the same manifest bytes. The test vectors in `testdata/vectors/`
(section 9) check that.

The key words MUST, MUST NOT, SHOULD and MAY are used as in RFC 2119. Sections marked *informative* describe what
ferrybox does today and may change without a protocol version bump.

- Protocol version: **1** (path prefix `/v1`, header `Ferrybox-Protocol: 1`)
- Chunker: **`fastcdc-v1`**
- Manifest: **`application/vnd.ferrybox.manifest.v1+json`**, `schemaVersion` 1
- Receipt: **`ferrybox.receipt.v1`**
- Document revision **6** (2026-12-18); changes are listed in section 14
- Reference code: `internal/sync/chunk` (chunker), `internal/sync/protocol` (canonical JSON, manifest, receipts),
  `internal/sync/store` and `internal/sync/api` (the daemon's side)

Contents: 1 [Overview](#1-overview) · 2 [Blobs](#2-blobs) · 3 [Chunking](#3-chunking-fastcdc-v1) ·
4 [Canonical JSON, times and names](#4-canonical-json-times-and-names) · 5 [Manifest](#5-manifest) ·
6 [Snapshots and tags](#6-snapshots-and-tags) · 7 [HTTP API](#7-http-api) · 8 [Receipts](#8-receipts) ·
9 [Test vectors](#9-test-vectors) · 10 [Versioning](#10-versioning) · 11 [Client outbox](#11-client-outbox) ·
12 [Daemon store](#12-daemon-store-informative) · 13 [Security](#13-security) · 14 [Changelog](#14-changelog) ·
A [Gear table](#appendix-a-gear-table) ·
B [Client checklist](#appendix-b-checklist-for-the-typescript-client)

## 1. Overview

| Word | Meaning |
| --- | --- |
| daemon | `ferrybox serve`: stores blobs and snapshots, serves the API below |
| client | whatever makes a snapshot next to the app: `@phuzle/ferrybox` (library + CLI) |
| tenant | one app being backed up; it has its own token, jobs, blobs and retention |
| job | what to back up for a tenant (one or more sources); snapshots belong to a job |
| source | one thing in a job: a folder, a file, a database dump, stdin, a command's output |
| blob | a piece of content, named by the SHA-256 of its bytes |
| manifest | a JSON document listing a snapshot's files and their blobs; itself a blob |
| snapshot | one committed manifest of a job, under a tag |
| receipt | the daemon's signed statement that a snapshot is committed |

A backup, from the client's side:

1. Read each source as a stream and cut it into chunks (section 3). Each chunk is a blob; its id is the SHA-256 of its
   bytes (section 2). Every blob is written to the client's outbox before it is sent (section 11).
2. Ask the daemon which blob ids it lacks (`POST /v1/{tenant}/blobs/missing`), then upload only those
   (`PUT /v1/{tenant}/blobs/{digest}`), up to 6 at a time, zstd-compressed when the client can.
3. Build the manifest (section 5), encode it as canonical JSON, and upload it as a blob too.
4. Commit: `PUT /v1/{tenant}/jobs/{job}/snapshots/{tag}` with the manifest's id. The daemon checks that the manifest is
   valid and every blob it names is stored, commits atomically, and returns a signed receipt (section 8).
5. Verify the receipt, then clear the outbox (section 11). If anything failed, the snapshot waits in the outbox and the
   next run (a push, or the daemon pulling over SSH) finishes it.

The daemon verifies every blob as it arrives, and the client verifies every blob it downloads. A snapshot counts only
once every blob is stored.

## 2. Blobs

### 2.1 Blob ids

A blob id (a *digest*) is

```
sha256:<64 lowercase hex digits of SHA-256(content)>
```

where *content* is the blob's **uncompressed** bytes. Ids are compared as strings; an id with uppercase hex, another
algorithm or another length is invalid (`DIGEST_INVALID`). The id does not depend on compression, so a client that
cannot compress (section 2.2) dedupes with one that can, and the daemon may re-compress stored blobs freely.

Grammar: `^sha256:[0-9a-f]{64}$`. Other algorithms are reserved for a later version.

Two kinds of blob exist, with the same id scheme and the same endpoints:

- **chunk blobs**: 1 to 4 194 304 bytes (`fastcdc-v1` MaxSize). Never empty: an empty file has no blobs.
- **manifest blobs**: canonical manifest JSON, up to 67 108 864 bytes (section 7.5).

Blobs are stored once per tenant. There is no deduplication across tenants (section 13).

### 2.2 Encodings

A blob travels in one of two representations, named by `Content-Type`:

| Content-Type | Body |
| --- | --- |
| `application/zstd` | the content compressed as Zstandard frames (RFC 8878) |
| `application/octet-stream` | the content as is |

HTTP `Content-Encoding` is **not** used for blobs, so proxies (cloudflared, tailscale funnels) and `fetch`
implementations never transform them. Requests with a `Content-Encoding` other than `identity` are refused with 415.

Rules for `application/zstd`:

- One or more zstd frames, concatenated. Decoders MUST accept several frames and MUST skip skippable frames.
- Frames MUST NOT use a dictionary (`Dictionary_ID` 0 or absent).
- Window size MUST be at most 8 MiB (2^23 bytes). Decoders MUST refuse larger windows (`BLOB_ENCODING_INVALID`) rather
  than allocate.
- Any compression level. The content checksum is optional (the SHA-256 id already covers the content).
- Compressed bytes are **not** deterministic across encoders or levels. Only the decompressed content is specified;
  nothing may depend on the compressed bytes.

The daemon always stores blobs zstd-compressed and SHOULD prefer to keep the client's frames when they are valid.
Clients SHOULD upload `application/zstd` when they have zstd (Node.js has `zlib.zstdCompress` from 22.15 and 23.8);
otherwise they upload `application/octet-stream` and the daemon compresses.

### 2.3 Verification

- The daemon decompresses every upload while it reads it, counts the bytes and hashes them. It MUST refuse the upload,
  and store nothing, if the decompressed size differs from `Ferrybox-Blob-Size` (`SIZE_INVALID`) or the SHA-256 differs
  from the id in the path (`DIGEST_INVALID`). It stops reading as soon as the size is exceeded (no decompression bombs).
- A blob becomes visible (to `blobs/missing`, `GET` and commits) only after it is verified and durably written (file
  and directory fsynced).
- Clients MUST verify the SHA-256 and size of every blob they download before using its bytes.
- The daemon re-verifies stored blobs on its scrub schedule (plan 6.4).

## 3. Chunking: `fastcdc-v1`

### 3.1 Overview

Every source is a byte stream (a file's contents, a database dump, stdin). It is cut with FastCDC (Xia et al., 2016)
using a Gear rolling hash and normalized chunking (level 2). Boundaries depend on content, so an insert or delete early
in a file changes only the chunk it lands in (the vectors in section 9 show 27 of 28 chunks surviving each edit).

Chunking restarts at the start of every stream: chunks never span two files or two sources.

### 3.2 Parameters

| Name | Value | Note |
| --- | --- | --- |
| `MinSize` | 262 144 (256 KiB) | bytes before the first possible cut; the hash starts here |
| `AvgSize` | 1 048 576 (1 MiB) | the normalization point: hard mask before it, easy mask after |
| `MaxSize` | 4 194 304 (4 MiB) | forced cut |
| `MaskS` | `0xfffffc0000000000` | the top 22 bits (log2(AvgSize) + 2), used in [MinSize, AvgSize) |
| `MaskL` | `0xffffc00000000000` | the top 18 bits (log2(AvgSize) − 2), used in [AvgSize, MaxSize) |
| hash | 64-bit unsigned, wrapping | `h = (h << 1) + GEAR[byte]` mod 2^64 |
| `GEAR` | 256 × uint64 | section 3.3 and appendix A |

The masks test the **most significant** bits, which depend on the last 64 bytes; both lie entirely in the high 32
bits of the hash (section 3.6). With these parameters the mean chunk on random data is about 1.2 MiB (about one chunk in
six cuts before AvgSize, most of the rest within ~256 KiB after it); runs of a single byte value never match and cut at
MaxSize.

### 3.3 Gear table

```
GEAR[i] = first 8 bytes, read as a big-endian uint64, of SHA-256("ferrybox fastcdc gear v1" || byte(i))
```

for i = 0…255, where the string is its 24 ASCII bytes with no terminator and `byte(i)` is one byte. The SHA-256 of the
whole table written as 256 big-endian uint64s (2048 bytes) is

```
7a88462c416863e2efe9335b1e781b088895b76f71d84fff27302a3751bb6910
```

Implementations MAY embed the table (appendix A) or derive it at start-up; either way they MUST check it against this
hash in their tests.

### 3.4 Algorithm

`cut(data)` returns the length of the chunk that starts at `data[0]`. `data` holds the remaining bytes of the stream,
or at least `MaxSize` of them (the function never reads past `data[MaxSize-1]`).

```
cut(data):
    n = len(data)
    if n <= MinSize: return n                 # also covers n == 0
    if n > MaxSize: n = MaxSize
    normal = min(AvgSize, n)
    h = 0                                     # uint64; reset for every chunk
    i = MinSize                               # bytes before MinSize are never hashed
    while i < normal:
        h = (h << 1) + GEAR[data[i]]          # mod 2^64
        if h & MaskS == 0: return i + 1       # the byte at i ends the chunk
        i = i + 1
    while i < n:
        h = (h << 1) + GEAR[data[i]]
        if h & MaskL == 0: return i + 1
        i = i + 1
    return n
```

A stream is the sequence `c1 = cut(s)`, `c2 = cut(s[c1:])`, … until no bytes remain. An empty stream has no chunks.
Every chunk but the last is between MinSize and MaxSize bytes; the last is between 1 and MaxSize.

### 3.5 Streaming

A chunker needs one buffer of MaxSize bytes. Before each `cut`, refill the buffer until it holds MaxSize unread bytes
or the stream has ended; then the result equals `cut` over the whole stream held in memory. `internal/sync/chunk`'s
`Chunker` does this and its tests compare it to the in-memory `Split` under 1-byte, half-buffer and early-EOF readers.

### 3.6 Implementing it in JavaScript (informative)

JavaScript has no fast 64-bit integers (BigInt is far too slow for this loop). Keep the hash as two uint32 halves; the
masks only touch the high half:

```js
// GEAR_HI[b] / GEAR_LO[b]: the high and low 32 bits of GEAR[b], as Uint32Array.
const MASK_S_HI = 0xfffffc00, MASK_L_HI = 0xffffc000;
// one step: h = (h << 1) + GEAR[b]  (mod 2^64)
const sumLo = ((lo << 1) >>> 0) + GEAR_LO[b];          // < 2^33, exact in a double
const carry = sumLo > 0xffffffff ? 1 : 0;
hi = (((hi << 1) | (lo >>> 31)) + GEAR_HI[b] + carry) >>> 0;   // uses the old lo
lo = sumLo >>> 0;
if ((hi & (i < normal ? MASK_S_HI : MASK_L_HI)) === 0) return i + 1;
```

An independent implementation built this way reproduced every vector in `chunk.json` in about 3 s on Node 22.

## 4. Canonical JSON, times and names

### 4.1 Canonical JSON

Manifests and receipts are hashed or signed, so their bytes must not depend on the encoder. Canonical JSON is the
subset of RFC 8785 (JCS) below. A value is encoded as:

- **object**: `{`, members sorted by key, `"key":value` joined by `,`, `}`. No whitespace anywhere. Keys MUST be ASCII,
  so sorting by bytes, by UTF-16 code units (JCS) and by code points all agree. Keys are unique.
- **array**: `[`, elements in order joined by `,`, `]`.
- **string**: UTF-8, in quotes. Escape `"` as `\"`, `\` as `\\`, U+0008 `\b`, U+0009 `\t`, U+000A `\n`, U+000C `\f`,
  U+000D `\r`, and every other code point below U+0020 as `\u00xx` with **lowercase** hex. Every other code point,
  including `/`, U+007F, U+2028, U+2029 and non-BMP characters, is written as itself. This is exactly what ECMAScript
  `JSON.stringify` does for a well-formed string. Strings MUST be valid Unicode (no lone surrogates, no invalid UTF-8).
- **integer**: shortest decimal form, `-` for negatives, no `+`, no leading zeros, no `-0`. MUST be within
  ±(2^53 − 1) = ±9 007 199 254 740 991, so JavaScript reads it exactly.
- **true**, **false**.

Not allowed: `null` (leave the member out), fractions, exponents, numbers beyond ±(2^53 − 1), a byte-order mark,
anything before or after the value.

A document is canonical if and only if `encode(parse(bytes)) == bytes`. The daemon MUST check this for every manifest
and refuse others (`MANIFEST_INVALID`); clients MUST check it for every receipt body (section 8.2). The check also
catches duplicate keys, whatever the parser does with them.

This byte-for-byte comparison is what makes a lenient parser strict. JavaScript's `JSON.parse` reads `0.0`, `1e0`,
`-0.0` and lone surrogate escapes without complaint, but re-encoding them gives `0`, `1`, `0` or an error, so the
bytes differ and the document is refused. Implementations MUST compare the bytes, never parsed values, and MUST NOT
accept a document their encoder cannot reproduce. `canonical-json.json` has vectors for each of these.

Notes for implementers:

- Go's `encoding/json` escapes `<`, `>`, `&`, U+2028 and U+2029 and is not canonical; use `protocol.Canonical`.
- In JavaScript, decode bytes with `new TextDecoder("utf-8", { fatal: true, ignoreBOM: true })`: the default decoder
  strips a BOM and replaces bad bytes, which would make non-canonical bytes look canonical. Check strings with
  `String.prototype.isWellFormed()` before `JSON.stringify`.

### 4.2 Times

Times are strings in RFC 3339, in UTC, in exactly the form Go's `time.RFC3339Nano` produces:

```
YYYY-MM-DDTHH:MM:SS[.fraction]Z
```

The fraction has 1 to 9 digits and no trailing zeros, and is left out when it is zero. Examples:
`2026-12-18T10:00:00Z`, `2026-12-18T10:00:02.5Z`, `2026-12-17T09:30:00.123456789Z`. Not allowed:
`2026-12-18T10:00:00.500Z`, `2026-12-18T15:30:00+05:30`, lowercase `t` or `z`.

In Node, take file times from `fs.stat(path, { bigint: true })` (`mtimeNs`) to keep nanoseconds; with `mtimeMs` the
fraction has at most 3 digits, which is fine.

### 4.3 Names

| Name | Grammar | Notes |
| --- | --- | --- |
| tenant, job | `^[a-z0-9][a-z0-9-]{0,62}$` | appear in URLs |
| tag | `^[A-Za-z0-9_][A-Za-z0-9._-]{0,127}$` | as in OCI; `latest` is reserved for the daemon |
| source name, label key | `^[a-z0-9][a-z0-9._-]{0,62}$` | |

A name that breaks its grammar is refused with `NAME_INVALID`. The recommended tag for a snapshot made at time *t* is
*t* in UTC as `YYYYMMDDTHHMMSSZ` (`20261218T100000Z`): it sorts by time and has no colons.

## 5. Manifest

A manifest is a canonical JSON object (section 4.1) describing one snapshot. Its blob id is the SHA-256 of its canonical
bytes. Example (shortened from `testdata/vectors/manifest.json`, pretty-printed here for reading; the real bytes have no
whitespace and the keys are sorted):

```json
{
  "schemaVersion": 1,
  "mediaType": "application/vnd.ferrybox.manifest.v1+json",
  "chunker": "fastcdc-v1",
  "created": "2026-12-18T10:00:00Z",
  "client": { "name": "@phuzle/ferrybox", "version": "0.1.0" },
  "labels": { "host": "web-1", "runtime": "docker" },
  "sources": [
    { "name": "db", "kind": "sqlite" },
    { "name": "images", "kind": "folder" }
  ],
  "entries": [
    { "path": "db/app.sqlite", "type": "file", "size": 5243003,
      "blobs": [ { "digest": "sha256:9f4fd98f…", "size": 1142469 }, … ] },
    { "path": "images", "type": "dir", "mode": 493, "mtime": "2026-12-17T09:00:00Z" },
    { "path": "images/a.jpg", "type": "file", "mode": 420, "mtime": "2026-12-17T09:30:00.123456789Z",
      "size": 307200, "blobs": [ { "digest": "sha256:524f2e2d…", "size": 307200 } ] },
    { "path": "images/empty.txt", "type": "file", "mode": 420, "size": 0, "blobs": [] },
    { "path": "images/link", "type": "symlink", "target": "a.jpg" },
    { "path": "images/sub", "type": "dir", "mode": 448 },
    { "path": "images/sub.txt", "type": "file", … },
    { "path": "images/sub/b.png", "type": "file", "mode": 2536, … }
  ]
}
```

### 5.1 Top level

| Field | Type | Required | Meaning |
| --- | --- | --- | --- |
| `schemaVersion` | integer | yes | `1` |
| `mediaType` | string | yes | `application/vnd.ferrybox.manifest.v1+json` |
| `chunker` | string | yes | `fastcdc-v1`: how the blobs were cut. The daemon refuses unknown chunkers |
| `created` | time | yes | when the client started the snapshot |
| `client` | object | yes | `name` and `version`, each 1 to 128 bytes, e.g. `@phuzle/ferrybox`, `0.1.0` |
| `labels` | object | no | up to 64 string labels: key per section 4.3, value up to 256 bytes (host, runtime…) |
| `sources` | array | yes | at least one source, sorted by `name`, names unique (section 5.2) |
| `entries` | array | yes | sorted by `path`, paths unique (section 5.3) |

Tenant and job are not in the manifest: the URL it is committed under names them, and the receipt binds the three.

### 5.2 Sources

| Field | Type | Meaning |
| --- | --- | --- |
| `name` | string | the first path segment of the source's entries (section 4.3 grammar) |
| `kind` | string | `folder`, `file`, `sqlite`, `postgres`, `mysql`, `mongodb`, `redis`, `stdin` or `command` |

New kinds may appear within version 1 (they match the source-name grammar); readers treat an unknown kind like `file`.

- A **folder** source holds a tree: an optional root entry whose path is exactly `<name>` (type `dir`, carrying the
  root's mode and mtime), and entries `<name>/<relative path>`.
- Every **other** kind holds exactly one entry: a `file` at `<name>/<filename>`. The client picks the file name:
  the original file's base name for `file` and `sqlite`, `stdin` for stdin, `stdout` for a command, and
  `<database>.<ext>` for dump presets (`.sql`, `.archive`, `.rdb`).

### 5.3 Entries

| Field | Type | file | dir | symlink | Meaning |
| --- | --- | --- | --- | --- | --- |
| `path` | string | yes | yes | yes | `<source>/<relative path>`, section 5.4 |
| `type` | string | `file` | `dir` | `symlink` | |
| `mode` | integer | opt | opt | opt | permission bits `mode & 0o7777`, e.g. 420 = 0644. setuid, setgid and sticky are recorded; a restore drops setuid and setgid unless asked (section 13) |
| `mtime` | time | opt | opt | opt | modification time; never `""` (leave it out instead) |
| `size` | integer | yes | — | — | the file's length in bytes |
| `blobs` | array | yes | — | — | the file's chunks in order: `{"digest", "size"}`; `[]` for an empty file |
| `target` | string | — | — | yes | the link's target as stored, 1 to 4096 bytes of UTF-8 without NUL (never `""`); may be absolute |

"—" means the field MUST be absent. The top-level `entries` field is always present: `[]` for a snapshot with no
entries. `mode` and `mtime` are left out when the source has none (a database dump, stdin);
a restore then uses 0644 for files, 0755 for dirs and the restore time. Owner and group are not recorded in v1.

### 5.4 Rules

A manifest is valid only if all of these hold. The daemon MUST check them on commit; clients MUST check them before
restoring from a manifest.

1. It is canonical JSON (section 4.1), at most 67 108 864 bytes, with at most 1 000 000 entries.
2. `schemaVersion`, `mediaType` and `chunker` have the values above; `created` and every `mtime` are canonical times.
3. `sources` is non-empty and sorted by name with no repeats.
4. `entries` are sorted by `path` **bytewise on the UTF-8 bytes** with no repeats. This is not tree order
   (`images/sub.txt` sorts before `images/sub/b.png`, since `.` is 0x2E and `/` is 0x2F) and not JavaScript's
   default string order (which compares UTF-16 code units: U+FF5E sorts after U+1F600 there, before it in UTF-8).
   In JavaScript, sort with `Buffer.compare` on the encoded paths.
5. A path is 1 to 4096 bytes of valid UTF-8 with no NUL, split by `/` into segments of 1 to 255 bytes, none `.` or `..`,
   and no leading or trailing `/`. Paths are stored as the file system gave them: no Unicode normalization, and no
   other characters refused (section 5.5).
6. The first segment of every path names a source; the per-kind shapes of section 5.2 hold.
7. Every entry has the fields its type requires and none it forbids; `mode` is at most `0o7777`; `mtime` and `target`
   are never empty strings; `entries` is present.
8. Every blob reference has a valid digest and a size from 1 to 4 194 304; a file's blob sizes add up to its `size`.
9. Object keys that differ from a defined field name only in letter case (`Size`, `PATH`) are refused: Go's decoder
   would match them and JavaScript's would not.
10. Nothing lives under a file or a symlink: every proper ancestor of an entry's path (`images/sub` for
    `images/sub/b.png`) is either absent or a `dir` entry. Otherwise a restore could write through a symlink.

Unknown fields are otherwise allowed and ignored (section 10). The daemon stores the manifest bytes as received, so
nothing is lost.

`manifest.json` has one invalid manifest per rule, each otherwise valid and sorted, so it fails for that rule alone.

### 5.5 Names other systems cannot hold

A Linux or macOS file name may contain `\`, `:`, a trailing dot or space, or be `CON` or `aux.txt`; two names may
differ only in letter case or Unicode normalization. These are real files, and a backup MUST NOT refuse them, so the
manifest accepts every name rule 5 allows. The danger is at restore time, and section 13 sets the rules there:
a restore treats `/` as the only separator, never interprets `\`, creates every file and folder exclusively
(`O_CREAT|O_EXCL`, no following of symlinks), and reports an entry it cannot create (a case or normalization
collision on APFS, a name the destination file system cannot hold) instead of overwriting or renaming silently.
Windows restores are not in v1; when they come, they refuse such names or restore them into a `.tar`.

## 6. Snapshots and tags

A snapshot is a tag of a job pointing to a manifest blob. Committing a snapshot is atomic: before it, the snapshot does
not exist; after the daemon answers 201, the manifest and every blob it names are stored, verified and durable.

- **Tags are immutable**, except `latest`. Committing a tag that exists with the **same** manifest returns 200 and the
  original receipt (so retries are safe); with a different manifest it fails with 409 `TAG_EXISTS`.
- Tags are case-sensitive, but two tags of one job MUST NOT differ only in ASCII case (the daemon keeps one file per
  tag, and macOS disks ignore case). Committing `20261218t100000z` when `20261218T100000Z` exists fails with 409
  `TAG_EXISTS`, whatever the manifest; `detail.tag` names the existing tag.
- **`latest`** is reserved. Only the daemon moves it, to each newly committed snapshot of the job (by commit time).
  `PUT …/snapshots/latest` fails with 400 `TAG_RESERVED`. `GET …/snapshots/latest` returns the receipt of the snapshot
  it points to, whose `tag` is the real tag.
- Clients SHOULD use the time tag of section 4.3. If that fails with `TAG_EXISTS` for a different manifest (two
  snapshots in one second), the client appends `.1`, `.2`, … and tries again.
- Retention (plan 6.4) deletes snapshots on the daemon's side; it never deletes the job's newest verified snapshot.

## 7. HTTP API

### 7.1 Base URL and transport

The API lives under `<base>/v1/`, where `<base>` is the daemon's push URL (e.g. `https://ferrybox.example.net`, or
`http://127.0.0.1:<port>` on the daemon's machine). In a pull the API runs over the client's stdin and stdout instead
(section 7.13). Clients MUST use HTTPS, except to a loopback
address (`127.0.0.0/8`, `::1`, `localhost`); they MUST refuse plain HTTP elsewhere unless the user explicitly sets an
`insecure` option. HTTP/1.1 and HTTP/2 both work. Clients MUST NOT follow redirects that change scheme or host while an
`Authorization` header is attached.

### 7.2 Authentication

Every endpoint except the capabilities document needs

```
Authorization: Bearer <token>
```

- A token belongs to exactly one tenant. It is opaque, at most 256 bytes; the daemon generates `fbx_` followed by 43
  base64url characters (32 random bytes). The daemon stores only its SHA-256 and compares in constant time.
- Missing, malformed or unknown token: **401** `UNAUTHORIZED`, with `WWW-Authenticate: Bearer realm="ferrybox"`.
- A valid token used on another tenant's path, or a disabled tenant: **403** `DENIED`.
- In a pull there is no token: the daemon started the client itself, and the connection stands for the tenant
  (section 7.13).

### 7.3 Headers

| Header | Direction | Meaning |
| --- | --- | --- |
| `Ferrybox-Protocol: 1` | both | protocol version. Clients MUST send it. A request without it is treated as version 1; a version the daemon does not speak gets 400 `PROTOCOL_UNSUPPORTED` with `detail.supported`. |
| `Ferrybox-Blob-Size` | request (PUT blob), response (GET/HEAD blob) | the blob's uncompressed size in bytes |
| `Ferrybox-Digest` | response (blob endpoints) | the blob id |
| `Ferrybox-Request-Id` | both | optional; the daemon echoes it or makes one up, and logs it |
| `User-Agent` | request | SHOULD be `<client>/<version>`, e.g. `ferrybox-js/0.1.0` |
| `Retry-After` | response (429, 503, 507) | seconds to wait (or an HTTP date) |

JSON bodies (other than blobs) use `Content-Type: application/json`, are UTF-8, and are at most 1 MiB. Receivers MUST
ignore JSON fields they do not know.

### 7.4 Errors

Every 4xx and 5xx response has a JSON body:

```json
{ "errors": [ { "code": "BLOB_UNKNOWN", "message": "2 blobs are not stored", "detail": { "missing": ["sha256:…"] } } ] }
```

`message` is for people; `detail` is optional and code-specific. Clients act on the code, falling back to the HTTP
status for codes they do not know.

| Status | Code | When |
| --- | --- | --- |
| 400 | `BAD_REQUEST` | malformed JSON body, missing field |
| 400 | `PROTOCOL_UNSUPPORTED` | unknown `Ferrybox-Protocol` version |
| 400 | `NAME_INVALID` | tenant, job or tag breaks its grammar |
| 400 | `TAG_RESERVED` | a client tried to commit `latest` |
| 400 | `DIGEST_INVALID` | malformed digest, or content does not hash to it |
| 400 | `SIZE_INVALID` | decompressed size differs from `Ferrybox-Blob-Size`, or a commit's `size` differs from the manifest blob's |
| 400 | `BLOB_ENCODING_INVALID` | broken zstd, a dictionary, or a window over 8 MiB |
| 400 | `MANIFEST_BLOB_UNKNOWN` | commit names a manifest blob that is not stored |
| 400 | `MANIFEST_INVALID` | the manifest breaks section 5.4; `detail.reason` says which rule |
| 400 | `BLOB_UNKNOWN` | commit: blobs the manifest names are not stored; `detail.missing` lists up to 10 000 |
| 401 | `UNAUTHORIZED` | no valid token |
| 403 | `DENIED` | token not valid for this tenant, or tenant disabled |
| 404 | `BLOB_UNKNOWN` | GET/HEAD of a blob that is not stored |
| 404 | `JOB_UNKNOWN` | the job does not exist and the tenant does not allow creating jobs on commit |
| 404 | `SNAPSHOT_UNKNOWN` | no such tag |
| 406 | `NOT_ACCEPTABLE` | `Accept` allows neither blob representation |
| 404 | `NOT_FOUND` | no such endpoint |
| 405 | `METHOD_NOT_ALLOWED` | the endpoint exists but not with this method; `Allow` lists the methods |
| 409 | `TAG_EXISTS` | the tag exists with a different manifest, or a tag differing only in case exists (section 6); `detail.manifest` and `detail.tag` are the existing ones |
| 411 | `LENGTH_REQUIRED` | blob upload without `Content-Length` |
| 413 | `TOO_LARGE` | a body or blob over the limits in section 7.5 |
| 415 | `UNSUPPORTED_MEDIA_TYPE` | wrong `Content-Type`, or a `Content-Encoding` other than identity |
| 429 | `TOO_MANY_REQUESTS` | slow down; honour `Retry-After` |
| 500 | `INTERNAL` | daemon bug |
| 503 | `UNAVAILABLE` | starting, shutting down, in maintenance, or too busy (too many uploads, downloads or commits at once); honour `Retry-After` |
| 507 | `STORAGE_FULL` | the daemon's disk is full |

### 7.5 Limits

| Limit | Value |
| --- | --- |
| chunk blob size (uncompressed) | 1 to 4 194 304 bytes |
| any blob size (uncompressed), so also the manifest | 67 108 864 bytes (64 MiB) |
| blob upload body (`Content-Length`) | 68 157 440 bytes (65 MiB) |
| zstd window | 8 MiB |
| digests per `blobs/missing` request | 10 000 |
| other JSON request bodies | 1 MiB |
| manifest entries | 1 000 000 |
| path / path segment / symlink target | 4096 / 255 / 4096 bytes |
| labels | 64, key 63 bytes, value 256 bytes |
| `n` in a snapshot list | 1 to 1000, default 100 |
| uploads in flight per client | 6 by default (`limits.uploadConcurrency`) |
| token | 256 bytes |

A daemon MAY lower the soft ones (`uploadConcurrency`, list size) and announces its values in the capabilities
document. It MUST NOT lower the blob, manifest or path limits below these.

### 7.6 Capabilities: `GET /v1/`

No authentication. Lets a client check the version and learn the receipt keys before its first upload.

```json
{
  "protocol": 1,
  "versions": [1],
  "chunkers": ["fastcdc-v1"],
  "blobTypes": ["application/zstd", "application/octet-stream"],
  "limits": { "blobMaxBytes": 67108864, "blobMaxBodyBytes": 68157440, "chunkMaxBytes": 4194304,
              "missingMaxDigests": 10000, "manifestMaxEntries": 1000000, "listMaxResults": 1000,
              "uploadConcurrency": 6 },
  "receiptKeys": [ { "key": "ed25519:1zGhq6Ji5asRcqHf-dZRa0hBewQmjFCoSjPXPegRB2M", "status": "active" },
                   { "key": "ed25519:9_V_4a2gIGcTzYkuKEE5h-fXEMipIvtkNXfbtiC6CMU", "status": "retired" } ]
}
```

`200`. `receiptKeys` lists every key the daemon signs with (section 8.4): one `active`, and any `retired` ones it still
holds. A client MUST NOT trust them from here on its own: see section 8.3.

### 7.7 Which blobs are missing: `POST /v1/{tenant}/blobs/missing`

Request:

```json
{ "digests": ["sha256:…", "sha256:…"] }
```

1 to 10 000 digests; repeats allowed. Response `200`:

```json
{ "missing": ["sha256:…"] }
```

`missing` holds the requested digests that are not stored and verified for this tenant, in the order of their first
appearance in the request, without repeats. Reporting a blob as present renews its lease (section 7.12).
A blob the daemon found damaged on its disk (section 12, scrub) is reported missing, so the next push that has it
uploads it again and repairs it; a commit that needs it fails with `BLOB_UNKNOWN` until then.

Errors: 400 `DIGEST_INVALID` (any malformed digest; nothing is answered), 400 `BAD_REQUEST`, 413 `TOO_LARGE`, 401, 403.

### 7.8 Upload a blob: `PUT /v1/{tenant}/blobs/{digest}`

```
PUT /v1/acme-web/blobs/sha256:9f4fd98f8ee0… HTTP/1.1
Authorization: Bearer fbx_…
Ferrybox-Protocol: 1
Content-Type: application/zstd
Content-Length: 1032187
Ferrybox-Blob-Size: 1142469

<zstd frames>
```

- `Content-Type`: `application/zstd` or `application/octet-stream` (for which `Content-Length` MUST equal
  `Ferrybox-Blob-Size`). `Content-Length` is required; chunked transfer encoding is refused with 411.
- **201 Created**: verified and stored. **200 OK**: it was already stored; the daemon MAY answer before reading the
  whole body and close the connection (ferrybox reads it anyway, since `fetch` reports such an answer as a network
  error). Both carry `Ferrybox-Digest` and mean the same thing to a client: stored. Ask `blobs/missing` first to
  avoid sending blobs the daemon has.
- An upload is atomic: on any error, or if the connection drops, nothing is stored and the whole blob is sent again.
- Errors: 400 `DIGEST_INVALID`, `SIZE_INVALID`, `BLOB_ENCODING_INVALID`; 411; 413 `TOO_LARGE`; 415; 401; 403; 429; 507.

### 7.9 Download a blob: `GET|HEAD /v1/{tenant}/blobs/{digest}`

- `Accept: application/zstd` returns the stored zstd frames; `Accept: application/octet-stream` returns the content
  decompressed. No `Accept`, or `*/*`, returns `application/zstd`. Neither acceptable: 406.
- `200` with `Content-Type`, `Content-Length` (of the body as sent), `Ferrybox-Blob-Size` and `Ferrybox-Digest`. `HEAD`
  returns the same headers and no body.
- 404 `BLOB_UNKNOWN` if the tenant has no such blob.
- The client MUST verify size and SHA-256 after decompressing (section 2.3).

### 7.10 Commit a snapshot: `PUT /v1/{tenant}/jobs/{job}/snapshots/{tag}`

Request:

```json
{ "manifest": "sha256:b0cbd51f82c8cf8e2b3ce6c5b095e622ed954dcc929c0aafd760b2717c78f609", "size": 2435 }
```

`manifest` is the id of the manifest blob, already uploaded; `size` is its length in bytes. The daemon, in order:

1. checks the names (400 `NAME_INVALID`, `TAG_RESERVED`);
2. if the tag exists: same manifest, answer **200** with the stored receipt; otherwise 409 `TAG_EXISTS`;
3. loads the manifest blob (400 `MANIFEST_BLOB_UNKNOWN`, `SIZE_INVALID`) and checks every rule of section 5.4
   (400 `MANIFEST_INVALID`);
4. checks every blob the manifest names is stored and verified (400 `BLOB_UNKNOWN` with `detail.missing`);
5. creates the job if it does not exist and the tenant allows it (else 404 `JOB_UNKNOWN`);
6. writes the snapshot durably and atomically, moves `latest`, and answers **201** with a signed receipt (section 8),
   as canonical JSON. Pretty-printed here; the real body has no whitespace:

```json
{
  "receipt": {
    "blobs": 11, "bytes": 6598801, "committed": "2026-12-18T10:00:02.5Z", "files": 8, "job": "app-db",
    "manifest": "sha256:b0cbd51f82c8cf8e2b3ce6c5b095e622ed954dcc929c0aafd760b2717c78f609",
    "protocol": 1, "tag": "20261218T100000Z", "tenant": "acme-web", "type": "ferrybox.receipt.v1"
  },
  "signatures": [
    { "key": "ed25519:1zGhq6Ji5asRcqHf-dZRa0hBewQmjFCoSjPXPegRB2M",
      "signature": "iHbVvsCtzY4Lr4QFtDMeAJgnSAd8Vjo9Yt51maxGCGA9ovO2r3lkf02NFxt1nkrgYdTEux6znilS9OE1Y61-BQ" },
    { "key": "ed25519:9_V_4a2gIGcTzYkuKEE5h-fXEMipIvtkNXfbtiC6CMU",
      "signature": "dEvoW0bS5VraY6i09WF2HgaONCAPloocJjOidM1zogCaupSpksuORkKn4HeMys4XfZz5-tSOu0uz0SZSOcqaCg" }
  ]
}
```

Two commits of different tags of one job may run at the same time; the daemon serializes them.

### 7.11 Read snapshots

`GET /v1/{tenant}/jobs/{job}/snapshots/{tag}`: `200` with the snapshot's receipt, signed now with every key the
daemon holds (section 8.4), as canonical JSON. The receipt's fields are the ones stored at commit; `latest` resolves to
the real tag. 404 `JOB_UNKNOWN` or `SNAPSHOT_UNKNOWN`.

To restore, a client first verifies the receipt (section 8.2) for the tenant and job it asked for, and for the tag
unless it asked for `latest`; then fetches the manifest blob the receipt names, checks its id, parses it (section 5.4),
and fetches its blobs, checking each one (section 2.3).

`GET /v1/{tenant}/jobs/{job}/snapshots?n=100&last=<tag>`: `200` with the newest snapshots first:

```json
{ "snapshots": [ { "tag": "20261218T100000Z", "manifest": "sha256:…", "committed": "2026-12-18T10:00:02.5Z" } ],
  "next": "20261217T100000Z" }
```

`next` is present when there are more; pass it as `last` to get the snapshots after it.

### 7.12 Uploading a snapshot, and resuming

Resumption works per blob: every blob is at most 4 MiB (the manifest at most 64 MiB), so an interrupted upload costs at
most one blob, and nothing finer-grained is needed. A client:

1. chunks and hashes its sources, writing every blob, then the manifest blob and the pending record, to the outbox
   (section 11); uploads may start as soon as a blob is in the outbox;
2. calls `blobs/missing` for all blob ids of the snapshot, in batches of up to 10 000;
3. uploads the missing ones, at most `uploadConcurrency` at a time, each verified by the daemon on arrival;
4. uploads the manifest blob (asking `blobs/missing` for it first is optional);
5. commits the tag. On 400 `BLOB_UNKNOWN`, it uploads the listed blobs and commits again.

After any interruption, the client starts again at step 2 with the same manifest: blobs already stored are skipped.
Every request is idempotent, so retrying any of them is safe.

**Blob lease.** The daemon MUST keep every blob for at least **7 days** after it was last uploaded or last reported
present by `blobs/missing`, even when no snapshot uses it. Beyond that, unreferenced blobs may be swept. The lease only
saves re-uploads: the outbox holds every blob of an unfinished snapshot, so a client offline for longer than the lease
still commits it, uploading what was swept.

**Retries.** Clients retry network errors, 408, 429, 500, 502, 503, 504 and 507, with exponential backoff from 1 s
doubling to 60 s, with full jitter, honouring `Retry-After` (capped at 10 minutes), up to 8 attempts per request in one
run. Other 4xx errors are not retried within the run. Whatever the failure, the unfinished snapshot stays in the outbox
(section 11) and the next run finishes it.

### 7.13 Pulls: the API over stdin and stdout

In a pull the daemon starts the client on the server, through `ssh` (and `docker exec -i` for an app in a container),
and the push API runs over that process's stdin and stdout. Nothing listens on the server, no port is forwarded, no
token exists, and the client is not installed: the daemon sends its code each time. In order:

1. The remote command finds Node 20 or newer, or bun, with `NODE_OPTIONS` and `BUN_OPTIONS` unset, and runs a fixed
   loader with it. It writes one line to stdout: `FBX:ready`, or why it cannot go on (`FBX:none`, `FBX:old <version>`,
   `FBX:nodocker`, `FBX:noshell`). The daemon skips what a login prints before that, up to 64 KiB. Without a Node the
   user chose, `FBX:none`, `FBX:old` and `FBX:noshell` lead to stream mode (below), and the command waits until its
   stdin ends.
2. The daemon writes one line of JSON, `{"size", "sha256", "config"}`, then `size` bytes: the client's code. The loader
   checks the SHA-256 and runs it with `config`: `{"tenant", "job", "sources": [{"kind", "name", "path", …}],
   "receiptKeys", "idleSeconds", "check"?}`. Names and paths travel only here, never on a command line or in the
   environment, where others on the server could read them.
3. The client writes the line `FBXPULL1`. From the next byte on, both pipes carry HTTP/2 with prior knowledge (RFC 9113,
   section 3.3); the client is the HTTP client. A later version of this channel gets another marker.

On this connection the daemon answers only `GET /v1/`, `POST …/blobs/missing`, `PUT …/blobs/{digest}`,
`PUT …/snapshots/{tag}` and `POST /v1/pull/report`, and only for the tenant the pull is for. Anything else, reading and
listing included, gets 403 `DENIED`. The header `Ferrybox-Pull` says what the client is doing: `drain` while it commits
snapshots from the tenant's outbox, of any job; `backup` for the run's own, which may only go to the run's job.
`Authorization` is not sent.

The client:

- first drains the outbox (section 11), if the app has one and runs as this user (see below), as the pull's tenant only: records of another tenant are
  left alone and logged. An outbox in use by the app is left to it; the backup goes on;
- then backs up **without** the outbox: it uploads each missing blob as it is cut, then the manifest, commits, verifies
  the receipt, and saves its file index. A run that is cut off leaves no snapshot, and blobs the next run finds stored;
- last, sends `POST /v1/pull/report`: `{"error"?, "code"?, "files", "bytes", "filesRead", "filesReused", "bytesRead",
  "drained", "notDrained", "warningCount", "runtime", "sources"?}`. The daemon shows it, but goes by what it saw itself:
  a run is done when its snapshot was committed;
- exits when stdin ends, when the connection closes, on SIGTERM, SIGINT or SIGHUP, and when nothing has come from the
  daemon for `idleSeconds` (60). The daemon pings a quiet connection every 15 s;
- writes nothing on the server but the file index and, during a SQLite backup, a copy of the database in a folder of its
  own (0700, the file 0600), deleted when it exits.

**The app's user.** The remote command and the client run as the user the login is, often root, while the app may run
as another. They use the app's own Node, folder, modules (`better-sqlite3`), settings and outbox only when all four
ids on the `Uid:` line of the app's `/proc/<pid>/status` are that user's; in a container, those of PID 1 and of every
other process too. Otherwise Node is looked for in the usual places, the outbox is left alone, and the run's log says
so: a broken-into app must not become root at the next backup. For the same reason `docker exec` starts in `/`, and
root makes no temporary files in a `TMPDIR` that another user owns. A Node path the user gives (`-node`) is run as the
login's user whatever the app runs as, so it must not be a file, or in a folder, that another user can write.

With `"check": true` it only looks at the sources and reports `"sources": [{"name", "ok", "detail"}]`.

**Limits.** The daemon stops a run that would store more new data than the job's size limit (50 GiB by default) or
leave less than 5 GiB free on its disk: 403 `PULL_STOPPED`, not retried. Each stored thing counts in whole blocks of
4 KiB.

**Stream mode.** A server without Node 20 or newer, or bun, cannot run the client. The daemon then reads the data
itself and is the client of this section, in its own process: same endpoints, same limits, same commit. The server sees
none of the push API. For each source the daemon runs one command there over the run's one ssh login (a master
connection whose socket is in a 0700 folder on the daemon's side; Windows' ssh cannot share one, so each command logs
in, without questions):

| Source | On a host | In a container |
| --- | --- | --- |
| folder, file | `tar` | `docker cp`, so the image needs neither `tar` nor a shell |
| SQLite | `sqlite3 -readonly … .backup` to a copy, then `cat` | the same, inside |
| database | its dump tool, with the client's own scripts | the same, inside |

- Everything is **sent in full** on every run, though only new blobs are stored. The run and `sync check` say so.
- The outbox there is not fetched.
- Paths and database names are on the commands' lines, where others on the server can read them. Passwords never are:
  a source names the variable that holds one.
- Every command runs under the client's guard, which ends it, children first, when its stdin ends: at a cancel, a limit
  or a lost connection. A command that sends nothing for 30 minutes is given up.
- The copy of a SQLite database is a 0600 file in a 0700 folder from `mktemp -d`. It is opened, deleted, and only then
  sent. A live database is never read as a plain file: without `sqlite3` the source fails.
- No snapshot is committed unless every command ended with status 0. The exception is GNU tar's status 1, a file that
  changed while it was read, which is a warning. An unreadable file is a warning with GNU tar, and an error with others.
- A dump's start and end are checked as the client checks them.
- None of the app's own files is run, whatever user it runs as.

An archive from a server is hostile input. The daemon writes nothing under its names. It skips, with a warning, names
that are absolute, have a `..`, are not UTF-8, are too long or come twice, devices and pipes, and hard links to anything
but an earlier file of the same archive. It refuses sparse files, archives that go on after their end, and more entries
or blobs than a manifest may hold. Symbolic links are kept as text. The finished manifest passes the same checks as a
pushed one.

## 8. Receipts

### 8.1 Contents

A receipt is the daemon's signed statement that a snapshot is committed: the manifest and every blob it names are
stored and verified. Fields (all required):

| Field | JSON type | Meaning |
| --- | --- | --- |
| `type` | string | `ferrybox.receipt.v1` |
| `protocol` | integer | `1` |
| `tenant`, `job` | string | where the snapshot is committed (section 4.3) |
| `tag` | string | the snapshot's tag; never `latest` |
| `manifest` | string | the manifest blob id |
| `files` | integer | number of `file` entries |
| `bytes` | integer | sum of their `size` (logical bytes, before deduplication and compression) |
| `blobs` | integer | number of distinct blob ids the file entries use (the manifest itself not counted) |
| `committed` | string | commit time (section 4.2) |

Counts are 0 to 2^53 − 1. A later daemon may add fields (section 10); they are signed like the others.

### 8.2 Signatures and verification

A commit (section 7.10) or snapshot read (section 7.11) answers with a body in canonical JSON:

```
{"receipt":{…},"signatures":[{"key":"ed25519:…","signature":"…"}, …]}
```

with 1 to 8 signatures, by distinct keys. `key` is `ed25519:` followed by the raw 32-byte Ed25519 public key in
unpadded base64url; `signature` is the 64-byte Ed25519 (RFC 8032) signature in unpadded base64url, of

```
message = "ferrybox-receipt-v1\n" || canonical(receipt)       # 19 ASCII bytes and a line feed, then the receipt
```

where `canonical(receipt)` is the `receipt` object exactly as it appears in the body, unknown fields included.

A client MUST check, in this order, and refuse the receipt if any check fails:

1. The body is at most 1 MiB and is canonical JSON, byte for byte (section 4.1).
2. No key differs from a defined name (`receipt`, `signatures`, `key`, `signature`, the fields of 8.1) only in case.
3. The receipt has every field of 8.1 with its JSON type; `type` and `protocol` have the values above; names, tag,
   manifest id and time are valid; counts are not negative; `tag` is not `latest`.
4. `tenant` and `job` are the ones the client committed to or asked for. `tag` and `manifest` are the ones it
   committed, whenever it knows them (always after a commit; a `GET` of `latest` knows neither).
5. There are 1 to 8 signatures with distinct, well-formed keys. Every signature by a trusted key (section 8.3)
   verifies, and there is at least one. Signatures by keys the client does not trust are ignored.

Only then may the client clear the snapshot from its outbox (section 11) or restore from it (section 7.11).

In Node, verify with `crypto.verify(null, message, publicKey, signature)`, where the public key comes from
`crypto.createPublicKey({ key: { kty: "OKP", crv: "Ed25519", x }, format: "jwk" })` and `x` is the part after
`ed25519:`. `internal/sync/protocol.VerifyReceipt` is the Go reference.

### 8.3 Which keys to trust

A client trusts a **list** of receipt keys, so a rotation (section 8.4) never strands it:

1. **Configured keys**: `receiptKeys` in the client's configuration, or `FERRYBOX_RECEIPT_KEYS` (comma-separated). The
   dashboard and `ferrybox setup` show the daemon's current keys next to the tenant's token, ready to copy.
2. **Pull mode**: the daemon sends the client every key it signs with, in `config.receiptKeys` on stdin (section 7.13).
3. **Trust on first use**, only when neither of the above gives keys: the client reads `GET /v1/` over HTTPS or
   loopback and pins every key listed there. The pin is keyed by the daemon's **origin** (scheme, host and port of the
   push URL) and stored in the client's state folder (`<state>/receipt-keys.json`, `{"<origin>": ["ed25519:…"]}`).
   A pinned origin is never re-pinned silently: a receipt signed only by other keys is refused, and the user updates
   the configuration or removes the pin. Loopback origins are never pinned.

A receipt proves the daemon committed the snapshot. It does not prove where the data came from; that is the token's job.

### 8.4 Key rotation

The daemon has one **active** receipt key and may keep up to 7 **retired** ones. It signs every receipt it sends,
fresh at send time, with all of them: on the first commit, on a repeated commit of the same tag (section 6), and on
`GET`. A client that trusts any one of those keys verifies the receipt.

To rotate:

1. Make a new key (dashboard or CLI). It becomes active; the old one becomes retired. Receipts now carry both
   signatures. Secrets stay in the daemon's secret store (Keychain on macOS).
2. Give clients the new key. Pull clients get it on stdin at their next run. Push clients need their configuration
   updated; until then they keep verifying with the old key, which still signs.
3. When no client needs it, delete the retired key. From then on its signature is gone from every receipt, including
   receipts of older snapshots.

If a client only trusts keys the daemon no longer holds, verification fails. The client then keeps the snapshot in
its outbox (never deleting data), records `lastError: "RECEIPT_KEY_UNTRUSTED"` with the keys the daemon offered, and
reports it on every run until the configuration is fixed. The next drain then repeats the commit (an idempotent `200`
with the stored receipt, freshly signed) and finishes. A snapshot never stays pending silently.

If a key may have leaked, skip the wait: make a new key and delete the old one at once, then update the clients.

## 9. Test vectors

All vectors are in `testdata/vectors/`, generated by the Go reference code and checked by its tests:

```
go test ./internal/sync/chunk ./internal/sync/protocol                        # check
go test ./internal/sync/chunk ./internal/sync/protocol -run TestVectors -update   # rewrite, then review the diff
```

A change that alters any vector changes the protocol: it needs a new chunker id, schema version or receipt type
(section 10), never an edit in place.

### 9.1 Generated inputs: `sha256-ctr-v1`

Inputs are described, not committed. A **rand** stream is the concatenation of 32-byte blocks:

```
block(seed, i) = SHA-256(utf8(seed) || uint64-big-endian(i))      for i = 0, 1, 2, …
```

An input is a list of segments, concatenated:

- `{"kind": "rand", "seed": "a", "offset": o, "length": n}`: bytes [o, o+n) of the rand stream for `seed`;
- `{"kind": "fill", "byte": b, "length": n}`: n copies of byte b (`offset` is present and 0; ignore it).

Each vector also gives the input's total `length` and `sha256`, so a client can check its generator before chunking.

### 9.2 Files

| File | What it pins |
| --- | --- |
| `chunk.json` | the parameters, gear table hash, and for 14 inputs (empty, edge sizes around MinSize, AvgSize and MaxSize, byte runs, a 32 MiB base and three edits of it) every chunk's `offset`, `length` and `digest` |
| `canonical-json.json` | `encode`: JSON text → canonical text; `check`: bytes (`inputHex`) → canonical or not (whitespace, key order, escapes, numbers including `0.0`, `1e0` and `-0.0`, `null`, BOM, invalid UTF-8, lone and misordered surrogates, duplicate keys) |
| `manifest.json` | `valid`: a manifest with every entry type and the path-order traps, its file inputs, its canonical bytes and digest; `invalid`: 36 manifests a daemon must refuse, each breaking one rule of section 5.4 |
| `receipt.json` | three throwaway Ed25519 keys (seeds = SHA-256("ferrybox receipt test key v1"), the same with `v2`, and 32 zero bytes), the exact signed message, and 26 bodies, each with the `expect` and `trusted` keys to verify it with and whether it must pass: rotation, ignored untrusted signatures, wrong tenant, job, tag or manifest, protocol 2, missing or mistyped fields, `latest`, case-variant keys, non-canonical numbers |

A client passes when it reproduces every `chunk.json` vector byte for byte, matches both canonical JSON lists, encodes
the valid manifest to the given bytes and digest and refuses every invalid one, and gets the stated result for every
receipt case.

## 10. Versioning

- **Protocol version** (`/v1`, `Ferrybox-Protocol: 1`). A daemon MAY serve several versions side by side and lists them
  in `versions`. A client uses the highest version both speak.
- **Compatible changes** stay in version 1: new endpoints, new optional request or response fields, new error codes,
  new capability fields, new source kinds, new optional manifest fields, new receipt fields. Every reader MUST ignore
  JSON fields it does not know, and receipt verification covers unknown fields too (section 8.2).
- **Breaking changes** need a new version: a change to the meaning of an existing field, a new required field, a new
  status code meaning for an existing case, a new digest algorithm. Within the formats:
  - a different chunker (any constant in section 3) gets a new id (`fastcdc-v2`); old snapshots keep restoring,
    and blobs simply stop deduplicating across the two;
  - a manifest change that a v1 reader would misread (for example owners or extended attributes that a restore must
    apply) gets `schemaVersion` 2 and a new media type;
  - a receipt change that alters what is signed gets a new `type` and prefix.
- A daemon refuses manifests with an unknown `schemaVersion` or `chunker` (`MANIFEST_INVALID`) instead of guessing.

## 11. Client outbox

This is for clients that push. A pull's own backup does not go through the outbox, which would write a second copy to
the server's disk; the daemon is there and can ask again. A pull does send what failed pushes left (section 7.13).

The outbox holds **every blob of every unfinished snapshot**, so a failed or offline backup is never lost, however
long the daemon is away: point-in-time data (a database dump, stdin) cannot be made again. It lives on the tenant's
machine, in `$FERRYBOX_OUTBOX`, else `$XDG_STATE_HOME/ferrybox/outbox`, else `~/.local/state/ferrybox/outbox` (inside a
container, on a volume that outlives the container). Every client version must be able to drain an outbox an older one
wrote, so its layout is part of the protocol:

```
<outbox>/v1/
  lock                                       held, with a heartbeat, by the one client using the outbox
  blobs/sha256/<first 2 hex>/<64 hex>.zst    a blob as zstd frames
  blobs/sha256/<first 2 hex>/<64 hex>        or as raw bytes (a client without zstd)
  pending/<tenant>/<job>/<tag>.json          a snapshot waiting to be committed
  failed/<tenant>/<job>/<tag>.json           a snapshot that cannot be committed (see Draining)
  done/<tenant>/<job>/<tag>.json             the verified commit response (receipt and signatures)
  tmp/                                       files being written
```

A pending record:

```json
{ "version": 1, "tenant": "acme-web", "job": "app-db", "tag": "20261218T100000Z",
  "manifest": "sha256:…", "size": 2435, "created": "2026-12-18T10:00:00Z",
  "attempts": 3, "lastAttempt": "2026-12-18T11:00:00Z", "lastError": "UNAVAILABLE" }
```

A failed record is the pending record plus `"failed"` (a time) and `"reason"`.

Readers ignore fields they do not know. Two optional ones: `offeredKeys`, the receipt keys the daemon offered when
none was trusted (section 8.4), and fields private to one client, such as the TypeScript client's `reread` (where to
read again a file its index reused, see the exception below). A client that does not know them drains the record all
the same; it only cannot re-read such a file.

**Writes are atomic**: write into `tmp/`, fsync, rename into place, fsync the folder. Outbox folders are 0700 and files
0600.

**A run**, in order:

1. Take the lock (below).
2. Drain the pending records already there (below), oldest `created` first.
3. Chunk the sources. Write each blob to `blobs/` **before** sending it anywhere; a blob whose file already exists is
   not written again. Uploads (section 7.12) may run while chunking continues.
4. Write the manifest blob, then the pending record. The pending record is the commit point: from here on the snapshot
   survives any crash or outage.
5. Drain this record.

A crash before step 4 leaves only blob files no record names; the sweep removes them.

The one exception to "every blob" is a file the client did not re-read because its index says it is unchanged (below).
Its blobs come from the job's newest committed snapshot, whose receipt the client verified; the daemon keeps them,
because retention never deletes a job's newest snapshot (section 6) and each job has one writing client. If the daemon
still reports one of them missing at drain time, the client re-reads the file; if its chunks no longer match, the
snapshot moves to `failed/`.

**The lock** is created with `O_CREAT|O_EXCL` and holds `{"pid": …, "host": …, "started": …, "heartbeat": …}`. Its
holder rewrites it (temp file and rename) with a fresh `heartbeat` at least every 60 seconds for as long as it runs,
however long the run takes. A lock is stale only when its `heartbeat` is more than 10 minutes old, or when it is on the
same host and its `pid` is not running. A client that finds a stale lock removes it and takes the lock with `O_EXCL`
again, so two clients cannot both win. A holder that finds its lock changed (another `pid` or `started`) when it
heartbeats stops at once and deletes nothing.

**Draining** a pending record: follow section 7.12 from step 2, reading blobs from the outbox. Then:

- on a receipt that verifies (section 8.2): write the response to `done/`, then delete the pending record;
- on 400 `BLOB_UNKNOWN` for a blob the outbox does not have and the client cannot re-read (see the exception above):
  move the record to `failed/` with the reason, and report it;
- on anything else: update `attempts`, `lastAttempt` and `lastError`, keep the record, and go on with the next one.

**The sweep** runs after draining, only by the lock holder:

1. Read every record in `pending/`, `failed/` and `done/`, and the manifest each names. If any record or manifest
   cannot be read or parsed, skip the whole sweep and report it: a blob is never deleted on a guess.
2. Delete a blob file only if no manifest read in step 1 names it (a record's manifest blob counts as named), **and**
   it is more than 24 hours old.
3. Delete `done/` records older than `keep_remote_days` (default 0). Their blobs go at the next sweep.

`failed/` records and their blobs stay until the user discards them; the client reports them on every run. Because
failed records live in their own folder, any valid tag works in every folder.

**The client's file index** (*informative*): to skip re-reading unchanged files, the client may keep a private index
from (source, path, size, mtime, inode, ctime) to the file's blob list. It is local and not part of the protocol. It is
updated only from snapshots whose receipt verified, MUST be dropped when the chunker id changes, and the client still
asks `blobs/missing` before reusing an entry.

## 12. Daemon store (informative)

So that a snapshot can be restored without ferrybox (plan, section 2: no lock-in), the daemon keeps plain files in
its workspace (`internal/sync/store`):

```
<workspace>/sync/tenants/<tenant>/
  blobs/sha256/<first 2 hex>/<64 hex>.zst          every blob, zstd (the client's frames when it sent zstd)
  jobs/<job>/snapshots/<tag>.json                  the signed commit response, as sent at commit
  jobs/<job>/latest                                the tag `latest` points to, and a line feed
  tmp/                                             uploads being verified
```

With `zstd -d` and a short script, a manifest and its blobs give back every file. A `<tag>.json` keeps the signatures
of the keys the daemon held at commit; after a key is deleted, `GET` the snapshot for one signed with today's keys.

The metadata database (domain `sync`: tenants, token hashes, jobs, snapshots, blob leases, receipt keys) indexes these
files. A blob or snapshot exists for the protocol once its row does, and a row is written only after its file is
durable; a commit's row is written with `synchronous=FULL`, so a 201 survives a power cut. Receipt keys live in the
secret store (`sync.receipt.<16 hex>`, the 32-byte Ed25519 seed); the database lists which are active or retired.

Retention (plan 6.4) runs once a day: a job keeps every snapshot from the last `keep_days` (30) days and at least its
`keep_last` (7) newest, and never its newest. The sweep that follows deletes blobs no remaining snapshot uses whose
lease (section 7.12) has run out; if any manifest of a tenant cannot be read, that tenant is not swept at all.

Removing a tenant puts a `.removing` marker in its folder, deletes its rows, then the folder; the sweep finishes what a
crash left. A tenant folder the database does not know and that has no marker is never deleted, only logged: the
database may be lost or an older copy. A new tenant of that name starts empty, and the old folder moves to
`.orphan-<name>-…` next to it.

A scrub runs once a week (and on demand: `ferrybox snapshots scrub -now`, or "Verify now" in the dashboard, which is
`POST /v1/sync/scrub` on the management API): it re-reads every stored blob and checks its size and id. A damaged or
missing one is marked bad in the database; from then on it counts as not stored (sections 7.7, 7.9, 7.10) until an
upload replaces it, and `ferrybox snapshots scrub` lists it with the snapshots that use it. `ferrybox restore` and
`ferrybox snapshots verify` check what they read the way section 7.11 orders a client to.

## 13. Security

- **Transport**: HTTPS, loopback, or a pull's ssh connection (section 7.13). Tokens never travel over plain HTTP to
  another host.
- **Pulls**: the server may be hostile. Its connection can add snapshots to its own tenant and nothing else: it cannot
  read, list or delete backups, or reach another tenant, and what it can store is limited. What it prints is cut,
  cleaned of control characters and scrubbed before it is kept. Runs that nobody started by hand never accept a new or
  changed host key.
- **Tokens**: per tenant, random, stored hashed, compared in constant time, never logged, never on a command line.
  Repeated authentication failures are rate-limited.
- **Tenant isolation**: blobs are stored and deduplicated per tenant. `blobs/missing` only answers about the caller's
  own tenant, so one tenant cannot learn whether another holds some content.
- **Untrusted input**: the daemon treats manifests and blobs as hostile: it enforces every size limit while reading,
  refuses oversized zstd windows, and never uses manifest paths to build its own storage paths.
- **Restores** treat manifests as hostile too, even after the receipt verifies:
  - paths are checked (section 5.4) and joined under the destination with `/` as the only separator;
  - every file and folder is created exclusively (`O_CREAT|O_EXCL` for files, `mkdir` that fails on an existing
    path), never through a symlink (`O_NOFOLLOW`, or `openat` relative to folders ferrybox created); symlinks are
    created last;
  - an entry that cannot be created (a name that collides by case or Unicode normalization on APFS, or that the
    destination cannot hold) is reported and skipped, never overwritten, renamed or merged silently; restoring into a
    `.tar` instead keeps every name;
  - setuid and setgid (`0o6000`) are dropped unless the user asks to keep them; sticky and permission bits are kept;
  - no file is written outside the destination.
- **Test restores** (`internal/sync/drill`) look into a backup without trusting it:
  - the copy goes into a folder only the user can open, without symlinks, setuid bits or the modes the manifest asks
    for, and is deleted when the test ends; what a crash left is deleted when ferrybox starts;
  - each SQLite database is opened in a process of its own with an empty environment, which may use little memory, CPU
    time and few files, cannot write to any file, and is killed when it takes too long. SQLite opens the file
    read-only, with `trusted_schema` off, without extensions or attached databases, and compiles nothing but reads;
  - that process has **no OS sandbox**: it runs as the user. Code run through a bug in SQLite could read what the user
    can read;
  - a test has a time limit, writes nothing deeper than 100 folders, and stops when disk space gets short;
  - names are cleaned of control and direction characters before they are kept, shown or logged, and results hold names
    and numbers only, never a value or a file's content;
  - a database copied as a plain file in WAL mode may lack its newest rows, so it is not called tested;
  - the integrity check covers a database's structure and indexes, not its CHECK constraints;
  - dumps of other databases are not loaded. Only their bytes are checked, and the result says so.
- **Receipts** are signed with a key that never leaves the daemon's secret store. A client clears its outbox only
  after verifying a receipt from a trusted key that names exactly what it committed.
- **Not in v1**: encryption at rest for backups (plan, section 12). Blobs are compressed, not encrypted.

## 14. Changelog

Protocol 1 has no released implementation yet, so these revisions changed it in place, without a version bump. Once a
daemon or client is released, changes follow section 10.

**Revision 7** (2026-12-22, T-83, pulls):

- **Pulls** (new section 7.13): the API runs over the client's stdin and stdout, without a token. This replaces the SSH
  reverse tunnel, and the URL and token on stdin (sections 7.1, 7.2, 8.3 and 13).
  Servers that cannot run the client are read by the daemon itself (stream mode).
- **Outbox** (section 11): a pull's own backup does not use it.
- Nothing a push client sends or verifies changed; the vectors are unchanged.

**Revision 6** (2026-12-18, T-20, the TypeScript client):

- **Outbox** (section 11): readers ignore unknown record fields; `offeredKeys` and client-private fields are named.
- Nothing a client sends or verifies changed; the vectors are unchanged.

**Revision 5** (2026-12-18, T-26):

- **Missing blobs** (section 7.7): a blob a scrub found damaged is reported missing, so a push repairs it.
- **Daemon store** (section 12): the weekly scrub.
- Nothing a client sends or verifies changed; the vectors are unchanged.

**Revision 4** (2026-12-18, T-25, from the review of T-18/T-19 in `.hq/docs/reviews/T-18-T-19.md`):

- **Errors** (section 7.4): 503 `UNAVAILABLE` also means the daemon is busy (too many transfers or commits at once).
  Clients already retry it.
- Nothing a client sends or verifies changed; the vectors are unchanged.

**Revision 3** (2026-12-18, T-18 and T-19, the daemon's side):

- **Tags** (section 6): two tags of one job may not differ only in case; such a commit gets 409 `TAG_EXISTS` with
  `detail.tag`.
- **Errors** (section 7.4): `NOT_FOUND` (404) and `METHOD_NOT_ALLOWED` (405) for unknown endpoints and methods, so
  every 4xx has a JSON body.
- **Daemon store** (section 12): the layout as built, with `tmp/`, what `<tag>.json` holds, and retention.
- Nothing a client sends or verifies changed otherwise; the vectors are unchanged.

**Revision 2** (2026-12-18, T-09, from the review of T-08 in `.hq/docs/reviews/T-08.md`):

- **Receipts** (section 8): the response carries `signatures` (one per daemon key) instead of `signature`, and the
  receipt drops its `key` field. The body must be canonical JSON. Verification now checks every field, `protocol`,
  and the expected tenant, job, tag and manifest. Clients trust a list of keys; pins are keyed by origin; a pull passes
  the keys on stdin; key rotation is specified (8.4). `receiptKeys` in `GET /v1/` became objects with a `status`.
- **Outbox** (section 11): every blob is written to the outbox before it is sent, not only on failure. The lock has a
  heartbeat and is stale only when the heartbeat is old. The sweep skips everything if any record is unreadable and
  only deletes blobs older than 24 hours. Failed snapshots move to `failed/` (no more `<tag>.failed.json`).
- **Manifest** (section 5): nothing may live under a file or a symlink (rule 10). `mtime` and `target` are never empty.
  `entries` is required. Section 5.5 says why unusual names are accepted and where they are handled.
- **Restores** (sections 7.11 and 13): verify the receipt first; create files exclusively without following symlinks;
  report collisions; drop setuid and setgid by default.
- **Canonical JSON** (section 4.1): the byte comparison is what makes parsing strict; this is now said outright.
- **Vectors**: `canonical-json.json` has 7 more check cases; `manifest.json` has 36 invalid manifests (was 19);
  `receipt.json` uses the new format, with 3 keys and 26 cases. `chunk.json`, and the valid manifest's bytes and
  digest, are unchanged.

**Revision 1** (2026-12-18, T-08): first version.


## Appendix A: gear table

`GEAR[i]` for i = 0…255, four per line; the number at the start of each line is the index of its first value. Derived
as in section 3.3; table SHA-256 `7a88462c416863e2efe9335b1e781b088895b76f71d84fff27302a3751bb6910`.

```
  0: 0x4779fc4843cd8b7b, 0xb889992b04ab7951, 0x91f1ced973bb8936, 0x770d80b7aca46df9
  4: 0x39ec46d193cba204, 0xcc5b030161a6000d, 0x047200d422cf3538, 0x7b41df05d353f11b
  8: 0x22da050a6faa5313, 0x90036d2ce2132cd5, 0xa87ac109dd81cdde, 0x5e1a65fc9736cca9
 12: 0xc634ffae66e6d76a, 0x15f4a3214c035429, 0x455a73c44bbe03d3, 0xa1394df299986368
 16: 0xb3dcd801e0863e61, 0xf71acfb076391f9e, 0x7fd91228689c3742, 0x0c0304644d33d49c
 20: 0xb55ccdc70bc83be6, 0xfeb1cdddefb61af6, 0xb2a6040e4f75cd26, 0x381ebf633ad5984f
 24: 0x576edc856217f9e6, 0x8fa7265b8be9417c, 0xf42c30dadddebf04, 0xf65d9f63e222c10a
 28: 0x9de5278ce1cfd61a, 0xec2e04ba322aa5c3, 0x8d01310e827c9a71, 0x7fa71e64cf5da1d3
 32: 0xd2cd8a4be9da665a, 0x6457e2bf680951fb, 0xac46ebe7912f0fd6, 0x75670dd1b359de4b
 36: 0x1025ee219555a862, 0x2c4dddd9bfe464d4, 0x8bedc5cfe1e21693, 0x591c43dddbcf773b
 40: 0xffee88cc538500f2, 0xcbb733c040aac0d6, 0x29211a09c2c94a7f, 0x70484f8485a27d7e
 44: 0x36201e504f09da4b, 0xf7e9eacec4d67f85, 0x078eab2a97770ec8, 0x39f7db5b9442696e
 48: 0xb8f43777b4cc8c83, 0x6613ced212af9563, 0xfbc1118fcf2d4ce8, 0x4c3d2db3f8e5a325
 52: 0x800e90150b56fd61, 0x904419851e07a3cc, 0xc8038dab4086312a, 0x85005ece82af21c2
 56: 0x6551c7b6e4c8ce6e, 0xb61acf658b61008b, 0x07f07a82c9eb2d62, 0xc2768dc0af2f6b49
 60: 0x924abe37863eeb25, 0x413fd2b0ef815d4a, 0xd710ab7eb069c639, 0xe90ac8804fbd40de
 64: 0x5288df260e9e868e, 0xdd6440461914f426, 0x8e402302b5791fde, 0xf7dc3ff92181f35f
 68: 0x6fadb36910c1fc8f, 0xf3d1dad4ed254494, 0x8aca67523f1b051b, 0xf677f23acbfbb3c7
 72: 0xce313a483a647220, 0x6683317e540fda93, 0xca0ac7de41416b1d, 0x60857edb7a7756c5
 76: 0x439c8788d39c8a33, 0x705be03a37c367b2, 0x202e7635719e7531, 0xc6d59a40f2c32d5b
 80: 0xf079f5d2ef18c602, 0x7c7bd205c6a935b3, 0x4ba20f5c67cb7ced, 0x32c21b96de456b74
 84: 0xa8fd3897e6eb53de, 0x99e6ef41e9fd0041, 0x12f43de3eca58760, 0x7e1b7a98c028fecc
 88: 0xe7f04c3604ee7b41, 0x8152dd1565f74f54, 0x6497d7ee8185eb64, 0x23fa1785e2e86b1e
 92: 0x1246ba3dd423946c, 0x41a4b90932c18844, 0x36d9b55fa4399d43, 0xc0a45d79d75df065
 96: 0xa601d1f2461258f7, 0x2b159f3b6a9e1f50, 0x4f0757030a61d2c2, 0xcf7a95a13f02c056
100: 0xdec7707e0a21eec3, 0x016ecfc494eff448, 0x9a882f23385f6d5b, 0x5c4181610fd4ed2e
104: 0x372fe318089e3660, 0x39aa0fd3126c75a3, 0xe482ae201a59f6c9, 0xc2c9e1c41b96424e
108: 0x066a602eb038189b, 0xdce3b7f80c53eda7, 0x69eff3b09a251d02, 0x076f2c631c3b8048
112: 0xea8d52baaf3e85b3, 0xaa77c2510ed81729, 0x0bcbf22d26810123, 0x807ebbde64a49551
116: 0xd8df46cf68bce3dd, 0x9ae59b105c69a0cc, 0x56c18097c533bdf3, 0xed7c01b5e50a0ab4
120: 0xf0057d8287c2b01c, 0x4e3a089a0727b47e, 0xb39d84e72ca38453, 0xfc68ac21e9ef8aa6
124: 0xedae830c0e08fdcc, 0x2bcd687a794dca2f, 0x3a9b307f8a2e2ac2, 0xc5d47e001afd3580
128: 0x0d406362a0ee1f1b, 0x56280bdb2716fe1b, 0xfa292d164c796416, 0x08ca0c5b843fe418
132: 0x0486d33311e703b7, 0x628ae4e37bfa2915, 0x5db94172dd8715de, 0x7bcaf5f1441bf0eb
136: 0x6c3937e26239b159, 0x5e03da64de9d97d6, 0xcc5f4806325653ab, 0x1739f5b011472dc1
140: 0x5aa435322f354a85, 0xf847d55ac3090fd5, 0xf55208182a0bac33, 0x019bd2d6f8c034b9
144: 0x4333326ac24dc52a, 0x9dad63fcc682ad2c, 0xd853d35430df8c4c, 0x4ad3ed6ce4ce3f2f
148: 0xf26f9c1226fc6583, 0x18a6fd0363121aa2, 0x4e57343018f4358d, 0xacadfff88d01adcb
152: 0xbd077c9c6a73b492, 0x45f5010ba6237f1f, 0xa91a3bd7ff58d685, 0xac19d217c229532f
156: 0x4006b2352a41a125, 0x3c624248c7986483, 0x8e18a0c3ea1ecf69, 0xe2348e4ebadf6d16
160: 0xfba9e789a293dbcc, 0x012a14daf8359d28, 0x591149d03a6ae062, 0xea0875720451f3df
164: 0xbbc6c89c1a1e4479, 0x0850f061791fb212, 0xbf88cd8250416a2a, 0xd4f98cd21ef83c90
168: 0x1c56f0b3da035eac, 0xdf7ba8ad02b51edb, 0xbbc421f18bfd72bc, 0xba1ddc627dbe7d54
172: 0x07b15ced99229b1e, 0x5879426663b0fb9a, 0x4a98ee48a8ca5d0e, 0x0d60fef55696b041
176: 0xed2d5530f90f87b1, 0x64c5066040674784, 0x6c4774a11eb2dd57, 0xfd00a4e4aaa5bc3b
180: 0x1927ced663f8c1a8, 0x8875f72eff17b484, 0xc69990b0b9d10c57, 0x372bcff0fe7cf097
184: 0x4a3e20738bc2e4a3, 0x85c7de99f6e73593, 0x31ee31de3171b50e, 0x3f7f07394fa2188e
188: 0x39c533aebad198cc, 0x9ce9a47ff8e9ddb1, 0xcc3d2a54b8c8f538, 0x78600bc661857178
192: 0x13e48264a98adb10, 0xa48307747727450b, 0x8c74053b940fca46, 0x0330c270f42957b9
196: 0x6797ceb750271bfe, 0x00ae7386b2e12c47, 0xef1677f0dea555df, 0x853680b73c4548bc
200: 0xd2827820cdc23575, 0x416ecf1fabe3099b, 0x1e03ade13234da88, 0x9aa09fec63f9c454
204: 0x873e1ae8814c1d49, 0x756944df4d1fdf42, 0xf483506d36c372b8, 0xdcb862f08eae6572
208: 0xcb8c7b78b8f7aacb, 0x4aa523dc9c3e25a7, 0x835ae6851515c13f, 0xb90694781e55b50a
212: 0x8a250a0b15c9a0a6, 0x3519b8e036bdaff4, 0x38cb6367ba978e25, 0x6d210ee01fc1f7ae
216: 0x305a74c9ca530dff, 0xa00f81afe1c73f7d, 0xe518a4e10ccc5939, 0x0003ac6f3840f052
220: 0x6cd87de8973cff40, 0xf142fe82f995b576, 0x25fbd5e6eb40f655, 0x1029ce1e8461b029
224: 0xa8ccfce8eea4a52b, 0x5f1d22c59de53ec2, 0xbfdb5e4c07dfb24f, 0x2043d226f787bdc5
228: 0xd63f05d374917a07, 0x631ea7a7b6ae4ab2, 0xe1bc12e24e755e46, 0x38a3dca6ff1e4e20
232: 0x620f14763c373915, 0x735c5090f85619d3, 0x8b5508ac99e43fcd, 0xc6625460b6aade02
236: 0x684f028d5295fe51, 0x1722d2ca11ad589e, 0x39accda144d5d942, 0xa7106006d74e7ede
240: 0x01ce1903fff98353, 0xcf1b3705a8b5ef34, 0x7a9cea136e41422b, 0x5380491795712b5e
244: 0xfa80a9ba753dd015, 0x6f9cffe0b4410051, 0x993863284b69dc5c, 0xe2bba84bf04f0f2f
248: 0x06e2ee0b34a27fc5, 0xdc6d0e6e1ffc8ed9, 0x25a18864d5d1b4f3, 0xbfa32ce11d0a183c
252: 0x3b23beb58dc5f608, 0x75cc77a3965246d2, 0xcd4e30d408a5aff1, 0x4878c9fe60986f20
```

## Appendix B: checklist for the TypeScript client

Choices the client must follow to interoperate with the daemon:

1. Chunk with `fastcdc-v1` exactly (section 3), the hash as two uint32 halves (section 3.6); check the gear table hash.
2. Blob ids are the SHA-256 of **uncompressed** bytes, lowercase hex with the `sha256:` prefix.
3. Upload `application/zstd` when `zlib.zstdCompress` exists (Node 22.15+ / 23.8+), else `application/octet-stream`;
   never set `Content-Encoding`. Download with `Accept: application/octet-stream` when there is no zstd decoder. Always
   send `Content-Length` and `Ferrybox-Blob-Size`.
4. Canonical JSON (section 4.1): ASCII keys sorted, `JSON.stringify` for strings after `isWellFormed()`, safe
   integers only, no `null`. Decode with `TextDecoder("utf-8", { fatal: true, ignoreBOM: true })`.
5. Times as section 4.2: UTC, trimmed fraction, `Z`.
6. Sort manifest entries with `Buffer.compare` on UTF-8 paths, never with the default `sort()`. Nothing under a
   file or symlink entry.
7. Leave out `mode` and `mtime` for stream sources (never write `""`); always write `size` and `blobs` (even `[]`) on
   files, and `entries` (even `[]`).
8. Commit with the time tag; on `TAG_EXISTS` append `.1`, `.2`, … (this also covers a tag that differs from an
   existing one only in case).
9. Verify receipts as section 8.2 says: canonical body, every field, the tenant, job, tag and manifest you committed,
   `protocol` 1, and a good signature by a trusted key; only then clear the outbox. Trust a list of keys (section 8.3).
10. Write every blob to the outbox before sending it, and keep the outbox layout and lock of section 11, so the
    daemon-driven pull can drain what a failed push left.
11. Restore with exclusive creates and no symlink following, and drop setuid/setgid by default (section 13).
12. Refuse plain HTTP to non-loopback hosts; send `Ferrybox-Protocol: 1` on every request.
13. Pass every file in `testdata/vectors/` (section 9).
