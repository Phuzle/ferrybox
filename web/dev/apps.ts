// The mock's Apps (/v1/apps, part 4 onwards), for the Apps screens (T-117).
// Answer shapes follow apps-api section 1 and the part 4 base (lists come
// wrapped: {"apps": [...]}, {"versions": [...]}, {"deployments": [...]});
// the shapes no part fixes yet are the screens' own (see pages/apps/api.ts).
//
// ?apps=<world> on the page's address (or MOCK_APPS) picks what there is,
// until another one is given:
//
//	little        a few apps: one deploying now, one that went back, one stopped
//	none          no apps yet; web-prod takes apps
//	nohost        no apps and no host takes apps yet
//	many          40 apps on two hosts, every state
//	down          web-prod does not answer; its deployment is "not known"
//	slow          as the first, every answer 4 s late (loading states)
//	failed        every Apps route answers 500
//
// Each world keeps its changes in memory until the mock restarts. In New
// app, an image with "private" in it needs a login (apps-code.ts), "missing" is not
// found, and "fail" deploys but goes back at the health check. pi can be
// switched on for apps; db-prod is refused (another program holds 80/443).

import type {
  AppPatch,
  App,
  AppsHost,
  Container,
  Database,
  Deployment,
  Domain,
  Environment,
  HostCheck,
  Kind,
  NewApp,
  Plan,
  PlanChange,
  Restore,
  Service,
  SourceRef,
  State,
  Step,
  SaveTemplate,
  Template,
  Variable,
  VariableChange,
  VariableDiff,
  VariableRevision,
  Version,
} from "../src/pages/apps/api"
import type { LogLine } from "../src/lib/docker-api"
import { dnsLeads } from "./dns"
import { codeCompose, codeProblem, codeRoutes, needsLogin } from "./apps-code"
import { iso } from "./fixtures/types"
import { asked, json, sleep } from "./monitor"

const MB = 1024 ** 2
const GB = 1024 ** 3
const sec = 1_000
const min = 60 * sec
const hour = 60 * min
const day = 24 * hour
const ago = (ms: number) => iso(Date.now() - ms)
const ahead = (ms: number) => iso(Date.now() + ms)

type Kinds = "apps.deploy.live" | "apps.deploy.went_back" | "apps.deploy.stopped" | "apps.deploy.broken" | "apps.cert.expiring"

export type AppsCtx = {
  req: Request
  url: URL
  p: Record<string, string>
  body: <T>() => Promise<T>
  // confirm answers ask's Response without ?confirm=, undefined with a good
  // token for target, and a 409 with a stale one.
  confirm: (target: string, ask: (confirm: string, expires: string) => Response) => Response | undefined
  unlocked: () => boolean
  tell: (n: { kind: Kinds; severity: "success" | "warning" | "error"; title: string; body?: string; link?: string; key?: string }) => void
  changed: (kind: string, id?: number) => void
}
export type AppsRoute = { method: string; pattern: string; handle: (c: AppsCtx) => Response | Promise<Response> }

// Every error answers {code, error}: a machine word and a sentence, as the daemon does.
const sentence = (s: string) => {
  const t = s.trim()
  const c = t.charAt(0).toUpperCase() + t.slice(1)
  return /[.?!]$/.test(c) ? c : `${c}.`
}
const codeOf = (status: number) => (status === 404 ? "not_found" : status === 400 ? "bad_request" : status === 423 ? "locked" : "failed")
const fail = (status: number, error: string, code?: string, more: object = {}) => json(status, { error: sentence(error), code: code ?? codeOf(status), ...more })
const askAgain = (error: string, more: object = {}) => (confirm: string, expires: string) => json(409, { error: sentence(error), code: "confirm_needed", confirm, expires, ...more })
const locked = () => fail(423, "To send passwords and keys, type your dashboard password.", "locked")

// ---- what there is

const ips: Record<string, string> = { "web-prod": "203.0.113.10", staging: "203.0.113.20", pi: "192.0.2.30", "db-prod": "10.0.4.12" }

type Vars = { revision: number; vars: Variable[]; secrets: Record<string, string>; history: VariableRevision[]; at: Map<number, { vars: Variable[]; secrets: Record<string, string> }> }
type Running = { at: number; fail: boolean; images: string[] }

type World = {
  apps: App[]
  hosts: AppsHost[]
  deployments: Deployment[]
  versions: Map<number, Version[]>
  vars: Map<number, Vars>
  restores: Map<number, Restore & { at: number; app: string; env: string; in_use_from?: string; in_use_to?: string }>
  running: Map<number, Running>
  added: Map<string, number>
  ids: { env: number; app: number; dep: number; ver: number; restore: number }
  out?: Pick<AppsCtx, "tell" | "changed">
}

const steps: State[] = ["waiting", "checking", "fetching", "switching", "live"]
const stepFor = 3 * sec

function newWorld(): World {
  return { apps: [], hosts: [], deployments: [], versions: new Map(), vars: new Map(), restores: new Map(), running: new Map(), added: new Map(), ids: { env: 0, app: 0, dep: 0, ver: 0, restore: 0 } }
}

const svc = (name: string, kind: Kind, more: Partial<Service> = {}): Service => ({ name, kind, parallel: false, ...(kind === "web" && { port: 3000 }), ...more })

function domain(name: string, host: string, service: string, state: Domain["dns"]["state"] = "ok", more: Partial<Domain> = {}): Domain {
  const ip = ips[host] ?? "203.0.113.99"
  return {
    name,
    service,
    dns: { state, want: { name, type: "A", values: [ip], ttl: 300 }, have: state === "ok" ? [ip] : state === "wrong" ? ["198.51.100.7"] : undefined, ports: true, checked: state === "unchecked" ? "" : ago(20 * min) },
    certificate: state === "ok" ? { domain: name, issuer: "Let's Encrypt R11", not_before: ago(30 * day), not_after: ahead(60 * day) } : undefined,
    ...more,
  }
}

function containers(a: App, e: Environment, state = "running", since = ago(3 * day)): void {
  const host = e.hosts[0].host
  for (const s of a.services) {
    s.containers = (s.containers ?? []).filter((c) => c.environment !== e.name)
    if (!e.current) continue
    const c: Container = { host, environment: e.name, name: `${a.name}_${e.name}_${s.name}_v${e.current}`, version: e.current, state: s.kind === "job" ? "exited" : state, health: s.kind === "web" && state === "running" ? "healthy" : undefined, started: since }
    s.containers.push(c)
  }
}

function addVersion(w: World, a: App, e: Environment, n: number, made: string, images?: string[]): Version {
  const v: Version = {
    id: ++w.ids.ver,
    app: a.name,
    environment: e.name,
    number: n,
    sum: crypto.randomUUID().replaceAll("-", "").slice(0, 16),
    changed: n === 1 ? undefined : ["web: a new image"],
    images: a.services.map((s, i) => ({ service: s.name, ref: images?.[i] ?? imageOf(a, s, n), digest: `sha256:${(n * 7919 + i).toString(16).padStart(12, "0")}`, platform: "linux/amd64" })),
    services: a.services.map((s) => ({ ...s, containers: undefined })),
    variables_revision: e.variables_revision,
    from: { source: a.source },
    made,
  }
  const list = w.versions.get(e.id) ?? []
  list.unshift(v)
  w.versions.set(e.id, list)
  return v
}

function imageOf(a: App, s: Service, n: number): string {
  if (s.kind === "data") return s.name.includes("redis") ? "redis:7.4" : "postgres:17"
  if (a.source.kind === "image" && a.source.image) return a.source.image
  return `ghcr.io/example/${a.name}-${s.name}:1.${n}`
}

// hidden is the history as the route gives it (T-113, change 3): no old or
// new value of a name that is secret now, or at a later revision.
function hidden(v: Vars): VariableRevision[] {
  const secretNow = new Set(v.vars.filter((x) => x.secret).map((x) => x.name))
  return v.history.map((r) => ({
    ...r,
    changes: r.changes.map((c) => {
      const later = secretNow.has(c.name) || v.history.some((o) => o.revision > r.revision && o.changes.some((x) => x.name === c.name && x.secret))
      return later ? { name: c.name, change: c.change, secret: c.secret } : c
    }),
  }))
}

