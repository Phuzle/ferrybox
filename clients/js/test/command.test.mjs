// Command and database sources, without Docker: real commands, and small
// stand-ins for the dump tools and for docker. The real tools are tested in
// databases.mjs.
import { spawn, spawnSync } from "node:child_process";
import { randomBytes } from "node:crypto";
import { chmodSync, existsSync, readFileSync, readdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import * as fb from "../dist/index.mjs";
import { assert, equal, rejects, test } from "./harness.mjs";
import { tempDir } from "./util.mjs";

const posix = process.platform !== "win32";
const dir = tempDir();
const secret = "pw-" + randomBytes(9).toString("hex");
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const sh = (script, ...args) => ["sh", "-c", script, "sh", ...args];

async function collect(it) {
  const parts = [];
  for await (const b of it) parts.push(Buffer.from(b));
  return Buffer.concat(parts);
}
const alive = (pid) => {
  try {
    process.kill(pid, 0);
    return true;
  } catch {
    return false;
  }
};
async function gone(pid, ms = 9000) {
  for (const end = Date.now() + ms; Date.now() < end; await sleep(50)) if (!alive(pid)) return true;
  return false;
}
async function pidIn(file) {
  for (let i = 0; i < 200; i++, await sleep(25)) if (existsSync(file) && readFileSync(file, "utf8").endsWith("\n")) return Number(readFileSync(file, "utf8"));
  throw new Error(`no pid in ${file}`);
}

/** Runs fn with programs (name: sh script) first on PATH, and extra variables. */
async function withTools(tools, env, fn) {
  const bin = tempDir();
  for (const [name, body] of Object.entries(tools)) {
    writeFileSync(join(bin, name), `#!/bin/sh\n${body}\n`);
    chmodSync(join(bin, name), 0o755);
  }
  const all = { PATH: `${bin}:${process.env.PATH}`, ...env };
  const old = Object.fromEntries(Object.keys(all).map((k) => [k, process.env[k]]));
  Object.assign(process.env, all);
  try {
    return await fn();
  } finally {
    for (const [k, v] of Object.entries(old)) if (v === undefined) delete process.env[k];
      else process.env[k] = v;
  }
}

/** A Ferry whose daemon is away: a good backup ends up pending in the outbox. */
const offline = (name) => new fb.Ferry({ url: "http://127.0.0.1:9", tenant: "acme", token: "t", state: join(dir, name), outbox: join(dir, name, "outbox"), retry: { attempts: 1, baseDelayMs: 1 } });

if (posix) {
  test("command: output arrives byte for byte, arguments are not shell text", async () => {
    const big = randomBytes(6 * 1024 * 1024 + 17);
    writeFileSync(join(dir, "big"), big);
    assert((await collect(fb.commandOutput({ argv: ["cat", join(dir, "big")] }))).equals(big), "6 MiB differ");
    const odd = ["$(id)", "a b", "`x`", "'\"", "-n", "", "*"];
    equal((await collect(fb.commandOutput({ argv: sh('printf "%s|" "$@"', ...odd) }))).toString(), odd.map((o) => o + "|").join(""));
    equal((await collect(fb.commandOutput({ argv: sh('printf "%s" "$PWD $A"'), cwd: dir, env: { A: "b" } }))).toString(), `${dir} b`);
    equal((await collect(fb.commandOutput({ argv: ["true"] }))).length, 0);
  });

  test("command: this client's token is not passed on", async () => {
    await withTools({}, { FERRYBOX_TOKEN: secret }, async () => {
      equal((await collect(fb.commandOutput({ argv: sh('printf %s "${FERRYBOX_TOKEN-none}"') }))).toString(), "none");
    });
  });

  test("command: a failure after output, a signal or a missing program fails the backup and records nothing", async () => {
    const cases = [
      [sh("echo partial; echo why >&2; exit 3"), "COMMAND_FAILED", /failed with exit status 3: why/],
      [sh("echo partial; kill -9 $$"), "COMMAND_FAILED", /ended by signal 9/],
      [sh("echo partial; exec 1>&-; sleep 0.2; exit 1"), "COMMAND_FAILED", /exit status 1/],
      [["ferrybox-no-such-program"], "COMMAND_NOT_FOUND", /ferrybox-no-such-program is not installed here/],
      [sh("exit 127"), "COMMAND_FAILED", /exit status 127/],
    ];
    const f = offline("fail");
    for (const [argv, code, re] of cases) {
      const e = await rejects(f.backup({ job: "j", sources: [{ kind: "command", name: "c", argv }] }), re, argv.join(" "));
      assert(e instanceof fb.CommandError, "a CommandError");
      equal(e.code, code);
    }
    equal((await f.status()).pending.length, 0, "nothing recorded");
    const ok = await f.backup({ job: "j", sources: [{ kind: "command", name: "c", argv: ["echo", "hi"], filename: "hi.txt" }] });
    equal(ok.status, "pending");
    equal(ok.bytes, 3);
    equal((await f.status()).pending.length, 1);
  });

  test("command: stderr in errors is bounded and has no secrets", async () => {
    const script = 'i=0; while [ $i -lt 3000 ]; do echo "noise line $i"; i=$((i+1)); done >&2; echo "key $K, postgres://bob:h@x/y@db/z, password=abc" >&2; exit 1';
    const e = await rejects(collect(fb.commandOutput({ argv: sh(script, "an-argument"), env: { K: secret } })), /exit status 1/);
    assert(e.message.length < 1300, `message has ${e.message.length} characters`);
    assert(e.message.endsWith("key ***, postgres://***@db/z, password=***"), e.message.slice(-120));
    assert(!e.message.includes("an-argument"), "no arguments in errors");
    // This process's own secrets too, as the database variables are.
    await withTools({}, { SOME_PASSWORD: secret }, async () => {
      const e2 = await rejects(collect(fb.commandOutput({ argv: sh('echo "x $SOME_PASSWORD" >&2; exit 1') })), /x \*\*\*/);
      assert(!JSON.stringify({ ...e2, m: e2.message }).includes(secret), "leaked");
    });
    equal(fb.scrub("(using password: YES)"), "(using password: YES)");
  });

  test("command: stopping the backup stops the command, even a quiet one", async () => {
    const f = offline("stop");
    const pidFile = join(dir, "stop.pid");
    const ac = new AbortController();
    const run = f.backup({ job: "j", signal: ac.signal, sources: [{ kind: "command", name: "c", argv: sh('echo $$ > "$1"; echo some; exec sleep 60', pidFile) }] });
    const failed = rejects(run, /was stopped/);
    const pid = await pidIn(pidFile);
    ac.abort();
    equal((await failed).code, "COMMAND_STOPPED");
    assert(!alive(pid), "the command is gone when backup() rejects");
    equal((await f.status()).pending.length, 0);
    await rejects(f.backup({ job: "j", signal: ac.signal, sources: [{ kind: "command", name: "c", argv: ["echo"] }] }), /was stopped/);
  });

  test("command: a reader that stops early stops the command", async () => {
    const pidFile = join(dir, "early.pid");
    for await (const b of fb.commandOutput({ argv: sh('echo $$ > "$1"; while :; do echo y; done', pidFile) })) {
      assert(b.length > 0);
      break;
    }
    assert(!alive(await pidIn(pidFile)), "still running");
  });

  test("command: a client killed with SIGKILL leaves no command behind", async () => {
    const pidFile = join(dir, "kill.pid");
    const lib = fileURLToPath(new URL("../dist/index.mjs", import.meta.url));
    const script = join(dir, "client.mjs");
    writeFileSync(script, `import { commandOutput } from ${JSON.stringify(lib)};
for await (const _ of commandOutput({ argv: ["sh", "-c", 'echo $$ > "$1"; exec sleep 60', "sh", ${JSON.stringify(pidFile)}] }));`);
    const client = spawn(process.execPath, [script], { stdio: "ignore" });
    const pid = await pidIn(pidFile);
    assert(alive(pid));
    client.kill("SIGKILL");
    assert(await gone(pid), "the command outlived its client");
  });

  test("command: in a container, docker gets the values by name and the guard", async () => {
    // Stands in for docker: records its arguments, then runs what follows the container's name.
    const log = join(dir, "docker.args");
    const docker = `printf '%s\\n' "$@" > ${log}; while [ "$1" != web-1 ]; do shift; done; shift; exec "$@"`;
    await withTools({ docker }, {}, async () => {
      equal((await collect(fb.commandOutput({ argv: sh('printf %s "$K"'), container: "web-1", env: { K: secret } }))).toString(), secret);
      const args = readFileSync(log, "utf8");
      assert(args.startsWith("exec\n-i\n-e\nK\nweb-1\nsh\n-c\n"), args.slice(0, 80));
      assert(!args.includes(secret), "a value in docker's arguments");
    });
    for (const container of ["", "-it", "a b", "a;b", "a/b"]) await rejects(collect(fb.commandOutput({ argv: ["true"], container })), /not a container name/);
  });

  test("command: the CLI's flags, with the daemon away", async () => {
    const cli = fileURLToPath(new URL("../dist/cli.mjs", import.meta.url));
    const state = join(dir, "cli");
    const run = (...args) => {
      const env = { ...process.env, FERRYBOX_URL: "http://127.0.0.1:9", FERRYBOX_TENANT: "acme", FERRYBOX_TOKEN: "t", FERRYBOX_STATE: state, FERRYBOX_OUTBOX: join(state, "outbox"), FERRYBOX_CLIENT_RETRY_MS: "1", FERRYBOX_CLIENT_RETRIES: "1" };
      const r = spawnSync(process.execPath, [cli, "backup", "--job", "j", ...args], { env, encoding: "utf8" });
      return { code: r.status, err: r.stderr, pending: existsSync(join(state, "outbox")) ? readdirSync(join(state, "outbox", "v1", "pending"), { recursive: true }).filter((n) => String(n).endsWith(".json")).length : 0 };
    };
    let r = run("--command", "out=n.txt", "--", "sh", "-c", "echo short; exit 4");
    equal(r.code, 1, r.err);
    assert(/sh failed with exit status 4/.test(r.err), r.err);
    equal(r.pending, 0);
    r = run("--command", "out=n.txt", "--", "echo", "--job", "x");
    equal(r.code, 3, r.err); // saved, not sent
    equal(r.pending, 1);
    for (const args of [["--command", "out"], ["--postgres", "db"], ["--folder", `f=${dir}`, "--", "echo"]]) equal(run(...args).code, 2, args.join(" "));
    await withTools({ pg_dump: "echo no such host >&2; exit 1" }, {}, async () => {
      r = run("--postgres", "db=app", "--db-host", "h", "--db-port", "5433");
      equal(r.code, 1);
      assert(/postgres dump here failed: no such host/.test(r.err), r.err);
    });
  });

  // --- presets ---

  const pgDump = (body = "") => `[ "$1" = --no-password ] || exit 9
printf -- '--\\n-- PostgreSQL database dump\\n--\\n-- db=%s user=%s host=%s port=%s pw=%s args=%s\\n' "$PGDATABASE" "\${PGUSER-}" "\${PGHOST-}" "\${PGPORT-}" "\${PGPASSWORD-}" "$*"
${body}
printf -- '\\n--\\n-- PostgreSQL database dump complete\\n--\\n\\n'`;
  const dump = async (s) => (await collect(fb.databaseDump({ name: "db", ...s }))).toString("latin1");

  test("postgres: settings and password go through the environment", async () => {
    await withTools({ pg_dump: pgDump() }, { PGPASSWORD: "", APP_PW: secret }, async () => {
      const out = await dump({ kind: "postgres", database: "my app", host: "db.internal", port: 5433, user: "bob", passwordEnv: "APP_PW" });
      assert(out.includes(`db=my app user=bob host=db.internal port=5433 pw=${secret} args=--no-password --format=plain`), out);
      await rejects(dump({ kind: "postgres", database: "x", passwordEnv: "NOT_SET_HERE" }), /variable NOT_SET_HERE is not set/);
    });
    const file = join(dir, "pw");
    writeFileSync(file, secret + "\n");
    await withTools({ pg_dump: pgDump() }, { PGPASSWORD: "", PGUSER: "", POSTGRES_USER: "owner", POSTGRES_PASSWORD_FILE: file }, async () => {
      const out = await dump({ kind: "postgres", database: "app" });
      assert(out.includes(`user=owner host= port= pw=${secret} `), "the official image's variables, and _FILE");
    });
  });

  test("presets: a dump without its end fails, even when the tool says it worked", async () => {
    await withTools({ pg_dump: pgDump("exit 0") }, {}, async () => {
      equal((await rejects(dump({ kind: "postgres", database: "a" }), /ends too early/)).code, "DUMP_INCOMPLETE");
    });
    for (const [kind, tool] of [["postgres", "pg_dump"], ["mysql", "mysqldump"], ["mongodb", "mongodump"], ["redis", "redis-cli"]]) {
      await withTools({ [tool]: "exit 0" }, {}, async () => {
        equal((await rejects(dump({ kind, database: "a" }), /ends too early/, kind)).code, "DUMP_INCOMPLETE");
      });
    }
  });

  test("presets: a clear message for a missing tool and for one older than the server", async () => {
    // A PATH with nothing on it but sh's own needs, so no real tool is found.
    await withTools({}, {}, async () => {
      const path = process.env.PATH;
      process.env.PATH = "/bin";
      try {
        for (const [kind, tool] of [["postgres", "pg_dump"], ["mysql", "mysqldump or mariadb-dump"], ["mongodb", "mongodump"], ["redis", "redis-cli"]]) {
          const bare = (s) => fb.databaseDump({ name: "db", database: "a", ...s });
          const hidden = { kind, ...(kind === "mysql" ? { tool: "mariadb-dump" } : {}) };
          if (["pg_dump", "mysqldump", "mariadb-dump", "mongodump", "redis-cli"].some((t) => existsSync(join("/bin", t)))) continue; // installed here
          const e = await rejects(collect(bare(hidden)), /is not installed here\. Install the database's client tools/, tool);
          equal(e.code, "TOOL_MISSING");
        }
      } finally {
        process.env.PATH = path;
      }
    });
    await withTools({ pg_dump: 'echo "pg_dump: error: aborting because of server version mismatch\npg_dump: detail: server version: 17.12 (Debian 17.12-1); pg_dump version: 15.20" >&2; exit 1' }, {}, async () => {
      const e = await rejects(dump({ kind: "postgres", database: "a" }), /pg_dump 15\.20 is older than the PostgreSQL server \(17\.12\)/);
      equal(e.code, "TOOL_TOO_OLD");
    });
  });

  const mysqlText = (head, server) => `-- ${head}\n--\n-- Host: localhost    Database: app\n-- ------------------------------------------------------\n-- Server version\t${server}\n\nSELECT 1;\n-- Dump completed\n`;
  async function* once(...parts) {
    for (const p of parts) yield Buffer.from(p);
  }
  const check = async (kind, bytes, warn) => collect(fb.checkDump(kind, once(...bytes), warn));

  test("mysql: tool and server versions are read from the dump", async () => {
    const old = [
      ["MySQL dump 10.13  Distrib 5.7.44, for Linux (x86_64)", "8.0.36"],
      ["MySQL dump 10.13  Distrib 8.0.36, for Linux (x86_64)", "8.4.13"],
      ["MariaDB dump 10.19  Distrib 10.6.12-MariaDB, for debian-linux-gnu (x86_64)", "5.5.5-10.11.6-MariaDB-log"],
      ["MariaDB dump 10.19-11.4.2-MariaDB, for debian-linux-gnu (x86_64)", "11.8.10-MariaDB-ubu2404"],
    ];
    for (const [h, s] of old) equal((await rejects(check("mysql", [mysqlText(h, s)]), /is older than the (MySQL|MariaDB) server/, h)).code, "TOOL_TOO_OLD");
    const fine = [
      ["MySQL dump 10.13  Distrib 8.4.13, for Linux (aarch64)", "8.0.36"],
      ["MariaDB dump 10.20-11.8.10-MariaDB, for debian-linux-gnu (aarch64)", "11.8.10-MariaDB-ubu2404"],
      ["MariaDB dump 10.19  Distrib 10.11.6-MariaDB, for debian-linux-gnu (x86_64)", "5.5.5-10.6.12-MariaDB"],
    ];
    const warnings = [];
    for (const [h, s] of fine) await check("mysql", [mysqlText(h, s)], (w) => warnings.push(w));
    equal(warnings.length, 0);
    await check("mysql", [mysqlText("MariaDB dump 10.19  Distrib 10.6.12-MariaDB, for x (y)", "8.4.13")], (w) => warnings.push(w));
    assert(/MySQL server with MariaDB's dump tool/.test(warnings[0]), warnings[0]);
  });

  test("mysql: which user and password, from the image's variables", async () => {
    const mysqldump = 'printf -- "-- MySQL dump 10.13  Distrib 8.4.0, for x (y)\\n-- pw=%s args=%s\\n-- Dump completed\\n" "${MYSQL_PWD-}" "$*"';
    const clear = Object.fromEntries(["MYSQL_PWD", "MYSQL_ROOT_PASSWORD", "MARIADB_ROOT_PASSWORD", "MYSQL_USER", "MYSQL_PASSWORD", "MARIADB_USER", "MARIADB_PASSWORD", "MYSQL_ALLOW_EMPTY_PASSWORD"].map((k) => [k, ""]));
    const seen = async (env, s = {}) => {
      const out = await withTools({ mysqldump }, { ...clear, ...env }, () => dump({ kind: "mysql", database: "-app", ...s }));
      const m = /pw=(.*?) args=.*?--set-gtid-purged=OFF ?(.*)\n/.exec(out);
      return `${m[1]} ${m[2]}`;
    };
    equal(await seen({}), " -- -app");
    equal(await seen({ MYSQL_ROOT_PASSWORD: "r", MYSQL_USER: "u", MYSQL_PASSWORD: "p" }), "r --user=root -- -app");
    equal(await seen({ MARIADB_USER: "u", MARIADB_PASSWORD: "p" }), "p --user=u -- -app");
    equal(await seen({ MYSQL_ROOT_PASSWORD: "r", MYSQL_USER: "u", MYSQL_PASSWORD: "p" }, { user: "u" }), "p --user=u -- -app");
    equal(await seen({ MYSQL_ROOT_PASSWORD: "r" }, { user: "other" }), " --user=other -- -app", "no wrong password for another user");
    equal(await seen({ MYSQL_PWD: "m", MYSQL_ROOT_PASSWORD: "r" }), "m -- -app", "the tool's own variable wins");
    equal(await seen({ X: "x" }, { passwordEnv: "X", port: 3307 }), "x --host=127.0.0.1 --port=3307 -- -app");
  });

  test("mongodb: the secret goes in on standard input, quoted; an empty dump fails", async () => {
    const mongodump = `case "$*" in *--config=/dev/stdin*) cat > ${join(dir, "mongo.conf")};; esac; echo "$*" > ${join(dir, "mongo.args")}; exit 1`;
    const pw = `it's "$x" \\ #: ${secret}`;
    await withTools({ mongodump }, { MPW: pw, MURI: `mongodb://u:${secret}@h/` }, async () => {
      await rejects(dump({ kind: "mongodb", database: "app", user: "bob", passwordEnv: "MPW" }));
      equal(readFileSync(join(dir, "mongo.conf"), "utf8"), `password: '${pw.replaceAll("'", "''")}'\n`);
      equal(readFileSync(join(dir, "mongo.args"), "utf8"), "--config=/dev/stdin --archive --db=app --username=bob --authenticationDatabase=admin\n");
      await rejects(dump({ kind: "mongodb", uriEnv: "MURI", oplog: true }));
      equal(readFileSync(join(dir, "mongo.conf"), "utf8"), `uri: 'mongodb://u:${secret}@h/'\n`);
      equal(readFileSync(join(dir, "mongo.args"), "utf8"), "--config=/dev/stdin --archive --oplog\n");
    });
    const header = Buffer.from("6de29981" + "05000000" + "00" + "ffffffff", "hex");
    equal((await rejects(check("mongodb", [header]), /does not exist or is empty/)).code, "DUMP_EMPTY");
  });

  test("redis: the end marker redis-cli adds on stdout is cut off", async () => {
    const rdb = Buffer.concat([Buffer.from("REDIS0012"), randomBytes(9000), Buffer.from([0xff]), randomBytes(8)]);
    const mark = randomBytes(20).toString("hex");
    assert((await check("redis", [rdb, mark.slice(0, 7), mark.slice(7)])).equals(rdb), "with a marker");
    assert((await check("redis", [rdb])).equals(rdb), "without one");
    const cut = Buffer.concat([Buffer.from("REDIS0012"), Buffer.alloc(9000)]);
    await rejects(check("redis", [cut]), /ends too early/);
    await rejects(check("redis", ["ERR something"]), /ends too early/);
  });

  test("presets: wrong options are refused without repeating a pasted secret", async () => {
    const url = `postgres://u:${secret}@h/db`;
    for (const s of [
      { kind: "postgres", database: url },
      { kind: "postgres" },
      { kind: "mysql", database: "a", host: url },
      { kind: "mysql", database: "a", user: "--defaults-file=x" },
      { kind: "mysql", database: "a", user: `backup:${secret}@tcp(10.0.0.5:3306)` },
      { kind: "redis", user: `u:${secret}` },
      { kind: "mongodb", user: `${secret}@h` },
      { kind: "postgres", database: "a", host: `u:${secret}@h` },
      { kind: "redis", passwordEnv: `${secret}!` },
      { kind: "redis", port: 0 },
      { kind: "mongodb", uriEnv: url },
      { kind: "mongodb", uriEnv: "U", user: "x" },
      { kind: "mongodb", oplog: true, database: "a" },
    ]) {
      const e = await rejects(offline("bad").backup({ job: "j", sources: [{ name: "db", ...s }] }), /source db: /, JSON.stringify(s));
      assert(!e.message.includes(secret), "leaked");
    }
  });

  test("presets: the command holds no secret, and the manifest only the kind and the file name", async () => {
    await withTools({ pg_dump: pgDump().replace("pw=%s", "pw=").replace('"${PGPASSWORD-}" ', "") }, { APP_PW: secret }, async () => {
      const src = { kind: "postgres", name: "db", database: "app", user: "bob", host: "db.internal", passwordEnv: "APP_PW" };
      assert(!JSON.stringify(fb.guardedArgv(fb.databaseCommand(src))).includes(secret));
      const f = offline("manifest");
      const r = await f.backup({ job: "j", sources: [src] });
      equal(r.status, "pending", r.error);
      const o = await fb.Outbox.open(f.outboxDir);
      const [rec] = await o.pending();
      const m = await o.manifest(rec.manifest, rec.size);
      equal(JSON.stringify(m.sources), '[{"kind":"postgres","name":"db"}]');
      equal(m.entries[0].path, "db/app.sql");
      const text = fb.canonical(m).toString();
      for (const s of [secret, "APP_PW", "db.internal", "bob"]) assert(!text.includes(s), `${s} in the manifest`);
    });
  });
}
