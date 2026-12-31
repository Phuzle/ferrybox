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
	q Runner // swaps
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

// mongoJournalDB keeps the moves of a swap under way, written before each
// is made, so that one cut off is undone (mongoUndo) before anything else.
const mongoJournalDB = "ferrybox_restore"

// mongoMoves is the code a swap and its check share: J the journal (the
// moves, and how many are done), move one collection, undo the moves done.
// Undo first moves back each collection whose name is free, then those the
// app made again in the meantime: that one is moved aside into o first,
// never dropped. What cannot be moved back keeps the journal, to be tried
// again.
const mongoMoves = `const J = db.getSiblingDB('` + mongoJournalDB + `').getCollection('swaps');
const has = (ns) => { const [d, ...c] = ns.split('.'); return colls(d).includes(c.join('.')); };
const move = (a, b) => { const r = A.runCommand({renameCollection: a, to: b}); if (!r || !r.ok) throw new Error((r && r.errmsg) || 'renameCollection failed'); };
const undo = (j) => {
  let n = j.done || 0;
  if (n < j.moves.length && !has(j.moves[n][0]) && has(j.moves[n][1])) n++;
  const later = [], errs = [];
  for (let i = n - 1; i >= 0; i--) {
    const [a, b] = j.moves[i];
    if (!has(b)) continue;
    if (has(a)) { later.push(j.moves[i]); continue; }
    try { move(b, a); } catch (e) { errs.push(String(e.message || e)); }
  }
  for (const [a, b] of later) {
    const c = a.split('.').slice(1).join('.');
    for (let k = 0; ; k++) {
      try {
        if (has(a)) move(a, j.o + '.' + c + '_during_swap_' + j.key + (k ? '_' + k : ''));
        move(b, a);
        break;
      } catch (e) { if (k >= 2) { errs.push(String(e.message || e)); break; } }
    }
  }
  if (errs.length) throw new Error(errs.join('; '));
  J.deleteOne({_id: j._id});
};
`

func (m *mongoDriver) swap(ctx context.Context, in, out, key string) error {
	live := m.t.Database
	// MongoDB cannot rename a database: each collection moves with
	// renameCollection, which is not one step. The app is stopped
	// (quietRunner); the moves are written down before they are made, and
	// a failure, or a cut off swap found later (swapped), moves back what
	// had moved. Views do not move, so a database with any is not swapped.
	var res struct{ Refused, Error, Stuck string }
	m2 := &mongoDriver{r: orRun(m.q, m.r), t: m.t}
	err := m2.js(ctx, mongoMoves+`const live = `+jsString(live)+`, inn = `+jsString(in)+`, o = `+jsString(out)+`, key = `+jsString(key)+`;
if ([live, inn].some((n) => db.getSiblingDB(n).getCollectionInfos({type: 'view'}).length > 0)) { out({refused: 'the database has views, which a swap cannot move; swap it by hand'}); quit(0); }
if (db.getMongo().getDBNames().includes(o)) { out({refused: o + ' is there already'}); quit(0); }
const j = {_id: key + ':' + o, key: key, o: o, moves: [], done: 0};
for (const c of colls(live)) j.moves.push([live + '.' + c, o + '.' + c]);
for (const c of colls(inn)) j.moves.push([inn + '.' + c, live + '.' + c]);
J.insertOne(j);
try {
  for (const [a, b] of j.moves) { move(a, b); j.done++; J.updateOne({_id: j._id}, {$set: {done: j.done}}); }
  J.deleteOne({_id: j._id});
} catch (e) {
  try { undo(j); } catch (e2) { out({stuck: String(e.message || e) + '; moving back: ' + String(e2.message || e2)}); quit(0); }
  out({error: String(e.message || e)}); quit(0);
}
out({});`, &res)
	switch {
	case err != nil:
		return err
	case res.Refused != "":
		return refuse("%s", res.Refused)
	case res.Stuck != "":
		return fmt.Errorf("the swap failed and could not all be moved back (ferrybox tries again when it starts): %s", res.Stuck)
	case res.Error != "":
		return fmt.Errorf("the swap failed and was moved back: %s", res.Error)
	}
	return nil
}

// canSwap refuses a database in use with views, which a swap cannot move.
func (m *mongoDriver) canSwap(ctx context.Context) error {
	var n int
	if err := m.js(ctx, "out(db.getSiblingDB("+jsString(m.t.Database)+").getCollectionInfos({type: 'view'}).length);", &n); err != nil {
		return err
	}
	if n > 0 {
		return refuse("the database in use has views, which a swap cannot move; restore it by hand")
	}
	return nil
}

// swapped undoes a swap the journal says is under way (then it did not
// happen); else in has collections when it did not happen.
func (m *mongoDriver) swapped(ctx context.Context, in, out, key string) (bool, error) {
	var res struct {
		Swapped bool
		Stuck   string
	}
	err := m.js(ctx, mongoMoves+`const j = J.findOne({_id: `+jsString(key+":"+out)+`});
if (j) { try { undo(j); out({swapped: false}); } catch (e) { out({stuck: String(e.message || e)}); } quit(0); }
out({swapped: colls(`+jsString(in)+`).length === 0});`, &res)
	if err == nil && res.Stuck != "" {
		err = fmt.Errorf("a swap that was cut off could not be moved back: %s", res.Stuck)
	}
	return res.Swapped, err
}

func (m *mongoDriver) drop(ctx context.Context, name, key string) error {
	var res struct{ Unfinished bool }
	// Never while a swap of this restore is unfinished: its data may be in
	// either.
	if err := m.js(ctx, `if (db.getSiblingDB('`+mongoJournalDB+`').getCollection('swaps').countDocuments({key: `+jsString(key)+`}) > 0) { out({unfinished: true}); quit(0); }
db.getSiblingDB(`+jsString(name)+`).dropDatabase(); out({});`, &res); err != nil {
		return err
	}
	if res.Unfinished {
		return fmt.Errorf("%w: a swap of this restore is unfinished; ferrybox moves it back first", ErrState)
	}
	return nil
}
