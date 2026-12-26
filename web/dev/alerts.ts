// The mock's alerts of everything (/v1/alerts), for the "monitoring"
// scenario: hosts, servers, backups, and Docker's own (dev/docker-alerts.ts)
// among them. All of it is made up.
//
// ?told=<state> on the page's address (or MOCK_TOLD) is how alerts go out:
// normal; calm, none now; failing, Slack takes none; ending, Relay's key ends
// soon; ended, it has; nochannel, only this computer's notifications; empty,
// not one alert yet. ?relay=<state> is how connecting Relay ends: done,
// refused, expired, no_phone, waiting. A channel whose address holds "wrong"
// fails its test from here, and one with "wall" from one server.

import type { Alert, AlertDetail, Alerting, Channel, ChannelInput, ChannelKind, RelayConnect, Rule } from "../src/lib/alerts"
import type { DockerAlert } from "../src/lib/docker-alerts"
import { dockerRoutes, type DockerCtx } from "./docker"
import { iso } from "./fixtures/types"
import { asked, fail, hostsOf, json, sleep, type MonitorCtx, type MonitorRoute } from "./monitor"

const min = 60_000
const hour = 60 * min
const day = 24 * hour

type Kept = AlertDetail & { container?: string }
type State = { told: string; relay: string; alerts: Kept[]; rules: Rule[]; channels: Channel[]; settings: Alerting; connects: Map<string, { began: number; end: string }>; n: number }

const told = (at: number, after: number, ...to: string[]) => to.map((channel) => ({ channel, at: iso(at + after * min) }))

function open(now: number): Kept[] {
  const at = { disk: now - 190 * min, silent: now - 5 * hour - 3 * min, oom: now - 15 * hour - 36 * min, soon: now - 27 * hour, cpu: now - 64 * min, backup: now - 7 * hour }
  return [
    {
      id: "probe:vault-2:disk-1", tone: "bad", urgent: true, where: "vault-2", host: "vault-2", title: "Disk 91% full", body: "42 GB left, and it gains 8.1 GB a day. Full in about 5 days.", at: iso(at.disk), by: "server", kind: "disk", metric: "disk",
      told: told(at.disk, 1, "c1", "c2"), fix: { label: "See its disk", href: "/ssh/hosts/vault-2?tab=usage&range=30d" }, chart: { metric: "disk", host: "vault-2" },
      todo: ["Keep fewer backups there, or keep them for less long.", "Or give the server a larger disk."],
    },
    {
      id: "host:staging:down", tone: "bad", urgent: true, where: "staging", host: "staging", title: "Does not answer", body: "ssh is refused on port 2222. If the server runs, its probe goes on measuring.", at: iso(at.silent), by: "mac", kind: "down",
      told: told(at.silent, 5, "desktop", "c1"), fix: { label: "Open staging", href: "/ssh/hosts/staging" },
      todo: ["Look at it in your provider's console.", "If it was moved, change its address in Hosts."],
    },
    {
      id: "probe:atlas:oom-importer", tone: "bad", where: "atlas", host: "atlas", container: "importer", title: "importer was ended 4 times for lack of memory", body: "At its own limit of 896 MB. The server itself has room left.", at: iso(at.oom), by: "server", kind: "oom", metric: "memory",
      told: told(at.oom, 0, "c1", "c2"), fix: { label: "Change its limit", href: "/docker/containers/importer?at=atlas" }, chart: { metric: "memory", host: "atlas", container: "importer" },
      todo: ["Give it more memory: it needs over 896 MB while it imports.", "It fills up over 3 to 6 hours, which can be a leak: its log may say more."],
    },
    {
      id: "probe:atlas:disk-soon", tone: "warn", where: "atlas", host: "atlas", title: "Disk full in about 9 days", body: "82% now, and it gains 2.4 GB a day.", at: iso(at.soon), by: "server", kind: "disk_soon", metric: "disk",
      told: told(at.soon, 1, "c2"), fix: { label: "See what can be freed", href: "/docker/cleanup?at=atlas" }, chart: { metric: "disk", host: "atlas" },
      todo: ["See what Docker keeps there: old images and logs are often most of it.", "Let ferrybox clean up once a week: Docker, Automation."],
    },
    { id: "backup:photos/library:late", tone: "warn", where: "", title: "The backup photos/library is late", body: "The last good one is 31 hours old. It should run every day.", at: iso(at.backup), by: "mac", kind: "backup", told: told(at.backup, 0, "desktop"), fix: { label: "Open photos", href: "/sync/apps/photos" }, todo: ["See in its last run what went wrong."] },
    { id: "probe:mail:cpu-1", tone: "warn", where: "mail", host: "mail", title: "CPU busy for an hour", body: "Over 90%.", at: iso(at.cpu), by: "server", kind: "cpu", metric: "cpu", told: told(at.cpu, 30, "c2"), snoozed: { until: iso(new Date(now + day).setHours(8, 0, 0, 0)) }, chart: { metric: "cpu", host: "mail" }, todo: ["Log in and look with top at what uses it."] },
  ]
}

