// The redesign's mockup (T-93): one person's machine, busy and almost
// empty, and the same machine while nothing has answered yet or nothing
// can be read. Every name, address and account is made up (addresses from
// the documentation ranges).

import type { HostStatus, Notification } from "../../src/lib/api"
import type { MockupHistory, Span, SpanState } from "../../src/mockup/history"
import { exampleStorage } from "../../src/mockup/proposed/model"
import base, { keyList } from "./default"
import empty from "./empty"
import { pullJob, push, run, schedule, snapshot, tagOf, type Leaf, type MockPull, type MockRun, type MockSync } from "./sync-data"
import { day, hour, iso, min, type Fixture, type FixtureFn } from "./types"

const MB = 1_000_000

const ours = { source: "ferrybox" as const, file: "/Users/you/.ssh/ferrybox/config", port: 22 }
const deployKey = ["/Users/you/.ssh/ferrybox/pubkeys/5e1f0a2b3c4d.pub"]

function hosts(now: number): HostStatus[] {
  const up = (ms: number) => ({ state: "up" as const, latency_ms: ms, checked_at: iso(now - 20_000) })
  const refused = "dial tcp 198.51.100.7:2222: connect: connection refused"
  return [
    { ...ours, name: "web-prod", line: 1, hostname: "203.0.113.10", user: "deploy", identity_files: deployKey, group: "production", health: up(38), login_check: { result: "ok", duration_ms: 412, checked_at: iso(now - 3 * hour) } },
    { ...ours, name: "db-prod", line: 7, hostname: "10.0.4.12", user: "ubuntu", identity_files: deployKey, proxy_jump: "web-prod", group: "production", container: "postgres", health: { state: "slow", latency_ms: 1840, checked_at: iso(now - 20_000), via: "web-prod", jump: up(38) } },
    { ...ours, name: "mail", line: 14, hostname: "203.0.113.25", user: "deploy", identity_files: deployKey, group: "production", health: up(44) },
    { ...ours, name: "staging", line: 20, hostname: "staging.example.com", user: "deploy", port: 2222, identity_files: deployKey, group: "staging", health: { state: "down", checked_at: iso(now - 45_000), error: refused } },
    { ...ours, name: "homelab", line: 27, hostname: "192.0.2.20", user: "you", identity_files: ["/Users/you/.ssh/id_ed25519_sk.pub"], group: "home", health: up(3) },
    { name: "pi", source: "config", file: "/Users/you/.ssh/config", line: 12, hostname: "raspberrypi.local", user: "pi", port: 22, group: "home", health: { state: "unknown" } },
    { name: "github.com", source: "config", file: "/Users/you/.ssh/config", line: 3, hostname: "github.com", user: "git", port: 22, identity_files: ["/Users/you/.ssh/id_ed25519"], health: up(112) },
  ]
}

// spans reads "state until this long ago" pairs, oldest first; the last
// goes on.
function spans(now: number, start: number, parts: [SpanState, number?][]): Span[] {
  let from = now - start
  return parts.map(([state, ago]) => {
    const s: Span = { from: iso(from), state, ...(ago !== undefined && { to: iso(now - ago) }) }
    if (ago !== undefined) from = now - ago
    return s
  })
}

// times is answer times that look measured, and are the same each time:
// they swell in the day, wander, and now and then jump. Nothing is
// measured while a host is down or not checked.
function times(now: number, long: number, n: number, ms: number, states: Span[], seed: number, slow = 1840): (number | null)[] {
  let drift = 0
  return Array.from({ length: n }, (_, i) => {
    const at = now - long + ((i + 1) * long) / n
    const state = states.find((s) => Date.parse(s.from) <= at && (!s.to || Date.parse(s.to) > at))?.state
    const r = uneven(seed * 131 + i)
    drift = drift * 0.82 + (r - 0.5) * 0.16
    if (state === "down" || state === "unknown" || !state) return null
    const daily = 0.11 * Math.sin((2 * Math.PI * (at / day)) + seed)
    const jump = uneven(seed * 57 + i * 3) > 0.975 ? 0.55 + r * 0.6 : 0
    if (state === "slow") return Math.round(slow * (0.86 + 0.14 * r))
    return Math.max(1, Math.round(ms * (1 + daily + drift + jump)))
  })
}
const measured = (now: number, ms: number, states: Span[], seed: number) => {
  const h = { spans: states, week: times(now, 7 * day, 168, ms, states, seed), day: times(now, day, 144, ms, states, seed + 40) }
  return h
}

