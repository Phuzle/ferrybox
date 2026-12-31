package backup

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"

	"github.com/Phuzle/ferrybox/internal/sync/pull"
)

// Dump is what Inspect found in a dump.
type Dump struct {
	Kind string `json:"kind"`
	Size int64  `json:"size"`
	Sum  string `json:"sum"` // sha256, hex
	// Server is the version of the server that made it, as the dump says
	// ("17.2", "8.4.3", "11.8.2-MariaDB-ubu2404"); "" if it does not say.
	Server string `json:"server,omitempty"`
	// Tool is the version of pg_dump (PostgreSQL only).
	Tool string `json:"tool,omitempty"`
	// Databases are the databases in a MongoDB archive.
	Databases []string `json:"databases,omitempty"`
	// Restricted: a PostgreSQL dump that starts with pg_dump's own
	// \restrict line (psql's restricted mode).
	Restricted bool `json:"restricted,omitempty"`
	// Extensions a PostgreSQL dump makes; ferrybox makes them first, in
	// the schema the dump names (ExtensionSchemas), else public.
	Extensions       []string          `json:"extensions,omitempty"`
	ExtensionSchemas map[string]string `json:"extension_schemas,omitempty"`
	// Code: a PostgreSQL dump has functions, procedures or triggers of its
	// own, which run with the rights of whoever uses the database.
	Code bool `json:"code,omitempty"`
	// Memory is how much memory the server used when it made a Redis dump,
	// as the dump says; 0 if it does not say.
	Memory int64 `json:"memory,omitempty"`
}

// Inspect reads a whole dump of kind and checks it before anything is
// loaded: that it is whole (as Sync checks a backup, pull.CheckedDump), which
// version made it, and, for SQL dumps, that it holds nothing that reaches
// outside the database it is loaded into (another database, roles, users,
// the client's shell). Every problem wraps ErrRefused.
func Inspect(kind string, r io.Reader) (Dump, error) {
	if !pull.IsDumpKind(kind) {
		return Dump{}, refuse("%q is not a database kind a restore knows", clip(kind))
	}
	d := Dump{Kind: kind}
	sum := sha256.New()
	head := &headBuffer{max: 64 << 10}
	counted := &countReader{r: pull.CheckedDump(kind, r)}
	src := io.TeeReader(counted, io.MultiWriter(sum, head))
	var err error
	switch kind {
	case Postgres, MySQL:
		var info sqlInfo
		info, err = scanSQL(kind, src)
		d.Restricted, d.Extensions, d.ExtensionSchemas, d.Code = info.Restricted, info.Extensions, info.Schemas, info.Code
	default:
		_, err = io.Copy(io.Discard, src)
	}
	if err != nil {
		if errors.Is(err, ErrRefused) {
			return Dump{}, err
		}
		return Dump{}, refuse("this dump cannot be loaded: %s", strings.TrimSuffix(err.Error(), "; nothing was backed up"))
	}
	d.Size, d.Sum = counted.n, hex.EncodeToString(sum.Sum(nil))
	h := head.b
	switch kind {
	case Postgres:
		if m := pgFromRE.FindSubmatch(h); m != nil {
			d.Server = string(m[1])
		}
		if m := pgByRE.FindSubmatch(h); m != nil {
			d.Tool = string(m[1])
		}
	case MySQL:
		if m := myServerRE.FindSubmatch(h); m != nil {
			d.Server = strings.TrimSpace(string(m[1]))
		}
	case MongoDB:
		d.Server, d.Databases = mongoPrelude(h)
	case Redis:
		d.Server, d.Memory = redisHead(h)
	}
	return d, nil
}

var (
	pgFromRE   = regexp.MustCompile(`(?m)^-- Dumped from database version (\S+)`)
	pgByRE     = regexp.MustCompile(`(?m)^-- Dumped by pg_dump version (\S+)`)
	myServerRE = regexp.MustCompile(`(?m)^-- Server version\s+([^\n]+)`)
	versionRE  = regexp.MustCompile(`(\d+)(?:\.(\d+))?`)
)

// version gives the first major.minor in s; ok is false if there is none.
func version(s string) (major, minor int, ok bool) {
	m := versionRE.FindStringSubmatch(strings.TrimPrefix(s, "5.5.5-"))
	if m == nil {
		return 0, 0, false
	}
	major, _ = strconv.Atoi(m[1])
	minor, _ = strconv.Atoi(m[2])
	return major, minor, true
}

// newer says whether version a is newer than b, comparing the major number
// only when majorOnly. Unknown versions are never newer.
func newer(a, b string, majorOnly bool) bool {
	am, an, ok1 := version(a)
	bm, bn, ok2 := version(b)
	if !ok1 || !ok2 {
		return false
	}
	if am != bm || majorOnly {
		return am > bm
	}
	return an > bn
}

type countReader struct {
	r io.Reader
	n int64
}

