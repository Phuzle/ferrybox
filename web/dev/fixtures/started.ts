// Home with little in it. newuser: nothing at all; started: one host, one key
// file, one app without a backup and one AWS sign-in, a few minutes old;
// unchecked: the same, with a host that only ssh can reach (a ProxyCommand)
// and nothing remembered; one: one host, all set up and well; five: five
// hosts, all well, a week later. Every name and address is made up.

import type { AWSSSOSession, HostStatus } from "../../src/lib/api"
import type { MockPast } from "../history"
import { ended, newTest } from "../restore-tests"
import { keyList, sshDirList } from "./default"
import empty from "./empty"
import { noSync, pullJob, push, run, schedule, site, snapshot, type MockSync } from "./sync-data"
import { day, hour, iso, min, type Fixture, type FixtureFn } from "./types"

export const newuser: FixtureFn = (now) => ({ ...empty(now), secretStore: "keychain" })

const made = 25 * min

export const started: FixtureFn = (now) => {
  const f = newuser(now)
  f.hosts = {
    hosts: [{ name: "vps", source: "config", file: "/Users/you/.ssh/config", line: 1, hostname: "203.0.113.40", user: "root", port: 22, health: { state: "up", latency_ms: 46, checked_at: iso(now - 2 * min) } }],
    link: { linked: false, at_top: false },
  }
  f.sshDir = sshDirList().filter((k) => k.HasPrivate)
  f.aws = { ...f.aws, status: { settings: {}, warn_minutes_effective: 15, profiles: [awsProfile(now)] }, sso: [awsSession(now)] }
  f.sync = { ...noSync(now), apps: [{ name: "blog", created: iso(now - 10 * min), disabled: false, createJobs: true, tokenCreated: iso(now - 10 * min) }] }
  f.past = {
    since: now - made,
    hosts: {},
    tunnels: [],
    events: [
      { at: now - 10 * min, kind: "change", object: "blog", result: "info", text: "App added", link: "/sync/apps/blog" },
      { at: now - 18 * min, kind: "sign-in", object: "work", result: "ok", text: "Signed in to AWS", link: "/aws/sso/work" },
    ],
  }
  return f
}

export const unchecked: FixtureFn = (now) => {
  const f = started(now)
  f.hosts.hosts = [{ ...f.hosts.hosts[0], proxy_command: "cloudflared access ssh --hostname %h", hostname: "vps.example.com", health: { state: "unknown", error: "reached through a ProxyCommand; only ssh can check it" } }]
  f.past = undefined
  return f
}

const awsProfile = (now: number): Fixture["aws"]["status"]["profiles"][number] => ({ profile: "dev", kind: "sso", sso_session: "work", default: true, healthy: true, account: "111122223333", role: "DeveloperAccess", checked_at: iso(now - 2 * min), sign_in_expires: iso(now + 7 * hour), sign_in_expires_in: 7 * 3600 })
const awsSession = (now: number): AWSSSOSession => ({ name: "work", start_url: "https://work-example.awsapps.com/start", region: "eu-west-1", scopes: ["sso:account:access"], owner: "ferrybox", token: { session: "work", signed_in: true, expires_at: iso(now + 7 * hour) }, login_running: false })

// ---- all set up, and well

const deployKey = ["/Users/you/.ssh/ferrybox/pubkeys/5e1f0a2b3c4d.pub"]
const host = (now: number, name: string, i: number, ms: number): HostStatus => ({ name, source: "ferrybox", file: "/Users/you/.ssh/ferrybox/config", line: 1 + i * 6, hostname: `203.0.113.${40 + i}`, user: "deploy", port: 22, identity_files: deployKey, health: { state: "up", latency_ms: ms, checked_at: iso(now - 2 * min) } })

