/// <reference types="node" />
// What the Apps screens send, against a real daemon (T-116): the calls of
// src/pages/apps/api.ts with the bodies the screens make, and the answers
// read by the screens' own code. TestScreensCalls (internal/apps) runs it
// against a walked daemon; BASE is its address. HOST is the app host
// (app-1), TEMPLATE a template with a web and a data service whose answers
// are ANSWERS (JSON). With DOWN (a path that takes the host away) the last
// part deletes an app while its host does not answer.

const base = process.env.BASE!
const host = process.env.HOST ?? "app-1"
const template = process.env.TEMPLATE ?? "shopkit"
const answers = JSON.parse(process.env.ANSWERS ?? `{"GREETING":"hello","API_KEY":"key-123456"}`) as Record<string, string>
const down = process.env.DOWN ?? "/walk/down"

const real = globalThis.fetch
globalThis.fetch = ((u: string, init?: RequestInit) => real(u.startsWith("/") ? base + u : u, init)) as typeof fetch
// A page that typed the password: its key is in the session (lib/terminals
// reads it when it loads).
const session = new Map<string, string>([["terminal-key", process.env.KEY ?? "walk-key"]])
Object.assign(globalThis, { sessionStorage: { getItem: (k: string) => session.get(k) ?? null, setItem: (k: string, v: string) => session.set(k, v), removeItem: (k: string) => session.delete(k) } })

const { appsApi, askThenGo, saysMore, errorCode } = await import("../src/pages/apps/api")
type Api = typeof import("../src/pages/apps/api")
const { planSteps } = await import("../src/pages/apps/plan-view")
const { request } = await import("../src/lib/api")

let failed = 0
const ok = (name: string, good: unknown, got?: unknown) => {
  console.log(good ? "ok  " : "FAIL", name, good ? "" : JSON.stringify(got))
  if (!good) failed++
}
const until = async <T>(name: string, ask: () => Promise<T>, good: (v: T) => unknown, seconds = 60): Promise<T> => {
  for (const end = Date.now() + seconds * 1000; ; await new Promise((r) => setTimeout(r, 100))) {
    const v = await ask()
    if (good(v)) return v
    if (Date.now() > end) {
      ok(name, false, v)
      return v
    }
  }
}
const fails = async (p: Promise<unknown>) => {
  try {
    await p
    return undefined
  } catch (e) {
    return e as Error & { status?: number; body?: unknown }
  }
}

// New app as new.tsx asks: first without choices (the services step), then
// with them (the plan step), then the plan's token.
type NewApp = Parameters<Api["appsApi"]["checkNew"]>[0]
const newApp = async (name: string, domain: string) => {
  const first: NewApp = { name, host, source: { kind: "template", template, answers } }
  const p1 = await appsApi.checkNew(first)
  ok(`${name}: first check is not refused`, !p1.refused, p1)
  const found = p1.to?.services ?? []
  ok(`${name}: the file's services`, found.some((s) => s.kind === "web") && found.some((s) => s.kind === "data"), found)
  const web = found.find((s) => s.kind === "web")!
  const withChoices: NewApp = { ...first, services: found.map((s) => ({ name: s.name, kind: s.kind, port: s.kind === "web" ? s.port : undefined })), domains: [{ name: domain, service: web.name, http: true }] }
  const p2 = await appsApi.checkNew(withChoices)
  ok(`${name}: plan with choices`, !p2.refused && !!p2.confirm && planSteps(p2).length > 0, p2)
  const d = await appsApi.create(withChoices, p2.confirm!)
  const live = await until(`${name}: live`, () => request<{ state: string }>("GET", `/v1/apps/deployments/${d.id}`), (x) => x.state === "live")
  ok(`${name}: deployed`, live.state === "live", live)
  return web.name
}

// ---- New app, then a refused plan for the same name