function vars(w: World, e: Environment): Vars {
  let v = w.vars.get(e.id)
  if (!v) {
    const t = ago(9 * day)
    const list: Variable[] = [
      { name: "NODE_ENV", secret: false, value: e.name, revision: 1, changed: t },
      { name: "LOG_LEVEL", secret: false, value: "info", revision: 3, changed: ago(2 * day) },
      { name: "DATABASE_URL", secret: true, set: true, revision: 1, changed: t },
      { name: "SMTP_PASSWORD", secret: true, set: true, revision: 3, changed: ago(2 * day) },
    ]
    const secrets = { DATABASE_URL: `postgres://app:made-up@db:5432/${e.app}`, SMTP_PASSWORD: "made-up-mail-password" }
    v = {
      revision: 3,
      vars: list,
      secrets,
      history: [
        { revision: 3, made: ago(2 * day), changes: [{ name: "LOG_LEVEL", change: "changed", secret: false, old: "debug", new: "info" }, { name: "SMTP_PASSWORD", change: "changed", secret: true }] },
        // Saved as plain text first; the history route hides that value now.
        { revision: 2, made: ago(5 * day), changes: [{ name: "SMTP_PASSWORD", change: "added", secret: false, new: "made-up-mail-password" }] },
        { revision: 1, made: t, changes: [{ name: "NODE_ENV", change: "added", secret: false, new: e.name }, { name: "LOG_LEVEL", change: "added", secret: false, new: "debug" }, { name: "DATABASE_URL", change: "added", secret: true }] },
      ],
      at: new Map(),
    }
    v.at.set(1, { vars: [list[0], { ...list[1], value: "debug", revision: 1, changed: t }, list[2]], secrets: { DATABASE_URL: secrets.DATABASE_URL } })
    v.at.set(2, { vars: [list[0], { ...list[1], value: "debug", revision: 1, changed: t }, list[2], { name: "SMTP_PASSWORD", secret: false, value: secrets.SMTP_PASSWORD, revision: 2, changed: ago(5 * day) }], secrets: { DATABASE_URL: secrets.DATABASE_URL } })
    v.at.set(3, { vars: structuredClone(list), secrets: { ...secrets } })
    w.vars.set(e.id, v)
  }
  return v
}

type AppSpec = {
  name: string
  title?: string
  source: SourceRef
  services: Service[]
  envs: { name: string; host: string; current: number; domains?: Domain[]; last?: Partial<Deployment> & { state: State }; stopped?: boolean; since?: number }[]
  made?: number
}

function makeApp(w: World, spec: AppSpec): App {
  const a: App = { id: ++w.ids.app, name: spec.name, title: spec.title ?? "", source: spec.source, services: structuredClone(spec.services), environments: [], created: ago(spec.made ?? 40 * day) }
  for (const es of spec.envs) {
    const e: Environment = { id: ++w.ids.env, app: a.name, name: es.name, hosts: [{ host: es.host }], domains: es.domains ?? [], current: es.current, variables_revision: 3, updates: "tell", created: a.created }
    a.environments.push(e)
    for (let n = 1; n <= es.current; n++) addVersion(w, a, e, n, ago((es.current - n + 1) * 4 * day + (es.since ?? 0)))
    if (es.current || es.last) {
      const last = es.last ?? { state: "live" as State }
      const started = Date.now() - (es.since ?? 3 * day)
      const d = deployment(w, a, e, Math.max(0, es.current - (last.state === "live" ? 1 : 0)), last.state === "live" ? es.current : es.current + 1, started)
      Object.assign(d, last)
      if (last.state !== "unknown") d.steps = stepsTo(d.state, started, d.state === "live" ? "live" : (last.known ?? "switching"))
      else d.steps = stepsTo("switching", started, "switching", true)
      if (d.state !== "unknown") d.ended = iso(started + 40 * sec)
      if (d.state !== "live" && d.state !== "unknown") addVersion(w, a, e, d.to, iso(started))
    }
    containers(a, e, es.stopped ? "exited" : "running", ago(es.since ?? 3 * day))
    if (es.stopped) e.stopped = true
  }
  w.apps.push(a)
  return a
}

function deployment(w: World, a: App, e: Environment, from: number, to: number, started = Date.now(), why = "deploy"): Deployment {
  const d: Deployment = { id: ++w.ids.dep, run: crypto.randomUUID().slice(0, 8), app: a.name, environment: e.name, host: e.hosts[0].host, from, to, state: "waiting", steps: [{ state: "waiting", started: iso(started) }], why, started: iso(started) }
  w.deployments.unshift(d)
  e.deployment = d
  return d
}

// stepsTo is the steps up to (and with) last; an end state adds its own.
function stepsTo(end: State, started: number, last: State, open = false): Step[] {
  const upTo = steps.indexOf(last === "live" ? "switching" : last)
  const out: Step[] = steps.slice(0, upTo + 1).map((s, i) => ({ state: s, started: iso(started + i * stepFor), ended: open && i === upTo ? undefined : iso(started + (i + 1) * stepFor) }))
  if (end !== last || end === "live") out.push({ state: end, started: iso(started + (upTo + 1) * stepFor), ended: iso(started + (upTo + 1) * stepFor) })
  return out
}

// ---- the worlds

const webAndDb = [svc("web", "web"), svc("worker", "worker"), svc("db", "data", { volumes: ["db-data"] })]

function little(w: World, down = false) {
  w.hosts = [
    { host: "web-prod", on: true, since: ago(60 * day), platform: "linux/amd64", proxy: "caddy 2.10", apps: 0, ...(down && { unreachable: "web-prod has not answered for 6 minutes." }) },
    { host: "staging", on: true, since: ago(50 * day), platform: "linux/amd64", proxy: "caddy 2.10", apps: 0 },
    { host: "pi", on: false, platform: "linux/arm64", apps: 0 },
    { host: "db-prod", on: false, platform: "linux/amd64", apps: 0, blocked: "nginx holds ports 80 and 443 there." },
  ]
  makeApp(w, {
    name: "shop",
    title: "The shop",
    source: { kind: "template", template: "web-and-db", answers: { image: "ghcr.io/example/shop:latest" } },
    services: webAndDb,
    envs: [
      {
        name: "production",
        host: "web-prod",
        current: 7,
        domains: [domain("shop.example.com", "web-prod", "web"), domain("www.shop.example.com", "web-prod", "web", "ok", { service: undefined, redirect_to: "shop.example.com" })],
        ...(down && { last: { state: "unknown", known: "switching", code: "no_answer", heard: ago(6 * min) }, since: 7 * min }),
      },
      { name: "staging", host: "staging", current: 9, domains: [domain("shop.staging.example.com", "staging", "web", "ok", { password: true })] },
    ],
  })
  makeApp(w, {
    name: "notes",
    source: { kind: "compose", compose: "services:\n  web:\n    image: ghcr.io/example/notes:2\n" },
    services: [svc("web", "web", { port: 8080 })],
    envs: [{ name: "production", host: "staging", current: 3, domains: [domain("notes.example.com", "staging", "web", "missing")], last: { state: "went_back", code: "health" }, since: 2 * hour }],
  })
  makeApp(w, {
    name: "reports",
    title: "Nightly reports",
    source: { kind: "image", image: "ghcr.io/example/reports:4" },
    services: [svc("send", "job"), svc("redis", "data", { volumes: ["redis-data"] })],
    envs: [{ name: "production", host: down ? "staging" : "web-prod", current: 4, stopped: true, last: { state: "stopped", code: "by_user" }, since: 6 * day }],
  })
  const blog = makeApp(w, {
    name: "blog",
    source: { kind: "code", via: "gh", repo: "example/blog", branch: "main" },
    services: [svc("web", "web", { port: 2368 }), svc("db", "data", { volumes: ["blog-db"] })],
    envs: [{ name: "production", host: "web-prod", current: 1, domains: [domain("blog.example.com", "web-prod", "web", "ok", { certificate: { domain: "blog.example.com", issuer: "Let's Encrypt R11", not_before: ago(80 * day), not_after: ahead(9 * day) } })] }],
  })
  if (!down) start(w, blog, blog.environments[0], ["ghcr.io/example/blog:2"])
  count(w)
}

const words = ["shop", "blog", "wiki", "notes", "crm", "status", "search", "mail", "chat", "files", "billing", "docs", "forms", "maps", "jobs", "track", "media", "auth", "queue", "photos"]

function many(w: World) {
  little(w)
  w.apps = w.apps.filter((a) => a.name !== "blog")
  w.running.clear()
  const states: (State | undefined)[] = ["broken", "went_back", "stopped", undefined, undefined, undefined, "live", undefined, "unknown", undefined]
  for (let i = 0; w.apps.length < 40; i++) {
    const name = `${words[i % words.length]}${i >= words.length ? `-${Math.floor(i / words.length) + 1}` : ""}`
    if (w.apps.some((a) => a.name === name)) continue
    const host = i % 3 === 0 ? "staging" : "web-prod"
    const st = states[i % states.length]
    const dState: Domain["dns"]["state"] = i % 11 === 4 ? "wrong" : i % 13 === 5 ? "missing" : "ok"
    const cert = i % 9 === 7 ? { certificate: { domain: `${name}.example.com`, issuer: "Let's Encrypt R11", not_before: ago(85 * day), not_after: ahead(3 * day), renew_error: "acme: too many requests for this domain" } } : {}
    makeApp(w, {
      name,
      title: i % 4 === 0 ? `${name[0].toUpperCase()}${name.slice(1)} for the team` : "",
      source: i % 2 ? { kind: "image", image: `ghcr.io/example/${name}:${i % 5}` } : { kind: "compose", compose: `services:\n  web:\n    image: ghcr.io/example/${name}\n` },
      services: i % 4 === 1 ? webAndDb : [svc("web", "web")],
      made: (i + 2) * day,
      envs: [
        {
          name: "production",
          host,
          current: (i % 12) + 1,
          domains: [domain(`${name}.example.com`, host, "web", dState, cert)],
          stopped: st === "stopped",
          ...(st && st !== "live" && { last: st === "unknown" ? { state: st, known: "fetching", code: "helper_gone", heard: ago(15 * min) } : { state: st, code: st === "broken" ? "back_failed" : st === "stopped" ? "by_user" : "health" } }),
          since: (i % 7) * hour + hour,
        },
      ],
    })
  }
  const busy = w.apps.find((a) => a.name === "docs")
  if (busy) start(w, busy, busy.environments[0], [`ghcr.io/example/docs:9`])
  count(w)
}

