// Getting an app's data back: which backup, and how to load a restored
// database. Pure helpers for pages/sync-restore.tsx and the task page.

import { shellWord } from "@/lib/program"
import { visibleText } from "@/lib/untrusted"
import type { Snapshot } from "@/lib/sync"

// lastGoodBefore is the newest undamaged backup taken at or before moment;
// list is newest first.
export function lastGoodBefore<T extends Pick<Snapshot, "committed" | "damaged">>(list: T[], moment: number): T | undefined {
  return list.find((s) => !s.damaged && Date.parse(s.committed) <= moment)
}

// localInput is a time as a datetime-local field wants it, in this
// browser's time zone.
export const localInput = (at: number) => new Date(at - new Date(at).getTimezoneOffset() * 60_000).toISOString().slice(0, 16)

// loadSteps are the commands that load a restored dump into a new, empty
// database (docs/site/sync/databases.md), or open a SQLite file. The names came out
// of a backup: they are quoted, and one with a character that cannot be
// seen gets no command at all.
export function loadSteps(kind: string, folder: string, path: string): string[] {
  const full = `${folder.replace(/\/+$/, "")}/${path}`
  if (visibleText(full) !== full) return []
  const file = shellWord(full)
  const [, base, ext] = /([^/]*)\.([a-z]+)$/.exec(path) ?? []
  const db = base && /^[a-z_][a-z0-9_]{0,50}$/i.test(base) ? `${base}_restored` : "restored"
  if (kind === "sqlite") return [`sqlite3 ${file} .tables`]
  if (kind === "postgres" && ext === "sql") return [`createdb ${db}`, `psql -X -v ON_ERROR_STOP=1 -1 -d ${db} -f ${file}`]
  if (kind === "mysql" && ext === "sql") return [`mysql -e 'CREATE DATABASE ${db}'`, `mysql ${db} < ${file}`]
  if (kind === "mongodb" && ext === "archive" && db !== "restored") return [`mongorestore ${shellWord(`--archive=${full}`)} --nsFrom='${base}.*' --nsTo='${db}.*'`]
  return []
}
