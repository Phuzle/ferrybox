// Database presets: each runs the engine's own dump tool, on this machine or
// inside a container, and checks the dump it streams. docs/site/sync/databases.md is the
// user's side: what each needs, and how to load a dump back.
import { CommandError, commandOutput, validEnvName, type Command } from "./command.js";

export type DatabaseKind = "postgres" | "mysql" | "mongodb" | "redis";

export const DATABASE_KINDS: readonly DatabaseKind[] = ["postgres", "mysql", "mongodb", "redis"];

export const isDatabaseKind = (k: string): k is DatabaseKind => (DATABASE_KINDS as readonly string[]).includes(k);

/** What every database preset takes. Passwords are never given here: only the name of the variable that holds one. */
export interface DatabaseOptions {
  /** Run the dump tool inside this container; default on this machine. */
  container?: string;
  /** The server, as seen from where the tool runs; default the tool's own (usually a local socket). */
  host?: string;
  port?: number;
  /** Default: the variables the engine's official image uses, then the tool's own default. */
  user?: string;
  /**
   * The environment variable that holds the password, where the tool runs. If
   * it is empty, <name>_FILE may name a file with the password. Default: the
   * tool's own variable, then those of the engine's official image.
   */
  passwordEnv?: string;
  /** The file's name in the snapshot. */
  filename?: string;
}

/** PostgreSQL through pg_dump, as SQL: <name>/<database>.sql. */
export interface PostgresSource extends DatabaseOptions {
  kind: "postgres";
  name: string;
  database: string;
}

/** MySQL or MariaDB through mysqldump or mariadb-dump, as SQL: <name>/<database>.sql. */
export interface MysqlSource extends DatabaseOptions {
  kind: "mysql";
  name: string;
  database: string;
  /** Default: mysqldump, else mariadb-dump, whichever is installed. */
  tool?: "mysqldump" | "mariadb-dump";
}

/** MongoDB through mongodump --archive: <name>/<database>.archive, or all.archive. */
export interface MongodbSource extends DatabaseOptions {
  kind: "mongodb";
  name: string;
  /** Default: every database. */
  database?: string;
  /** The environment variable that holds a mongodb:// URI, instead of host, port, user and passwordEnv. */
  uriEnv?: string;
  /** Also record writes made during the dump, for one point in time. Needs a replica set, and every database. */
  oplog?: boolean;
}

/** Redis through redis-cli --rdb: <name>/dump.rdb, the whole server. */
export interface RedisSource extends DatabaseOptions {
  kind: "redis";
  name: string;
}

export type DatabaseSource = PostgresSource | MysqlSource | MongodbSource | RedisSource;

// The scripts run with the tool's settings as $1, $2…, never pasted into the
// text. Secrets are read from the environment there and handed on through the
// environment or standard input, never as arguments.
//
// val NAME sets $v to the variable NAME, else to the content of the file that
// NAME_FILE names (Docker secrets). password NAME does so and insists.
const PRELUDE = `fail() { echo "ferrybox: $1" >&2; exit 1; }
missing() { echo "ferrybox: tool missing" >&2; exit 127; }
has() { command -v "$1" >/dev/null 2>&1; }
val() {
  eval "v=\\\${$1-}"
  [ -z "$v" ] || return 0
  eval "f=\\\${$1_FILE-}"
  [ -z "$f" ] || v=$(cat "$f") || fail "cannot read the file $1_FILE names"
}
first() { for n in "$@"; do val "$n"; [ -z "$v" ] || return 0; done; }
password() { val "$1"; [ -n "$v" ] || fail "the environment variable $1 is not set where the dump runs"; }
`;