function count(w: World) {
  for (const h of w.hosts) h.apps = w.apps.filter((a) => a.environments.some((e) => e.hosts[0].host === h.host)).length
}

const worlds = new Map<string, World>()

function world(name: string): World {
  let w = worlds.get(name)
  if (w) return w
  w = newWorld()
  if (name === "none" || name === "nohost") {
    little(w)
    w.apps = []
    w.deployments = []
    w.running.clear()
    if (name === "nohost") for (const h of w.hosts) Object.assign(h, { on: false, since: undefined, proxy: undefined })
    count(w)
  } else if (name === "many") many(w)
  else little(w, name === "down")
  worlds.set(name, w)
  return w
}

// ---- deployments that move on

function start(w: World, a: App, e: Environment, images: string[], failing = false, why = "deploy", to?: number): Deployment {
  const d = deployment(w, a, e, e.current, to ?? Math.max(e.current, ...(w.versions.get(e.id) ?? []).map((v) => v.number)) + 1, Date.now(), why)
  if (!to) addVersion(w, a, e, d.to, iso(Date.now()), images)
  w.running.set(d.id, { at: Date.now(), fail: failing, images })
  return d
}

function advance(w: World, d: Deployment) {
  const r = w.running.get(d.id)
  if (!r) return
  const i = Math.floor((Date.now() - r.at) / stepFor)
  const before = d.state
  const a = w.apps.find((x) => x.name === d.app)
  const e = a?.environments.find((x) => x.name === d.environment)
  if (r.fail && i >= 4) {
    d.state = "went_back"
    d.code = "health"
    d.error = "web never became healthy: GET / answered 502 three times. Version " + d.from + " runs again."
    d.steps = stepsTo("went_back", r.at, "switching")
  } else {
    d.state = steps[Math.min(i, steps.length - 1)]
    d.steps = d.state === "live" ? stepsTo("live", r.at, "live") : stepsTo(d.state, r.at, d.state, true)
  }
  d.heard = iso(Date.now())
  if (d.state === before) return
  w.out?.changed("apps.deployment.log", d.id)
  w.out?.changed("apps.deployment", d.id)
  if (d.state !== "live" && d.state !== "went_back") return
  d.ended = iso(Date.now())
  w.running.delete(d.id)
  if (a && e) {
    if (d.state === "live") {
      e.current = d.to
      containers(a, e, "running", iso(Date.now()))
    }
    const link = `/apps/deployments/${d.id}`
    const key = `app:${a.name}:${e.name}`
    w.out?.tell(
      d.state === "live"
        ? { kind: "apps.deploy.live", severity: "success", title: `${a.name} is live: version ${d.to}`, link, key }
        : { kind: "apps.deploy.went_back", severity: "error", title: `${a.name} went back to version ${d.from}`, body: d.error, link, key }
    )
  }
  w.out?.changed("apps")
}

setInterval(() => {
  for (const w of worlds.values()) for (const id of [...w.running.keys()]) {
    const d = w.deployments.find((x) => x.id === id)
    if (d) advance(w, d)
  }
}, 1_000)

const clock = (ms: number) => new Date(ms).toTimeString().slice(0, 8)

function logOf(w: World, d: Deployment): string {
  const out: string[] = []
  const at = (s: Step) => clock(Date.parse(s.started))
  const r = w.running.get(d.id)
  const images = r?.images ?? w.versions.get(w.apps.find((a) => a.name === d.app)?.environments.find((e) => e.name === d.environment)?.id ?? 0)?.find((v) => v.number === d.to)?.images.map((i) => i.ref) ?? []
  for (const s of d.steps) {
    const t = at(s)
    if (s.state === "waiting") out.push(`${t} helper: started on ${d.host}, run ${d.run}`, `${t} helper: version ${d.to} of ${d.app} (${d.environment}), from version ${d.from || "none"}`)
    if (s.state === "checking") out.push(`${t} check: ${d.host} has 2.1 GB of memory and 14 GB of disk free`, `${t} check: the compose file of version ${d.to} is valid`)
    if (s.state === "fetching") for (const i of images.length ? images : ["(no image)"]) out.push(`${t} fetch: ${i}: pulled`)
    if (s.state === "switching") out.push(`${t} switch: starting version ${d.to}`, `${t} switch: web is healthy`, `${t} switch: Caddy sends the domains to version ${d.to}`)
    if (s.state === "live") out.push(`${t} live: version ${d.to} is live${d.from ? `; version ${d.from} is kept to go back to` : ""}`)
    if (s.state === "went_back") out.push(`${t} error: web: GET / answered 502 (3 of 3)`, `${t} back: version ${d.from} runs again; version ${d.to} is stopped`)
    if (s.state === "stopped") out.push(`${t} stop: stopped before the switch; nothing changed`)
  }
  if (d.state === "unknown") out.push(`${clock(Date.parse(d.heard ?? d.started))} (ferrybox has heard nothing from ${d.host} since)`)
  return out.join("\n") + "\n"
}

// ---- plans

function foundServices(src: SourceRef, w: World, port?: number): Service[] {
  if (src.kind === "code") return foundServices({ kind: "compose", compose: codeCompose }, w)
  if (src.kind === "image") return [svc("web", "web", { port: port ?? 3000 })]
  if (src.kind === "template") return templates.find((t) => t.name === src.template)?.kinds.map((k, i) => svc(k === "data" ? "db" : i === 0 ? "web" : k, k)) ?? []
  void w
  return composeServices(src.compose ?? "").map(([n]) => svc(n, /db|postgres|mysql|redis|mongo/.test(n) ? "data" : /worker|queue/.test(n) ? "worker" : /cron|job|migrate/.test(n) ? "job" : "web"))
}

// composeServices is each service of a compose file's services block, with
// its image (a rough reading: enough for the mock).
function composeServices(text: string): [name: string, image: string][] {
  const block = /^services:\s*\n((?:[ \t].*\n?|\s*\n)*)/m.exec(text)?.[1] ?? ""
  return [...block.matchAll(/^ {2}([a-z0-9_-]+):\s*\n((?: {4,}.*\n?)*)/gm)].map((m) => [m[1], /image:\s*(\S+)/.exec(m[2])?.[1] ?? ""])
}

function planOf(w: World, host: string, app: string, env: string, from: number, services: Service[], images: string[], more: Partial<Plan> = {}): Plan {
  const changes: PlanChange[] = services.map((s, i) => ({ service: s.name, kind: s.kind, change: from === 0 ? "new" : s.kind === "data" ? "same" : "image", ...(from > 0 && s.kind !== "data" && { old: images[i]?.replace(/:[^:]*$/, ":old"), new: images[i] }) }))
  const data = services.filter((s) => s.kind === "data").map((s) => s.name)
  const to: Version = {
    id: 0,
    app,
    environment: env,
    number: from + 1,
    sum: "",
    images: services.map((s, i) => ({ service: s.name, ref: images[i] ?? "", digest: "", platform: "linux/amd64" })),
    services,
    variables_revision: 3,
    from: { source: { kind: "image" } },
    made: iso(Date.now()),
  }
  void w
  return {
    app,
    environment: env,
    host,
    from,
    to,
    services: changes,
    room: { disk_free: 14 * GB, disk_needed: 420 * MB, memory_free: 2.1 * GB, memory_needed: 180 * MB * services.length },
    backups: from > 0 ? data : [],
    rehearsal: false,
    gap: false,
    ...more,
  }
}

const templates: Template[] = [
  { name: "static-site", title: "Static website", what: "A web server for a folder of files.", kinds: ["web"] },
  {
    name: "web-and-db",
    title: "Web app with a database",
    what: "Your image, with PostgreSQL beside it and a daily backup.",
    kinds: ["web", "data"],
    questions: [
      { name: "image", label: "Image of the web app", default: "ghcr.io/example/web:latest" },
      { name: "db_password", label: "Database password", secret: true, made_up: true },
    ],
  },
  {
    name: "automation",
    title: "Workflow automation",
    what: "A tool that runs small jobs on a schedule or when something happens, with its own database.",
    kinds: ["web", "worker", "data"],
    questions: [
      { name: "timezone", label: "Time zone", default: "UTC" },
      { name: "key", label: "Encryption key", secret: true, made_up: true },
    ],
  },
]

const nameRe = /^[a-z][a-z0-9-]{0,29}$/
const reserved = ["new", "check", "deployments", "hosts", "domains", "templates", "code", "github", "builds", "registry-logins"]

function badName(w: World, name: string): Response | undefined {
  if (!nameRe.test(name)) return fail(400, `${name || "(empty)"} is not a name: lowercase letters, digits and dashes, starting with a letter`, "bad_name")
  if (reserved.includes(name)) return fail(400, `${name} is a word the dashboard uses: choose another name`, "reserved")
  if (w.apps.some((a) => a.name === name)) return fail(409, `there is an app named ${name} already`, "taken")
  return undefined
}

function checkImage(image: string): Response | undefined {
  const login = image.includes("private") && needsLogin(image)
  if (login) return login
  if (image.includes("missing")) return fail(400, `${image}: no such image`, "pull")
  return undefined
}

