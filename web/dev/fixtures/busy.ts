// busy: one person's machine with everything in use and a history of 90
// days; many: the same with 40 hosts; nohistory: the same on a daemon that has
// no history routes yet. Every name, address and account is made up
// (addresses from the documentation ranges).

import type { HostStatus, Notification } from "../../src/lib/api"
import type { RestoreTest } from "../../src/lib/restore-tests"
import { spanWords } from "../../src/lib/history"
import { uneven, type MockPast, type MockSpan, type MockState } from "../history"
import { ended, newTest, waiting, type MockTests } from "../restore-tests"
import base, { keyList } from "./default"
import { pullJob, push, run, schedule, snapshot, tagOf, type Leaf, type MockPull, type MockRun, type MockSync } from "./sync-data"
import { day, hour, iso, min, type Fixture, type FixtureFn } from "./types"

const MB = 1_000_000
const sizeText = (n: number) => (n >= 1000 * MB ? `${(n / 1000 / MB).toFixed(1)} GB` : `${(n / MB).toFixed(n < 10 * MB ? 1 : 0)} MB`)

const ours = { source: "ferrybox" as const, file: "/Users/you/.ssh/ferrybox/config", port: 22 }
const deployKey = ["/Users/you/.ssh/ferrybox/pubkeys/5e1f0a2b3c4d.pub"]

function hosts(now: number): HostStatus[] {
  const up = (ms: number) => ({ state: "up" as const, latency_ms: ms, checked_at: iso(now - 20_000) })
  const refused = "dial tcp 198.51.100.7:2222: connect: connection refused"
  return [
    { ...ours, name: "web-prod", line: 1, hostname: "203.0.113.10", user: "deploy", identity_files: deployKey, group: "production", health: up(38), login_check: { result: "ok", duration_ms: 412, checked_at: iso(now - 3 * hour) } },
    { ...ours, name: "db-prod", line: 7, hostname: "10.0.4.12", user: "ubuntu", identity_files: deployKey, proxy_jump: "web-prod", group: "production", container: "postgres", health: { state: "unknown", via: "web-prod", jump: up(38) } },
    { ...ours, name: "mail", line: 14, hostname: "203.0.113.25", user: "deploy", identity_files: deployKey, group: "production", health: { state: "slow", latency_ms: 1840, checked_at: iso(now - 20_000) } },
    { ...ours, name: "staging", line: 20, hostname: "staging.example.com", user: "deploy", port: 2222, identity_files: deployKey, group: "staging", health: { state: "down", checked_at: iso(now - 45_000), error: refused } },
    { ...ours, name: "homelab", line: 27, hostname: "192.0.2.20", user: "you", identity_files: ["/Users/you/.ssh/id_ed25519_sk.pub"], group: "home", health: { state: "up", checked_at: iso(now - 20_000) } },
    { name: "pi", source: "config", file: "/Users/you/.ssh/config", line: 12, hostname: "raspberrypi.local", user: "pi", port: 22, group: "home", health: { state: "unknown" } },
    { name: "github.com", source: "config", file: "/Users/you/.ssh/config", line: 3, hostname: "github.com", user: "git", port: 22, identity_files: ["/Users/you/.ssh/id_ed25519"], health: up(112) },
  ]
}

// spans reads "state until this long ago" pairs, oldest first; the last
// goes on.
function spans(now: number, start: number, parts: [MockState, number?][]): MockSpan[] {
  let from = now - start
  return parts.map(([state, ago]) => {
    const s: MockSpan = { from, state, ...(ago !== undefined && { to: now - ago }) }
    if (ago !== undefined) from = now - ago
    return s
  })
}

// grown is one app's stored bytes a day, with a small wave so that it reads
// as measured. The last is what the app holds now.
const grown = (now: number, app: string, from: number, to: number, wave: number, n = 90) => ({
  app,
  points: Array.from({ length: n }, (_, i) => ({ at: now - (n - 1 - i) * day, bytes: Math.round(from + ((to - from) * i) / (n - 1) + (i === n - 1 ? 0 : Math.sin(i * 1.7) * wave)) })),
})