/** $1 database, $2 user, $3 host, $4 port, $5 password variable. */
const POSTGRES = `${PRELUDE}has pg_dump || missing
export PGDATABASE="$1"
if [ -n "$2" ]; then PGUSER=$2; fi
if [ -z "\${PGUSER-}" ]; then
  first POSTGRES_USER POSTGRESQL_USERNAME
  if [ -n "$v" ]; then PGUSER=$v; elif [ "$(id -u)" = 0 ]; then PGUSER=postgres; fi
fi
if [ -n "\${PGUSER-}" ]; then export PGUSER; fi
if [ -n "$3" ]; then export PGHOST="$3"; fi
if [ -n "$4" ]; then export PGPORT="$4"; fi
if [ -n "$5" ]; then password "$5"; else first PGPASSWORD POSTGRES_PASSWORD POSTGRESQL_PASSWORD; fi
if [ -n "$v" ]; then export PGPASSWORD="$v"; fi
exec pg_dump --no-password --format=plain`;

/** $1 database, $2 user, $3 host, $4 port, $5 password variable, $6 tool. */
const MYSQL = `${PRELUDE}db=$1 user=$2 host=$3 port=$4 tool=$6
if [ -n "$tool" ]; then has "$tool" || missing
elif has mysqldump; then tool=mysqldump
elif has mariadb-dump; then tool=mariadb-dump
else missing; fi
if [ -n "$5" ]; then password "$5"; pw=$v
else
  first MYSQL_USER MARIADB_USER; app=$v
  first MYSQL_ROOT_PASSWORD MARIADB_ROOT_PASSWORD; root=$v
  first MYSQL_PASSWORD MARIADB_PASSWORD; pw=$v
  if [ -z "$user" ] && [ -z "\${MYSQL_PWD-}" ]; then
    if [ -n "$root" ] || [ -n "\${MYSQL_ALLOW_EMPTY_PASSWORD-}\${MARIADB_ALLOW_EMPTY_ROOT_PASSWORD-}" ]; then user=root
    elif [ -n "$pw" ]; then user=$app; fi
  fi
  if [ -n "\${MYSQL_PWD-}" ]; then pw=$MYSQL_PWD
  elif [ "$user" = root ]; then pw=$root
  elif [ -z "$user" ] || [ "$user" != "$app" ]; then pw=; fi
fi
if [ -n "$pw" ]; then export MYSQL_PWD="$pw"; fi
if [ -n "$port" ] && [ -z "$host" ]; then host=127.0.0.1; fi
set -- --single-transaction --quick --routines --triggers --events --hex-blob --no-tablespaces \\
  --default-character-set=utf8mb4 --comments --skip-dump-date
case $("$tool" --version) in *MariaDB*) ;; *) set -- "$@" --set-gtid-purged=OFF ;; esac
if [ -n "$user" ]; then set -- "$@" "--user=$user"; fi
if [ -n "$host" ]; then set -- "$@" "--host=$host"; fi
if [ -n "$port" ]; then set -- "$@" "--port=$port"; fi
exec "$tool" "$@" -- "$db"`;

/** $1 database, $2 user, $3 host, $4 port, $5 password variable, $6 URI variable, $7 oplog. */
const MONGODB = `${PRELUDE}has mongodump || missing
db=$1 user=$2 host=$3 port=$4 pwenv=$5 uri=$6 oplog=$7
quoted() { printf %s "$v" | sed "s/'/''/g"; }
set -- --archive
if [ -n "$db" ]; then set -- "$@" "--db=$db"; fi
if [ -n "$oplog" ]; then set -- "$@" --oplog; fi
if [ -n "$uri" ]; then
  password "$uri"; key=uri
else
  if [ -n "$host" ]; then set -- "$@" "--host=$host"; fi
  if [ -n "$port" ]; then set -- "$@" "--port=$port"; fi
  if [ -z "$user" ]; then first MONGO_INITDB_ROOT_USERNAME; user=$v; fi
  key=
  if [ -n "$user" ]; then
    if [ -n "$pwenv" ]; then password "$pwenv"; else password MONGO_INITDB_ROOT_PASSWORD; fi
    key=password
    set -- "$@" "--username=$user" --authenticationDatabase=admin
  elif [ -n "$pwenv" ]; then fail "a password needs a user"; fi
fi
[ -n "$key" ] || exec mongodump "$@"
secret=$(quoted)
exec mongodump --config=/dev/stdin "$@" <<EOF
$key: '$secret'
EOF`;