function newAppPlan(w: World, n: NewApp): Plan | Response {
  const bad = badName(w, n.name)
  if (bad) return bad
  const h = w.hosts.find((x) => x.host === n.host)
  if (!h?.on) return fail(400, `${n.host || "(no host)"} does not take apps yet`, "no_host")
  if (h.unreachable) return fail(409, h.unreachable, "no_host")
  const image = n.source.kind === "image" ? n.source.image ?? "" : n.source.kind === "template" ? n.source.answers?.image ?? "" : ""
  const no = image && checkImage(image)
  if (no) return no
  const odd = n.source.kind === "code" && codeProblem(n.source)
  if (odd) return planOf(w, n.host, n.name, "production", 0, [], [], { refused: `The source could not be read: ${odd}` })
  if (n.source.kind === "compose" && foundServices(n.source, w).length === 0) return fail(400, "the compose file has no services", "bad_compose")
  const services = n.services?.length ? n.services.map((s) => svc(s.name, s.kind, s.port ? { port: s.port } : {})) : foundServices(n.source, w)
  const fromCompose = n.source.kind === "compose" || n.source.kind === "code" ? Object.fromEntries(composeServices(n.source.kind === "code" ? codeCompose : n.source.compose ?? "")) : {}
  const images = services.map((s) => fromCompose[s.name] || (s.kind === "data" ? "postgres:17" : image || `ghcr.io/example/${n.name}-${s.name}:latest`))
  const taken = (d: string) => w.apps.some((a) => a.environments.some((e) => e.domains.some((x) => x.name === d)))
  const doms = (n.domains ?? []).map((d) => domain(d.name, n.host, d.service, d.name.endsWith(".example.net") ? "ok" : "missing", { http: d.http, certificate: undefined }))
  const clash = doms.find((d) => taken(d.name))
  return planOf(w, n.host, n.name, "production", 0, services, images, {
    domains: doms,
    ...(clash && { refused: `${clash.name} belongs to another app already` }),
    warnings: doms.some((d) => d.dns.state !== "ok") ? ["A domain has no DNS record yet: the app starts, but nobody reaches it by name until you add the record."] : undefined,
  })
}

// ---- routes

const A = "/v1/apps/{app}"
const E = `${A}/environments/{env}`

type Got = { w: World; a: App; e: Environment }
type C = AppsCtx & { w: World }

function find(c: C): Got | Response {
  const w = c.w
  const a = w.apps.find((x) => x.name === c.p.app)
  if (!a) return fail(404, `no app named ${c.p.app}`)
  const e = c.p.env ? a.environments.find((x) => x.name === c.p.env) : a.environments[0]
  if (!e) return fail(404, `${a.name} has no environment ${c.p.env}`)
  return { w, a, e }
}

const hostDown = (w: World, e: Environment) => w.hosts.find((h) => h.host === e.hosts[0].host)?.unreachable

function view(w: World, a: App): App {
  for (const e of a.environments) {
    const last = w.deployments.find((d) => d.app === a.name && d.environment === e.name)
    if (last) {
      advance(w, last)
      e.deployment = last
    }
  }
  return a
}