function history(now: number, sync: MockSync): MockPast {
  const since = now - 90 * day
  const old = 90 * day
  const night = (n: number) => now - lastAt(now, 3) + n * day
  const hosts: MockPast["hosts"] = {
    "web-prod": { ms: 38, seed: 1, spans: spans(now, old, [["up", 3 * day + 5 * hour], ["down", 3 * day + 5 * hour - 9 * min], ["up"]]) },
    // db-prod is behind web-prod: ferrybox does not check it by itself, so it
    // has no history.
    mail: { ms: 44, slowMs: 1840, seed: 3, spans: spans(now, old, [["up", 4 * day], ["slow", 4 * day - 2 * hour], ["up", 2 * hour + 10 * min], ["slow"]]) },
    // It restarts at 03:00, which is when its backup runs.
    staging: { ms: 52, seed: 4, spans: spans(now, old, [["up", night(2) + 10 * min], ["down", night(2) - 20 * min], ["up", night(1) + 10 * min], ["down", night(1) - 20 * min], ["up", night(0) + 10 * min], ["down", night(0) - 20 * min], ["up", 25 * min], ["down"]]) },
    homelab: { ms: 0.3, seed: 5, spans: spans(now, 20 * day, [["up", 6 * hour + 40 * min], ["down", 6 * hour], ["up"]]) },
    "github.com": { ms: 112, seed: 7, spans: spans(now, old, [["up"]]) },
  }
  const drops = [4, 11, 19, 26, 38, 52].map((m) => now - 5 * hour - m * min)
  const open = (from: number, to?: number, ended?: "dropped" | "stopped" | "lost") => ({ from: now - from, ...(to !== undefined && { to: now - to, ended }) })
  const tunnels: MockPast["tunnels"] = [
    { id: 1, name: "orders-db", spans: [{ from: now - 5 * hour }, ...drops.map((to, i) => ({ from: (drops[i + 1] ?? to - 12 * hour) + min, to, ended: "dropped" as const }))] },
    { id: 3, name: "analytics", spans: [open(7 * hour)] },
    { id: 4, name: "homelab:3000", spans: [open(6 * hour), open(2 * day, 6 * hour + 40 * min, "dropped")] },
    { id: 5, name: "staging:9229", spans: [open(night(0) - 20 * min, 25 * min, "dropped"), open(2 * day, night(0) + 10 * min, "dropped")] },
    { id: 2, name: "web-prod:8080", spans: [open(3 * day, 2 * day, "stopped")] },
    { id: 20, name: "svc/web", spans: [open(3 * hour), open(2 * day, 3 * hour + min, "dropped")] },
    { id: 21, name: "svc/metrics", spans: [open(5 * day, 4 * day, "stopped")] },
    { id: 6, name: "playground", spans: [open(10 * hour, 2 * hour, "dropped")] },
  ]
  const events: MockPast["events"] = []
  const add = (ago: number, kind: string, object: string, result: "ok" | "failed" | "info", text: string, more: { detail?: string; link?: string; first?: number; count?: number } = {}) => events.push({ at: now - ago, kind, object, result, text, ...more })
  for (const [name, h] of Object.entries(hosts))
    h.spans.forEach((s, i) => {
      if (i === 0) return
      const before = h.spans[i - 1]
      const back = before.state === "down" && s.state !== "unknown"
      // As the daemon: only down and back. A slow host is no event.
      if (!back && s.state !== "down") return
      add(now - s.from, "host", name, back ? "ok" : "failed", back ? "Host is back up" : "Host went down", { detail: back ? `It was down for ${spanWords(s.from - before.from)}` : undefined, link: `/ssh/hosts/${name}` })
    })
  // A tunnel's name in the timeline is its title in Activity.
  const titles: Record<number, string> = { 1: "Tunnel to orders-db via dev", 6: "Tunnel to playground via sandbox-admin", 4: "Forward 3000:localhost:3000 through homelab", 5: "Forward 9229:localhost:9229 through staging", 20: "Forward 18080 to svc/web in shop on orders-eks" }
  for (const t of tunnels) {
    const title = titles[t.id] ?? t.name
    const link = t.id === 1 || t.id === 3 || t.id === 6 ? "/tunnels" : `/tunnels/${t.id}`
    const lost = t.spans.filter((s) => s.ended === "dropped").sort((a, b) => b.to! - a.to!)
    if (t.id === 1) add(now - lost[0].to!, "tunnel", title, "failed", "Tunnel dropped", { count: lost.length, first: lost[lost.length - 1].to, link })
    else for (const s of lost) add(now - s.to!, "tunnel", title, "failed", "Tunnel dropped", { link })
    // It says when a tunnel is back after a problem, not each time one opens.
    const last = t.spans.find((s) => s.to === undefined)
    if (last && lost.length) add(now - last.from, "tunnel", title, "ok", "Tunnel is back", { link })
  }
  for (const r of sync.pull!.runs) {
    if (r.state === "running") continue
    const bad = r.state !== "done"
    add(now - Date.parse(r.ended ?? r.started), "backup", `${r.tenant}/${r.job}`, bad ? "failed" : "ok", bad ? "Backup failed" : "Backed up", { detail: bad ? undefined : `${sizeText(r.bytes)}, ${sizeText(r.stored)} new`, link: `/sync/runs/${r.id}` })
  }
  add(2 * hour, "sign-in", "sandbox", "failed", "AWS sign-in ended", { link: "/aws/sso/sandbox" })
  add(7 * hour + 20 * min, "sign-in", "work", "ok", "Signed in to AWS", { link: "/aws/sso/work" })
  add(3 * hour + 8 * min, "key", "deploy-ed25519", "ok", "Key installed on mail", { link: "/keys/5e1f0a2b3c4d" })
  add(day + 2 * hour, "change", "shop/database", "info", "Kept for 30 days", { detail: "it was 14 days", link: "/sync/apps/shop" })
  add(5 * hour + 12 * min, "change", "homelab", "info", "Host added", { link: "/ssh/hosts/homelab" })
  add(2 * day + 3 * hour, "change", "~/.aws/config", "info", "Added 1 profile (ci-upload)", { link: "/aws/history" })
  add(3 * day + 8 * hour, "change", "ferrybox", "info", "Updated to v0.3.0", { link: "/settings/updates" })
  // The sizes at the end are what the apps hold (a test keeps them together).
  const GB = 1000 * MB
  const apps = [
    grown(now, "photos", 222.4 * GB, 239_590 * MB, 0.3 * GB),
    grown(now, "shop", 7.1 * GB, 11_481.6 * MB, 0.06 * GB),
    grown(now, "mailbox", 3.3 * GB, 4_238 * MB, 0.02 * GB),
    grown(now, "wiki", 0.61 * GB, 702 * MB, 0.004 * GB),
    grown(now, "notes", 0.271 * GB, 278.2 * MB, 0.001 * GB),
    grown(now, "old-blog", 158.6 * MB, 158.6 * MB, 0),
    grown(now, "shop-staging", 117 * MB, 124.02 * MB, 0.5 * MB),
  ]
  return { since, hosts, tunnels, events, storage: { free: 52 * GB, disk: 494 * GB, floor: 5 * 1024 ** 3, apps } }
}