/** $1 user, $2 host, $3 port, $4 password variable. */
const REDIS = `${PRELUDE}has redis-cli || missing
user=$1 host=$2 port=$3
if [ -n "$4" ]; then password "$4"; else first REDISCLI_AUTH REDIS_PASSWORD; fi
if [ -n "$v" ]; then export REDISCLI_AUTH="$v"; fi
set --
if [ -n "$user" ]; then set -- "$@" --user "$user"; fi
if [ -n "$host" ]; then set -- "$@" -h "$host"; fi
if [ -n "$port" ]; then set -- "$@" -p "$port"; fi
exec redis-cli "$@" --rdb -`;

function checkOptions(s: DatabaseSource): void {
  // These values end up in messages, arguments or the manifest, and a pasted
  // URL holds a password: say which option is wrong, never its value.
  const bad = (what: string, why: string): never => {
    throw new Error(`source ${s.name}: ${what} ${why}`);
  };
  const database = "database" in s ? s.database : undefined;
  if ((s.kind === "postgres" || s.kind === "mysql") && !database) bad("database", "is missing: name the database to dump");
  for (const [what, v] of Object.entries({ database, user: s.user, host: s.host })) {
    if (v === undefined) continue;
    if (typeof v !== "string" || v === "" || /[\0\r\n]/.test(v)) bad(what, "is empty or has characters it cannot have");
    if (v.includes("://") || /\bpassword\s*=/i.test(v)) bad(what, "looks like a connection string; give the plain name, and the password through an environment variable");
  }
  if (s.user !== undefined && /[:@]/.test(s.user)) bad("user", "cannot have a : or @; give the plain name, and the password through an environment variable");
  if (s.host?.includes("@")) bad("host", "cannot have an @; give the plain name or address, and the user and password on their own");
  if (s.host?.startsWith("-") || s.user?.startsWith("-")) bad("host or user", "cannot start with a dash");
  if (s.port !== undefined && !(Number.isInteger(s.port) && s.port > 0 && s.port < 65536)) bad("port", "is not a port number");
  const uriEnv = s.kind === "mongodb" ? s.uriEnv : undefined;
  for (const [what, v] of Object.entries({ passwordEnv: s.passwordEnv, uriEnv })) {
    if (v !== undefined && !validEnvName(v)) bad(what, "must be the name of an environment variable, not a password or a URL");
  }
  if (s.kind === "mysql" && s.tool !== undefined && s.tool !== "mysqldump" && s.tool !== "mariadb-dump") bad("tool", "must be mysqldump or mariadb-dump");
  if (s.kind === "mongodb") {
    if (uriEnv && (s.host || s.port || s.user || s.passwordEnv)) bad("uriEnv", "replaces host, port, user and passwordEnv; give one or the other");
    if (s.oplog && database) bad("oplog", "works only for every database at once: leave database out");
  }
}

/** The dump's file name in the snapshot (docs/protocol.md, section 5.2). */
export function databaseFilename(s: DatabaseSource): string {
  checkOptions(s); // first: the name below is made from the database's, and shown in errors
  if (s.filename !== undefined) return s.filename;
  switch (s.kind) {
    case "postgres":
    case "mysql":
      return `${s.database}.sql`;
    case "mongodb":
      return `${s.database ?? "all"}.archive`;
    case "redis":
      return "dump.rdb";
  }
}