const routes: (Omit<AppsRoute, "handle"> & { handle: (c: C) => Response | Promise<Response> })[] = [
  // Lists that are not one app's.
  { method: "GET", pattern: "/v1/apps", handle: ({ w, url }) => {
    const host = url.searchParams.get("host")
    return json(200, { apps: w.apps.filter((a) => !host || a.environments.some((e) => e.hosts[0].host === host)).map((a) => view(w, a)) })
  } },
  { method: "GET", pattern: "/v1/apps/hosts", handle: ({ w }) => (count(w), json(200, { hosts: w.hosts })) },
  { method: "GET", pattern: "/v1/apps/domains", handle: ({ w }) => json(200, { domains: w.apps.flatMap((a) => a.environments.flatMap((e) => e.domains.map((d) => ({ ...d, app: a.name, environment: e.name, host: e.hosts[0].host })))) }) },
  { method: "GET", pattern: "/v1/apps/templates", handle: () => json(200, { templates }) },
  { method: "GET", pattern: "/v1/apps/templates/{name}", handle: ({ p }) => {
    const t = templates.find((x) => x.name === p.name)
    return t ? json(200, t) : fail(404, `no template named ${p.name}`)
  } },
  { method: "GET", pattern: "/v1/apps/deployments", handle: ({ w, url }) => {
    const app = url.searchParams.get("app")
    const env = url.searchParams.get("env")
    const limit = Number(url.searchParams.get("limit") ?? 50)
    if (!(limit >= 1 && limit <= 500)) return fail(400, "limit must be 1 to 500")
    const list = w.deployments.filter((d) => (!app || d.app === app) && (!env || d.environment === env)).slice(0, limit)
    for (const d of list) advance(w, d)
    return json(200, { deployments: list })
  } },
  { method: "GET", pattern: "/v1/apps/deployments/{id}", handle: ({ w, p }) => {
    const d = w.deployments.find((x) => String(x.id) === p.id)
    if (!d) return fail(404, `no deployment ${p.id}`)
    advance(w, d)
    return json(200, d)
  } },
  { method: "GET", pattern: "/v1/apps/deployments/{id}/log", handle: ({ w, p, url }) => {
    const d = w.deployments.find((x) => String(x.id) === p.id)
    if (!d) return fail(404, `no deployment ${p.id}`)
    advance(w, d)
    const all = logOf(w, d)
    const offset = Math.min(Number(url.searchParams.get("offset") ?? 0) || 0, all.length)
    const part = all.slice(offset, offset + 64 * 1024)
    return json(200, { text: part, offset: offset + part.length, done: !w.running.has(d.id) && offset + part.length >= all.length })
  } },
  // Take it as it is, as Go: the first call says what runs, the second takes it.
  { method: "POST", pattern: "/v1/apps/deployments/{id}/take", handle: ({ w, p, changed, confirm }) => {
    const d = w.deployments.find((x) => String(x.id) === p.id)
    if (!d) return fail(404, `no deployment ${p.id}`)
    if (d.state !== "unknown") return fail(409, `deployment ${d.id} is ${d.state}, not unknown`, "ended")
    const e = w.apps.find((x) => x.name === d.app)!.environments.find((x) => x.name === d.environment)!
    if (hostDown(w, e)) return fail(409, hostDown(w, e)!, "no_host")
    const no = confirm(`take:${d.id}`, askAgain(`${d.host} serves version ${d.to} of ${d.app}. Taking it as it is records version ${d.to} as live and ends this deployment as stopped`))
    if (no) return no
    Object.assign(d, { state: "stopped", code: "taken", error: `Taken as it is: the host serves version ${d.to}.`, ended: iso(Date.now()) })
    e.current = d.to
    changed("apps.deployment", d.id)
    changed("apps")
    return json(200, d)
  } },
  { method: "POST", pattern: "/v1/apps/deployments/{id}/stop", handle: ({ w, p, changed, tell }) => {
    const d = w.deployments.find((x) => String(x.id) === p.id)
    if (!d) return fail(404, `no deployment ${p.id}`)
    advance(w, d)
    const a = w.apps.find((x) => x.name === d.app)!
    const e = a.environments.find((x) => x.name === d.environment)!
    if (d.state === "broken" || (d.state === "unknown" && d.code === "helper_gone")) {
      if (hostDown(w, e)) return fail(409, hostDown(w, e)!, "no_host")
      return json(202, start(w, a, e, [], false, "back", d.from))
    }
    if (!w.running.has(d.id)) return fail(409, `deployment ${d.id} has ended`, "ended")
    const before = steps.indexOf(d.state) < steps.indexOf("switching")
    const r = w.running.get(d.id)!
    w.running.delete(d.id)
    Object.assign(d, { state: before ? "stopped" : "went_back", code: "by_user", ended: iso(Date.now()), steps: stepsTo(before ? "stopped" : "went_back", r.at, d.state) })
    changed("apps.deployment", d.id)
    changed("apps.deployment.log", d.id)
    if (!before) tell({ kind: "apps.deploy.went_back", severity: "warning", title: `${a.name} went back to version ${d.from}`, body: "You stopped the deployment.", link: `/apps/deployments/${d.id}`, key: `app:${a.name}:${e.name}` })
    return json(200, d)
  } },

  // Hosts.
  { method: "POST", pattern: "/v1/apps/hosts/{host}/check", handle: async ({ w, p, confirm }) => {
    const h = w.hosts.find((x) => x.host === p.host)
    if (!h) return fail(404, `${p.host} is not a host ferrybox knows`)
    await sleep(1_200)
    const blocked = !!h.blocked
    const fresh = h.platform === "linux/arm64"
    const check: HostCheck = {
      host: h.host,
      checks: [
        { name: "Owner", ok: true, detail: "No other ferrybox runs apps here." },
        { name: "Docker", ok: fresh ? "fix" : true, detail: fresh ? "Not installed: ferrybox installs it." : "Docker 28.3 runs." },
        { name: "Ports 80 and 443", ok: !blocked, detail: blocked ? "nginx holds them. ferrybox never stops what it did not start: stop it yourself, or use another host." : "Free." },
        { name: "Platform", ok: true, detail: h.platform ?? "linux/amd64" },
      ],
      will: [
        ...(fresh ? ["Install Docker from its own packages."] : []),
        "Start Caddy in a container, on ports 80 and 443.",
        "Write /opt/ferrybox/owner, so that no other ferrybox uses this host for apps.",
        "Install the helper that runs deployments on the host.",
      ],
      ...(blocked && { refused: h.blocked }),
    }
    if (blocked) return json(200, check)
    return confirm(`host:${h.host}`, (t, expires) => json(200, { ...check, confirm: t, expires }))!
  } },
  { method: "PUT", pattern: "/v1/apps/hosts/{host}/address", handle: ({ w, p, body, changed }) => {
    const h = w.hosts.find((x) => x.host === p.host)
    if (!h?.on) return fail(409, "Caddy is not running on this host: use it for apps first.", "no_proxy")
    const address = String((body as { address?: string })?.address ?? "")
    if (address && !/^[0-9a-fA-F:.]+$/.test(address)) return fail(400, `${address} is not an IP address`, "bad_request")
    changed("apps.hosts")
    return json(200, { address })
  } },
  { method: "POST", pattern: "/v1/apps/hosts/{host}/on", handle: ({ w, p, url, confirm, changed }) => {
    const h = w.hosts.find((x) => x.host === p.host)
    if (!h) return fail(404, `${p.host} is not a host ferrybox knows`)
    if (h.blocked) return fail(409, h.blocked, "blocked")
    if (!url.searchParams.get("confirm")) return fail(400, "check the host first: POST …/check gives the token", "confirm_needed")
    const no = confirm(`host:${h.host}`, askAgain("check the host again"))
    if (no) return no
    const job = { host: h.host, action: "on", state: "running", started: iso(Date.now()), steps: [
      { id: "owner", text: "Write the owner file", state: "running" },
      { id: "docker", text: "Docker", state: "waiting" },
      { id: "caddy", text: "Caddy", state: "waiting" },
      { id: "helper", text: "The helper", state: "waiting" },
    ] }
    Object.assign(h, { job })
    setTimeout(() => {
      Object.assign(job, { state: "done", ended: iso(Date.now()), steps: job.steps.map((s) => ({ ...s, state: "done" })) })
      Object.assign(h, { on: true, since: iso(Date.now()), proxy: "2.10.2" })
      changed("apps.hosts")
    }, 4_000)
    return json(202, job)
  } },

  // A new app.
  // Planning and making one take an unlocked page, as ferrybox does.
  { method: "POST", pattern: "/v1/apps/check", handle: async (c) => {
    const { w, body, confirm } = c
    if (!c.unlocked()) return locked()
    const n = await body<NewApp>()
    await sleep(700)
    const plan = newAppPlan(w, n)
    if (plan instanceof Response) return plan
    return confirm(`new:${n.name}`, (t, expires) => json(200, { ...plan, confirm: plan.refused ? undefined : t, expires }))!
  } },
  { method: "POST", pattern: "/v1/apps", handle: async (c) => {
    const { w, body, confirm, changed } = c
    if (!c.unlocked()) return locked()
    const n = await body<NewApp>()
    const plan = newAppPlan(w, n)
    if (plan instanceof Response) return plan
    if (plan.refused) return fail(409, plan.refused, "refused")
    const no = confirm(`new:${n.name}`, askAgain("look at the plan first"))
    if (no) return no
    const services = (plan.to?.services ?? []).map((s) => ({ ...s }))
    const a = makeApp(w, { name: n.name, source: n.source, services, made: 0, envs: [{ name: "production", host: n.host, current: 0, domains: plan.domains }] })
    const e = a.environments[0]
    w.deployments = w.deployments.filter((d) => d.app !== a.name)
    for (const d of e.domains) w.added.set(d.name, Date.now())
    const image = plan.to?.images.map((i) => i.ref) ?? []
    const d = start(w, a, e, image, image.some((i) => i.includes("fail")))
    count(w)
    changed("apps")
    return json(202, d)
  } },

  // One app.
  { method: "GET", pattern: A, handle: (c) => {
    const g = find(c)
    return g instanceof Response ? g : json(200, view(g.w, g.a))
  } },
  { method: "PATCH", pattern: A, handle: async (c) => {
    const g = find(c)
    if (g instanceof Response) return g
    const b = await c.body<AppPatch>()
    if (b.title !== undefined) g.a.title = b.title.trim() || g.a.name
    for (const s of b.services ?? []) {
      const have = g.a.services.find((x) => x.name === s.name)
      if (!have) return fail(400, `${g.a.name} has no service ${s.name}`)
      // As Go: after the first deployment no service turns into data or out of it.
      const deployed = g.a.environments.some((e) => e.current > 0 || !!e.deployment)
      if (s.kind !== undefined && deployed && (have.kind === "data") !== (s.kind === "data"))
        return fail(409, `${have.name} was a ${have.kind} service and is now ${s.kind}: a service does not turn into a data service or stop being one after the first version. Give the new kind a service of its own name`, "kind_fixed")
      if (s.kind !== undefined) have.kind = s.kind
      if (s.port !== undefined) have.port = s.port
      if (s.parallel !== undefined) have.parallel = s.parallel
      if (have.kind !== "web") delete have.port
      if (have.kind === "data" || have.kind === "job") have.parallel = false
    }
    c.changed("apps")
    return json(200, g.a)
  } },
  { method: "GET", pattern: `${E}/source`, handle: (c) => {
    const g = find(c)
    if (g instanceof Response) return g
    const old = g.e.current > 0 && g.e.current % 2 === 0
    return json(200, { updates: g.e.updates, live: g.e.current ? "3f9a1c7d".repeat(5) : undefined, new: old ? "b81e02d4".repeat(5) : undefined, problem: old && g.e.updates === "deploy" ? "Not deployed by itself: it adds the service miner." : undefined, at: iso(Date.now() - 40_000) })
  } },
  { method: "PATCH", pattern: E, handle: async (c) => {
    const g = find(c)
    if (g instanceof Response) return g
    const b = await c.body<{ updates: "tell" | "deploy" }>()
    if (b.updates === "deploy") {
      if (!c.unlocked()) return locked()
      if (g.a.source.kind !== "code") return fail(409, `${g.a.name} does not come from code, so there are no new commits to deploy.`, "wrong_kind")
      const from = g.a.source.repo ?? g.a.source.folder ?? g.a.source.url
      const no = c.confirm(`updates:${g.e.id}`, askAgain(`Deploy each new commit on ${g.a.source.branch} of ${from} to ${g.a.name} ${g.e.name} without asking? Everyone who can push there can then change which version of its images runs. A commit that changes anything else in the compose file still waits for you.`))
      if (no) return no
    }
    g.e.updates = b.updates
    c.changed("apps")
    return json(200, g.e)
  } },
  { method: "PUT", pattern: `${A}/source`, handle: async (c) => {
    if (!c.unlocked()) return locked()
    const g = find(c)
    if (g instanceof Response) return g
    const s = await c.body<SourceRef>()
    await sleep(700)
    const odd = codeProblem(s)
    if (odd) return fail(400, odd, "source")
    g.a.source = { ...s, branch: s.branch || "main" }
    c.changed("apps")
    return json(200, g.a)
  } },
  { method: "DELETE", pattern: A, handle: (c) => {
    const g = find(c)
    if (g instanceof Response) return g
    const vols = c.url.searchParams.getAll("volume")
    // As Go: volumes by their short name; one the app does not have is a 400.
    const known = [...new Set(g.a.services.flatMap((s) => s.volumes ?? []))]
    const unknown = vols.find((v) => !known.includes(v))
    if (unknown) return fail(400, `${g.a.name} has no volume called "${unknown}": give a volume by its short name (${known.join(", ") || "it has none"})`, "bad_request")
    const gone = g.a.environments.filter((e) => hostDown(g.w, e)).map((e) => e.hosts[0].host)
    const no = gone.length
      ? c.confirm(`forget:${g.a.name}`, askAgain(`The host of ${gone.join(", ")} does not answer. Forgetting the app removes only ferrybox's record of it and its secrets; on the host stay its containers, volumes, files and site on ${gone.join(", ")}`, { forget: true, stays: [`its containers, volumes, files and site on ${gone.join(", ")}`] }))
      : c.confirm(`delete:${g.a.name}:${vols.join(",")}`, askAgain(`this stops and removes ${g.a.name} on every host${vols.length ? `, and deletes the volumes ${vols.join(", ")}` : "; its volumes stay"}. Send it again with ?confirm=<token>.`))
    if (no) return no
    g.w.apps = g.w.apps.filter((x) => x !== g.a)
    count(g.w)
    c.changed("apps")
    return json(200, {})
  } },
  { method: "POST", pattern: `${A}/environments`, handle: async (c) => {
    const g = find(c)
    if (g instanceof Response) return g
    const b = await c.body<{ name: string; host: string }>()
    if (!nameRe.test(b.name ?? "")) return fail(400, `${b.name || "(empty)"} is not a name: lowercase letters, digits and dashes`, "bad_name")
    if (g.a.environments.some((e) => e.name === b.name)) return fail(409, `${g.a.name} has an environment ${b.name} already`, "taken")
    if (!g.w.hosts.some((h) => h.host === b.host && h.on)) return fail(400, `${b.host} does not take apps`, "no_host")
    const e: Environment = { id: ++g.w.ids.env, app: g.a.name, name: b.name, hosts: [{ host: b.host }], domains: [], current: 0, variables_revision: 1, updates: "tell", created: iso(Date.now()) }
    g.a.environments.push(e)
    count(g.w)
    c.changed("apps")
    return json(201, e)
  } },

  // One environment.
  { method: "GET", pattern: `${E}/versions`, handle: (c) => {
    const g = find(c)
    return g instanceof Response ? g : json(200, { versions: (g.w.versions.get(g.e.id) ?? []).map((v) => ({ ...v, compose: undefined })) })
  } },
  { method: "GET", pattern: `${E}/versions/{n}`, handle: (c) => {
    const g = find(c)
    if (g instanceof Response) return g
    const v = g.w.versions.get(g.e.id)?.find((x) => String(x.number) === c.p.n)
    return v ? json(200, { ...v, compose: `services:\n${v.services.map((s) => `  ${s.name}:\n    image: ${v.images.find((i) => i.service === s.name)?.ref}\n`).join("")}` }) : fail(404, `no version ${c.p.n}`)
  } },
  { method: "POST", pattern: `${E}/plan`, handle: async (c) => {
    const g = find(c)
    if (g instanceof Response) return g
    await sleep(600)
    if (hostDown(g.w, g.e)) return fail(409, hostDown(g.w, g.e)!, "no_host")
    const src = g.a.source
    const image = src.kind === "image" ? src.image ?? "" : ""
    const no = image && checkImage(image)
    if (no) return no
    const next = Math.max(g.e.current, ...(g.w.versions.get(g.e.id) ?? []).map((v) => v.number))
    const images = g.a.services.map((s) => imageOf(g.a, s, next + 1))
    const busy = g.w.running.has(g.e.deployment?.id ?? -1)
    const plan = planOf(g.w, g.e.hosts[0].host, g.a.name, g.e.name, next, g.a.services, images, {
      variables: vars(g.w, g.e).history[0]?.changes,
      ...(busy && { warnings: [`Version ${g.e.deployment!.to} is deploying now: deploying again stops it first.`] }),
    })
    return c.confirm(`deploy:${g.a.name}:${g.e.name}`, (t, expires) => json(200, { ...plan, confirm: t, expires }))!
  } },
  { method: "POST", pattern: `${E}/deployments`, handle: (c) => {
    const g = find(c)
    if (g instanceof Response) return g
    const no = c.confirm(`deploy:${g.a.name}:${g.e.name}`, askAgain("look at the plan first"))
    if (no) return no
    const old = g.e.deployment
    if (old && g.w.running.has(old.id)) {
      g.w.running.delete(old.id)
      Object.assign(old, { state: "stopped", code: "replaced", ended: iso(Date.now()) })
    }
    const images = g.a.services.map((s) => imageOf(g.a, s, g.e.current + 1))
    const d = start(g.w, g.a, g.e, images, images.some((i) => i.includes("fail")))
    c.changed("apps")
    return json(202, d)
  } },
  { method: "POST", pattern: `${E}/stop`, handle: (c) => {
    const g = find(c)
    if (g instanceof Response) return g
    const no = c.confirm(`stop:${g.a.name}:${g.e.name}`, askAgain(`this stops every container of ${g.a.name} ${g.e.name}; data stays. Send it again with ?confirm=<token>.`))
    if (no) return no
    containers(g.a, g.e, "exited", iso(Date.now()))
    g.e.stopped = true
    c.changed("apps")
    return new Response(null, { status: 204 })
  } },
  { method: "POST", pattern: `${E}/start`, handle: (c) => {
    const g = find(c)
    if (g instanceof Response) return g
    if (hostDown(g.w, g.e)) return fail(409, hostDown(g.w, g.e)!, "no_host")
    containers(g.a, g.e, "running", iso(Date.now()))
    delete g.e.stopped
    c.changed("apps")
    return json(200, g.e)
  } },
  { method: "POST", pattern: `${E}/services/{service}/restart`, handle: async (c) => {
    const g = find(c)
    if (g instanceof Response) return g
    const s = g.a.services.find((x) => x.name === c.p.service)
    if (!s) return fail(404, `${g.a.name} has no service ${c.p.service}`)
    await sleep(800)
    for (const x of s.containers ?? []) if (x.environment === g.e.name) x.started = iso(Date.now())
    return json(200, {})
  } },
  { method: "GET", pattern: `${E}/resources`, handle: (c) => {
    const g = find(c)
    if (g instanceof Response) return g
    const list = g.a.services.flatMap((s, i) => (s.containers ?? []).filter((x) => x.environment === g.e.name && x.state === "running").map((x) => ({ name: x.name, memory: (90 + i * 140 + (g.a.id % 5) * 30) * MB, cpu: Math.round((0.4 + ((g.a.id * 7 + i * 13) % 40) / 3) * 10) / 10, ...(s.kind === "data" && { memory_limit: 1 * GB }) })))
    return json(200, { containers: list })
  } },
  { method: "GET", pattern: `${E}/logs`, handle: (c) => {
    const g = find(c)
    if (g instanceof Response) return g
    return logStream(g, c.url.searchParams.get("service") ?? "", c.req)
  } },

  // Save as template, as Go: preview lists the values kept; a taken name is 409.
  { method: "POST", pattern: `${E}/save-template`, handle: async (c) => {
    const g = find(c)
    if (g instanceof Response) return g
    const b = await c.body<SaveTemplate>()
    if (!nameRe.test(b.name ?? "")) return fail(400, `${b.name || "(empty)"} can't be a template's name`, "bad_request")
    if (!b.title?.trim()) return fail(400, "give the template a title", "bad_request")
    const priv = (v: string) => /:\/\/[^/@\s:]+:[^/@\s]+@/.test(v) || v.includes(g.a.name) || g.e.domains.some((d) => v.includes(d.name))
    const kept = vars(g.w, g.e).vars.filter((v) => !v.secret && v.value && !(b.ask ?? []).includes(v.name)).map((v) => ({ name: v.name, value: v.value!, ask: priv(v.value!) }))
    if (b.preview) return json(200, { name: b.name, title: b.title, what: "", kinds: [], kept })
    if (templates.some((t) => t.name === b.name) && !b.replace) return fail(409, `A template called ${b.name} is saved already: save again with replace to replace it`, "name_taken")
    const t: Template = { name: b.name, title: b.title, what: `Saved from ${g.a.name} (${g.e.name}), version ${g.e.current}.`, kinds: g.a.services.map((s) => s.kind) }
    const i = templates.findIndex((x) => x.name === b.name)
    if (i >= 0) templates[i] = t
    else templates.push(t)
    return json(201, { ...t, kept })
  } },

  // Variables.
  { method: "GET", pattern: `${E}/variables`, handle: (c) => {
    const g = find(c)
    if (g instanceof Response) return g
    const v = vars(g.w, g.e)
    return json(200, { revision: v.revision, variables: v.vars })
  } },
  { method: "GET", pattern: `${E}/variables/history`, handle: (c) => {
    const g = find(c)
    return g instanceof Response ? g : json(200, { revisions: hidden(vars(g.w, g.e)) })
  } },
  { method: "PUT", pattern: `${E}/variables`, handle: async (c) => {
    const g = find(c)
    if (g instanceof Response) return g
    const b = await c.body<{ revision: number; changes: VariableChange[] }>()
    if (b.changes.some((x) => x.secret && x.value) && !c.unlocked()) return locked()
    const v = vars(g.w, g.e)
    if (b.revision !== v.revision) return fail(409, "the variables changed since you read them: read them again", "changed")
    for (const ch of b.changes) if (!ch.remove && !/^[A-Za-z_][A-Za-z0-9_]*$/.test(ch.name)) return fail(400, `${ch.name || "(empty)"} is not a variable name`, "bad_name")
    const diffs: VariableDiff[] = []
    const now = iso(Date.now())
    const rev = v.revision + 1
    for (const ch of b.changes) {
      const have = v.vars.find((x) => x.name === ch.name)
      if (ch.remove) {
        if (!have) continue
        v.vars = v.vars.filter((x) => x !== have)
        delete v.secrets[ch.name]
        diffs.push({ name: ch.name, change: "removed", secret: have.secret, ...(!have.secret && { old: have.value }) })
        continue
      }
      const secret = ch.secret ?? have?.secret ?? false
      if (have && !have.secret && !secret && have.value === ch.value) continue
      if (secret && ch.value === undefined && have?.secret) continue
      diffs.push({ name: ch.name, change: have ? "changed" : "added", secret, ...(!secret && { old: have?.secret ? undefined : have?.value, new: ch.value }) })
      const next: Variable = secret ? { name: ch.name, secret: true, set: true, revision: rev, changed: now } : { name: ch.name, secret: false, value: ch.value ?? "", revision: rev, changed: now }
      if (secret) v.secrets[ch.name] = ch.value ?? v.secrets[ch.name] ?? ""
      else delete v.secrets[ch.name]
      v.vars = have ? v.vars.map((x) => (x === have ? next : x)) : [...v.vars, next]
    }
    if (diffs.length) {
      v.revision = rev
      v.history.unshift({ revision: rev, made: now, changes: diffs })
      v.at.set(rev, { vars: structuredClone(v.vars), secrets: { ...v.secrets } })
      g.e.variables_revision = rev
      c.changed("apps.variables")
    }
    return json(200, { revision: v.revision, variables: v.vars })
  } },
  { method: "POST", pattern: `${E}/variables/undo`, handle: async (c) => {
    const g = find(c)
    if (g instanceof Response) return g
    const b = await c.body<{ revision: number; to: number }>()
    const v = vars(g.w, g.e)
    if (b.revision !== v.revision) return fail(409, "the variables changed since you read them: read them again", "changed")
    const then = v.at.get(b.to)
    if (!then) return fail(404, `no revision ${b.to}`)
    const rev = v.revision + 1
    const now = iso(Date.now())
    const names = new Set([...v.vars, ...then.vars].map((x) => x.name))
    const diffs: VariableDiff[] = []
    for (const n of names) {
      const a = v.vars.find((x) => x.name === n)
      const t = then.vars.find((x) => x.name === n)
      if (!t) diffs.push({ name: n, change: "removed", secret: a!.secret, old: a!.value })
      else if (!a) diffs.push({ name: n, change: "added", secret: t.secret, new: t.value })
      else if (a.value !== t.value || v.secrets[n] !== then.secrets[n]) diffs.push({ name: n, change: "changed", secret: t.secret, old: a.value, new: t.value })
    }
    v.vars = then.vars.map((x) => ({ ...x, ...(diffs.some((d) => d.name === x.name) && { revision: rev, changed: now }) }))
    v.secrets = { ...then.secrets }
    v.revision = rev
    v.history.unshift({ revision: rev, made: now, changes: diffs })
    v.at.set(rev, { vars: structuredClone(v.vars), secrets: { ...v.secrets } })
    g.e.variables_revision = rev
    c.changed("apps.variables")
    return json(200, { revision: v.revision, variables: v.vars })
  } },
  { method: "POST", pattern: `${E}/variables/reveal`, handle: async (c) => {
    const g = find(c)
    if (g instanceof Response) return g
    if (!c.unlocked()) return locked()
    const b = await c.body<{ names: string[] }>()
    const v = vars(g.w, g.e)
    return json(200, { revision: v.revision, values: Object.fromEntries(b.names.filter((n) => n in v.secrets).map((n) => [n, v.secrets[n]])) })
  } },

  // Domains.
  { method: "POST", pattern: `${E}/domains`, handle: async (c) => {
    const g = find(c)
    if (g instanceof Response) return g
    const b = await c.body<{ name: string; service?: string; redirect_to?: string; http?: boolean }>()
    const name = (b.name ?? "").trim().toLowerCase()
    if (!/^([a-z0-9-]+\.)+[a-z]{2,}$/.test(name)) return fail(400, `${name || "(empty)"} is not a domain name`, "bad_name")
    if (g.w.running.has(g.e.deployment?.id ?? -1)) return fail(409, "a deployment of this environment runs: add the domain when it ends", "deploying")
    if (g.w.apps.some((a) => a.environments.some((e) => e.domains.some((d) => d.name === name)))) return fail(409, `${name} belongs to an app already`, "taken")
    await sleep(900)
    const d = domain(name, g.e.hosts[0].host, b.service ?? "web", name.endsWith(".example.net") ? "ok" : "missing", { http: b.http, ...(b.redirect_to && { service: undefined, redirect_to: b.redirect_to }) })
    g.e.domains.push(d)
    g.w.added.set(name, Date.now())
    c.changed("apps.domains")
    return json(201, d)
  } },
  { method: "POST", pattern: `${E}/domains/{name}/check`, handle: async (c) => {
    const g = find(c)
    if (g instanceof Response) return g
    const d = g.e.domains.find((x) => x.name === c.p.name)
    if (!d) return fail(404, `${g.a.name} ${g.e.name} has no domain ${c.p.name}`)
    await sleep(900)
    // A record added in the mock "arrives" 20 s after the domain was.
    const since = g.w.added.get(d.name)
    // So does one that the mock's DNS (dev/dns.ts) has now.
    if (d.dns.state !== "ok" && ((since && Date.now() - since > 20 * sec) || dnsLeads(d.name, d.dns.want.values))) {
      Object.assign(d, domain(d.name, g.e.hosts[0].host, d.service ?? "web", "ok", { http: d.http, password: d.password, redirect_to: d.redirect_to }))
      if (d.redirect_to) d.service = undefined
    }
    d.dns.checked = iso(Date.now())
    c.changed("apps.domains")
    return json(200, d)
  } },
  { method: "PUT", pattern: `${E}/domains/{name}/password`, handle: async (c) => {
    const g = find(c)
    if (g instanceof Response) return g
    if (!c.unlocked()) return locked()
    const d = g.e.domains.find((x) => x.name === c.p.name)
    if (!d) return fail(404, `${g.a.name} ${g.e.name} has no domain ${c.p.name}`)
    if (g.w.running.has(g.e.deployment?.id ?? -1)) return fail(409, "a deployment of this environment runs: try again when it ends", "deploying")
    const b = await c.body<{ password: string }>()
    if (b.password && b.password.length < 8) return fail(400, "a password has at least 8 characters", "short")
    d.password = !!b.password
    c.changed("apps.domains")
    return json(200, d)
  } },
  { method: "DELETE", pattern: `${E}/domains/{name}`, handle: (c) => {
    const g = find(c)
    if (g instanceof Response) return g
    const d = g.e.domains.find((x) => x.name === c.p.name)
    if (!d) return fail(404, `${g.a.name} ${g.e.name} has no domain ${c.p.name}`)
    const no = c.confirm(`domain:${d.name}`, askAgain(`${d.name} stops reaching ${g.a.name}. Send it again with ?confirm=<token>.`))
    if (no) return no
    g.e.domains = g.e.domains.filter((x) => x !== d)
    c.changed("apps.domains")
    return json(200, {})
  } },

  // Databases and restores.
  { method: "GET", pattern: `${E}/databases`, handle: (c) => {
    const g = find(c)
    return g instanceof Response ? g : json(200, { databases: databases(g) })
  } },
  { method: "POST", pattern: `${E}/databases/{service}/restore`, handle: (c) => {
    const g = find(c)
    if (g instanceof Response) return g
    const db = databases(g).find((x) => x.service === c.p.service)
    if (!db) return fail(404, `${g.a.name} has no database ${c.p.service}`)
    const snap = c.url.searchParams.get("snapshot") ?? ""
    if (!db.snapshots.some((s) => s.tag === snap)) return fail(404, `no backup ${snap || "(none given)"} of ${db.service}`)
    const no = c.confirm(`restore:${g.a.name}:${g.e.name}:${db.service}:${snap}`, askAgain(`this loads the backup into a new, empty database beside ${db.service}. ${db.service} itself does not change yet.`))
    if (no) return no
    const id = ++g.w.ids.restore
    const r = { id, service: db.service, snapshot: snap, state: "loading" as const, progress: 0, at: Date.now(), app: g.a.name, env: g.e.name }
    g.w.restores.set(id, r)
    return json(202, restoreView(r))
  } },
  { method: "GET", pattern: `${E}/databases/{service}/restore/{id}`, handle: (c) => {
    const g = find(c)
    if (g instanceof Response) return g
    const r = g.w.restores.get(Number(c.p.id))
    return r ? json(200, restoreView(r)) : fail(404, `no restore ${c.p.id}`)
  } },
  { method: "DELETE", pattern: `${E}/databases/{service}/restore/{id}`, handle: (c) => {
    const g = find(c)
    if (g instanceof Response) return g
    const r = g.w.restores.get(Number(c.p.id))
    if (!r) return fail(404, `no restore ${c.p.id}`)
    if (r.state === "swapped") return fail(409, "it is swapped in already", "swapped")
    // As Go: a copy that was in use (swapped in, then a way back) is thrown
    // away only after a yes, since what was written to it goes with it.
    if (r.in_use_from) {
      const no = c.confirm(`throw:${r.id}`, askAgain(`The loaded copy was in use from ${r.in_use_from} to ${r.in_use_to}, and what was written to it then is lost with it.`))
      if (no) return no
    }
    r.state = "thrown_away"
    return json(200, restoreView(r))
  } },
  { method: "POST", pattern: `${E}/databases/{service}/restore/{id}/swap`, handle: async (c) => {
    const g = find(c)
    if (g instanceof Response) return g
    const r = g.w.restores.get(Number(c.p.id))
    if (!r) return fail(404, `no restore ${c.p.id}`)
    if (restoreView(r).state !== "ready") return fail(409, "the backup is not loaded yet", "not_ready")
    const no = c.confirm(`swap:${r.id}`, askAgain(`${r.service} stops for a few seconds, and the loaded copy takes its place. The old data is kept for 7 days.`))
    if (no) return no
    await sleep(1_500)
    // As Go when the host stops answering mid-swap (T-122 must 6): a restore
    // with an odd id is unknown for a few seconds, then swapped.
    if (r.id % 2 === 1) {
      Object.assign(r, { state: "unknown", progress: "Swapping", unknownUntil: Date.now() + 6 * sec, error: "The host did not answer. Ferrybox does not know yet whether the swap took place; it asks the host again, and nothing can be done with this restore until then." })
      return json(200, restoreView(r))
    }
    Object.assign(r, { state: "swapped", can_go_back: true })
    return json(200, restoreView(r))
  } },
  // T-119's three more: the list (a reload picks a restore up again), the
  // way back after a swap, and removing the old database (no way back).
  { method: "GET", pattern: `${E}/databases/{service}/restore`, handle: (c) => {
    const g = find(c)
    if (g instanceof Response) return g
    return json(200, { restores: [...g.w.restores.values()].filter((r) => r.app === g.a.name && r.env === g.e.name && r.service === c.p.service).sort((a, b) => Number(b.id) - Number(a.id)).map(restoreView) })
  } },
  { method: "POST", pattern: `${E}/databases/{service}/restore/{id}/back`, handle: async (c) => {
    const g = find(c)
    if (g instanceof Response) return g
    const r = g.w.restores.get(Number(c.p.id))
    if (!r) return fail(404, `no restore ${c.p.id}`)
    if (r.state !== "swapped" || r.old_removed) return fail(409, "there is no way back: the old database was removed")
    const no = c.confirm(`back:${r.id}`, askAgain(`${r.service} gets the database it had before the swap.`))
    if (no) return no
    await sleep(1_500)
    Object.assign(r, { state: "ready", can_go_back: false, in_use_from: r.in_use_from ?? new Date(Date.now() - 60_000).toISOString(), in_use_to: new Date().toISOString() })
    return json(200, restoreView(r))
  } },
  // A swap whose end is not known: the user says how it ended (as Go's
  // Decide).
  ...(["took-place", "did-not-take-place"] as const).map((how) => ({ method: "POST", pattern: `${E}/databases/{service}/restore/{id}/${how}`, handle: (c: C) => {
    const g = find(c)
    if (g instanceof Response) return g
    const r = g.w.restores.get(Number(c.p.id))
    if (!r) return fail(404, `no restore ${c.p.id}`)
    if (r.state !== "unknown") return fail(409, `the restore is ${r.state}`, "wrong_state")
    const back = typeof r.progress === "string" && /back/i.test(r.progress)
    const no = c.confirm(`${how}:${r.id}`, askAgain("ferrybox takes your word for it and stops asking the host."))
    if (no) return no
    const took = how === "took-place"
    const state = took !== back ? "swapped" : "ready"
    // As Go: the host did not answer, so the app may be left stopped.
    Object.assign(r, { state, can_go_back: state === "swapped", progress: undefined, unknownUntil: undefined, error: took ? undefined : "It did not take place, as you said; the host did not answer.", warning: "ferrybox could not see the app started again after the swap: if it is stopped, start it" })
    return json(200, restoreView(r))
  } })),
  { method: "POST", pattern: `${E}/databases/{service}/restore/{id}/remove-old`, handle: (c) => {
    const g = find(c)
    if (g instanceof Response) return g
    const r = g.w.restores.get(Number(c.p.id))
    if (!r) return fail(404, `no restore ${c.p.id}`)
    if (r.state !== "swapped" || r.old_removed) return fail(409, "the old database is removed already")
    const no = c.confirm(`old:${r.id}`, askAgain("the database from before the swap is deleted; there is no way back after this."))
    if (no) return no
    Object.assign(r, { old_removed: true, can_go_back: false })
    return json(200, restoreView(r))
  } },
]