function tunnels(now: number): Fixture["forwards"] {
  const mac = { kind: "L", bindAddr: "127.0.0.1", retries: 0 }
  const ssm = { ...mac, via: "ssm", instance: "i-0ba5710000000001", enabled: true }
  const kube = { ...mac, via: "kubectl", host: "arn:aws:eks:eu-west-1:111122223333:cluster/orders-eks", namespace: "shop", awsProfile: "dev", kubeCluster: "orders-eks" }
  return [
    { ...ssm, id: 1, host: "dev", bindPort: 15432, targetHost: "orders-db.abc123.eu-west-1.rds.amazonaws.com", targetPort: 5432, created: iso(now - day), state: "connected", since: iso(now - 5 * hour) },
    { ...ssm, id: 3, host: "dev", bindPort: 13306, targetHost: "analytics.cluster-abc123.eu-west-1.rds.amazonaws.com", targetPort: 3306, created: iso(now - 7 * hour), state: "connected", since: iso(now - 7 * hour) },
    { ...ssm, id: 6, host: "sandbox-admin", bindPort: 25432, targetHost: "playground.def456.us-east-1.rds.amazonaws.com", targetPort: 5432, created: iso(now - 10 * hour), state: "needs-aws-sign-in", lastError: "the AWS sign-in for sandbox-admin has ended; sign in again", lastErrorAt: iso(now - 2 * hour) },
    { ...mac, id: 4, host: "homelab", bindPort: 3000, targetHost: "localhost", targetPort: 3000, enabled: true, created: iso(now - 40 * day), state: "connected", since: iso(now - 6 * hour) },
    { ...mac, id: 5, host: "staging", bindPort: 9229, targetHost: "localhost", targetPort: 9229, enabled: true, created: iso(now - 12 * day), state: "retrying", retries: 14, lastError: "ssh: connect to host staging.example.com port 2222: Connection refused", lastErrorAt: iso(now - 40_000), nextTry: iso(now + 80_000) },
    { ...mac, id: 2, host: "web-prod", bindPort: 8080, targetHost: "localhost", targetPort: 80, enabled: false, created: iso(now - 3 * day), state: "off" },
    { ...kube, id: 20, bindPort: 18080, targetPort: 80, resource: "svc/web", enabled: true, created: iso(now - 2 * day), state: "connected", since: iso(now - 3 * hour) },
    { ...kube, id: 21, bindPort: 19090, targetPort: 9090, resource: "svc/metrics", enabled: false, created: iso(now - 5 * day), state: "off" },
  ]
}

