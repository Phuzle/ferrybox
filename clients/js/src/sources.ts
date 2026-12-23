// Sources (docs/protocol.md, section 5.2): what a backup reads, cut into blobs
// that go to the outbox before anything is sent (section 11).
import { createReadStream, promises as fs } from "node:fs";
import { basename, join, resolve } from "node:path";
import { chunkStream } from "./chunker.js";
import { commandOutput, type Command } from "./command.js";
import { databaseDump, databaseFilename, isDatabaseKind, type DatabaseSource } from "./databases.js";
import { FileIndex, sameStamp, stampOf, type IndexEntry } from "./fileindex.js";
import { PATH_MAX_BYTES, SEGMENT_MAX_BYTES, type BlobRef, type Entry } from "./manifest.js";
import type { BlobSink as Outbox } from "./outbox.js";
import { digest, formatTimeNs, utf8Length, validSourceName } from "./protocol.js";
import { backupSqlite, type SqliteMethod } from "./sqlite.js";

/** A folder: its tree, file by file, unchanged files reused from the index. */
export interface FolderSource {
  kind: "folder";
  name: string;
  path: string;
  /** Leave out a path (relative to the folder, "/"-separated); a left-out folder's contents are not read. */
  exclude?: (rel: string, isDir: boolean) => boolean;
}

/** One file, stored as <name>/<its base name>. */
export interface FileSource {
  kind: "file";
  name: string;
  path: string;
}

/** A live SQLite database, copied with a backup API, stored as <name>/<its base name>. */
export interface SqliteSource {
  kind: "sqlite";
  name: string;
  path: string;
  /** Where the app's node_modules are, to find better-sqlite3; default the current folder, null to not use it. */
  appDir?: string | null;
}

/** A byte stream (default: process.stdin), stored as <name>/<filename> (default "stdin"). */
export interface StreamSource {
  kind: "stdin";
  name: string;
  stream?: AsyncIterable<Uint8Array | string>;
  filename?: string;
}

/**
 * A command's standard output, stored as <name>/<filename> (default "stdout").
 * The backup fails unless the command exits with status 0.
 */
export interface CommandSource extends Command {
  kind: "command";
  name: string;
  filename?: string;
}

export type Source = FolderSource | FileSource | SqliteSource | StreamSource | CommandSource | DatabaseSource;

export interface Warning {
  path: string;
  message: string;
}

/** What building a snapshot gave: its entries, and what to remember once it commits. */
export interface Built {
  sources: { name: string; kind: string }[];
  entries: Entry[];
  warnings: Warning[];
  /** Index entries for every file read or reused, to save once the receipt verifies. */
  index: Map<string, IndexEntry>;
  /** Sources with files reused from the index (see PendingRecord.reread). */
  reread: Record<string, { kind: string; path: string }>;
  stats: { filesRead: number; filesReused: number; bytesRead: number; sqlite?: SqliteMethod };
}

export interface BuildOptions {
  outbox: Outbox;
  /** The job's index, from its last verified snapshot; none means read everything. */
  index?: FileIndex;
  /**
   * Asks the daemon which blobs it lacks, before reusing index entries. If it
   * throws (offline), nothing is reused.
   */
  missing?: (digests: string[]) => Promise<string[]>;
  log?: (msg: string) => void;
  /** Aborting it stops the build, and any command it runs, with an error. */
  signal?: AbortSignal;
}

const fatal = new TextDecoder("utf-8", { fatal: true, ignoreBOM: true });

/** Chunks a stream into the outbox; returns its blob list and size. */
export async function chunkToOutbox(outbox: Outbox, stream: AsyncIterable<Uint8Array | string>, signal?: AbortSignal): Promise<{ blobs: BlobRef[]; size: number }> {
  const blobs: BlobRef[] = [];
  let size = 0;
  for await (const c of chunkStream(stream)) {
    signal?.throwIfAborted();
    outbox.checkLock();
    const d = digest(c);
    await outbox.writeBlob(c, d);
    blobs.push({ digest: d, size: c.length });
    size += c.length;
  }
  return { blobs, size };
}

/** Checks the file name of a source that is one stream. */
function segment(fname: string, source: string): string {
  if (fname === "" || fname.includes("/") || fname.includes("\0") || fname === "." || fname === ".." || utf8Length(fname) > SEGMENT_MAX_BYTES) {
    throw new Error(`file name ${JSON.stringify(fname)} for source ${source} is not a single path segment`);
  }
  return fname;
}

const modeOf = (mode: bigint) => Number(mode & 0o7777n);