function databases(g: Got): Database[] {
  return g.a.services
    .filter((s) => s.kind === "data")
    .map((s, i) => {
      const bad = g.a.id % 6 === 2
      const linked = !(g.a.id % 7 === 3)
      return {
        service: s.name,
        engine: s.name.includes("redis") ? "Redis 7.4" : "PostgreSQL 17",
        ...(linked && { sync_app: `${g.a.name}-${g.e.name}-${s.name}`, schedule: "every day at 03:00" }),
        state: !linked ? "off" : bad ? "failed" : "ok",
        ...(bad && linked && { why: "pg_dump: connection refused" }),
        ...(linked && { last: ago((bad ? 30 : 5) * hour), size: (84 + i * 20) * MB }),
        snapshots: linked ? Array.from({ length: 6 }, (_, k) => ({ tag: `snap-${g.a.id}-${k + 1}`, made: ago((k * 24 + 5) * hour), size: (84 - k * 2) * MB })) : [],
      }
    })
}

function restoreView(r: Restore & { at: number }): Restore {
  const { at, ...out } = r as Restore & { at: number; app?: string; env?: string }
  delete (out as { app?: string }).app
  delete (out as { env?: string }).env
  delete (out as { unknownUntil?: number }).unknownUntil
  const u = r as Restore & { unknownUntil?: number }
  if (u.state === "unknown") {
    if (Date.now() < (u.unknownUntil ?? 0)) return { ...out, tables: undefined }
    Object.assign(u, { state: "swapped", can_go_back: true, error: undefined, progress: undefined, unknownUntil: undefined })
    return restoreView(r)
  }
  if (out.state !== "loading") return { ...out, ...(out.state !== "thrown_away" && { tables: tables() }) }
  const p = Math.min(100, Math.round(((Date.now() - at) / (8 * sec)) * 100))
  if (p < 100) return { ...out, progress: p }
  r.state = "ready"
  return { ...out, state: "ready", progress: 100, tables: tables() }
}