// ---- backups

type Plan = {
  app: string
  job: string
  /** Hours since the newest run, between runs, and how many runs. */
  newest: number
  every: number
  count: number
  /** MB in the newest backup, and how much it grew with each run. */
  size: number
  grow: number
  /** Runs that failed, by age: 0 is the newest. */
  failed?: Record<number, { code: string; error: string }>
  leaves: Leaf[]
  /** The app sends this one itself: it has snapshots and no runs. */
  pushed?: boolean
}

const unreachable = { code: "unreachable", error: "ssh: connect to host staging.example.com port 2222: Connection refused" }

// The last hh:00 of this Mac's clock, at least an hour ago so that nothing
// else in the story overlaps it; weekday 0 is a Sunday.
function lastAt(now: number, h: number, weekday?: number): number {
  const d = new Date(now)
  d.setHours(h, 0, 0, 0)
  while (d.getTime() > now - hour || (weekday !== undefined && d.getDay() !== weekday)) d.setDate(d.getDate() - 1)
  return d.getTime()
}
const ago = (now: number, at: number) => (now - at) / hour

const plansAt = (now: number): Plan[] => [
  {
    app: "shop", job: "database", newest: 3, every: 6, count: 122, size: 412, grow: 1.1,
    failed: { 13: { code: "disk_full", error: "this Mac's disk is too full: 1.2 GB free, 2 GB kept free" } },
    leaves: [["main/shop.dump", 398 * MB], ["main/globals.sql", 14_200], ["cache/dump.rdb", 14 * MB]],
  },
  {
    app: "shop", job: "uploads", newest: ago(now, lastAt(now, 3)), every: 24, count: 30, size: 8_420, grow: 41,
    failed: { 6: { code: "client", error: "the backup client stopped: signal: killed" }, 21: { code: "unreachable", error: "ssh: connect to host 203.0.113.10 port 22: Operation timed out" } },
    leaves: [["uploads/products/teapot-blue.jpg", 2_410_000], ["uploads/products/teapot-green.jpg", 2_380_000], ["uploads/products/mug-large.jpg", 1_940_000], ["uploads/banners/winter.png", 4_100_000], ["uploads/index.json", 81_000]],
  },
  { app: "shop-staging", job: "database", newest: ago(now, lastAt(now, 3)), every: 24, count: 30, size: 96, grow: 0.2, failed: { 0: unreachable, 1: unreachable, 2: unreachable, 17: unreachable }, leaves: [["main/shop.dump", 95 * MB]] },
  { app: "photos", job: "library", newest: ago(now, lastAt(now, 3, 0)), every: 168, count: 9, size: 184_300, grow: 1_260, leaves: [["library/2026/11/IMG_4410.HEIC", 3_100_000], ["library/2026/12/IMG_4523.HEIC", 2_900_000], ["library/2026/12/IMG_4524.MOV", 148 * MB], ["library/albums.sqlite", 61 * MB]] },
  { app: "notes", job: "vault", newest: 5.4, every: 6, count: 122, size: 214, grow: 0.05, leaves: [["vault/Projects/ferry timetable.md", 4_200], ["vault/Recipes/bread.md", 1_900], ["vault/attachments/scan-0142.pdf", 2_100_000]] },
  { app: "mailbox", job: "nightly", newest: 58, every: 24, count: 24, size: 3_260, grow: 9, pushed: true, leaves: [["mail/you/cur/1734900000.M1", 48_000], ["mail/you/cur/1734900411.M2", 7_400], ["mail/sieve/filters.sieve", 2_100]] },
  { app: "wiki", job: "nightly", newest: ago(now, lastAt(now, 4)), every: 24, count: 30, size: 540, grow: 0.8, leaves: [["data/pages/home.txt", 3_100], ["data/media/logo.svg", 5_200], ["conf/local.php", 1_800, 0o600]] },
  { app: "old-blog", job: "files", newest: 40 * 24, every: 168, count: 2, size: 122, grow: 0, leaves: [["site/index.html", 9_100]] },
]

