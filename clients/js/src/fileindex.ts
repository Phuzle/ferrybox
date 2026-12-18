// The client's file index (docs/protocol.md, section 11, informative): from
// a file's identity (source, path, size, mtime, ctime, inode, device) to its
// blob list, so unchanged files are not read again. Private to this client;
// updated only from snapshots whose receipt verified; dropped when the chunker
// changes. The client still asks blobs/missing before reusing an entry.
import { randomBytes } from "node:crypto";
import { promises as fs } from "node:fs";
import { join } from "node:path";
import { CHUNKER_ID } from "./chunker.js";
import type { BlobRef } from "./manifest.js";

/** What identifies an unchanged file, as fs.stat(…, { bigint: true }) gives it. */
export interface FileStamp {
  size: string;
  mtimeNs: string;
  ctimeNs: string;
  ino: string;
  dev: string;
}

export interface IndexEntry extends FileStamp {
  blobs: BlobRef[];
}

export function stampOf(st: { size: bigint; mtimeNs: bigint; ctimeNs: bigint; ino: bigint; dev: bigint }): FileStamp {
  return { size: String(st.size), mtimeNs: String(st.mtimeNs), ctimeNs: String(st.ctimeNs), ino: String(st.ino), dev: String(st.dev) };
}

export const sameStamp = (a: FileStamp, b: FileStamp) =>
  a.size === b.size && a.mtimeNs === b.mtimeNs && a.ctimeNs === b.ctimeNs && a.ino === b.ino && a.dev === b.dev;

/** The index of one tenant's job. Keys are "<source>\0<path in the source>". */
export class FileIndex {
  constructor(
    readonly path: string,
    readonly files: Map<string, IndexEntry> = new Map(),
  ) {}

  static pathFor(stateDir: string, tenant: string, job: string): string {
    return join(stateDir, "index", tenant, `${job}.json`);
  }

  /** Loads an index; an unreadable one, or one of another chunker, is empty. */
  static async load(path: string): Promise<FileIndex> {
    try {
      const v = JSON.parse(await fs.readFile(path, "utf8")) as { chunker?: string; files?: Record<string, IndexEntry> };
      if (v.chunker !== CHUNKER_ID || !v.files) return new FileIndex(path);
      return new FileIndex(path, new Map(Object.entries(v.files)));
    } catch {
      return new FileIndex(path);
    }
  }

  static key(source: string, rel: string): string {
    return `${source}\0${rel}`;
  }

  /** Writes the index atomically. */
  async save(): Promise<void> {
    const dir = join(this.path, "..");
    await fs.mkdir(dir, { recursive: true, mode: 0o700 });
    const tmp = join(dir, `.${randomBytes(6).toString("hex")}.tmp`);
    await fs.writeFile(tmp, JSON.stringify({ chunker: CHUNKER_ID, files: Object.fromEntries(this.files) }), { mode: 0o600 });
    await fs.rename(tmp, this.path);
  }
}