func (c *countReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

type headBuffer struct {
	max int
	b   []byte
}

func (h *headBuffer) Write(p []byte) (int, error) {
	if room := h.max - len(h.b); room > 0 {
		h.b = append(h.b, p[:min(room, len(p))]...)
	}
	return len(p), nil
}

// pgCopyRE: a line that starts a COPY's data, in pg_dump's output.
var pgCopyRE = regexp.MustCompile(`(?i)^COPY\s[^\n]*\bFROM\s+stdin;\s*$`)

// mongoPrelude reads the server version and the databases from the start of
// a mongodump archive: a magic number, a header document, then one document
// per collection, then 0xffffffff.
func mongoPrelude(h []byte) (server string, dbs []string) {
	if len(h) < 8 {
		return "", nil
	}
	p := h[4:]
	doc, rest, ok := bsonDoc(p)
	if !ok {
		return "", nil
	}
	server = doc["server_version"]
	seen := map[string]bool{}
	for len(rest) >= 4 && binary.LittleEndian.Uint32(rest) != 0xffffffff {
		doc, rest, ok = bsonDoc(rest)
		if !ok {
			break
		}
		if db := doc["db"]; db != "" && !seen[db] {
			seen[db] = true
			dbs = append(dbs, db)
		}
	}
	return server, dbs
}

// bsonDoc reads one BSON document's top-level string fields.
func bsonDoc(p []byte) (map[string]string, []byte, bool) {
	if len(p) < 5 {
		return nil, nil, false
	}
	size := int(int32(binary.LittleEndian.Uint32(p)))
	if size < 5 || size > len(p) {
		return nil, nil, false
	}
	doc, b := map[string]string{}, p[4:size-1]
	for len(b) > 0 {
		t := b[0]
		end := bytes.IndexByte(b[1:], 0)
		if end < 0 {
			break
		}
		key := string(b[1 : 1+end])
		b = b[2+end:]
		var n int
		switch t {
		case 0x02: // string
			if len(b) < 4 {
				return doc, p[size:], true
			}
			l := int(int32(binary.LittleEndian.Uint32(b)))
			if l < 1 || 4+l > len(b) {
				return doc, p[size:], true
			}
			doc[key] = string(b[4 : 4+l-1])
			n = 4 + l
		case 0x01, 0x09, 0x11, 0x12:
			n = 8
		case 0x10:
			n = 4
		case 0x08:
			n = 1
		case 0x0A:
			n = 0
		case 0x07:
			n = 12
		case 0x03, 0x04:
			if len(b) < 4 {
				return doc, p[size:], true
			}
			n = int(int32(binary.LittleEndian.Uint32(b)))
		case 0x05:
			if len(b) < 4 {
				return doc, p[size:], true
			}
			n = 5 + int(int32(binary.LittleEndian.Uint32(b)))
		default:
			return doc, p[size:], true
		}
		if n < 0 || n > len(b) {
			break
		}
		b = b[n:]
	}
	return doc, p[size:], true
}

// redisHead reads the fields at the start of an RDB file: the version of the
// server that made it, and the memory it used then.
func redisHead(h []byte) (server string, memory int64) {
	if len(h) < 9 || !bytes.HasPrefix(h, []byte("REDIS")) {
		return "", 0
	}
	b := h[9:]
	for len(b) > 0 && b[0] == 0xfa {
		var key, val string
		var ok bool
		if key, b, ok = rdbString(b[1:]); !ok {
			break
		}
		if val, b, ok = rdbString(b); !ok {
			break
		}
		switch key {
		case "redis-ver", "valkey-ver":
			server = val
		case "used-mem":
			n, _ := strconv.ParseInt(val, 10, 64)
			memory = max(n, 0)
		}
	}
	return server, memory
}

// noTables says whether a whole dump of kind holds no table (no collection)
// at all. Redis: never asked, an empty one is not unusual.
func noTables(kind string, dump []byte) bool {
	switch kind {
	case Postgres, MySQL:
		return !tableRE.Match(dump)
	case MongoDB:
		server, dbs := mongoPrelude(dump)
		return server != "" && len(dbs) == 0
	}
	return false
}

var tableRE = regexp.MustCompile(`(?m)^CREATE (UNLOGGED |FOREIGN )?TABLE `)

func rdbString(b []byte) (string, []byte, bool) {
	if len(b) < 1 {
		return "", nil, false
	}
	var n int
	switch b[0] >> 6 {
	case 0:
		n, b = int(b[0]&0x3f), b[1:]
	case 1:
		if len(b) < 2 {
			return "", nil, false
		}
		n, b = int(b[0]&0x3f)<<8|int(b[1]), b[2:]
	case 2:
		if b[0] != 0x80 || len(b) < 5 {
			return "", nil, false
		}
		n, b = int(binary.BigEndian.Uint32(b[1:])), b[5:]
	default: // an integer
		switch b[0] {
		case 0xc0:
			if len(b) < 2 {
				return "", nil, false
			}
			return strconv.Itoa(int(int8(b[1]))), b[2:], true
		case 0xc1:
			if len(b) < 3 {
				return "", nil, false
			}
			return strconv.Itoa(int(int16(binary.LittleEndian.Uint16(b[1:])))), b[3:], true
		case 0xc2:
			if len(b) < 5 {
				return "", nil, false
			}
			return strconv.Itoa(int(int32(binary.LittleEndian.Uint32(b[1:])))), b[5:], true
		}
		return "", nil, false
	}
	if n > len(b) {
		return "", nil, false
	}
	return string(b[:n]), b[n:], true
}

// describe names a dump for a message.
func (d Dump) describe() string {
	s := fmt.Sprintf("%s dump of %d bytes", d.Kind, d.Size)
	if d.Server != "" {
		s += " from version " + d.Server
	}
	return s
}