/** The command a preset runs, before the guard. Its arguments hold no secret. */
export function databaseCommand(s: DatabaseSource): Command {
  checkOptions(s);
  const port = s.port === undefined ? "" : String(s.port);
  const [user, host, pw] = [s.user ?? "", s.host ?? "", s.passwordEnv ?? ""];
  let script: string;
  let args: string[];
  switch (s.kind) {
    case "postgres":
      [script, args] = [POSTGRES, [s.database, user, host, port, pw]];
      break;
    case "mysql":
      [script, args] = [MYSQL, [s.database, user, host, port, pw, s.tool ?? ""]];
      break;
    case "mongodb":
      [script, args] = [MONGODB, [s.database ?? "", user, host, port, pw, s.uriEnv ?? "", s.oplog ? "1" : ""]];
      break;
    case "redis":
      [script, args] = [REDIS, [user, host, port, pw]];
      break;
  }
  return { argv: ["sh", "-c", script, "ferrybox-dump", ...args], ...(s.container !== undefined ? { container: s.container } : {}) };
}

const TOOLS: Record<DatabaseKind, string> = { postgres: "pg_dump", mysql: "mysqldump or mariadb-dump", mongodb: "mongodump", redis: "redis-cli" };

const older = (tool: string, toolVersion: string, server: string, serverVersion: string) =>
  new CommandError(
    `${tool} ${toolVersion} is older than the ${server} server (${serverVersion}), so its dump could be wrong or incomplete. ` +
      `Use a ${tool} of the server's version or newer: run the preset inside the database's own container, or update the client tools`,
    "TOOL_TOO_OLD",
  );

/** Turns a failed preset's error into one that names the fix. */
function explain(s: DatabaseSource, e: CommandError): CommandError {
  const where = s.container === undefined ? "here" : `in container ${s.container}`;
  const tool = (s.kind === "mysql" && s.tool) || TOOLS[s.kind];
  if (e.exitCode === 127 && e.stderr.includes("ferrybox: tool missing")) {
    const fix = s.container === undefined ? "Install the database's client tools, or name the container the database runs in" : "Name the database's own container, or one that has the client tools";
    return new CommandError(`${tool} is not installed ${where}. ${fix}`, "TOOL_MISSING", 127, e.stderr);
  }
  const pg = s.kind === "postgres" && /server version: (\S+?);? (?:.*?)pg_dump version: (\S+)/s.exec(e.stderr);
  if (pg) return older("pg_dump", pg[2]!, "PostgreSQL", pg[1]!);
  if (e.code !== "COMMAND_FAILED") return e;
  let hint = "";
  if (s.kind === "mysql" && /column_statistics/i.test(e.stderr)) hint = " (this is MySQL's mysqldump against a MariaDB or older MySQL server: use the server's own dump tool)";
  if (s.kind === "redis" && /NOAUTH/.test(e.stderr)) hint = " (the server wants a password: set REDISCLI_AUTH where the dump runs, or passwordEnv)";
  return new CommandError(`${s.kind} dump ${where} failed: ${e.stderr || e.message}${hint}`, e.code, e.exitCode, e.stderr);
}

/** Bytes held back until the dump is known to be whole. */
const HOLD = 4096;

const incomplete = (kind: string) => new CommandError(`the ${kind} dump ends too early, although the tool reported success; nothing was backed up`, "DUMP_INCOMPLETE");

/** The first bytes: refuses a tool older than the server where the dump names both. */
function checkHead(kind: DatabaseKind, head: Buffer, warn: (msg: string) => void): void {
  if (kind === "mysql") {
    const text = head.toString("latin1");
    const tool = /^-- (?:MySQL|MariaDB) dump [\d.]+(?:-|\s+Distrib )(\d+)\.(\d+)[^\n]*/m.exec(text);
    const server = /^-- Server version\s+(?:5\.5\.5-)?(\d+)\.(\d+)[^\n]*/m.exec(text);
    if (!tool || !server) return;
    const toolMaria = /MariaDB/.test(tool[0]);
    const serverMaria = /MariaDB/i.test(server[0]);
    if (toolMaria !== serverMaria) {
      warn(`dumped a ${serverMaria ? "MariaDB" : "MySQL"} server with ${toolMaria ? "MariaDB" : "MySQL"}'s dump tool; use the server's own tool to be sure it loads back`);
    } else if (Number(tool[1]) < Number(server[1]) || (tool[1] === server[1] && Number(tool[2]) < Number(server[2]))) {
      throw older(toolMaria ? "mariadb-dump" : "mysqldump", `${tool[1]}.${tool[2]}`, serverMaria ? "MariaDB" : "MySQL", `${server[1]}.${server[2]}`);
    }
  }
  if (kind === "redis" && head.toString("latin1", 0, 5) !== "REDIS") throw incomplete(kind);
  if (kind === "mongodb" && head.length >= 8) {
    // The magic number, one BSON header, then a document per collection, or
    // the terminator at once: mongodump exits 0 for a database that is not there.
    if (head.readUInt32LE(0) !== 0x8199e26d) throw incomplete(kind);
    const next = 4 + head.readInt32LE(4);
    if (next + 4 <= head.length && head.readUInt32LE(next) === 0xffffffff) {
      throw new CommandError("the mongodb dump holds no collections: the database does not exist or is empty", "DUMP_EMPTY");
    }
  }
}