function ended(now: number): Kept[] {
  const one = (id: string, tone: Alert["tone"], where: string, title: string, ago: number, long: number, to: string[], more: Partial<Kept> = {}): Kept => ({ id, tone, where, host: where || undefined, title, at: iso(now - ago), ended: iso(now - ago + long), by: "server", told: told(now - ago, 1, ...to), ...more })
  const list = [
    one("probe:web-prod:cpu-7", "warn", "web-prod", "CPU busy for 48 min", 30 * hour, 48 * min, ["c2"], { body: "Over 90%.", kind: "cpu", metric: "cpu", chart: { metric: "cpu", host: "web-prod" } }),
    one("probe:web-prod:health-2", "warn", "web-prod", "The health check of payments failed", 31 * hour, 6 * min, ["c1"], { kind: "health", container: "payments" }),
    one("host:db-prod:down-3", "bad", "db-prod", "Did not answer", 3 * day, 9 * min, ["c1", "desktop"], { body: "It restarted.", by: "mac", kind: "down" }),
    one("probe:db-prod:boot-1", "warn", "db-prod", "The server restarted", 3 * day, 0, ["c2"], { body: "It was off for 71 seconds.", kind: "restart" }),
    one("host:atlas:down-4", "bad", "atlas", "Did not answer", 3.6 * day, 7 * hour, ["c1", "desktop"], { body: "It was turned off.", by: "mac", kind: "down" }),
    one("backup:shop/uploads:failed-8", "bad", "", "Backup shop/uploads failed", 5 * day, 95 * min, ["c1", "desktop"], { body: "The next one worked.", by: "mac", kind: "backup" }),
    one("probe:mail:memory-2", "warn", "mail", "Memory over 92%", 9 * day, 2 * hour, ["c2"], { body: "Highest 95%.", kind: "memory", metric: "memory", chart: { metric: "memory", host: "mail" } }),
    one("probe:atlas:disk-3", "bad", "atlas", "Disk 88% full", 16.4 * day, 9 * hour, ["c1", "c2"], { body: "Then 48.6 GB were freed.", kind: "disk", metric: "disk", chart: { metric: "disk", host: "atlas" } }),
  ]
  // Enough for a second page.
  for (let i = 0; i < 31; i++) list.push(one(`probe:mail:old-${i}`, "warn", i % 3 ? "mail" : "web-prod", i % 2 ? "CPU busy for long" : "Memory over 92%", (19 + i * 6.5) * day, (25 + i * 7) * min, ["c2"], { kind: i % 2 ? "cpu" : "memory" }))
  return list
}