// As Go: the rows of the database in use are the server's estimates, and
// not known for a table never counted.
const tables = () => [
  { name: "orders", backup: 18_204, now: 18_391, now_about: true },
  { name: "customers", backup: 2_311, now: 2_315, now_about: true },
  { name: "products", backup: 412, now: 412, now_about: true },
  { name: "sessions", backup: 9_870, now: 0, now_about: true },
  { name: "audit_log", backup: 51_200, now: -1, now_unknown: true },
]

// ---- logs of a service, as /v1/docker/…/logs sends them

const enc = new TextEncoder()
const pools: Record<Kind, [LogLine["stream"], string][]> = {
  web: [
    ["stdout", "GET / 200 12ms"],
    ["stdout", "GET /api/products 200 31ms"],
    ["stdout", "POST /api/cart 201 44ms"],
    ["stderr", "warn: slow query on orders (812 ms)"],
    ["stdout", "GET /health 200 1ms"],
    ["stderr", "error: payment provider timed out after 10s"],
  ],
  worker: [
    ["stdout", "job email.send done in 210ms"],
    ["stdout", "job report.build done in 1.9s"],
    ["stderr", "warn: retrying job image.resize (1 of 3)"],
  ],
  job: [["stdout", "sent 14 reports"]],
  data: [
    ["stdout", "LOG:  checkpoint starting: time"],
    ["stdout", "LOG:  checkpoint complete: wrote 41 buffers"],
  ],
}

