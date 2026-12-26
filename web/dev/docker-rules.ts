// The mock's Docker rules (/v1/docker/rules), on the made-up containers. No
// rule does anything here.
//
// ?rules=<state> on the page's address (or MOCK_RULES): normal, none (none of
// one's own, as with ?docker=empty), many (40) or failed.

import type { RuleDetail, RuleKind, RulePreview, RuleSettings } from "../src/lib/docker-rules"
import { boxes, fail, health, json, type DockerCtx, type DockerRoute } from "./docker"
import type { MockContainer } from "./fixtures/docker"
import { iso } from "./fixtures/types"

const MIN = 60_000
const HOUR = 60 * MIN
const DAY = 24 * HOUR

// ---- protection

const said = new Map<string, boolean>()
export const guarded = (c: MockContainer) => said.get(c.name) ?? (!c.temporary && /postgres|redis|clickhouse|minio|mysql|mongo/.test(c.image))

// ---- the sentence, as the daemon makes it

function hour(time: string): string {
  const [h, m] = time.split(":").map(Number)
  return `${h % 12 || 12}${m ? `:${String(m).padStart(2, "0")}` : ""} ${h < 12 ? "am" : "pm"}`
}
const who = (s: RuleSettings, every: string) => s.project ?? s.container ?? every
const names = (l: string[]) => (l.length > 6 ? `${l.length} containers` : l.length < 2 ? l.join("") : `${l.slice(0, -1).join(", ")} and ${l[l.length - 1]}`)

function textOf(kind: RuleKind, s: RuleSettings): string {
  switch (kind) {
    case "schedule":
      return `Stop ${who(s, "every container")} at ${hour(s.stop_at!)} ${{ daily: "every day", weekdays: "on weekdays", weekends: "at weekends" }[s.days ?? "daily"]}${s.start_at ? `, start it at ${hour(s.start_at)}` : ""}`
    case "threshold":
      return `When ${who(s, "any container")} uses ${s.percent}% of its ${s.of === "cpu" ? "CPU" : "memory"} for ${s.minutes} min, ${{ tell: "tell me", restart: "restart it", stop: "stop it", limit: `limit it to ${s.cores} ${s.cores === 1 ? "core" : "cores"}` }[s.do!]}`
    case "idle":
      return `Stop ${who(s, "every container")} after ${s.hours} h without activity`
    case "tests":
      return `Stop test containers after ${s.hours} h without activity${s.low_memory ? ", or when memory is low" : ""}`
    case "repair":
      return "Repair the connection to Docker when it breaks"
  }
}

const about = (kind: RuleKind, s: RuleSettings, c: MockContainer) => (kind === "repair" ? false : kind === "tests" ? !!c.temporary : !!s.all || (!!s.project && c.project === s.project) || c.name === s.container)
const touches = (kind: RuleKind, s: RuleSettings) => kind !== "repair" && s.do !== "tell"

// ---- what was measured in the last 7 days, made up

const peaks: { ago: number; name: string; of: string; percent: number; minutes: number }[] = [
  { ago: 6 * DAY + 5 * HOUR, name: "shop-api", of: "cpu", percent: 91, minutes: 12 },
  { ago: 4 * DAY + 12 * MIN, name: "analytics-vector", of: "memory", percent: 84, minutes: 6 },
  { ago: 3 * DAY + 2 * HOUR, name: "analytics-clickhouse", of: "cpu", percent: 88, minutes: 22 },
  { ago: 2 * DAY + 7 * HOUR, name: "shop-web", of: "cpu", percent: 82, minutes: 7 },
  { ago: DAY + 2 * HOUR + 20 * MIN, name: "test-mongo-1", of: "memory", percent: 93, minutes: 18 },
  { ago: DAY + HOUR, name: "analytics-clickhouse", of: "cpu", percent: 95, minutes: 9 },
  { ago: 9 * HOUR, name: "shop-api", of: "memory", percent: 86, minutes: 5 },
]
const idles: { ago: number; names: string[]; hours: number }[] = [
  { ago: 5 * DAY + 4 * HOUR, names: ["analytics-grafana"], hours: 9 },
  { ago: 4 * DAY + 3 * HOUR, names: ["test-mongo-1"], hours: 6 },
  { ago: 3 * DAY + 11 * HOUR, names: ["mailpit"], hours: 14 },
  { ago: 2 * DAY + 6 * HOUR, names: ["test-mongo-1", "test-mongo-2"], hours: 3 },
  { ago: 2 * DAY, names: ["docs-search", "docs-site"], hours: 5 },
  { ago: DAY + 9 * HOUR, names: ["shop-web"], hours: 8 },
]
const outage = 3 * DAY + 5 * HOUR

type Run = { at: number; text: string }

function within(at: number, from: string, to: string): boolean {
  const t = new Date(at).toTimeString().slice(0, 5)
  return from <= to ? t >= from && t < to : t >= from || t < to
}