/** The last bytes: returns those that belong to the dump, or throws if it has no proper end. */
function checkTail(kind: DatabaseKind, tail: Buffer): Buffer {
  const n = tail.length;
  switch (kind) {
    case "postgres":
      if (!tail.includes("\n-- PostgreSQL database dump complete\n")) throw incomplete(kind);
      return tail;
    case "mysql":
      if (!/\n-- Dump completed[^\n]*\n$/.test(tail.toString("latin1"))) throw incomplete(kind);
      return tail;
    case "mongodb":
      if (n < 4 || tail.readUInt32LE(n - 4) !== 0xffffffff) throw incomplete(kind);
      return tail;
    case "redis":
      // An RDB file ends with 0xFF and an 8-byte checksum. Writing to stdout,
      // redis-cli adds the 40 hex digits the server marks the end with.
      if (n >= 49 && tail[n - 49] === 0xff && /^[0-9a-f]{40}$/.test(tail.toString("latin1", n - 40))) return tail.subarray(0, n - 40);
      if (n < 9 || tail[n - 9] !== 0xff) throw incomplete(kind);
      return tail;
  }
}

/** Passes a dump through and checks its start and end. It must be a dump whose tool exited with status 0. */
export async function* checkDump(kind: DatabaseKind, dump: AsyncIterable<Uint8Array>, warn: (msg: string) => void = () => {}): AsyncGenerator<Uint8Array> {
  let held: Buffer = Buffer.alloc(0);
  let started = false;
  for await (const b of dump) {
    held = Buffer.concat([held, b]);
    if (held.length <= HOLD) continue;
    if (!started) checkHead(kind, held, warn);
    started = true;
    yield held.subarray(0, held.length - HOLD);
    held = held.subarray(held.length - HOLD);
  }
  if (!started) checkHead(kind, held, warn);
  yield checkTail(kind, held);
}

/** Runs a preset and yields its dump. Throws unless the whole dump arrived. */
export async function* databaseDump(s: DatabaseSource, opts: { signal?: AbortSignal; warn?: (msg: string) => void } = {}): AsyncGenerator<Uint8Array> {
  try {
    yield* checkDump(s.kind, commandOutput(databaseCommand(s), opts.signal), opts.warn);
  } catch (e) {
    throw e instanceof CommandError ? explain(s, e) : e;
  }
}

/** One line on how to load a restored dump into an empty database, for a source kind that is a dump. */
export function loadHint(kind: string): string | undefined {
  switch (kind) {
    case "postgres":
      return "createdb NEW, then: psql -X -v ON_ERROR_STOP=1 -1 -d NEW -f FILE";
    case "mysql":
      return "create an empty database NEW, then: mysql NEW < FILE (MariaDB: mariadb NEW < FILE)";
    case "mongodb":
      return "mongorestore --archive=FILE (add --oplogReplay for a dump made with oplog)";
    case "redis":
      return "stop Redis, copy FILE to dump.rdb in its data folder, start it with appendonly off";
    default:
      return undefined;
  }
}