function logStream(g: Got, service: string, req: Request): Response {
  const s = g.a.services.find((x) => x.name === service)
  if (!s) return fail(404, `${g.a.name} has no service ${service}`)
  const c = s.containers?.find((x) => x.environment === g.e.name)
  const down = hostDown(g.w, g.e)
  const pool = pools[s.kind]
  const after = Date.parse(req.headers.get("Last-Event-ID") ?? "") || 0
  let timer: ReturnType<typeof setInterval> | undefined
  const body = new ReadableStream<Uint8Array>({
    start(ctrl) {
      const send = (text: string) => ctrl.enqueue(enc.encode(`${text}\n\n`))
      const put = (list: LogLine[]) => list.length && send(`event: lines\nid: ${list[list.length - 1].at}\ndata: ${JSON.stringify(list)}`)
      const line = (i: number, at: number): LogLine => ({ at: iso(at), stream: pool[i % pool.length][0], text: pool[i % pool.length][1] })
      if (down) {
        send(`event: end\ndata: ${JSON.stringify({ container: null, why: down })}`)
        return ctrl.close()
      }
      send(`retry: 2000\nevent: start\ndata: ${JSON.stringify({ name: c?.name ?? service, state: c?.state ?? "exited" })}`)
      put(Array.from({ length: 40 }, (_, k) => line(k, Date.now() - (40 - k) * 9_000)).filter((l) => Date.parse(l.at!) > after))
      if (!c || c.state !== "running") {
        send(`event: end\ndata: ${JSON.stringify({ container: null, why: "it is not running" })}`)
        return ctrl.close()
      }
      let i = 40
      timer = setInterval(() => put([line(i++, Date.now())]), 1_700)
    },
    cancel: () => clearInterval(timer),
  })
  return new Response(body, { headers: { "Content-Type": "text/event-stream", "Cache-Control": "no-store" } })
}

// appsRoutes are the routes, in the order to match them (fixed paths before
// {app}). The world comes from ?apps= on the page's address.
// The world stays until another one is given (?apps=little is the first).
let picked = Bun.env.MOCK_APPS ?? ""

export const appsRoutes: AppsRoute[] = [...codeRoutes, ...routes].map((r) => ({
  method: r.method,
  pattern: r.pattern,
  handle: async (c) => {
    const given = asked(c, "apps")
    if (given !== undefined) picked = given === "little" ? "" : given
    const name = picked
    if (name === "failed") return fail(500, "the apps database could not be read: disk I/O error")
    if (name === "slow") await sleep(4_000)
    const w = world(name === "slow" ? "" : name)
    w.out = { tell: c.tell, changed: c.changed }
    return r.handle({ ...c, w })
  },
}))