function runsOf(kind: RuleKind, s: RuleSettings, now: number): Run[] {
  const free = boxes().filter((c) => about(kind, s, c) && !(guarded(c) && touches(kind, s))).map((c) => c.name)
  const out: Run[] = []
  if (kind === "schedule" && free.length) {
    for (let back = 0; back <= 7; back++) {
      const d = new Date(now - back * DAY)
      const weekend = d.getDay() % 6 === 0
      if ((s.days === "weekdays" && weekend) || (s.days === "weekends" && !weekend)) continue
      const [h, m] = s.stop_at!.split(":").map(Number)
      const at = d.setHours(h, m, 0, 0)
      if (at < now && at > now - 7 * DAY) out.push({ at, text: `Stop ${names([...free].sort())}${s.start_at ? ` until ${hour(s.start_at)}` : ""}` })
    }
  }
  if (kind === "threshold")
    for (const p of peaks)
      if (p.of === s.of && p.percent >= s.percent! && p.minutes >= s.minutes! && free.includes(p.name))
        out.push({ at: now - p.ago, text: `${{ tell: "Tell you about", restart: "Restart", stop: "Stop", limit: "Limit" }[s.do!]} ${p.name}: ${p.percent}% of its ${s.of === "cpu" ? "CPU" : "memory"} for ${s.minutes} min` })
  if (kind === "idle" || kind === "tests")
    for (const i of idles) {
      const some = i.names.filter((n) => free.includes(n))
      if (some.length && i.hours >= s.hours!) out.push({ at: now - i.ago, text: `Stop ${names(some)}: no activity for ${s.hours} h` })
    }
  if (kind === "tests" && s.low_memory && free.length) out.push({ at: now - DAY - 2 * HOUR, text: `Stop ${names(free)}: memory was low` })
  if (kind === "repair" && (!s.from || within(now - outage, s.from, s.to!))) out.push({ at: now - outage, text: "Repair the connection. It was gone for 18 min" })
  return out.sort((a, b) => b.at - a.at)
}

function preview(kind: RuleKind, s: RuleSettings): RulePreview {
  const now = Date.now()
  const runs = runsOf(kind, s, now)
  return {
    text: textOf(kind, s),
    from: iso(now - 7 * DAY),
    measured: boxes().length > 0,
    total: runs.length,
    runs: runs.map((r) => ({ at: iso(r.at), text: r.text })),
    spared: touches(kind, s) ? boxes().filter((c) => about(kind, s, c) && guarded(c)).map((c) => c.name) : [],
    note:
      kind === "schedule"
        ? "It goes by what ran at that time. Containers that are gone are not in it."
        : kind === "repair"
          ? "ferrybox writes these down only while it runs."
          : "Worked out from the average of each minute, with the limits of today. Containers that are gone are not in it.",
  }
}

// ---- the rules

type State = "normal" | "none" | "many" | "failed"
const rule = (id: string, kind: RuleKind, on: boolean, settings: RuleSettings, log: RuleDetail["log"] = []): RuleDetail => ({ id, kind, on, built_in: kind === "tests" || kind === "repair", text: textOf(kind, settings), settings, last: log.find((l) => l.result === "did") ?? null, stopped: [], log })

function start(state: State): RuleDetail[] {
  const now = Date.now()
  const ago = (ms: number) => iso(now - ms)
  const nights: RuleSettings = { project: "shop", days: "weekdays", stop_at: "22:00", start_at: "06:00" }
  const stops = [1, 2, 3, 4, 5, 6].map((d) => new Date(now - d * DAY)).filter((d) => d.getDay() % 6 !== 0)
  const own: RuleDetail[] = [
    rule("5b1e07c2a9d4", "schedule", true, nights, stops.flatMap((d) => [
      { at: iso(new Date(d.getTime() + DAY).setHours(6, 0, 4, 0)), result: "did" as const, text: "Started shop-api, shop-web and shop-worker again" },
      { at: iso(d.setHours(22, 0, 6, 0)), result: "did" as const, text: "Stopped shop-api, shop-web and shop-worker" },
    ]).filter((l) => Date.parse(l.at) < now)),
    rule("c83f1d6e0b27", "threshold", true, { container: "analytics-vector", of: "memory", percent: 80, minutes: 5, do: "tell", cooldown: 30 }, [{ at: ago(4 * DAY + 12 * MIN), result: "did", text: "Told you: analytics-vector used 84% of its memory for 5 min" }]),
    rule("91a4be52d70f", "idle", true, { project: "docs", hours: 4, cooldown: 30 }, [
      { at: ago(5 * HOUR), result: "failed", text: "Could not stop docs-site: Docker says: tried to kill container, but did not receive an exit event" },
      { at: ago(DAY + 3 * HOUR), result: "skipped", text: "Left docs-site alone: it was started or stopped by someone else meanwhile" },
      { at: ago(2 * DAY), result: "did", text: "Stopped docs-search and docs-site: no activity for 4 h" },
    ]),
  ]
  const more = Array.from({ length: 37 }, (_, i) => rule(`${(i + 16).toString(16)}0de41c07b${(i + 16).toString(16)}`, "idle", i % 3 !== 0, { container: `service-with-a-rather-long-name-${i + 1}`, hours: 1 + (i % 12), cooldown: 60 }))
  return [
    ...(state === "none" ? [] : state === "many" ? [...own, ...more] : own),
    rule("tests", "tests", false, { hours: 2, low_memory: true, cooldown: 30 }),
    rule("repair", "repair", false, {}),
  ]
}

