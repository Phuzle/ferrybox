// The logic and the example data of the proposed features (T-94). Nothing
// here asks the daemon: none of these features exists. The names, sizes and
// times are made up.

export const minute = 60_000
export const hour = 60 * minute
export const day = 24 * hour
const MB = 1e6
const GB = 1e9

// ---- storage

export type Point = { at: number; bytes: number }

// The forecast needs a week of points: with fewer, one large backup would
// decide it.
export const forecastDays = 7

export type Forecast = { state: "unknown" } | { state: "steady" } | { state: "full"; perDay: number; days: number }

// forecast is when free bytes are used up, from the growth of the last 30
// points (one a day), by least squares.
export function forecast(points: Point[], free: number): Forecast {
  if (points.length < forecastDays) return { state: "unknown" }
  const last = points.slice(-30)
  const n = last.length
  const x = last.map((p) => (p.at - last[0].at) / day)
  const mx = x.reduce((a, b) => a + b, 0) / n
  const my = last.reduce((a, p) => a + p.bytes, 0) / n
  const over = last.reduce((a, p, i) => a + (x[i] - mx) * (p.bytes - my), 0)
  const under = x.reduce((a, v) => a + (v - mx) ** 2, 0)
  const perDay = under ? over / under : 0
  // Less than 1 MB a day is noise.
  if (perDay < MB) return { state: "steady" }
  return { state: "full", perDay, days: Math.max(0, free) / perDay }
}

// spanWords is a long time in round words: "about 7 months".
export function spanWords(days: number): string {
  if (days < 1) return "less than a day"
  const of = (n: number, one: string) => `about ${n} ${one}${n === 1 ? "" : "s"}`
  if (days < 14) return of(Math.round(days), "day")
  if (days < 60) return of(Math.round(days / 7), "week")
  if (days < 720) return of(Math.round(days / 30.4), "month")
  return "more than 2 years"
}

export type AppStorage = { app: string; points: Point[]; bytes: number; month: number; keepDays: number; keepBytes: { days: number; bytes: number }[] }

// series grows from `from` to `to` over n days, with a small daily wave so
// that it reads as measured.
function series(now: number, n: number, from: number, to: number, wave: number): Point[] {
  return Array.from({ length: n }, (_, i) => {
    const t = n === 1 ? 1 : i / (n - 1)
    const bump = i === n - 1 ? 0 : Math.sin(i * 1.7) * wave
    return { at: now - (n - 1 - i) * day, bytes: Math.round(from + (to - from) * t + bump) }
  })
}

export type Storage = { free: number; floor: number; disk: number; total: Point[]; apps: AppStorage[] }

// The sizes at the end are what the mock API says of the same apps (a test
// holds them together), so that every page has the same total.
export function exampleStorage(now: number): Storage {
  const app = (name: string, from: number, to: number, wave: number, keepDays: number): AppStorage => {
    const points = series(now, 90, from, to, wave)
    const month = to - points[points.length - 31].bytes
    const perDay = Math.max(0, to - from) / 90
    return {
      app: name,
      points,
      bytes: to,
      month,
      keepDays,
      keepBytes: [7, 30, 90, 365].map((days) => ({ days, bytes: Math.round(to + (days - keepDays) * perDay * 0.8) })).map((k) => ({ ...k, bytes: Math.max(Math.round(to * 0.4), k.bytes) })),
    }
  }
  const apps = [
    app("photos", 222.4 * GB, 239_590 * MB, 0.3 * GB, 30),
    app("shop", 7.1 * GB, 11_481.6 * MB, 0.06 * GB, 30),
    app("mailbox", 3.3 * GB, 4_238 * MB, 0.02 * GB, 30),
    app("wiki", 0.61 * GB, 702 * MB, 0.004 * GB, 30),
    app("notes", 0.271 * GB, 278.2 * MB, 0.001 * GB, 30),
    app("old-blog", 158.6 * MB, 158.6 * MB, 0, 30),
    app("shop-staging", 117 * MB, 124.02 * MB, 0.5 * MB, 30),
  ]
  const total = apps[0].points.map((p, i) => ({ at: p.at, bytes: apps.reduce((n, a) => n + a.points[i].bytes, 0) }))
  return { free: 52 * GB, floor: 5 * GB, disk: 494 * GB, total, apps }
}

