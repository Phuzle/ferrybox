// Writes what the daemon (Go) needs to run database dumps itself, on servers
// without Node or bun, from the client's own code: the guard and the dump
// scripts (pull/dumps.json, embedded into ferrybox), and test vectors for the
// parts that Go has to repeat (internal/sync/pull/testdata/dumps.json).
//
// Run it after a change to src/command.ts or src/databases.ts:
//   bun run build && node scripts/gen-dumps.mjs
// test/dumps.test.mjs fails when the files are out of date.
import { readFileSync, writeFileSync } from "node:fs";
import { checkDump, databaseCommand, databaseFilename, GUARD_SCRIPT } from "../dist/index.mjs";

const SCRIPTS = new URL("../pull/dumps.json", import.meta.url);
const VECTORS = new URL("../../../internal/sync/pull/testdata/dumps.json", import.meta.url);

const base = {
  postgres: { kind: "postgres", name: "db", database: "app" },
  mysql: { kind: "mysql", name: "db", database: "app" },
  mongodb: { kind: "mongodb", name: "db" },
  redis: { kind: "redis", name: "db" },
};
const where = { user: "u", host: "h", port: 1234, passwordEnv: "PW" };

function commands() {
  const sources = [
    ...Object.values(base),
    ...Object.values(base).map((s) => ({ ...s, ...where })),
    { ...base.mysql, tool: "mariadb-dump" },
    { ...base.mongodb, database: "app" },
    { ...base.mongodb, uriEnv: "URI", oplog: true },
    { ...base.postgres, database: "it's $(x) é" },
    { ...base.postgres, host: "fd00::5" },
    // Refused, with the reason in databases.ts.
    { kind: "postgres", name: "db" },
    { ...base.postgres, database: "postgres://u:p@h/db" },
    { ...base.postgres, database: "a\nb" },
    { ...base.mysql, user: "backup:s3cret@tcp(10.0.0.5:3306)" },
    { ...base.redis, user: "u:p" },
    { ...base.mongodb, user: "u@h" },
    { ...base.postgres, host: "u:p@h" },
    { ...base.postgres, user: "-x" },
    { ...base.postgres, host: "-x" },
    { ...base.postgres, port: 65536 },
    { ...base.postgres, passwordEnv: "hunter2!" },
    { ...base.mysql, tool: "sh" },
    { ...base.mongodb, uriEnv: "URI", host: "h" },
    { ...base.mongodb, database: "app", oplog: true },
  ];
  return sources.map((source) => {
    try {
      const { argv } = databaseCommand(source);
      return { source, args: argv.slice(4), file: databaseFilename(source) };
    } catch {
      return { source, refused: true };
    }
  });
}

const latin1 = (s) => Buffer.from(s, "latin1");
const pg = (body) => latin1(`--\n-- PostgreSQL database dump\n--\n${body}\n--\n-- PostgreSQL database dump complete\n--\n\n`);
const my = (tool, server, body = "") => latin1(`${tool}\n--\n-- Host: localhost    Database: app\n-- ------------------------------------------------------\n-- Server version\t${server}\n${body}\n-- Dump completed\n`);
const MYSQL84 = "-- MySQL dump 10.13  Distrib 8.4.13, for Linux (x86_64)";
const MYSQL80 = "-- MySQL dump 10.13  Distrib 8.0.40, for Linux (x86_64)";
const MARIA11 = "/*M!999999\\- enable the sandbox mode */ \n-- MariaDB dump 10.19-11.8.10-MariaDB, for debian-linux-gnu (x86_64)";
const u32 = (n) => {
  const b = Buffer.alloc(4);
  b.writeUInt32LE(n);
  return b;
};
const magic = u32(0x8199e26d);
const header = Buffer.concat([u32(8), latin1("abcd")]);
const end = u32(0xffffffff);
const rdb = Buffer.concat([latin1("REDIS0012"), Buffer.alloc(5000, 7), Buffer.from([0xff]), latin1("checksum")]);

const DUMPS = [
  ["postgres", "whole", pg("x")],
  ["postgres", "whole, longer than what is held back", pg("x".repeat(9000))],
  ["postgres", "cut off", pg("x".repeat(9000)).subarray(0, 8000)],
  ["postgres", "empty", Buffer.alloc(0)],
  ["mysql", "whole", my(MYSQL84, "8.4.13")],
  ["mysql", "whole and long", my(MYSQL84, "8.4.13", "é\xff".repeat(4000))],
  ["mysql", "older tool", my(MYSQL80, "8.4.13")],
  ["mysql", "older tool, long", my(MYSQL80, "8.4.13", "x".repeat(9000))],
  ["mysql", "newer tool", my(MYSQL84, "8.0.40")],
  ["mysql", "the other vendor's tool", my(MARIA11, "8.4.13")],
  ["mysql", "MariaDB with an old-style version", my(MARIA11, "5.5.5-11.8.10-MariaDB-ubu2404")],
  ["mysql", "cut off", my(MYSQL84, "8.4.13").subarray(0, 150)],
  ["mongodb", "whole", Buffer.concat([magic, header, latin1("collections"), end])],
  ["mongodb", "no collections", Buffer.concat([magic, header, end])],
  ["mongodb", "not an archive", latin1("hello there")],
  ["mongodb", "cut off", Buffer.concat([magic, header, latin1("collections")])],
  ["redis", "whole", rdb],
  ["redis", "with the end mark of redis-cli", Buffer.concat([rdb, latin1("0123456789abcdef0123456789abcdef01234567")])],
  ["redis", "cut off", rdb.subarray(0, 4000)],
  ["redis", "an error instead", latin1("-ERR no")],
];

async function dumps() {
  const out = [];
  for (const [kind, what, input] of DUMPS) {
    const v = { kind, what, input: input.toString("base64") };
    try {
      const parts = [];
      let warnings = 0;
      for await (const b of checkDump(kind, [input], () => warnings++)) parts.push(b);
      Object.assign(v, { output: Buffer.concat(parts).toString("base64"), warnings });
    } catch (e) {
      v.code = e.code;
    }
    out.push(v);
  }
  return out;
}

const json = (v) => JSON.stringify(v, null, 1) + "\n";

/** The files and what they should hold. */
export async function files() {
  const scripts = Object.fromEntries(Object.entries(base).map(([k, s]) => [k, databaseCommand(s).argv[2]]));
  return [
    [SCRIPTS, json({ guard: GUARD_SCRIPT, scripts })],
    [VECTORS, json({ commands: commands(), dumps: await dumps() })],
  ];
}

export async function outOfDate() {
  return (await files()).filter(([f, want]) => {
    try {
      return readFileSync(f, "utf8") !== want;
    } catch {
      return true;
    }
  }).map(([f]) => f.pathname);
}

if (process.argv[1]?.endsWith("gen-dumps.mjs")) for (const [f, text] of await files()) writeFileSync(f, text);