const rulesOf = (now: number): Rule[] => [
  { id: "disk", kind: "disk", by: "server", value: 85, minutes: 10, hosts: "all", channels: ["c1", "c2"], urgent: true, on: true, last: { at: iso(now - 190 * min), host: "vault-2" } },
  { id: "disk_soon", kind: "disk_soon", by: "server", days: 14, hosts: "all", channels: ["c2"], on: true, last: { at: iso(now - 27 * hour), host: "atlas" } },
  { id: "oom", kind: "oom", by: "server", hosts: "all", channels: ["c1", "c2"], on: true, last: { at: iso(now - 52 * min), host: "atlas" } },
  { id: "memory", kind: "memory", by: "server", value: 92, minutes: 10, hosts: "all", channels: ["c2"], on: true, last: { at: iso(now - 9 * day), host: "mail" } },
  { id: "cpu", kind: "cpu", by: "server", value: 90, minutes: 30, hosts: "all", channels: ["c2"], on: true, last: { at: iso(now - 64 * min), host: "mail" } },
  { id: "restart", kind: "restart", by: "server", hosts: "all", channels: ["c2"], on: true, last: { at: iso(now - 3 * day), host: "db-prod" } },
  { id: "container", kind: "container", by: "server", value: 3, minutes: 10, hosts: "all", channels: ["c1"], urgent: true, on: true, last: null },
  { id: "health", kind: "health", by: "server", hosts: ["web-prod"], channels: ["c1"], on: true, last: { at: iso(now - 31 * hour), host: "web-prod" } },
  { id: "down", kind: "down", by: "mac", minutes: 5, hosts: "all", channels: ["c1", "desktop"], urgent: true, on: true, last: { at: iso(now - 5 * hour - 3 * min), host: "staging" } },
  { id: "backup", kind: "backup", by: "mac", hosts: "all", channels: ["desktop"], on: true, last: { at: iso(now - 7 * hour), host: "" } },
  { id: "docker", kind: "docker", by: "mac", hosts: "all", channels: ["desktop"], on: true, last: { at: iso(now - 8 * min), host: "" } },
]

const channelsOf = (now: number): Channel[] => [
  { id: "c1", kind: "relay", name: "Relay", to: "Maya's phone", last: iso(now - 190 * min), ends: iso(now + 290 * day) },
  { id: "c2", kind: "slack", name: "Slack", to: "#server-room", last: iso(now - 64 * min) },
  { id: "desktop", kind: "desktop", name: "This Mac", to: "Notifications", last: iso(now - 7 * hour) },
]

const demos = ["normal", "calm", "failing", "ending", "ended", "nochannel", "empty"]

function fresh(demo: string): State {
  const now = Date.now()
  const s: State = { told: demo, relay: "done", alerts: [...open(now), ...ended(now)], rules: rulesOf(now), channels: channelsOf(now), settings: { quiet: { on: true, from: "23:00", to: "06:45" }, silent: true, peers: false, sending: {} }, connects: new Map(), n: 1 }
  const [relay, slack] = s.channels
  if (demo === "calm") s.alerts = ended(now)
  if (demo === "failing") {
    Object.assign(slack, { last: iso(now - 11 * hour), failed: { since: iso(now - 8 * hour), why: "Slack answers no_service: this webhook was removed or switched off", fix: "Make a new one in Slack, and put it in here", lost: 3 } })
    for (const a of s.alerts) if (Date.parse(a.at) > now - 8 * hour) a.told = a.told?.map((t) => (t.channel === "c2" ? { ...t, error: "Slack answers no_service" } : t))
  }
  if (demo === "ending") relay.ends = iso(now + 6 * day)
  if (demo === "ended") Object.assign(relay, { ends: iso(now - 2 * hour), failed: { since: iso(now - 2 * hour), why: "its key has ended", fix: "Connect Relay again", lost: 1 } })
  if (demo === "nochannel" || demo === "empty") {
    s.channels = s.channels.filter((c) => c.kind === "desktop")
    s.rules = s.rules.map((r) => ({ ...r, channels: r.by === "mac" ? ["desktop"] : [], last: null }))
    s.settings = { ...s.settings, silent: false, quiet: { on: false, from: "22:00", to: "07:00" } }
    s.alerts = demo === "empty" ? [] : open(now).filter((a) => !a.snoozed).map((a) => ({ ...a, told: a.told?.filter((t) => t.channel === "desktop") }))
  }
  return s
}

const known = new WeakMap<object, State>()
function stateOf(c: MonitorCtx): State {
  const want = asked(c, "told")
  let x = known.get(c.s)
  if (!x || (want && demos.includes(want) && want !== x.told)) known.set(c.s, (x = fresh(want && demos.includes(want) ? want : (process.env.MOCK_TOLD ?? "normal"))))
  x.relay = asked(c, "relay") ?? x.relay
  return x
}