await newApp("shop", "shop.walk.test")
const refused = await appsApi.checkNew({ name: "shop", host, source: { kind: "template", template, answers } })
ok("refused: says why", !!refused.refused, refused)
ok("refused: lists are lists", Array.isArray(refused.services), refused)
let drawn = true
try {
  planSteps(refused)
} catch {
  drawn = false
}
ok("refused: the plan view draws it", drawn)
const banana = await appsApi.checkNew({ name: "fruit", host, source: { kind: "template", template, answers }, services: [{ name: "web", kind: "banana" as "web", port: 80 }] })
ok("refused: a kind that is not one", !!banana.refused, banana)

// ---- PATCH: no service turns into data or out of it after the first version

const kind = await fails(appsApi.patchApp("shop", { services: [{ name: "web", kind: "data" }] }))
ok("kind: web to data is refused", kind && errorCode(kind) === "kind_fixed", kind?.body)

// ---- stop then start, as settings.tsx does (askThenGo)

const stopped = await askThenGo(() => appsApi.stop("shop", "production"), (t) => appsApi.stop("shop", "production", t) as Promise<unknown>)
ok("stop: done without a second question", !!stopped && !stopped.asked, stopped)
const afterStop = await request<{ environments: { stopped?: boolean; current: number }[] }>("GET", "/v1/apps/shop")
ok("stop: the environment says stopped", afterStop.environments[0].stopped === true, afterStop.environments[0])
await appsApi.start("shop", "production")
const afterStart = await request<{ environments: { stopped?: boolean }[] }>("GET", "/v1/apps/shop")
ok("start: no longer stopped", !afterStart.environments[0].stopped, afterStart.environments[0])

// ---- Save as template, as save-template.tsx does: preview, then save

const preview = await appsApi.saveTemplate("shop", "production", { name: "shop-copy", title: "Shop copy", preview: true })
ok("save template: the preview lists what it keeps", Array.isArray(preview.kept) || preview.kept === undefined, preview)
const saved = await appsApi.saveTemplate("shop", "production", { name: "shop-copy", title: "Shop copy" })
ok("save template: saved", saved.name === "shop-copy", saved)
const again = await fails(appsApi.saveTemplate("shop", "production", { name: "shop-copy", title: "Shop copy" }))
ok("save template: a taken name is name_taken", again && errorCode(again) === "name_taken", again?.body)

// ---- delete with a volume, as settings.tsx does: short names

const full = await fails(appsApi.remove("shop", ["shop_production_db-data"]))
ok("delete: a full name is a 400", full?.status === 400, full?.body)
const shop = await request<{ services: { volumes?: string[] }[] }>("GET", "/v1/apps/shop")
const volumes = [...new Set(shop.services.flatMap((s) => s.volumes ?? []))]
ok("delete: the app's volumes", volumes.length > 0, shop.services)
const removed = await askThenGo(() => appsApi.remove("shop", volumes), (t) => appsApi.remove("shop", volumes, t))
ok("delete: done", !!removed && !removed.asked, removed)
const gone = await fails(request("GET", "/v1/apps/shop"))
ok("delete: the app is gone", gone?.status === 404, gone?.body)

// ---- delete while the host is away: Forget, after it says what stays

const up = await appsApi.lookHost(host)
ok("look at the host: it answers", up.host === host && up.on && !up.unreachable, up)

if (down) {
  await newApp("shop", "shop.walk.test")
  await real(base + down, { method: "POST" })
  const first = await askThenGo(() => appsApi.remove("shop", []), (t) => appsApi.remove("shop", [], t))
  ok("away: not done at once", !!first.asked, first)
  ok("away: it says forget and what stays", !!first.asked && saysMore(first.asked) && !!first.asked.forget && (first.asked.stays?.length ?? 0) > 0, first.asked)
  if (first.asked) {
    const second = await askThenGo(() => appsApi.remove("shop", []), (t) => appsApi.remove("shop", [], t), first.asked.confirm)
    ok("away: forgotten after the second yes", !!second && !second.asked, second)
  }
  const forgotten = await fails(request("GET", "/v1/apps/shop"))
  ok("away: the app is forgotten", forgotten?.status === 404, forgotten?.body)
}

if (failed) {
  console.log(`${failed} failed`)
  process.exit(1)
}
console.log("all ok")