// The last value is what the host's row says now.
const ends = <T extends { week: (number | null)[]; day: (number | null)[] }>(ms: number, h: T): T => ({ ...h, week: [...h.week.slice(0, -1), ms], day: [...h.day.slice(0, -1), ms] })

const stored = (now: number): MockupHistory["storage"] => {
  const s = exampleStorage(now)
  return { disk: s.disk, free: s.free, apps: Object.fromEntries(s.apps.map((a) => [a.app, a.points.slice(-30).map((p) => p.bytes)])) }
}

function history(now: number): MockupHistory {
  const week = 7 * day
  const night = (n: number) => now - lastAt(now, 3) + n * day
  return {
    hosts: {
      "web-prod": ends(38, measured(now, 38, spans(now, week, [["up", 3 * day + 5 * hour], ["down", 3 * day + 5 * hour - 9 * min], ["up"]]), 1)),
      "db-prod": ends(1840, measured(now, 61, spans(now, week, [["up", 4 * day], ["slow", 4 * day - 2 * hour], ["up", 2 * hour + 10 * min], ["slow"]]), 2)),
      mail: ends(44, measured(now, 44, spans(now, week, [["up"]]), 3)),
      // It restarts at 03:00, which is when its backup runs.
      staging: measured(now, 52, spans(now, week, [["up", night(2) + 10 * min], ["down", night(2) - 20 * min], ["up", night(1) + 10 * min], ["down", night(1) - 20 * min], ["up", night(0) + 10 * min], ["down", night(0) - 20 * min], ["up", 25 * min], ["down"]]), 4),
      homelab: ends(3, measured(now, 3.4, spans(now, week, [["up", 6 * hour + 40 * min], ["down", 6 * hour], ["up"]]), 5)),
      pi: measured(now, 9, spans(now, week, [["up", 2 * day], ["unknown"]]), 6),
      "github.com": ends(112, measured(now, 112, spans(now, week, [["up"]]), 7)),
    },
    storage: stored(now),
    signIns: {
      work: [
        { from: iso(now - 7 * hour - 20 * min) },
        { from: iso(now - 30 * hour), to: iso(now - 22 * hour) },
        { from: iso(now - 54 * hour), to: iso(now - 46 * hour) },
        { from: iso(now - 5 * day), to: iso(now - 5 * day + 8 * hour) },
      ],
      sandbox: [{ from: iso(now - 10 * hour), to: iso(now - 2 * hour) }],
      personal: [{ from: iso(now - 50 * min) }],
    },
    tunnels: {
      1: spans(now, day, [["up", 6 * hour], ["down", 5 * hour], ["up"]]),
      3: spans(now, 7 * hour, [["up"]]),
      4: spans(now, 2 * day, [["up", 6 * hour + 40 * min], ["down", 6 * hour], ["up"]]),
      5: spans(now, 2 * day, [["up", night(0) + 10 * min], ["down", night(0) - 20 * min], ["up", 25 * min], ["down"]]),
      2: spans(now, 3 * day, [["up", 2 * day], ["unknown"]]),
      20: spans(now, 2 * day, [["up", 3 * hour + 1 * min], ["down", 3 * hour], ["up"]]),
      21: spans(now, 5 * day, [["up", 4 * day], ["unknown"]]),
      6: spans(now, 10 * hour, [["up", 2 * hour], ["down"]]),
    },
  }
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

// uneven is a number from 0 to 1 that is always the same for one i.
const uneven = (i: number) => Math.abs((Math.sin(i * 12.9898) * 43_758.5453) % 1)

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
      if (!failed) snaps.push(snapshot(p.app, p.job, at, p.leaves, { bytes, files, tag: tagOf(at) }))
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
    scrub: { last: { id: 1, started: iso(now - 2 * day), finished: iso(now - 2 * day + 41_000), blobs: 41_212, bytes: 201_000 * MB, bad: 0 }, bad: [] },
    taken: [],
    pull,
  }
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
  f.forwards = tunnels(now)
  f.sync = backups(now)
  f.mockupHistory = history(now)
  return f satisfies Fixture
}