// ---- the timeline

export type EventKind = "backup" | "tunnel" | "host" | "sign-in" | "key" | "change"
export type Result = "ok" | "failed" | "info"
export type TimelineEvent = {
  id: string
  at: number
  kind: EventKind
  result: Result
  // object is what it happened to: "shop/database", "web-prod".
  object: string
  text: string
  detail?: string
}
export type FoldedEvent = TimelineEvent & { times: number; first: number }

export const kindLabels: Record<EventKind, string> = { backup: "Backups", tunnel: "Tunnels", host: "Servers", "sign-in": "Sign-ins", key: "Keys", change: "Changes" }
export const eventKinds = Object.keys(kindLabels) as EventKind[]

// fold joins repeats: the same thing with the same object, next to each
// other and less than an hour apart. events are newest first.
export function fold(events: TimelineEvent[]): FoldedEvent[] {
  const out: FoldedEvent[] = []
  for (const e of events) {
    const last = out[out.length - 1]
    if (last && last.kind === e.kind && last.object === e.object && last.text === e.text && last.first - e.at < hour) {
      last.times++
      last.first = e.at
    } else out.push({ ...e, times: 1, first: e.at })
  }
  return out
}

export type TimelineFilter = { kinds: EventKind[]; failed: boolean; query: string }

export function filterEvents(events: TimelineEvent[], f: TimelineFilter): TimelineEvent[] {
  const words = f.query.toLowerCase().split(/\s+/).filter(Boolean)
  return events.filter(
    (e) => (!f.kinds.length || f.kinds.includes(e.kind)) && (!f.failed || e.result === "failed") && words.every((w) => `${e.object} ${e.text} ${e.detail ?? ""}`.toLowerCase().includes(w))
  )
}

// byDay groups events under "Today", "Yesterday" or the date, in this
// machine's time zone.
export function byDay<T extends { at: number }>(events: T[], now: number): { label: string; events: T[] }[] {
  const start = new Date(now)
  start.setHours(0, 0, 0, 0)
  const yesterday = new Date(start)
  yesterday.setDate(start.getDate() - 1)
  const out: { label: string; events: T[] }[] = []
  for (const e of events) {
    const label = e.at >= start.getTime() ? "Today" : e.at >= yesterday.getTime() ? "Yesterday" : new Date(e.at).toLocaleDateString("en-GB", { weekday: "long", day: "numeric", month: "long" })
    const last = out[out.length - 1]
    if (last?.label === label) last.events.push(e)
    else out.push({ label, events: [e] })
  }
  return out
}

export function exampleEvents(now: number): TimelineEvent[] {
  const e = (ago: number, kind: EventKind, result: Result, object: string, text: string, detail?: string) => ({ at: now - ago, kind, result, object, text, detail })
  const list = [
    e(25 * minute, "host", "failed", "staging", "Server went down", "Connection refused on port 2222"),
    e(2 * hour, "sign-in", "failed", "sandbox", "AWS sign-in ended"),
    e(3 * hour, "backup", "ok", "shop/database", "Backed up", "412 MB, 1.9 MB new"),
    e(3 * hour + 8 * minute, "key", "ok", "deploy-ed25519", "Key installed on mail"),
    e(5 * hour, "tunnel", "ok", "orders-db", "Tunnel connected", "Port 15432 on this Mac"),
    ...[4, 11, 19, 26, 38, 52].map((m) => e(5 * hour + m * minute, "tunnel", "failed", "orders-db", "Tunnel dropped", "Connection reset by the server")),
    e(6 * hour, "host", "ok", "homelab", "Server is back up", "It was down for 40 minutes"),
    e(6 * hour + 40 * minute, "host", "failed", "homelab", "Server went down", "No route to host"),
    e(7 * hour + 20 * minute, "sign-in", "ok", "work", "Signed in to AWS"),
    e(9 * hour, "backup", "failed", "shop-staging/database", "Backup failed", "Connection refused on staging"),
    e(day + 2 * hour, "change", "info", "shop/database", "Now kept for 30 days", "It was 14 days"),
    e(day + 9 * hour, "backup", "ok", "shop/uploads", "Backed up", "8.4 GB, 58 MB new"),
    e(2 * day + 3 * hour, "change", "info", "~/.aws/config", "Added 3 profiles", "Can be undone in the config history"),
    e(2 * day + 8 * hour, "backup", "ok", "wiki/nightly", "Backed up", "540 MB, 2 MB new"),
    e(3 * day + 2 * hour, "backup", "ok", "photos/library", "Test restore passed", "albums.sqlite: 3 tables, 48,210 photos"),
    e(3 * day + 5 * hour - 9 * minute, "host", "ok", "web-prod", "Server is back up", "It was down for 9 minutes"),
    e(3 * day + 5 * hour, "host", "failed", "web-prod", "Server went down", "Connection timed out"),
    e(3 * day + 8 * hour, "change", "info", "ferrybox", "Updated to v0.3.0"),
  ]
  return list.map((x, i) => ({ ...x, id: `e${i}` }))
}