// backups: apps that are pulled every night from the first host.
function backups(now: number, apps: string[], days: number): MockSync {
  const at = (i: number, k = 0) => now - 6 * hour - i * day - k * 20 * min
  const snaps = apps.map((app, k) => Array.from({ length: days }, (_, i) => snapshot(app, "nightly", at(i, k), site(days - i))))
  return {
    ...noSync(now),
    push: push(now),
    apps: apps.map((name) => ({ name, created: iso(now - (days + 1) * day), disabled: false, createJobs: true })),
    jobs: apps.map((tenant, k) => ({ tenant, name: "nightly", created: iso(now - (days + 1) * day), keepDays: 30, keepLast: 7, snapshots: snaps[k] })),
    scrub: { last: { id: 1, started: iso(now - 2 * day), finished: iso(now - 2 * day + 12_000), blobs: 212, bytes: 61_000_000, bad: 0 }, bad: [] },
    pull: {
      connections: [{ name: "vps", host: "vps", created: iso(now - (days + 1) * day) }],
      apps: apps.map((tenant) => ({ tenant, connection: "vps", runtime: "docker" as const, target: tenant, created: iso(now - (days + 1) * day), jobs: [pullJob("nightly", iso(now - (days + 1) * day), [{ kind: "folder", name: "files", path: `/srv/${tenant}` }])] })),
      runs: Array.from({ length: days }, (_, i) => apps.map((app, k) => run(1000 - i * apps.length - k, app, "nightly", at(i, k), { stored: 2_000_000 + ((i * 7 + k * 3) % 5) * 900_000 }))).flat(),
      schedules: apps.map((app, k) => schedule(app, "nightly", { next: iso(now + 18 * hour), lastGood: iso(at(0, k)) })),
    },
    tests: { tests: [ended(newTest(3, snaps[0][0], now - 5 * hour, "manual"), snaps[0][0], now - 5 * hour + 9_000)], often: {} },
  }
}

function well(now: number, names: [name: string, ms: number][], apps: string[], days: number): Fixture {
  const f = newuser(now)
  f.hosts = { hosts: names.map(([name, ms], i) => host(now, name, i, ms)), link: { linked: true, file: "/Users/you/.ssh/config", line: 1, at_top: true } }
  f.keys = keyList(now).slice(0, 1).map((k) => ({ ...k, hosts: names.map(([n]) => n) }))
  f.sync = backups(now, apps, days)
  const since = now - days * day
  const past: MockPast = {
    since,
    hosts: Object.fromEntries(names.map(([name, ms], i) => [name, { ms, seed: i + 2, spans: [{ from: since, state: "up" as const }] }])),
    tunnels: [],
    events: f.sync.pull.runs.slice(0, 6).map((r) => ({ at: Date.parse(r.ended ?? r.started), kind: "backup", object: `${r.tenant}/${r.job}`, result: "ok" as const, text: "Backed up", link: `/sync/runs/${r.id}` })),
  }
  past.events.push({ at: now - 5 * hour, kind: "restore", object: `${apps[0]}/nightly`, result: "ok", text: "Test restore passed", link: "/sync/tests/3" })
  f.past = past
  return f
}

export const one: FixtureFn = (now) => well(now, [["vps", 46]], ["blog"], 2)

export const five: FixtureFn = (now) => {
  const f = well(now, [["vps", 46], ["web", 38], ["mail", 52], ["homelab", 3], ["builds", 71]], ["blog", "shop", "wiki"], 8)
  f.forwards = [{ id: 1, kind: "L", host: "homelab", bindAddr: "127.0.0.1", bindPort: 3000, targetHost: "localhost", targetPort: 3000, enabled: true, created: iso(now - 6 * day), state: "connected", since: iso(now - 9 * hour), retries: 0 }]
  f.past!.tunnels = [{ id: 1, name: "homelab:3000", spans: [{ from: now - 9 * hour }, { from: now - 6 * day, to: now - 9 * hour - min, ended: "dropped" }] }]
  f.aws = { ...f.aws, status: { settings: {}, warn_minutes_effective: 15, profiles: [awsProfile(now)] }, sso: [awsSession(now)] }
  return f
}
