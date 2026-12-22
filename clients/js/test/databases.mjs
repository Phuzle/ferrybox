// The database presets against real servers: back up, restore into an empty
// database, compare. Needs Docker, so it is not part of run.mjs or CI:
//
//   bun run build && node test/databases.mjs [postgres|mysql|mariadb|mongodb|redis|command]...
//
// Images not on this machine are pulled. One test runs at a time and every
// container has a memory limit, so other containers are left alone. It starts containers named
// fbdbtest-<random>-… with a password made for this run, and removes exactly
// those. The dumps go through the client's own outbox and restore code, not
// through a daemon.
import { execFile, spawn } from "node:child_process";
import { randomBytes } from "node:crypto";
import { readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import * as fb from "../dist/index.mjs";
import { assert, deepEqual, equal, rejects } from "./harness.mjs";
import { tempDir } from "./util.mjs";

const IMAGES = {
  postgres: (process.env.FB_POSTGRES ?? "postgres:15-alpine,postgres:16-alpine,postgres:17-alpine,postgres:18-alpine").split(","),
  mysql: (process.env.FB_MYSQL ?? "mysql:8.4").split(","),
  mariadb: (process.env.FB_MARIADB ?? "mariadb:10.11,mariadb:11").split(","),
  mongodb: (process.env.FB_MONGODB ?? "mongo:8.0.20").split(","),
  redis: (process.env.FB_REDIS ?? "redis:8-alpine").split(","),
};
const only = process.argv.slice(2);
const wants = (k) => only.length === 0 || only.includes(k);

const prefix = `fbdbtest-${randomBytes(4).toString("hex")}`;
const password = `p'w"$ ${randomBytes(12).toString("hex")}`; // quoting mistakes must show
// The mysql image's own setup breaks on a quote in the root password.
const mysqlPassword = password.replace("'", "");
const root = tempDir("fbdb-");
const started = [];

/** Runs docker; input goes to its standard input, env to its environment (never its arguments). */
function docker(args, { input, env = {}, ok = true } = {}) {
  return new Promise((res, rej) => {
    const c = execFile("docker", args, { encoding: "buffer", maxBuffer: 1 << 28, env: { ...process.env, ...env } }, (e, out, err) => {
      if (e && ok) rej(new Error(`docker ${args.slice(0, 3).join(" ")}…: ${(err.toString() + out.toString()).slice(-600)}`));
      else res({ code: e ? e.code : 0, out: out.toString("utf8"), err: err.toString("utf8") });
    });
    c.stdin.on("error", () => {});
    c.stdin.end(input);
  });
}
async function start(name, image, env, ...cmd) {
  const full = `${prefix}-${name}`;
  started.push(full);
  await docker(["run", "-d", "--name", full, "--memory", "1g", ...Object.keys(env).flatMap((k) => ["-e", k]), image, ...cmd], { env });
  return full;
}
const ip = async (c) => (await docker(["inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", c])).out.trim();
async function ready(c, args, opts = {}) {
  // Twice in a row: the images' first start runs a temporary server.
  for (let i = 0, good = 0; i < 240; i++) {
    good = (await docker(["exec", ...(opts.flags ?? []), c, ...args], { ...opts, ok: false })).code === 0 ? good + 1 : 0;
    if (good >= 3) return;
    await new Promise((r) => setTimeout(r, 250));
  }
  throw new Error(`${c} is not ready after 60 s: ${(await docker(["logs", "--tail", "5", c], { ok: false })).err}`);
}

/** Backs up sources through an outbox and restores them from it, as the daemon would hold them. */
let n = 0;
async function roundTrip(...sources) {
  const id = String(n++);
  const outbox = await fb.Outbox.open(join(root, id, "outbox"));
  await outbox.lock();
  try {
    const built = await fb.buildSnapshot(sources, { outbox });
    const { bytes } = fb.encodeManifest(
      fb.sortManifest({ schemaVersion: 1, mediaType: fb.MANIFEST_MEDIA_TYPE, chunker: fb.CHUNKER_ID, created: fb.formatTime(Date.now()), client: { name: "test", version: "1" }, sources: built.sources, entries: built.entries }),
    );
    assert(!bytes.toString().includes(password), "the password is in the manifest");
    const to = join(root, id, "restored");
    const r = await fb.restoreTree(fb.parseManifest(bytes), {
      to,
      blob: async (d) => {
        const b = await outbox.readBlob(d);
        return b.zstd ? fb.zstdDecompress(b.body, fb.MAX_SIZE) : b.body;
      },
    });
    equal(r.skipped.length, 0);
    return { built, read: (p) => readFileSync(join(to, p)) };
  } finally {
    await outbox.unlock();
  }
}
const drain = async (s) => {
  for await (const _ of fb.databaseDump({ name: "db", ...s }));
};
const noLeak = (e) => assert(![password, mysqlPassword].some((p) => `${e.message}${e.stderr}`.includes(p)), "the password is in an error");

/** Runs make once, when a test first needs it. */
const lazy = (make) => {
  let p;
  return () => (p ??= make());
};
const jobs = [];
const results = [];
function job(name, fn) {
  jobs.push(async () => {
    const t = Date.now();
    try {
      const versions = await fn();
      results.push(true);
      console.log(`ok   ${name}${versions ? `: ${versions}` : ""} (${Date.now() - t} ms)`);
    } catch (e) {
      results.push(false);
      console.log(`FAIL ${name}\n     ${String(e?.stack ?? e).replaceAll(password, "***").split("\n").slice(0, 8).join("\n     ")}`);
    }
  });
}

// --- PostgreSQL ---

const PG_DATA = `
create table people(id bigserial primary key, name text not null unique, born date, score numeric(12,4), raw bytea, tags text[], doc jsonb);
insert into people(name, born, score, raw, tags, doc) values
  ('naïve 文件 😀', '1990-02-03', 12.3456, '\\x00ff10', '{a,"b c"}', '{"k":[1,null]}'), (E'tab\\tquote'' back\\\\slash\\nline', null, null, null, null, null);
create table notes(id int primary key, person bigint references people on delete cascade, body text);
insert into notes select g, 1 + g % 2, repeat(md5(g::text), 8) from generate_series(1, 30000) g;
create index notes_person on notes(person);
create view counts as select person, count(*) n from notes group by person;
create function twice(i int) returns int language sql as $$ select i * 2 $$;
select nextval('people_id_seq');`;

if (wants("postgres")) {
  const servers = new Map();
  for (const image of IMAGES.postgres) {
    const psql = (c, db, sql) => docker(["exec", "-i", c, "psql", "-X", "-q", "-At", "-v", "ON_ERROR_STOP=1", "-U", "owner", "-d", db, "-f", "-"], { input: sql });
    const up = lazy(async () => {
      const c = await start(image.replace(/[^a-z0-9]+/g, "-"), image, { POSTGRES_USER: "owner", POSTGRES_PASSWORD: password, POSTGRES_DB: "app" });
      await ready(c, ["psql", "-h", "127.0.0.1", "-U", "owner", "-d", "app", "-c", "select 1"], { flags: ["-e", "PGPASSWORD"], env: { PGPASSWORD: password } });
      return c;
    });
    servers.set(image, up);
    job(`postgres, ${image}: dump, load, compare`, async () => {
      const c = await up();
      await psql(c, "app", PG_DATA);
      const { built, read } = await roundTrip({ kind: "postgres", name: "db", database: "app", container: c });
      equal(built.entries[0].path, "db/app.sql");
      assert(built.entries[0].blobs.length > 1, "the dump spans several blobs");
      await docker(["exec", c, "createdb", "-U", "owner", "copy"]);
      await docker(["exec", "-i", c, "psql", "-X", "-v", "ON_ERROR_STOP=1", "-1", "-U", "owner", "-d", "copy", "-f", "-"], { input: read("db/app.sql") });
      const look = "select * from people order by id; select md5(string_agg(n::text, ',' order by id)) from notes n; select * from counts order by 1; select twice(21), nextval('people_id_seq');";
      equal((await psql(c, "copy", look)).out, (await psql(c, "app", look)).out);
      // The copy dumps to the same SQL (\\restrict lines hold a random key; the lookups above moved both sequences alike).
      const sql = async (db) => (await roundTrip({ kind: "postgres", name: "db", database: db, container: c })).read(`db/${db}.sql`).toString().replace(/^\\(un)?restrict .*$/gm, "");
      equal(await sql("copy"), await sql("app"), "the copy's dump differs");
      // Stopping a dump, or a pipeline, half way.
      for (const source of [fb.databaseCommand({ kind: "postgres", name: "db", database: "app", container: c }), { container: c, argv: ["sh", "-c", "pg_dump -U owner app | cat | cat; sleep 60"] }]) {
        for await (const _ of fb.commandOutput(source)) break;
      }
      const e = await rejects(drain({ kind: "postgres", database: "nope", container: c }), /postgres dump in container .* failed: .*"nope" does not exist/);
      equal(e.code, "COMMAND_FAILED");
      // The server is the container's PID 1: an orphan killed by a signal makes it restart every connection.
      const log = await docker(["logs", c]);
      assert(!/terminated by signal|reinitializing|recovery mode/.test(log.err + log.out), "the dump made the server restart its connections");
      return (await docker(["exec", c, "pg_dump", "--version"])).out.trim();
    });
  }
  if (IMAGES.postgres.length > 1) {
    job("postgres: over the network with a password; an older pg_dump is refused by name", async () => {
      const [oldest, newest] = await Promise.all([servers.get(IMAGES.postgres[0])(), servers.get(IMAGES.postgres.at(-1))()]);
      await drain({ kind: "postgres", database: "postgres", container: newest, host: await ip(oldest), port: 5432, user: "owner", passwordEnv: "POSTGRES_PASSWORD" });
      const e = await rejects(drain({ kind: "postgres", database: "app", container: oldest, host: await ip(newest) }), /pg_dump \S+ is older than the PostgreSQL server/);
      equal(e.code, "TOOL_TOO_OLD");
      const bad = await rejects(drain({ kind: "postgres", database: "postgres", container: newest, host: await ip(oldest), passwordEnv: "PG_MAJOR" }), /password authentication failed/);
      noLeak(bad);
    });
  }
}

// --- MySQL and MariaDB ---

const MY_DATA = `
create table people(id bigint auto_increment primary key, name varchar(200) character set utf8mb4 not null unique, born date, score decimal(12,4), raw blob, doc json);
insert into people(name, born, score, raw, doc) values ('naïve 文件 😀', '1990-02-03', 12.3456, x'00ff10275c', '{"k": [1, null]}'), ('tab\\tquote'' back\\\\slash\\nline', null, null, null, null);
create table notes(id int primary key, person bigint, body text, foreign key (person) references people(id) on delete cascade);
insert into notes with recursive g(i) as (select 1 union all select i + 1 from g where i < 900) select a.i * 1000 + b.i, 1 + b.i % 2, repeat(md5(a.i * 1000 + b.i), 8) from g a join g b where a.i <= 30;
create view counts as select person, count(*) n from notes group by person;
delimiter //
create procedure twice(i int) begin select i * 2; end//
create trigger upper_name before insert on people for each row begin set new.score = coalesce(new.score, 1); end//
create event tidy on schedule every 1 day do begin delete from notes where id < 0; end//
delimiter ;`;

function mysqlJobs(kind, client, dumpTool, rootVar) {
  const servers = new Map();
  for (const image of IMAGES[kind]) {
    const sql = (c, db, input) => docker(["exec", "-i", "-e", "MYSQL_PWD", c, client, "--default-character-set=utf8mb4", "-uroot", "-N", ...(db ? [db] : [])], { input, env: { MYSQL_PWD: mysqlPassword } });
    const up = lazy(async () => {
      const c = await start(image.replace(/[^a-z0-9]+/g, "-"), image, { [rootVar]: mysqlPassword, [rootVar.replace("ROOT_PASSWORD", "DATABASE")]: "app", [rootVar.replace("ROOT_PASSWORD", "USER")]: "bob", [rootVar.replace("ROOT_PASSWORD", "PASSWORD")]: mysqlPassword });
      await ready(c, [client, "-uroot", "-h127.0.0.1", "app", "-e", "select 1"], { flags: ["-e", "MYSQL_PWD"], env: { MYSQL_PWD: mysqlPassword } });
      return c;
    });
    servers.set(image, up);
    job(`${kind}, ${image}: dump, load, compare`, async () => {
      const c = await up();
      // The app's own user, picked by name, with the password the image keeps for it.
      await drain({ kind: "mysql", database: "app", container: c, user: "bob" });
      await sql(c, "app", MY_DATA);
      const { built, read } = await roundTrip({ kind: "mysql", name: "db", database: "app", container: c });
      equal(built.entries[0].path, "db/app.sql");
      equal(built.warnings.length, 0, JSON.stringify(built.warnings));
      assert(built.entries[0].blobs.length > 1, "the dump spans several blobs");
      await sql(c, "", "create database copy");
      await sql(c, "copy", read("db/app.sql"));
      const look = `select id, name, born, score, hex(raw), doc from people order by id; select count(*), sum(crc32(concat(id, '/', person, '/', body))) from notes; select * from counts order by 1; call twice(21);
        select routine_name from information_schema.routines where routine_schema = database(); select trigger_name from information_schema.triggers where trigger_schema = database(); select event_name from information_schema.events where event_schema = database();`;
      const want = (await sql(c, "app", look)).out;
      assert(/😀/.test(want) && /twice\nupper_name\ntidy/.test(want), want.slice(0, 500));
      equal((await sql(c, "copy", look)).out, want);
      const text = async (db) => (await roundTrip({ kind: "mysql", name: "db", database: db, container: c })).read(`db/${db}.sql`).toString("latin1").replaceAll("`copy`", "`app`").replace(/^(-- Host: .*Database: |-- Dumping (?:events|routines) for database ').*$/gm, "$1");
      equal(await text("copy"), await text("app"), "the copy's dump differs");
      await rejects(drain({ kind: "mysql", database: "nope", container: c }), /nope/);
      noLeak(await rejects(drain({ kind: "mysql", database: "app", container: c, passwordEnv: "HOME" }), /Access denied/));
      return (await docker(["exec", c, dumpTool, "--version"])).out.trim();
    });
  }
  return servers;
}
if (wants("mysql")) mysqlJobs("mysql", "mysql", "mysqldump", "MYSQL_ROOT_PASSWORD");
const maServers = wants("mariadb") ? mysqlJobs("mariadb", "mariadb", "mariadb-dump", "MARIADB_ROOT_PASSWORD") : new Map();
if (maServers.size > 1) {
  job("mariadb: an older mariadb-dump is refused by name", async () => {
    const all = [...maServers.values()];
    const [oldest, newest] = await Promise.all([all[0](), all.at(-1)()]);
    const e = await rejects(drain({ kind: "mysql", database: "app", container: oldest, host: await ip(newest) }), /mariadb-dump \S+ is older than the MariaDB server/);
    equal(e.code, "TOOL_TOO_OLD");
  });
}

// --- MongoDB ---

if (wants("mongodb")) {
  for (const image of IMAGES.mongodb) {
    const name = image.replace(/[^a-z0-9]+/g, "-");
    const env = { MONGO_INITDB_ROOT_USERNAME: "root", MONGO_INITDB_ROOT_PASSWORD: password };
    const sh = (c, js) => docker(["exec", "-i", c, "sh", "-c", 'exec mongosh --quiet -u root -p "$MONGO_INITDB_ROOT_PASSWORD" --eval "$1"', "sh", js]);
    const load = (c, bytes, ...args) => docker(["exec", "-i", c, "sh", "-c", 'exec mongorestore -u root -p "$MONGO_INITDB_ROOT_PASSWORD" --authenticationDatabase admin --archive "$@"', "sh", ...args], { input: bytes });
    job(`mongodb, ${image}: dump, load, compare`, async () => {
      const [a, b] = await Promise.all([start(`${name}-a`, image, env), start(`${name}-b`, image, env)]);
      await Promise.all([a, b].map((c) => ready(c, ["sh", "-c", 'exec mongosh --quiet -u root -p "$MONGO_INITDB_ROOT_PASSWORD" --eval "db.runCommand({ping:1})"'])));
      await sh(a, `const d = db.getSiblingDB("app");
        d.people.insertMany([{_id: 1, name: "naïve 文件 😀", n: NumberDecimal("1.10"), l: NumberLong("9007199254740993"), at: new Date(0), raw: BinData(0, "AP8Q")}, {_id: ObjectId(), nested: {a: [1, null, {b: true}]}}]);
        d.people.createIndex({name: 1}, {unique: true, sparse: true});
        for (let i = 0; i < 6; i++) d.notes.insertMany([...Array(5000).keys()].map((k) => ({_id: i * 5000 + k, body: "note ".repeat(40) + (i * 5000 + k)})));
        db.getSiblingDB("other").t.insertOne({_id: 1});`);
      const look = `const d = db.getSiblingDB("app"); print(EJSON.stringify({c: d.getCollectionNames().sort(), p: d.people.find().sort({_id: 1}).toArray(), i: d.people.getIndexes(), h: d.runCommand({dbHash: 1}).collections}, {relaxed: false}))`;
      const { built, read } = await roundTrip({ kind: "mongodb", name: "db", database: "app", container: a }, { kind: "mongodb", name: "every", container: a });
      deepEqual(built.entries.map((e) => e.path), ["db/app.archive", "every/all.archive"]);
      await load(b, read("db/app.archive"));
      const want = (await sh(a, look)).out;
      assert(/😀/.test(want) && /9007199254740993/.test(want), want.slice(0, 300));
      equal((await sh(b, look)).out, want);
      equal((await sh(b, 'print(db.getSiblingDB("other").t.countDocuments())')).out.trim(), "0");
      await load(b, read("every/all.archive"), "--nsInclude=other.*");
      equal((await sh(b, 'print(db.getSiblingDB("other").t.countDocuments())')).out.trim(), "1");
      equal((await rejects(drain({ kind: "mongodb", database: "nope", container: a }), /does not exist or is empty/)).code, "DUMP_EMPTY");
      noLeak(await rejects(drain({ kind: "mongodb", container: a, passwordEnv: "HOME" }), /[Aa]uthentication failed/));
      return (await docker(["exec", a, "sh", "-c", "mongod --version | head -1; mongodump --version | head -1"])).out.trim().replace("\n", ", ");
    });
    job(`mongodb, ${image}: a URI and --oplog on a replica set`, async () => {
      const c = await start(`${name}-rs`, image, { APP_URI: "mongodb://127.0.0.1:27017/?replicaSet=rs0" }, "--replSet", "rs0");
      await ready(c, ["mongosh", "--quiet", "--eval", "db.runCommand({ping:1})"]);
      await docker(["exec", c, "mongosh", "--quiet", "--eval", 'rs.initiate({_id:"rs0",members:[{_id:0,host:"127.0.0.1:27017"}]}); while (!db.hello().isWritablePrimary) sleep(100); db.getSiblingDB("app").t.insertOne({_id: 7})']);
      const { read } = await roundTrip({ kind: "mongodb", name: "db", container: c, uriEnv: "APP_URI", oplog: true });
      await docker(["exec", c, "mongosh", "--quiet", "--eval", 'db.getSiblingDB("app").dropDatabase()']);
      await docker(["exec", "-i", c, "mongorestore", "--archive", "--oplogReplay"], { input: read("db/all.archive") });
      equal((await docker(["exec", c, "mongosh", "--quiet", "--eval", 'print(db.getSiblingDB("app").t.findOne()._id)'])).out.trim(), "7");
    });
  }
}

// --- Redis ---

if (wants("redis")) {
  for (const image of IMAGES.redis) {
    const name = image.replace(/[^a-z0-9]+/g, "-");
    const cli = (c, ...args) => docker(["exec", "-i", "-e", "REDISCLI_AUTH", c, "redis-cli", ...args], { env: { REDISCLI_AUTH: password } });
    const keys = async (c) => {
      const lua = "local r = {} for _, k in ipairs(redis.call('keys', '*')) do r[#r+1] = k .. ' ' .. redis.call('type', k).ok .. ' ' .. redis.sha1hex(redis.call('dump', k)) .. ' ' .. redis.call('pexpiretime', k) end table.sort(r) return r";
      return (await cli(c, "--raw", "eval", lua, "0")).out;
    };
    job(`redis, ${image}: dump, load, compare`, async () => {
      // The password reaches the server through its config on standard input's file, not its arguments.
      const env = { REDIS_PASSWORD: password };
      const a = await start(`${name}-a`, image, env, "sh", "-c", 'printf \'requirepass "%s"\\n\' "$(printf %s "$REDIS_PASSWORD" | sed \'s/["\\\\]/\\\\&/g\')" > /tmp/r.conf; exec redis-server /tmp/r.conf');
      await ready(a, ["sh", "-c", 'REDISCLI_AUTH=$REDIS_PASSWORD redis-cli ping | grep -q PONG']);
      const script = "for i = 1, 40000 do redis.call('set', 'n:' .. i, redis.sha1hex(i) .. redis.sha1hex(-i)) end redis.call('rpush', 'list', 'a', 'b\\0c') redis.call('hset', 'h', 'f', '文件') redis.call('zadd', 'z', 1.5, 'm') redis.call('sadd', 's', 1, 2, 3) redis.call('xadd', 'x', '1-1', 'k', 'v') redis.call('set', 'ttl', 1, 'px', 86400000)";
      await cli(a, "eval", script, "0");
      const { built, read } = await roundTrip({ kind: "redis", name: "cache", container: a });
      equal(built.entries[0].path, "cache/dump.rdb");
      const rdb = read("cache/dump.rdb");
      // An empty server that loads the file as it starts.
      const b = `${prefix}-${name}-b`;
      started.push(b);
      await docker(["create", "--name", b, image, "redis-server", "--appendonly", "no"]);
      const file = join(root, "dump.rdb");
      writeFileSync(file, rdb, { mode: 0o644 });
      await docker(["cp", file, `${b}:/data/dump.rdb`]);
      await docker(["start", b]);
      await ready(b, ["redis-cli", "ping"]);
      assert(/RDB looks OK/.test((await docker(["exec", b, "redis-check-rdb", "/data/dump.rdb"])).out), "redis-check-rdb");
      const want = await keys(a);
      equal(want.trim().split("\n").length, 40006);
      equal(await keys(b), want);
      noLeak(await rejects(drain({ kind: "redis", container: a, passwordEnv: "HOME" }), /WRONGPASS|NOAUTH/));
      await rejects(drain({ kind: "redis", container: a, port: 1 }), /refused/);
      const e = await rejects(drain({ kind: "postgres", database: "x", container: a }), /pg_dump is not installed in container .*\. Name the database's own container/);
      equal(e.code, "TOOL_MISSING");
      return (await docker(["exec", a, "redis-server", "--version"])).out.trim();
    });
  }
}

// --- commands in containers, with each kind of sh ---

if (wants("command")) {
  for (const [what, image, entry] of [["busybox sh", IMAGES.redis[0], ["sleep", "600"]], ["bash", IMAGES.mysql[0], ["sleep", "600"]], ["dash", IMAGES.mariadb.at(-1), ["sleep", "600"]]]) {
    job(`command in a container (${what}): stop, SIGKILL and failures leave nothing`, async () => {
      const c = await start(`cmd-${image.replace(/[^a-z0-9]+/g, "-")}`, image, {}, ...entry);
      // Finds the marker in every process's arguments except its own.
      const running = async () => (await docker(["exec", c, "sh", "-c", 'for p in /proc/[0-9]*; do [ "$p" = "/proc/$$" ] || tr "\\0" " " < $p/cmdline 2>/dev/null | grep -c "[s]leep 4242"; done | grep -c 1'], { ok: false })).out.trim();
      const until = async (v) => {
        for (let i = 0; i < 80; i++) {
          const r = await running();
          if (v === "0" ? r === "0" : r !== "0") return;
          await new Promise((r2) => setTimeout(r2, 100));
        }
        throw new Error(`processes: ${await running()}, want ${v}`);
      };
      const source = { container: c, argv: ["sleep", "4242"] };
      const ac = new AbortController();
      const run = rejects(async () => {
        for await (const _ of fb.commandOutput(source, ac.signal));
      }, /was stopped/);
      await until("some");
      ac.abort();
      await run;
      await until("0");

      const lib = fileURLToPath(new URL("../dist/index.mjs", import.meta.url));
      const file = join(root, `client-${c}.mjs`);
      writeFileSync(file, `import { commandOutput } from ${JSON.stringify(lib)};\nfor await (const _ of commandOutput(${JSON.stringify(source)}));`);
      const client = spawn(process.execPath, [file], { stdio: "ignore", detached: true });
      await until("some");
      process.kill(-client.pid, "SIGKILL");
      await until("0");

      const all = async (argv) => {
        let size = 0;
        for await (const b of fb.commandOutput({ container: c, argv })) size += b.length;
        return size;
      };
      equal(await all(["head", "-c", "3000000", "/dev/zero"]), 3000000);
      await rejects(all(["sh", "-c", "echo part; exit 3"]), /exit status 3/);
      await rejects(all(["sh", "-c", "echo part; kill -9 $$"]), /ended by signal 9/);
      await rejects(all(["no-such-program"]), /no-such-program is not installed in container/);
      await rejects(fb.commandOutput({ container: `${prefix}-none`, argv: ["true"] }).next(), /No such container/);
    });
  }
}

let cleaned = false;
async function cleanup() {
  if (cleaned) return;
  cleaned = true;
  if (started.length) await docker(["rm", "-f", "-v", ...started], { ok: false });
}
for (const s of ["SIGINT", "SIGTERM"]) process.on(s, () => void cleanup().then(() => process.exit(130)));
try {
  for (const j of jobs) await j();
} finally {
  await cleanup();
}
const failed = results.filter((r) => !r).length;
console.log(`${failed ? "FAIL" : "PASS"} ${results.length - failed}/${results.length}`);
process.exit(failed ? 1 : 0);