function backups(now: number): MockSync {
  const made = iso(now - 200 * day)
  const [at3, at4, sunday] = [lastAt(now, 3), lastAt(now, 4), lastAt(now, 3, 0)]
  let id = 900
  const runs: MockRun[] = []
  const jobs: MockSync["jobs"] = []
  for (const p of plansAt(now)) {
    const snaps: MockSync["jobs"][number]["snapshots"] = []
    for (let i = 0; i < p.count; i++) {
      const at = now - p.newest * hour - i * p.every * hour
      const failed = p.failed?.[i]
      const bytes = Math.round((p.size - i * p.grow) * MB)
      // What changed since the run before: some days more than others.
      const stored = Math.round((p.grow * (0.35 + 1.7 * uneven(i + p.count)) + p.size * 0.001) * MB)
      const files = p.leaves.length * 400 - i * 3
      if (!failed) snaps.push(snapshot(p.app, p.job, at, p.leaves, { bytes, files, tag: tagOf(at), ...(p.job === "database" && { sources: [{ name: "main", kind: "postgres" }, ...(p.app === "shop" ? [{ name: "cache", kind: "redis" }] : [])] }) }))
      if (p.pushed) continue
      runs.push(
        run(id--, p.app, p.job, at, {
          ...(failed ? { state: "failed", ...failed } : { files, bytes, stored }),
          trigger: "schedule",
          ended: iso(at + (failed ? 21_000 : 30_000 + (stored / MB) * 900)),
          mode: "client",
        })
      )
    }
    jobs.push({ tenant: p.app, name: p.job, created: made, keepDays: 30, keepLast: 7, snapshots: snaps })
  }
  runs.push(run(901, "photos", "library", now - 6 * min, { state: "running", trigger: "manual", live: true, files: 812, bytes: 2_400 * MB, stored: 640 * MB }))
  runs.sort((a, b) => Date.parse(b.started) - Date.parse(a.started))
  const pull: MockPull = {
    connections: [
      { name: "web", host: "web-prod", created: made },
      { name: "staging", host: "staging", created: made },
      { name: "home", host: "homelab", created: made },
      { name: "this-mac", host: "", created: made },
    ],
    apps: [
      { tenant: "shop", connection: "web", runtime: "docker", target: "shop-web", created: made, jobs: [
        pullJob("database", made, [{ kind: "postgres", name: "main", database: "shop", passwordEnv: "PGPASSWORD" }, { kind: "redis", name: "cache" }]),
        pullJob("uploads", made, [{ kind: "folder", name: "uploads", path: "/app/uploads" }]),
      ] },
      { tenant: "shop-staging", connection: "staging", runtime: "docker", target: "shop-web", created: made, jobs: [pullJob("database", made, [{ kind: "postgres", name: "main", database: "shop" }])] },
      { tenant: "photos", connection: "home", runtime: "host", created: made, jobs: [pullJob("library", made, [{ kind: "folder", name: "library", path: "/srv/photos" }], 500 * 1024 ** 3)] },
      { tenant: "wiki", connection: "home", runtime: "systemd", target: "wiki.service", created: made, jobs: [pullJob("nightly", made, [{ kind: "folder", name: "data", path: "/srv/wiki/data" }, { kind: "folder", name: "conf", path: "/srv/wiki/conf" }])] },
      { tenant: "notes", connection: "this-mac", runtime: "host", created: made, jobs: [pullJob("vault", made, [{ kind: "folder", name: "vault", path: "~/Notes" }])] },
      { tenant: "old-blog", connection: "web", runtime: "pm2", target: "blog", created: made, jobs: [pullJob("files", made, [{ kind: "folder", name: "site", path: "/srv/blog" }])] },
    ],
    runs,
    schedules: [
      schedule("shop", "database", { kind: "hours", hours: 6, at: undefined, next: iso(now + 3 * hour), lastGood: iso(now - 3 * hour) }),
      schedule("shop", "uploads", { next: iso(at3 + day), lastGood: iso(at3) }),
      schedule("shop-staging", "database", { next: iso(at3 + day), failing: true, failingSince: iso(at3 - 2 * day), late: true, lateSince: iso(at3 - day), lastGood: iso(at3 - 3 * day) }),
      schedule("photos", "library", { kind: "weekly", weekday: "sun", alertAfterSeconds: 8 * 86_400, next: iso(sunday + 7 * day), lastGood: iso(sunday) }),
      schedule("notes", "vault", { kind: "hours", hours: 6, at: undefined, next: iso(now + 36 * min), lastGood: iso(now - 5.4 * hour) }),
      schedule("wiki", "nightly", { at: "04:00", next: iso(at4 + day), lastGood: iso(at4) }),
      schedule("mailbox", "nightly", { kind: "none", at: undefined, state: "none", alertAfter: 2 * 86_400, late: true, lateSince: iso(now - 10 * hour), lastGood: iso(now - 58 * hour) }),
      schedule("old-blog", "files", { kind: "weekly", weekday: "mon", state: "disabled" }),
    ],
  }
  const app = (name: string, more: { disabled?: boolean; tokenCreated?: string } = {}) => ({ name, created: made, disabled: false, createJobs: true, ...more })
  return {
    push: push(now),
    apps: [app("mailbox", { tokenCreated: made }), app("notes"), app("old-blog", { disabled: true }), app("photos"), app("shop"), app("shop-staging"), app("wiki")],
    jobs,
    tasks: [],
    scrub: { last: { id: 1, started: iso(now - 2 * day), finished: iso(now - 2 * day + 41_000), blobs: 41_212, bytes: 254_000 * MB, bad: 0 }, bad: [] },
    taken: [],
    pull,
  }
}