// Docker's own alerts, asked at its routes.
async function docker(c: MonitorCtx, at: string): Promise<{ open: DockerAlert[]; ended: DockerAlert[] }> {
  const url = new URL("/v1/docker/alerts", c.url)
  if (at) url.searchParams.set("at", at)
  const route = dockerRoutes.find((r) => r.method === "GET" && r.pattern === "/v1/docker/alerts")!
  const answer = await route.handle({ ...c, url, p: {} } as unknown as DockerCtx)
  return answer.ok ? ((await answer.json()) as { open: DockerAlert[]; ended: DockerAlert[] }) : { open: [], ended: [] }
}
const ofDocker = (at: string, a: DockerAlert): Alert => ({ id: `docker:${at}:${a.id}`, tone: a.tone, urgent: a.urgent, where: at, host: at || undefined, title: a.title, body: a.body, at: a.at, ended: a.ended, told: a.told ? [{ channel: "desktop", at: a.at }] : [], by: "mac", kind: a.kind, container: a.container, snoozed: a.snoozed, waiting: a.waiting })

async function everything(c: MonitorCtx, x: State): Promise<Alert[]> {
  const places = x.told === "calm" || x.told === "empty" ? [] : ["", ...(c.s.dockerServers ?? []).map((p) => p.at)]
  const theirs = await Promise.all(places.map(async (at) => {
    const l = await docker(c, at)
    return [...l.open, ...l.ended].map((a) => ofDocker(at, a))
  }))
  return [...x.alerts, ...theirs.flat()]
}

const short = (a: Kept): Alert => ({ ...a, todo: undefined, chart: undefined }) as Alert
const noAlert = () => fail(404, "not_found", "There is no such alert any more.")

const names: Record<ChannelKind, string> = { relay: "Relay", slack: "Slack", discord: "Discord", ntfy: "ntfy", email: "Email", webhook: "Webhook", desktop: "This Mac" }
// hints say where a channel goes, without what is secret in its address.
function hint(q: ChannelInput): string {
  if (q.kind === "email") return q.mail?.to ?? ""
  try {
    const u = new URL(q.url ?? "")
    return q.kind === "ntfy" ? u.host : q.kind === "webhook" ? u.host : ""
  } catch {
    return ""
  }
}
// How the test of a channel goes, by the words in its address.
const addresses = new WeakMap<Channel, string>()

