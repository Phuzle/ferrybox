package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// mongoScript runs mongosh or mongorestore as the root user of the official
// image. The password never goes on a command line: mongosh reads it from
// its environment, mongorestore from a private file.
const mongoScript = prelude + `first MONGO_INITDB_ROOT_USERNAME; FBX_U=$v
first MONGO_INITDB_ROOT_PASSWORD; FBX_P=$v
export FBX_U FBX_P
op=$1 db=$2 src=$3
case $op in
js) command -v mongosh >/dev/null 2>&1 || fail "mongosh is not in the container"
  exec mongosh --quiet --norc mongodb://127.0.0.1:27017/admin --eval "$db" ;;
dump) command -v mongodump >/dev/null 2>&1 || fail "mongodump is not in the container"
  set -- --host=127.0.0.1 --archive --quiet "--db=$db"
  if [ -z "$FBX_U" ]; then exec mongodump "$@"; fi
  c=$(mktemp); trap 'rm -f "$c"' EXIT; chmod 600 "$c"
  printf 'password: "%s"\n' "$(printf '%s' "$FBX_P" | sed 's/\\/\\\\/g; s/"/\\"/g')" >"$c"
  mongodump "$@" "--username=$FBX_U" --authenticationDatabase=admin "--config=$c" ;;
load) command -v mongorestore >/dev/null 2>&1 || fail "mongorestore is not in the container"
  set -- --host=127.0.0.1 --archive --stopOnError --quiet "--nsInclude=$src.*" "--nsFrom=$src.*" "--nsTo=$db.*"
  if [ -z "$FBX_U" ]; then exec mongorestore "$@"; fi
  c=$(mktemp); trap 'rm -f "$c"' EXIT; chmod 600 "$c"
  printf 'password: "%s"\n' "$(printf '%s' "$FBX_P" | sed 's/\\/\\\\/g; s/"/\\"/g')" >"$c"
  mongorestore "$@" "--username=$FBX_U" --authenticationDatabase=admin "--config=$c" ;;
free) free /data/db ;;
esac
`

// mongoAuth logs in when the image has a root user.
const mongoAuth = `const A = db.getSiblingDB('admin'); if (process.env.FBX_U) A.auth(process.env.FBX_U, process.env.FBX_P);
const out = (x) => print('FBX ' + JSON.stringify(x));
const colls = (n) => db.getSiblingDB(n).getCollectionInfos({type: 'collection'}).map((c) => c.name).filter((c) => !c.startsWith('system.'));
`

type mongoDriver struct {
	r Runner
	t Target
}

func (m *mongoDriver) run(ctx context.Context, args []string, stdin io.Reader) (string, error) {
	var out strings.Builder
	err := shell(ctx, m.r, m.t.Container, mongoScript, args, stdin, &out)
	return out.String(), err
}

// js runs code and decodes what it gave with out() into v.
func (m *mongoDriver) js(ctx context.Context, code string, v any) error {
	text, err := m.run(ctx, []string{"js", mongoAuth + code, ""}, nil)
	if err != nil {
		return err
	}
	for _, l := range strings.Split(text, "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(l), "FBX "); ok {
			return json.Unmarshal([]byte(rest), v)
		}
	}
	return fmt.Errorf("mongosh gave no answer: %s", clip(strings.TrimSpace(text)))
}

func (m *mongoDriver) server(ctx context.Context) (string, error) {
	var v string
	if err := m.js(ctx, "out(db.version());", &v); err != nil {
		return "", errors.Join(errors.New("MongoDB does not answer"), err)
	}
	return v, nil
}

func (m *mongoDriver) tool(context.Context) (string, error) { return "", nil }

func (m *mongoDriver) free(ctx context.Context) (int64, error) {
	return freeOf(m.run(ctx, []string{"free", "", ""}, nil))
}

func jsString(s string) string { b, _ := json.Marshal(s); return string(b) }

func (m *mongoDriver) exists(ctx context.Context, name string) (bool, error) {
	var ok bool
	err := m.js(ctx, "out(db.getMongo().getDBNames().includes("+jsString(name)+"));", &ok)
	return ok, err
}

// create does nothing: MongoDB makes a database with its first collection.
func (m *mongoDriver) create(context.Context, string, string) error { return nil }

func (m *mongoDriver) load(ctx context.Context, name string, d Dump, dump io.Reader) error {
	src := m.t.Database
	if len(d.Databases) == 1 {
		src = d.Databases[0]
	}
	_, err := m.run(ctx, []string{"load", name, src}, dump)
	return err
}

func (m *mongoDriver) look(ctx context.Context, name string, _ bool) (Look, error) {
	var l Look
	err := m.js(ctx, `const d = db.getSiblingDB(`+jsString(name)+`); const l = {tables: [], size: 0};
for (const c of colls(`+jsString(name)+`)) {
  const s = d.getCollection(c).stats();
  const rows = s.size > `+fmt.Sprint(exactUpTo)+` ? d.getCollection(c).estimatedDocumentCount() : d.getCollection(c).countDocuments({});
  l.tables.push({name: c, rows: rows, size: (s.storageSize || 0) + (s.totalIndexSize || 0)});
}
const st = d.stats(); l.size = (st.storageSize || 0) + (st.indexSize || 0);
l.tables.sort((a, b) => a.name < b.name ? -1 : 1);
out(l);`, &l)
	return l, err
}

func (m *mongoDriver) swap(ctx context.Context, in, out, _ string) error {
	live := m.t.Database
	// MongoDB cannot rename a database: each collection moves with
	// renameCollection. That is not one step, so a failure moves back what
	// had moved. Views do not move, so a database with any is not swapped.
	var res struct{ Refused, Error string }
	err := m.js(ctx, `const live = `+jsString(live)+`, inn = `+jsString(in)+`, o = `+jsString(out)+`;
if ([live, inn].some((n) => db.getSiblingDB(n).getCollectionInfos({type: 'view'}).length > 0)) { out({refused: 'the database has views, which a swap cannot move; swap it by hand'}); quit(0); }
if (db.getMongo().getDBNames().includes(o)) { out({refused: o + ' is there already'}); quit(0); }
const done = [];
try {
  for (const c of colls(live)) { const r = A.runCommand({renameCollection: live + '.' + c, to: o + '.' + c}); if (!r.ok) throw new Error(r.errmsg); done.push([live + '.' + c, o + '.' + c]); }
  for (const c of colls(inn)) { const r = A.runCommand({renameCollection: inn + '.' + c, to: live + '.' + c}); if (!r.ok) throw new Error(r.errmsg); done.push([inn + '.' + c, live + '.' + c]); }
} catch (e) {
  for (const [a, b] of done.reverse()) { A.runCommand({renameCollection: b, to: a}); }
  out({error: String(e.message || e)}); quit(0);
}
out({});`, &res)
	switch {
	case err != nil:
		return err
	case res.Refused != "":
		return refuse("%s", res.Refused)
	case res.Error != "":
		return fmt.Errorf("the swap failed and was moved back: %s", res.Error)
	}
	return nil
}

func (m *mongoDriver) drop(ctx context.Context, name, _ string) error {
	var ok any
	return m.js(ctx, "out(db.getSiblingDB("+jsString(name)+").dropDatabase());", &ok)
}