// Every way a test can end, a few days of them.
function restoreTests(now: number, sync: MockSync): MockTests {
  let id = 40
  const tests: MockTests["tests"] = []
  const add = (ago: number, app: string, job: string, back: number, took: number, tables?: [name: string, rows: number | null, before: number | null, note?: string][], more: Partial<RestoreTest> = {}) => {
    const snap = sync.jobs.find((j) => j.tenant === app && j.name === job)!.snapshots[back]
    const at = now - ago
    const oddOnes = (tables ?? []).filter(([, rows, before]) => rows === 0 && !!before)
    const db = tables && { path: "library/albums.sqlite", source: "library", bytes: 61 * MB, result: oddOnes.length ? "odd" : "passed", check: "full", detail: "", tableCount: tables.length, rows: tables.reduce((n, t) => n + (t[1] ?? 0), 0), beforeAt: tables.some((t) => t[2] !== null) ? iso(at - 7 * day) : "", tables: tables.map(([name, rows, before, note]) => ({ name, rows, before, ...(note && { note }) })) }
    const odd = oddOnes.map(([table, , before]) => ({ code: "table_empty", database: "library/albums.sqlite", table, before, beforeAt: iso(at - 7 * day), text: `${table} has 0 rows, ${before!.toLocaleString("en-US")} before` }))
    const t = ended(newTest(id--, snap, at, more.trigger ?? "schedule"), snap, at + took * 1000, db ? [db] : [], { odd, ...(odd.length && { summary: `albums.sqlite: ${odd[0].text}` }), ...more })
    tests.push(t)
  }
  const albums = (now: number, before: number | null): [string, number | null, number | null, string?][] => [["albums", 214, 212], ["people", 38, 38], ["photos", 48_210, 47_904], ["shares", now, before], ["photos_search", null, null, "a virtual table: not counted"]]
  add(3 * hour - 5 * min, "shop", "database", 0, 14)
  add(26 * hour, "shop", "uploads", 1, 71)
  add(lastAt(now, 4) ? now - lastAt(now, 4) - 4 * min : 0, "wiki", "nightly", 0, 9)
  add(now - lastAt(now, 3, 0) - 40 * min, "photos", "library", 0, 1_260, albums(0, 1_204))
  add(6 * day, "shop-staging", "database", 4, 11, undefined, { state: "error", result: "", code: "no_space", error: "there was not enough room on this Mac for a copy: it needs 192 MB", summary: "Not enough room for a copy", steps: [], parts: [], files: 0, bytes: 0 })
  add(8 * day, "mailbox", "nightly", 6, 52, undefined, { trigger: "manual", result: "failed", summary: "2 files are not complete", problems: [{ path: "mail/you/cur/1734900411.M2", text: "It is shorter than it was when it was backed up" }, { path: "mail/sieve/filters.sieve", text: "Its data does not match its digest" }] })
  add(now - lastAt(now, 3, 0) + 7 * day - 40 * min, "photos", "library", 1, 1_244, albums(1_204, null).map(([n, rows, , note]) => [n, rows, null, note]))
  add(7 * day, "wiki", "nightly", 6, 10, undefined, {
    result: "odd",
    summary: "conf has no files",
    odd: [{ code: "no_files", text: "conf has no files" }],
    parts: [{ source: "data", kind: "folder", result: "passed", detail: "All its files are complete" }, { source: "conf", kind: "folder", result: "odd", detail: "0 files" }],
  })
  // A scheduled test of a backup whose file list cannot be read ends at once.
  add(30 * hour, "mailbox", "nightly", 1, 0, undefined, { result: "failed", summary: "Its file list is damaged", problems: [{ path: "", text: "Its file list is damaged" }], files: 0, bytes: 0, step: 0, steps: waiting(), parts: [] })
  return { tests: tests.sort((a, b) => Date.parse(b.started) - Date.parse(a.started)).map((t, i, all) => ({ ...t, id: all.length + 20 - i })), often: { shop: "each", photos: "each", wiki: "week", "shop-staging": "month" } }
}

