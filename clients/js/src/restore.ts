// Restoring a snapshot into a folder (docs/protocol.md, section 13): the
// manifest is hostile even after its receipt verifies. Every folder and file
// is created exclusively and never through a symlink; symlinks come last;
// nothing is overwritten, renamed or merged; setuid and setgid are dropped
// unless asked.
import { constants as fsc, promises as fs } from "node:fs";
import { join } from "node:path";
import type { Entry, Manifest } from "./manifest.js";

export interface RestoreOptions {
  /** The destination folder: it must not exist, or be empty. */
  to: string;
  /** Keep setuid and setgid bits (default: drop them). */
  keepSetID?: boolean;
  /** Gets a blob's verified content. */
  blob: (digest: string, size: number) => Promise<Uint8Array>;
  /** Restore only entries under these sources (default: all). */
  sources?: string[];
  log?: (msg: string) => void;
}

export interface RestoreResult {
  files: number;
  dirs: number;
  symlinks: number;
  bytes: number;
  /** Entries not restored, and why (a collision, a name the destination cannot hold, a folder that failed). */
  skipped: { path: string; reason: string }[];
}

/** Error codes that mean one blob is bad or gone, not that the daemon is. */
const DAMAGE = new Set(["DIGEST_INVALID", "SIZE_INVALID", "BLOB_ENCODING_INVALID", "BLOB_UNKNOWN", "BLOB_DAMAGED"]);

const isErr = (e: unknown, code: string) => (e as NodeJS.ErrnoException | undefined)?.code === code;

/**
 * A canonical time as seconds since the epoch, keeping the fraction (a Date
 * would cut it to milliseconds); fs.utimes takes fractional seconds.
 */
function timeOf(mtime: string | undefined): number | undefined {
  if (!mtime) return undefined;
  const m = /^(.*?)(?:\.(\d{1,9}))?Z$/.exec(mtime);
  if (!m) return undefined;
  const ms = Date.parse(m[1] + "Z");
  if (Number.isNaN(ms)) return undefined;
  return ms / 1000 + (m[2] ? Number(m[2].padEnd(9, "0")) / 1e9 : 0);
}

/** Restores the entries of a (validated) manifest under opts.to. */
export async function restoreTree(m: Manifest, opts: RestoreOptions): Promise<RestoreResult> {
  if (process.platform === "win32") throw new Error("restore is not supported on Windows yet: it cannot create files without following symlinks");
  const res: RestoreResult = { files: 0, dirs: 0, symlinks: 0, bytes: 0, skipped: [] };
  try {
    const existing = await fs.readdir(opts.to);
    if (existing.length > 0) throw new Error(`${opts.to} is not empty: restore into a new or empty folder`);
  } catch (e) {
    if (!isErr(e, "ENOENT")) throw e;
    await fs.mkdir(opts.to, { recursive: true, mode: 0o755 });
  }
  const only = opts.sources ? new Set(opts.sources) : undefined;
  const setidMask = opts.keepSetID ? 0o7777 : 0o1777;
  // Folders this restore created (and so may write into), and ones it could not.
  const created = new Set<string>([""]);
  const failed = new Set<string>();
  const dirMeta: { path: string; mode: number; mtime?: number }[] = [];
  const links: Entry[] = [];

  const skip = (path: string, reason: string) => {
    res.skipped.push({ path, reason });
    opts.log?.(`skipped ${path}: ${reason}`);
  };
  const parentOf = (p: string) => (p.includes("/") ? p.slice(0, p.lastIndexOf("/")) : "");
  const failedAncestor = (p: string): string | undefined => {
    for (let q = parentOf(p); q !== ""; q = parentOf(q)) if (failed.has(q)) return q;
    return undefined;
  };
  // Makes the folder rel (and any parents no entry named) exclusively.
  const mkdir = async (rel: string, mode: number): Promise<boolean> => {
    if (created.has(rel)) return true;
    if (failed.has(rel)) return false;
    const parent = parentOf(rel);
    if (!created.has(parent) && !(await mkdir(parent, 0o755))) return false;
    try {
      await fs.mkdir(join(opts.to, ...rel.split("/")), { mode: 0o700 });
      created.add(rel);
      dirMeta.push({ path: rel, mode });
      res.dirs++;
      return true;
    } catch (e) {
      failed.add(rel);
      skip(rel, isErr(e, "EEXIST") ? "a folder or file of that name exists already (names that differ only in case or Unicode form collide here)" : (e as Error).message);
      return false;
    }
  };

  for (const e of m.entries) {
    const src = e.path.split("/", 1)[0]!;
    if (only && !only.has(src)) continue;
    const bad = failedAncestor(e.path);
    if (bad !== undefined) {
      skip(e.path, `its folder ${bad} was not restored`);
      continue;
    }
    if (e.type === "dir") {
      if (await mkdir(e.path, (e.mode ?? 0o755) & setidMask)) {
        const meta = dirMeta.find((d) => d.path === e.path);
        if (meta) {
          meta.mode = (e.mode ?? 0o755) & setidMask;
          const t = timeOf(e.mtime);
          if (t !== undefined) meta.mtime = t;
        }
      }
      continue;
    }
    if (!(await mkdir(parentOf(e.path), 0o755))) {
      skip(e.path, `its folder ${parentOf(e.path)} was not restored`);
      continue;
    }
    if (e.type === "symlink") {
      links.push(e);
      continue;
    }
    if (e.type !== "file") {
      skip(e.path, `unknown entry type ${e.type}`);
      continue;
    }
    const abs = join(opts.to, ...e.path.split("/"));
    let h: fs.FileHandle;
    try {
      h = await fs.open(abs, fsc.O_WRONLY | fsc.O_CREAT | fsc.O_EXCL | (fsc.O_NOFOLLOW ?? 0), 0o600);
    } catch (err) {
      skip(e.path, isErr(err, "EEXIST") ? "a file or folder of that name exists already (names that differ only in case or Unicode form collide here)" : (err as Error).message);
      continue;
    }
    let written = 0;
    try {
      for (const b of e.blobs ?? []) {
        const data = await opts.blob(b.digest, b.size);
        await h.write(data);
        written += data.length;
      }
      await h.chmod((e.mode ?? 0o644) & setidMask);
    } catch (err) {
      // Never leave a partial file. A damaged or missing blob costs this
      // file; anything else (the daemon gone) stops the restore.
      await h.close();
      await fs.rm(abs, { force: true });
      if (DAMAGE.has((err as { code?: string }).code ?? "")) {
        skip(e.path, `not restored: ${(err as Error).message}`);
        continue;
      }
      throw err;
    }
    await h.close();
    res.bytes += written;
    const t = timeOf(e.mtime);
    if (t !== undefined) await fs.utimes(abs, t, t);
    res.files++;
  }

  for (const e of links) {
    const abs = join(opts.to, ...e.path.split("/"));
    try {
      await fs.symlink(e.target!, abs);
      const t = timeOf(e.mtime);
      if (t !== undefined) await fs.lutimes(abs, t, t).catch(() => {});
      res.symlinks++;
    } catch (err) {
      skip(e.path, isErr(err, "EEXIST") ? "a file or folder of that name exists already" : (err as Error).message);
    }
  }

  // Folder modes and times last, deepest first, so writing into them is done.
  dirMeta.sort((a, b) => b.path.split("/").length - a.path.split("/").length);
  for (const d of dirMeta) {
    if (d.path === "") continue;
    const abs = join(opts.to, ...d.path.split("/"));
    await fs.chmod(abs, d.mode);
    if (d.mtime !== undefined) await fs.utimes(abs, d.mtime, d.mtime);
  }
  return res;
}