interface FileItem {
  source: string;
  rel: string;
  abs: string;
  entry: Entry;
  stamp: ReturnType<typeof stampOf>;
}

/** Reads every source into entries, writing their blobs to the outbox. */
export async function buildSnapshot(sources: Source[], opts: BuildOptions): Promise<Built> {
  const names = new Set<string>();
  for (const s of sources) {
    if (!validSourceName(s.name)) throw new Error(`source name ${JSON.stringify(s.name)}: use a-z, 0-9, ".", "_" and "-", starting with a letter or digit`);
    if (names.has(s.name)) throw new Error(`two sources named ${s.name}`);
    names.add(s.name);
  }
  const built: Built = {
    sources: sources.map((s) => ({ name: s.name, kind: s.kind })),
    entries: [],
    warnings: [],
    index: new Map(),
    reread: {},
    stats: { filesRead: 0, filesReused: 0, bytesRead: 0 },
  };
  const files: FileItem[] = [];

  for (const s of sources) {
    switch (s.kind) {
      case "folder":
        await walkFolder(s, built, files);
        break;
      case "file": {
        const abs = resolve(s.path);
        const st = await fs.stat(abs, { bigint: true });
        if (!st.isFile()) throw new Error(`${s.path} is not a file`);
        const fname = basename(abs);
        const entry: Entry = { path: `${s.name}/${fname}`, type: "file", mode: modeOf(st.mode) };
        const mtime = formatTimeNs(st.mtimeNs);
        if (mtime) entry.mtime = mtime;
        built.entries.push(entry);
        files.push({ source: s.name, rel: fname, abs, entry, stamp: stampOf(st) });
        break;
      }
      case "sqlite": {
        const tmp = opts.outbox.tmpPath(".sqlite");
        try {
          built.stats.sqlite = await backupSqlite(s.path, tmp, s.appDir, opts.signal);
          opts.log?.(`${s.name}: copied ${s.path} with ${built.stats.sqlite}`);
          const { blobs, size } = await chunkToOutbox(opts.outbox, createReadStream(tmp, { highWaterMark: 1 << 20 }), opts.signal);
          built.entries.push({ path: `${s.name}/${basename(resolve(s.path))}`, type: "file", size, blobs });
          built.stats.bytesRead += size;
        } finally {
          await fs.rm(tmp, { force: true });
        }
        break;
      }
      case "stdin": {
        const fname = segment(s.filename ?? "stdin", s.name);
        const { blobs, size } = await chunkToOutbox(opts.outbox, s.stream ?? process.stdin, opts.signal);
        built.entries.push({ path: `${s.name}/${fname}`, type: "file", size, blobs });
        built.stats.bytesRead += size;
        break;
      }
      case "command":
      case "postgres":
      case "mysql":
      case "mongodb":
      case "redis": {
        const path = `${s.name}/${segment(s.kind === "command" ? (s.filename ?? "stdout") : databaseFilename(s), s.name)}`;
        const output = isDatabaseKind(s.kind)
          ? databaseDump(s as DatabaseSource, { signal: opts.signal, warn: (message) => built.warnings.push({ path, message }) })
          : commandOutput(s as CommandSource, opts.signal);
        const { blobs, size } = await chunkToOutbox(opts.outbox, output, opts.signal);
        built.entries.push({ path, type: "file", size, blobs });
        built.stats.bytesRead += size;
        break;
      }
      default:
        throw new Error(`unknown source kind ${JSON.stringify((s as { kind: unknown }).kind)}`);
    }
  }

  // Files whose index entry still matches may be reused, if the daemon still
  // has their blobs. Everything else is read.
  const reuse = new Map<FileItem, IndexEntry>();
  if (opts.index && opts.missing) {
    for (const f of files) {
      const ie = opts.index.files.get(FileIndex.key(f.source, f.rel));
      if (ie && sameStamp(ie, f.stamp)) reuse.set(f, ie);
    }
    if (reuse.size > 0) {
      try {
        const all = [...new Set([...reuse.values()].flatMap((e) => e.blobs.map((b) => b.digest)))];
        const missing = new Set(await opts.missing(all));
        for (const [f, ie] of reuse) if (ie.blobs.some((b) => missing.has(b.digest))) reuse.delete(f);
      } catch (e) {
        opts.log?.(`cannot ask the daemon about unchanged files (${(e as Error).message}); reading them all`);
        reuse.clear();
      }
    }
  }
  for (const f of files) {
    const ie = reuse.get(f);
    if (ie) {
      f.entry.size = Number(ie.size);
      f.entry.blobs = ie.blobs;
      built.stats.filesReused++;
      const src = sources.find((s) => s.name === f.source)!;
      built.reread[f.source] = { kind: src.kind, path: resolve((src as FolderSource | FileSource).path) };
    } else {
      try {
        const { blobs, size } = await chunkToOutbox(opts.outbox, createReadStream(f.abs, { highWaterMark: 1 << 20 }), opts.signal);
        f.entry.size = size;
        f.entry.blobs = blobs;
        built.stats.filesRead++;
        built.stats.bytesRead += size;
      } catch (e) {
        const code = (e as NodeJS.ErrnoException).code;
        if (code !== "EACCES" && code !== "ENOENT" && code !== "EPERM" && code !== "EISDIR") throw e;
        built.warnings.push({ path: f.entry.path, message: `not backed up: ${(e as Error).message}` });
        built.entries.splice(built.entries.indexOf(f.entry), 1);
        continue;
      }
    }
    built.index.set(FileIndex.key(f.source, f.rel), { ...f.stamp, size: String(f.entry.size), blobs: f.entry.blobs! });
  }
  return built;
}