const isState = (s: string | null | undefined): s is State => ["normal", "none", "many", "failed"].includes(s ?? "")
let state: State = isState(process.env.MOCK_RULES) ? process.env.MOCK_RULES : "normal"
let rules = start(state)
let none = false

// look takes the state that the page's address asks for.
function look(c: DockerCtx) {
  const ref = c.req.headers.get("referer")
  const want = ref && URL.canParse(ref) ? new URL(ref).searchParams.get("rules") : undefined
  const empty = boxes().length === 0
  if (isState(want) && want !== state) rules = start((state = want))
  else if (empty !== none) rules = start(empty ? "none" : state)
  none = empty
}

const kinds: RuleKind[] = ["schedule", "threshold", "idle"]

// refuse is what the daemon says to a rule that could do nothing.
function refuse(kind: RuleKind, s: RuleSettings): Response | undefined {
  const all = boxes().filter((c) => about(kind, s, c))
  if (kinds.includes(kind) && touches(kind, s) && all.length && all.every(guarded)) return fail(409, "protected", `${names(all.map((c) => c.name))} ${all.length === 1 ? "is" : "are"} protected, so a rule cannot stop, restart or limit it.`)
  return undefined
}

const own: DockerRoute[] = [
  { method: "GET", pattern: "/v1/docker/rules", handle: () => json(200, { health: health(), rules: rules.map(({ log, ...r }) => (void log, r)) }) },
  {
    method: "POST",
    pattern: "/v1/docker/rules",
    handle: async (c) => {
      const q = await c.body<{ kind: RuleKind; settings: RuleSettings; on?: boolean }>()
      const no = kinds.includes(q.kind) ? refuse(q.kind, q.settings) : fail(400, "bad_request", "There is no such kind of rule: use schedule, threshold or idle.")
      if (no) return no
      const r = rule(crypto.randomUUID().slice(-12), q.kind, q.on ?? true, q.settings)
      rules = [r, ...rules]
      return json(201, r)
    },
  },
  {
    method: "POST",
    pattern: "/v1/docker/rules/preview",
    handle: async (c) => {
      const q = await c.body<{ kind: RuleKind; settings: RuleSettings }>()
      return json(200, preview(q.kind, q.settings))
    },
  },
  { method: "GET", pattern: "/v1/docker/rules/{id}", handle: (c) => withRule(c, (r) => json(200, r)) },
  {
    method: "PATCH",
    pattern: "/v1/docker/rules/{id}",
    handle: async (c) => {
      const q = await c.body<{ on?: boolean; settings?: RuleSettings }>()
      return withRule(c, (r) => {
        const no = q.settings && refuse(r.kind, q.settings)
        if (no) return no
        const now = { ...r, on: q.on ?? r.on, settings: q.settings ?? r.settings }
        now.text = textOf(r.kind, now.settings)
        rules = rules.map((x) => (x === r ? now : x))
        return json(200, now)
      })
    },
  },
  {
    method: "DELETE",
    pattern: "/v1/docker/rules/{id}",
    handle: (c) =>
      withRule(c, (r) => {
        if (r.built_in) return fail(409, "built_in", "This rule is part of ferrybox. Turn it off instead.")
        rules = rules.filter((x) => x !== r)
        return new Response(null, { status: 204 })
      }),
  },
  {
    method: "PUT",
    pattern: "/v1/docker/containers/{name}/protected",
    handle: async (c) => {
      const q = await c.body<{ protected: boolean }>()
      const box = boxes().find((x) => x.name === c.p.name)
      if (!box) return fail(404, "not_found", `There is no container ${c.p.name}.`)
      said.set(box.name, q.protected)
      return json(200, { name: box.name, protected: q.protected })
    },
  },
]

const withRule = (c: DockerCtx, f: (r: RuleDetail) => Response) => {
  const r = rules.find((x) => x.id === c.p.id)
  return r ? f(r) : fail(404, "not_found", `There is no rule ${c.p.id}.`)
}

export const ruleRoutes: DockerRoute[] = own.map((r) => ({
  ...r,
  handle: (c) => {
    look(c)
    return state === "failed" && r.pattern.includes("/rules") ? fail(500, "failed", "the database is locked") : r.handle(c)
  },
}))
