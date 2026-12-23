// A consistent copy of a live SQLite database, through its backup API: the
// runtime's node:sqlite when it has backup(), else the app's own
// better-sqlite3, else the sqlite3 command-line tool.
import { execFile } from "node:child_process";
import { createRequire } from "node:module";
import { basename, dirname, join, resolve } from "node:path";

export type SqliteMethod = "node:sqlite" | "better-sqlite3" | "sqlite3-cli";

interface NodeSqlite {
  DatabaseSync: new (path: string, opts?: Record<string, unknown>) => { close(): void };
  backup?: (db: unknown, path: string) => Promise<unknown>;
}

interface BetterSqlite {
  new (path: string, opts?: Record<string, unknown>): { backup(dest: string): Promise<unknown>; close(): void };
}

/**
 * Copies the database at src to dest (which must not exist) with a backup
 * API, so the copy is consistent while the app writes. appDir is where the
 * app's node_modules are, to find better-sqlite3; default the current folder,
 * null to not look for it.
 * Aborting signal kills the command-line tool. Returns the method used; throws, listing what it tried, if none works.
 */
export async function backupSqlite(src: string, dest: string, appDir: string | null = process.cwd(), signal?: AbortSignal): Promise<SqliteMethod> {
  const abs = resolve(src);
  const tried: string[] = [];

  let mod: NodeSqlite | undefined;
  try {
    mod = (await import("node:sqlite" as string)) as NodeSqlite;
  } catch (e) {
    tried.push(`node:sqlite: ${(e as Error).message}`);
  }
  if (mod && typeof mod.backup === "function") {
    const db = new mod.DatabaseSync(abs, { readOnly: true });
    try {
      await mod.backup(db, dest);
      return "node:sqlite";
    } finally {
      db.close();
    }
  } else if (mod) {
    tried.push("node:sqlite: this runtime has no backup()");
  }

  let Better: BetterSqlite | undefined;
  if (appDir !== null) try {
    Better = createRequire(join(resolve(appDir), "noop.js"))("better-sqlite3") as BetterSqlite;
  } catch (e) {
    tried.push(`better-sqlite3: ${(e as Error).message.split("\n")[0]}`);
  }
  if (Better) {
    const db = new Better(abs, { readonly: true, fileMustExist: true });
    try {
      await db.backup(dest);
      return "better-sqlite3";
    } finally {
      db.close();
    }
  }

  // The CLI runs in dest's folder and gets a bare file name, so no path
  // needs quoting in its dot-command.
  try {
    await new Promise<void>((ok, fail) => {
      execFile("sqlite3", ["-readonly", abs, `.backup main ${basename(dest)}`], { cwd: dirname(dest), timeout: 60 * 60_000, ...(signal ? { signal } : {}) }, (err, _out, stderr) => {
        if (err) fail(new Error(stderr.trim() || err.message));
        else ok();
      });
    });
    return "sqlite3-cli";
  } catch (e) {
    tried.push(`sqlite3: ${(e as Error).message}`);
  }
  throw new Error(`cannot back up SQLite database ${abs}: no backup API worked (${tried.join("; ")})`);
}