// small: the day after setup: one server, one key, one backup so far.
const small: FixtureFn = (now) => {
  const f = empty(now)
  const at = lastAt(now, 3)
  const made = iso(at - 11 * hour)
  f.secretStore = "keychain"
  f.hosts = {
    hosts: [{ ...ours, name: "homelab", line: 1, hostname: "192.0.2.20", user: "you", identity_files: deployKey, health: { state: "up", latency_ms: 4, checked_at: iso(now - 20_000) } }],
    link: { linked: true, file: "/Users/you/.ssh/config", line: 1, at_top: true },
  }
  f.keys = keyList(now).slice(0, 1).map((k) => ({ ...k, name: "homelab-ed25519", comment: "you@homelab", created: made, hosts: ["homelab"] }))
  f.sync = {
    push: push(now),
    apps: [{ name: "wiki", created: made, disabled: false, createJobs: true }],
    jobs: [{ tenant: "wiki", name: "nightly", created: made, keepDays: 30, keepLast: 7, snapshots: [snapshot("wiki", "nightly", at, [["data/pages/home.txt", 3_100], ["data/media/logo.svg", 5_200]], { bytes: 42 * MB, files: 318 })] }],
    tasks: [],
    scrub: { bad: [] },
    taken: [],
    pull: {
      connections: [{ name: "home", host: "homelab", created: made }],
      apps: [{ tenant: "wiki", connection: "home", runtime: "host", created: made, jobs: [pullJob("nightly", made, [{ kind: "folder", name: "data", path: "/srv/wiki/data" }])] }],
      runs: [run(1, "wiki", "nightly", at, { files: 318, bytes: 42 * MB, stored: 39 * MB })],
      schedules: [schedule("wiki", "nightly", { next: iso(at + day), lastGood: iso(at) })],
    },
  }
  const since: Span[] = [{ from: made, state: "up" }]
  f.mockupHistory = { hosts: { homelab: ends(4, measured(now, 4, since, 5)) }, signIns: {}, tunnels: {}, storage: { disk: 494e9, free: 308e9, apps: { wiki: [42 * MB * 1.3] } } }
  return f satisfies Fixture
}

// loading: nothing answers, for as long as anyone looks.
const loading: FixtureFn = (now) => ({ ...busy(now), delayMs: 3_600_000 })

// failing: the daemon is up, and can read none of its parts.
const failing: FixtureFn = (now) => {
  const locked = { status: 500, error: "database is locked" }
  const off = { status: 503, error: "sync is not started: its folder cannot be opened" }
  const apps = Object.fromEntries(plansAt(now).map((p) => [`GET /v1/sync/tenants/${p.app}`, off]))
  return {
    ...busy(now),
    errors: {
      "GET /v1/hosts": { status: 500, error: "/Users/you/.ssh/config:31: Bad configuration option: IdentitiesOnlyy" },
      "GET /v1/keys": locked,
      "GET /v1/aws/status": { status: 503, error: "aws config: not read yet" },
      "GET /v1/aws/sso": { status: 503, error: "aws config: not read yet" },
      "GET /v1/forwards": { status: 500, error: "forwards: supervisor is not running" },
      "GET /v1/sync/tenants": off,
      "GET /v1/sync/jobs": off,
      "GET /v1/sync/runs": off,
      "GET /v1/sync/pulls": off,
      "GET /v1/sync/schedules": off,
      "GET /v1/mockup/history": locked,
      ...apps,
    },
  }
}

export { busy, failing, loading, small }