async function walkFolder(s: FolderSource, built: Built, files: FileItem[]): Promise<void> {
  const root = resolve(s.path);
  const st = await fs.stat(root, { bigint: true });
  if (!st.isDirectory()) throw new Error(`${s.path} is not a folder`);
  const rootEntry: Entry = { path: s.name, type: "dir", mode: modeOf(st.mode) };
  const rm = formatTimeNs(st.mtimeNs);
  if (rm) rootEntry.mtime = rm;
  built.entries.push(rootEntry);

  const walk = async (dir: string, rel: string): Promise<void> => {
    // Names as bytes, to find ones that are not UTF-8. Not withFileTypes:
    // bun ignores it with encoding "buffer", and every entry gets lstat anyway.
    let ents: Buffer[];
    try {
      ents = await fs.readdir(dir, { encoding: "buffer" });
    } catch (e) {
      built.warnings.push({ path: `${s.name}${rel ? "/" + rel : ""}`, message: `folder not read: ${(e as Error).message}` });
      return;
    }
    for (const raw of ents) {
      let name: string;
      try {
        name = fatal.decode(raw);
      } catch {
        built.warnings.push({ path: `${s.name}/${rel ? rel + "/" : ""}${raw.toString("latin1")}`, message: "skipped: the name is not valid UTF-8" });
        continue;
      }
      if (name === "" || name === "." || name === ".." || name.includes("/")) continue;
      const r = rel ? `${rel}/${name}` : name;
      const path = `${s.name}/${r}`;
      if (utf8Length(name) > SEGMENT_MAX_BYTES || utf8Length(path) > PATH_MAX_BYTES || name.includes("\0")) {
        built.warnings.push({ path, message: "skipped: the name or path is too long" });
        continue;
      }
      const abs = join(dir, name);
      let lst;
      try {
        lst = await fs.lstat(abs, { bigint: true });
      } catch (e) {
        built.warnings.push({ path, message: `skipped: ${(e as Error).message}` });
        continue;
      }
      if (s.exclude?.(r, lst.isDirectory())) continue;
      const mtime = formatTimeNs(lst.mtimeNs);
      if (lst.isDirectory()) {
        const e: Entry = { path, type: "dir", mode: modeOf(lst.mode) };
        if (mtime) e.mtime = mtime;
        built.entries.push(e);
        await walk(abs, r);
      } else if (lst.isFile()) {
        const e: Entry = { path, type: "file", mode: modeOf(lst.mode) };
        if (mtime) e.mtime = mtime;
        built.entries.push(e);
        files.push({ source: s.name, rel: r, abs, entry: e, stamp: stampOf(lst) });
      } else if (lst.isSymbolicLink()) {
        let target: string;
        try {
          target = fatal.decode(await fs.readlink(abs, { encoding: "buffer" }));
        } catch (e) {
          built.warnings.push({ path, message: `skipped: ${(e as Error).message ?? "the link target is not valid UTF-8"}` });
          continue;
        }
        if (target === "" || utf8Length(target) > PATH_MAX_BYTES || target.includes("\0")) {
          built.warnings.push({ path, message: "skipped: the link target is empty or too long" });
          continue;
        }
        const e: Entry = { path, type: "symlink", target };
        if (mtime) e.mtime = mtime;
        built.entries.push(e);
      } else {
        built.warnings.push({ path, message: "skipped: not a file, folder or symlink (socket, FIFO or device)" });
      }
    }
  };
  await walk(root, "");
}