function notes(now: number): Notification[] {
  const n = (id: number, ago: number, x: Pick<Notification, "kind" | "severity" | "title" | "body" | "link">): Notification => ({ id, count: 1, read: ago > 3 * hour, dismissed: false, createdAt: iso(now - ago), updatedAt: iso(now - ago), ...x })
  return [
    n(6, 25 * min, { kind: "host.down", severity: "error", title: "staging is down", body: "connection refused on port 2222", link: "/ssh/hosts/staging" }),
    n(5, 2 * hour, { kind: "aws.session.expired", severity: "error", title: "AWS sign-in sandbox has ended", link: "/aws/sso/sandbox" }),
    n(4, 3 * hour, { kind: "key.installed", severity: "success", title: "deploy-ed25519 is on mail", link: "/keys/5e1f0a2b3c4d" }),
    n(3, 5 * hour, { kind: "forward.back", severity: "info", title: "Tunnel to orders-db is back", link: "/aws/databases/orders-db?profile=dev" }),
  ]
}

const busy: FixtureFn = (now) => {
  const f = base(now)
  const signedIn = (session: string, inMs: number) => ({ sso_session: session, kind: "sso", healthy: true, checked_at: iso(now - 2 * min), sign_in_expires: iso(now + inMs), sign_in_expires_in: inMs / 1000 })
  const work = 40 * min
  const personal = 7 * hour + 10 * min
  f.hosts = { hosts: hosts(now), link: { linked: true, file: "/Users/you/.ssh/config", line: 1, at_top: true } }
  f.keys = keyList(now).map((k) => (k.name === "deploy-ed25519" ? { ...k, hosts: ["web-prod", "db-prod", "mail", "staging"] } : k.name === "yubikey" ? { ...k, created: iso(now - 90 * day), hosts: ["homelab"] } : { ...k, hosts: [] }))
  f.sshDir = f.sshDir.filter((k) => k.HasPrivate)
  f.notifications = notes(now)
  f.aws.status = {
    settings: { default_profile: "dev", warn_minutes: 60 },
    warn_minutes_effective: 60,
    profiles: [
      { ...signedIn("work", work), profile: "dev", default: true, account: "111122223333", role: "DeveloperAccess", role_expires: iso(now + work), role_expires_in: work / 1000 },
      { ...signedIn("work", work), profile: "prod-readonly", account: "444455556666", role: "ReadOnly" },
      { profile: "sandbox-admin", kind: "sso", sso_session: "sandbox", healthy: false, needs_sign_in: true, account: "999900001111", role: "AdministratorAccess", sign_in_expires: iso(now - 2 * hour) },
      { ...signedIn("personal", personal), profile: "home-admin", account: "222233334444", role: "AdministratorAccess" },
      { profile: "ci-upload", kind: "keys", healthy: true, account: "222233334444", role: "user/ci-upload", checked_at: iso(now - 10 * min) },
    ],
  }
  const sso = (name: string, expires?: number) => ({ name, start_url: `https://${name}-example.awsapps.com/start`, region: "eu-west-1", scopes: ["sso:account:access"], owner: "ferrybox" as const, token: { session: name, signed_in: expires !== undefined, ...(expires !== undefined && { expires_at: iso(now + expires) }) }, login_running: false })
  f.aws.sso = [sso("work", work), { ...sso("sandbox"), token: { session: "sandbox", signed_in: false, expires_at: iso(now - 2 * hour) } }, sso("personal", personal)]
  const added = now - 2 * day - 3 * hour
  const file = "/Users/you/.aws/config"
  f.awsHistory = [
    {
      entry: { id: "20260101T120000Z", time: iso(added), file, file_kind: "aws-config", backup: "/Users/you/.aws/ferrybox/backups/config-20260101T120000Z", before: "b1", after: "a1", action: "profiles.add", summary: "Added 1 profile (ci-upload)", changes: [{ kind: "profile", name: "ci-upload", change: "added", owner: "ferrybox", fields: [{ key: "region", to: "eu-west-1" }] }] },
      undo: { removeProfiles: ["ci-upload"] },
    },
  ]
  f.forwards = tunnels(now)
  f.sync = backups(now)
  f.sync.tests = restoreTests(now, f.sync)
  f.past = history(now, f.sync)
  return f satisfies Fixture
}