// ---- a backup set up here and approved in the terminal

export type SourceKind = "folder" | "sqlite" | "postgres" | "mysql"
export const sourceLabels: Record<SourceKind, { label: string; what: string; example: string }> = {
  folder: { label: "Folder", what: "Path", example: "/app/uploads" },
  sqlite: { label: "SQLite file", what: "Path", example: "/app/data/shop.db" },
  postgres: { label: "PostgreSQL", what: "Database", example: "shop" },
  mysql: { label: "MySQL or MariaDB", what: "Database", example: "shop" },
}
export type Source = { id: number; kind: SourceKind; what: string }
export type Draft = { host: string; app: string; container: string; sources: Source[]; every: "day" | "week" | "6h"; at: string; keepDays: string }

export type DraftProblems = { app?: string; container?: string; at?: string; keepDays?: string; sources: Record<number, string> }

export function draftProblems(d: Draft): DraftProblems {
  const p: DraftProblems = { sources: {} }
  if (!d.app) p.app = "Give it a name."
  else if (!/^[a-z0-9][a-z0-9-]{0,62}$/.test(d.app)) p.app = "Lower-case letters, digits and dashes."
  if (!/^[a-zA-Z0-9][\w.-]*$/.test(d.container)) p.container = "The container's name on that server."
  if (d.every !== "6h" && !/^([01]\d|2[0-3]):[0-5]\d$/.test(d.at)) p.at = "A time such as 03:00."
  if (!/^\d+$/.test(d.keepDays) || Number(d.keepDays) < 1 || Number(d.keepDays) > 3650) p.keepDays = "1 to 3650 days."
  for (const s of d.sources) {
    const file = s.kind === "folder" || s.kind === "sqlite"
    if (!s.what.trim()) p.sources[s.id] = file ? "Where it is on the server." : "The database's name."
    else if (file && !s.what.startsWith("/")) p.sources[s.id] = "A full path, from /."
  }
  return p
}

export const hasProblems = (p: DraftProblems) => !!(p.app || p.container || p.at || p.keepDays || Object.keys(p.sources).length)

export function whenText(d: Pick<Draft, "every" | "at">): string {
  return d.every === "6h" ? "Every 6 hours" : d.every === "day" ? `Every day at ${d.at}` : `Every Sunday at ${d.at}`
}

// draftSummary is what the terminal prints before it asks. The page shows
// the same lines, so that the two can be compared.
export function draftSummary(d: Draft): { label: string; value: string }[] {
  return [
    { label: "Server", value: `${d.host}, container ${d.container}` },
    ...d.sources.map((s) => ({ label: "Reads", value: `${sourceLabels[s.kind].label} ${s.what.trim()}` })),
    { label: "Runs", value: whenText(d) },
    { label: "Keeps", value: `${d.keepDays} days` },
  ]
}

// ---- backups to go back to

export type TestState = "passed" | "failed" | "none"
export type Backup = { id: string; at: number; bytes: number; damaged: boolean; test: TestState }