function badChannel(q: ChannelInput): Response | undefined {
  if (q.url && !/^https?:\/\//.test(q.url)) return fail(400, "bad_request", "The address must begin with https://.")
  if (q.kind === "slack" && q.url && !q.url.includes("slack.com") && !q.url.includes("wrong") && !q.url.includes("wall")) return fail(400, "bad_request", "That is not a webhook of Slack: it begins with https://hooks.slack.com/.")
  return undefined
}

export const alertsRoutes: MonitorRoute[] = [
  {
    method: "GET",
    pattern: "/v1/alerts",
    handle: async (c) => {
      const all = await everything(c, stateOf(c))
      const over = all.filter((a) => a.ended).sort((a, b) => Date.parse(b.ended!) - Date.parse(a.ended!))
      const before = Date.parse(c.url.searchParams.get("ended_before") ?? "") || Infinity
      return json(200, { open: all.filter((a) => !a.ended).map(short), ended: over.filter((a) => Date.parse(a.ended!) < before).slice(0, 20).map(short), ended_total: over.length })
    },
  },
  { method: "GET", pattern: "/v1/alerts/rules", handle: (c) => json(200, { rules: stateOf(c).rules }) },
  {
    method: "POST",
    pattern: "/v1/alerts/rules",
    handle: async (c) => {
      const x = stateOf(c)
      const r: Rule = { ...(await c.body<Rule>()), id: `r${++x.n}`, last: null }
      x.rules.push(r)
      return json(201, r)
    },
  },
  {
    method: "PUT",
    pattern: "/v1/alerts/rules/{id}",
    handle: async (c) => {
      const x = stateOf(c)
      const i = x.rules.findIndex((r) => r.id === c.p.id)
      if (i < 0) return fail(404, "not_found", "There is no such rule any more.")
      x.rules[i] = { ...x.rules[i], ...(await c.body<Rule>()), id: c.p.id, last: x.rules[i].last }
      return json(200, x.rules[i])
    },
  },
  {
    method: "DELETE",
    pattern: "/v1/alerts/rules/{id}",
    handle: (c) => {
      const x = stateOf(c)
      const no = c.confirm(`rule:${c.p.id}`, "Nobody is told by this rule any more.")
      if (no) return no
      x.rules = x.rules.filter((r) => r.id !== c.p.id)
      return new Response(null, { status: 204 })
    },
  },
  { method: "GET", pattern: "/v1/alerts/channels", handle: (c) => json(200, { channels: stateOf(c).channels }) },
  {
    method: "POST",
    pattern: "/v1/alerts/channels",
    handle: async (c) => {
      const x = stateOf(c)
      const q = await c.body<ChannelInput>()
      const no = badChannel(q)
      if (no) return no
      const ch: Channel = { id: `c${++x.n + 10}`, kind: q.kind, name: q.name || names[q.kind], to: hint(q), mail: q.mail }
      addresses.set(ch, `${q.url ?? ""} ${q.mail?.server ?? ""}`)
      if (!x.channels.some((k) => k.kind !== "desktop")) x.rules = x.rules.map((r) => ({ ...r, channels: [...(r.channels ?? []), ch.id] }))
      x.channels.push(ch)
      return json(201, ch)
    },
  },
  {
    method: "PUT",
    pattern: "/v1/alerts/channels/{id}",
    handle: async (c) => {
      const ch = stateOf(c).channels.find((k) => k.id === c.p.id)
      if (!ch) return fail(404, "not_found", "There is no such channel any more.")
      const q = await c.body<ChannelInput>()
      const no = badChannel(q)
      if (no) return no
      if (q.url || q.mail) {
        ch.to = hint(q)
        ch.mail = q.mail
        addresses.set(ch, `${q.url ?? ""} ${q.mail?.server ?? ""}`)
      }
      ch.name = q.name || ch.name
      return json(200, ch)
    },
  },
  {
    method: "DELETE",
    pattern: "/v1/alerts/channels/{id}",
    handle: (c) => {
      const x = stateOf(c)
      const no = c.confirm(`channel:${c.p.id}`, "This needs a yes.")
      if (no) return no
      x.channels = x.channels.filter((k) => k.id !== c.p.id)
      x.rules = x.rules.map((r) => ({ ...r, channels: (r.channels ?? []).filter((k) => k !== c.p.id) }))
      return new Response(null, { status: 204 })
    },
  },
  {
    method: "POST",
    pattern: "/v1/alerts/channels/{id}/test",
    handle: async (c) => {
      const ch = stateOf(c).channels.find((k) => k.id === c.p.id)
      if (!ch) return fail(404, "not_found", "There is no such channel any more.")
      await sleep(1_400)
      if (ch.kind === "desktop") return json(200, { mac: { ok: true }, hosts: [] })
      const to = addresses.get(ch) ?? ""
      const wrong = to.includes("wrong") || !!ch.failed
      const why = ch.kind === "slack" ? "Slack answers no_service: this webhook was removed or switched off" : `${names[ch.kind]} answers 404: there is nothing at this address`
      const hosts = hostsOf(c).filter((h) => h.state === "ok").map((h) => (wrong ? { host: h.host, ok: false, error: why } : to.includes("wall") && h.host === "atlas" ? { host: h.host, ok: false, error: "no answer within 20 seconds. A firewall may keep this server from going out" } : { host: h.host, ok: true }))
      if (!wrong) Object.assign(ch, { last: iso(Date.now()), failed: null })
      return json(200, { mac: wrong ? { ok: false, error: why } : { ok: true }, hosts })
    },
  },
  {
    method: "POST",
    pattern: "/v1/alerts/channels/relay/connect",
    handle: async (c) => {
      const x = stateOf(c)
      await sleep(700)
      const id = crypto.randomUUID().slice(0, 8)
      x.connects.set(id, { began: Date.now(), end: x.relay })
      return json(200, connectOf(x, id))
    },
  },
  { method: "GET", pattern: "/v1/alerts/channels/relay/connect/{id}", handle: (c) => (stateOf(c).connects.has(c.p.id) ? json(200, connectOf(stateOf(c), c.p.id)) : fail(404, "not_found", "That request is over. Ask again.")) },
  { method: "GET", pattern: "/v1/alerts/settings", handle: (c) => json(200, sendingOf(c)) },
  {
    method: "PUT",
    pattern: "/v1/alerts/settings",
    handle: async (c) => {
      const x = stateOf(c)
      x.settings = { ...x.settings, ...(await c.body<Alerting>()) }
      return json(200, sendingOf(c))
    },
  },
  {
    method: "GET",
    pattern: "/v1/alerts/{id}",
    handle: async (c) => {
      const x = stateOf(c)
      const a = x.alerts.find((y) => y.id === c.p.id) ?? (await everything(c, x)).find((y) => y.id === c.p.id)
      return a ? json(200, a) : noAlert()
    },
  },
  {
    method: "POST",
    pattern: "/v1/alerts/{id}/snooze",
    handle: async (c) => {
      const q = await c.body<{ hours?: number; always?: boolean }>()
      return snooze(c, q.always ? { always: true } : { until: iso(Date.now() + (q.hours ?? 1) * hour) }, q.always ? "always" : q.hours === 1 ? "1h" : "tomorrow")
    },
  },
  { method: "DELETE", pattern: "/v1/alerts/{id}/snooze", handle: (c) => snooze(c, null) },
]

async function snooze(c: MonitorCtx, how: Alert["snoozed"], docker?: string): Promise<Response> {
  const own = /^docker:(.*):([^:]+)$/.exec(c.p.id)
  if (own) {
    const url = new URL("/v1/docker/alerts", c.url)
    if (own[1]) url.searchParams.set("at", own[1])
    const route = dockerRoutes.find((r) => r.method === "POST" && r.pattern === `/v1/docker/alerts/{id}/${how ? "snooze" : "wake"}`)!
    const answer = await route.handle({ ...c, url, p: { id: own[2] }, body: async () => ({ for: docker }) } as unknown as DockerCtx)
    return answer.ok ? json(200, ofDocker(own[1], (await answer.json()) as DockerAlert)) : answer
  }
  const a = stateOf(c).alerts.find((y) => y.id === c.p.id)
  if (!a) return noAlert()
  a.snoozed = how
  return json(200, short(a))
}

function sendingOf(c: MonitorCtx): Alerting {
  const word = (s: string) => (s === "ok" || s === "starting" ? "ok" : s === "outdated" ? "old" : "waiting") as "ok" | "old" | "waiting"
  return { ...stateOf(c).settings, sending: Object.fromEntries(hostsOf(c).filter((h) => h.state !== "off").map((h) => [h.host, word(h.state)])) }
}

function connectOf(x: State, id: string): RelayConnect {
  const k = x.connects.get(id)!
  const over = Date.now() - k.began > 6_000 && k.end !== "waiting"
  const joined = k.end === "no_phone" && Date.now() - k.began > 20_000
  if (over && (k.end === "done" || k.end === "no_phone")) {
    const now = Date.now()
    const old = x.channels.find((c) => c.kind === "relay")
    if (old) Object.assign(old, { failed: null, ends: iso(now + 365 * day) })
    else {
      x.channels.unshift({ id: "c1", kind: "relay", name: "Relay", to: "", ends: iso(now + 365 * day) })
      x.rules = x.rules.map((r) => (r.channels?.some((k) => k !== "desktop") ? r : { ...r, channels: ["c1", ...(r.channels ?? [])] }))
      x.settings = { ...x.settings, silent: true }
    }
    const joinedNow = k.end === "done" || joined
    Object.assign(x.channels.find((c) => c.kind === "relay")!, { to: joinedNow ? "Maya's phone" : "No phone yet", no_phone: !joinedNow })
  }
  return { id, url: "https://relay.example.com/connect/K7QM", code: "K7QM-42XD", state: joined ? "done" : over ? (k.end as RelayConnect["state"]) : "waiting" }
}