// many: 40 hosts, five of them in trouble.
const many: FixtureFn = (now) => {
  const f = busy(now)
  const places = ["ams", "fra", "nyc", "sgp"]
  const more = Array.from({ length: 33 }, (_, i): HostStatus => {
    const name = `${["app", "queue", "cache", "worker"][i % 4]}-${places[i % 3]}-${String(i + 1).padStart(2, "0")}`
    const checked_at = iso(now - 20_000)
    return { ...ours, name, line: 40 + i * 6, hostname: `198.51.100.${10 + i}`, user: "deploy", identity_files: deployKey, group: places[i % 3], health: i === 8 || i === 21 ? { state: "down", checked_at, error: `dial tcp 198.51.100.${10 + i}:22: i/o timeout` } : i === 14 ? { state: "slow", latency_ms: 2310, checked_at } : { state: "up", latency_ms: 18 + Math.round(uneven(i) * 90), checked_at } }
  })
  f.hosts.hosts.push(...more)
  more.forEach((h, i) => {
    const state = h.health.state
    f.past!.hosts[h.name] = { ms: h.health.latency_ms && state !== "slow" ? h.health.latency_ms : 40, slowMs: 2310, seed: 20 + i, spans: spans(now, 30 * day, state === "up" ? [["up"]] : [["up", 50 * min + i * min], [state]]) }
  })
  return f
}

const missing = { status: 404, error: "404 page not found" }
const nohistory: FixtureFn = (now) => ({ ...busy(now), sync: { ...backups(now), tests: null, drafts: null }, past: undefined, errors: { "GET /v1/timeline": missing, "GET /v1/history/hosts": missing, "GET /v1/history/tunnels": missing, "GET /v1/history/storage": missing } })

export { busy, many, nohistory }