export type RestoreApp = {
  app: string
  job: string
  /** What can be taken out of a backup on its own. */
  parts: { id: string; label: string; what: string; share: number; load?: string }[]
  backups: Backup[]
}

export const restoreFolder = (app: string, at: number) => {
  const d = new Date(at)
  const two = (n: number) => String(n).padStart(2, "0")
  return `~/Restored/${app}-${d.getFullYear()}-${two(d.getMonth() + 1)}-${two(d.getDate())}-${two(d.getHours())}${two(d.getMinutes())}`
}

export function exampleBackups(now: number): Backup[] {
  return Array.from({ length: 28 }, (_, i) => ({ id: `b${i}`, at: now - 3 * hour - i * 6 * hour, bytes: Math.round((412 - i * 1.1) * MB), damaged: i === 5, test: "none" }))
}

export function exampleRestores(now: number): RestoreApp[] {
  return [
    {
      app: "shop",
      job: "database",
      parts: [
        { id: "main", label: "PostgreSQL shop", what: "main/shop.dump", share: 0.966, load: "createdb shop_restored && pg_restore --dbname shop_restored main/shop.dump" },
        { id: "cache", label: "Redis cache", what: "cache/dump.rdb", share: 0.034 },
      ],
      backups: exampleBackups(now),
    },
    {
      app: "photos",
      job: "library",
      parts: [
        { id: "library", label: "Photos folder", what: "library/", share: 0.9997 },
        { id: "albums", label: "SQLite file", what: "library/albums.sqlite", share: 0.0003 },
      ],
      // The same runs as the tests' example: the newest and the third passed,
      // the second failed.
      backups: Array.from({ length: 9 }, (_, i) => ({
        id: `p${i}`,
        at: now - 74 * hour - i * 7 * day,
        bytes: Math.round((184_300 - i * 1_260) * MB),
        damaged: false,
        test: i === 0 || i === 2 ? "passed" : i === 1 ? "failed" : "none",
      })),
    },
  ]
}

// backupBefore is the newest undamaged backup made before a moment, to go
// back to: "the shop broke at noon". backups are newest first.
export const backupBefore = (backups: Backup[], at: number) => backups.find((b) => b.at <= at && !b.damaged)

// ---- test restores

export type TestStep = { title: string; detail: string; result: "ok" | "failed" }
export type RestoreTest = { id: string; at: number; took: number; passed: boolean; summary: string; steps: TestStep[]; tables: { name: string; rows: number; before: number }[] }

// Steps in words, in the order they run: "Test now" plays them.
export const testSteps = ["Restore to a private folder", "Open the database", "Check its structure", "Compare with the last test", "Delete the copy"]

export function exampleTests(now: number): RestoreTest[] {
  const good = (id: string, ago: number, photos: number, before: number): RestoreTest => ({
    id,
    at: now - ago,
    took: 38,
    passed: true,
    summary: `Opened, 3 tables, ${photos.toLocaleString("en-GB")} photos`,
    steps: [
      { title: testSteps[0], detail: "albums.sqlite, 61 MB", result: "ok" },
      { title: testSteps[1], detail: "Read-only, in a process of its own", result: "ok" },
      { title: testSteps[2], detail: "No errors found", result: "ok" },
      { title: testSteps[3], detail: "No table shrank by more than half", result: "ok" },
      { title: testSteps[4], detail: "61 MB freed", result: "ok" },
    ],
    tables: [
      { name: "photos", rows: photos, before },
      { name: "albums", rows: 318, before: 311 },
      { name: "people", rows: 96, before: 96 },
    ],
  })
  const bad = good("t2", 10 * day + 2 * hour, 0, 47_798)
  return [
    // It compares with the last test that passed.
    good("t1", 3 * day + 2 * hour, 48_210, 47_798),
    {
      ...bad,
      passed: false,
      summary: "Opened, but the photos table is empty",
      steps: bad.steps.map((s, i) => (i === 3 ? { ...s, detail: "photos has 0 rows; it had 47,798", result: "failed" as const } : s)),
    },
    good("t3", 17 * day + 2 * hour, 47_798, 47_390),
  ]
}
