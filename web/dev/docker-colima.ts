// The mock's Colima, on made-up things: no virtual machine is read or touched.
// ?colima=<how> on the page's address (it stays until another one is given):
//
//   normal     all goes well
//   lost       two containers do not come back
//   nostart    it stops, and does not start again
//   nostop     it does not stop
//   unlisted   nobody can say what runs, so nothing is stopped
//   kept       a job of the user's starts it again whenever it ends
//   fixed      a job of the user's sets the memory
//   pending    settings wait for a restart
//   two        there is a second profile
//   odd        ferrybox can't read the settings file
//   none       this ferrybox can't do it here (Linux)

import type { ActivityItem } from "../src/lib/activity"
import type { ColimaAction, ColimaContainer, ColimaJob, ColimaList, ColimaProfile, ColimaQuestion, ColimaSettings, ColimaStep } from "../src/lib/docker-colima"
import { mockDocker, type DockerCtx, type DockerRoute } from "./docker"
import { iso } from "./fixtures/types"

const ways = ["normal", "lost", "nostart", "nostop", "unlisted", "kept", "fixed", "pending", "two", "odd", "none"] as const
type Way = (typeof ways)[number]
const isWay = (x: unknown): x is Way => ways.includes(x as Way)

const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json", "Cache-Control": "no-store" } })
const fail = (status: number, code: string, error: string) => json(status, { error, code })
const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms))

type Machine = { settings: ColimaSettings; used: ColimaSettings; job?: ColimaJob; missing: string[]; open: boolean }
const fresh = (): Record<string, Machine> => ({
  default: { settings: { cpus: 6, memory: way === "pending" ? 20 : 16, disk: 100 }, used: { cpus: 6, memory: 16, disk: 100 }, missing: [], open: false },
  ...(way === "two" && { tests: { settings: { cpus: 2, memory: 2, disk: 20 }, used: { cpus: 2, memory: 2, disk: 20 }, missing: [], open: false } }),
})

let way: Way = "normal"
let all = fresh()
let testsRun = false
let n = 0
const jobs = new Map<string, ColimaJob>()
const tokens = new Map<string, { key: string; until: number }>()

function look(c: DockerCtx) {
  const ref = c.req.headers.get("referer")
  const want = c.url.searchParams.get("colima") ?? (ref && URL.canParse(ref) ? new URL(ref).searchParams.get("colima") : null)
  if (!isWay(want) || want === way) return
  way = want
  all = fresh()
}

const runs = (name: string) => (name === "default" ? mockDocker.state() !== "stopped" : testsRun)
const kept = "The job me.colima starts Colima again whenever it ends. To stop it, `launchctl bootout` it first."

function profile(name: string): ColimaProfile {
  const m = all[name]
  const running = runs(name)
  return {
    name,
    running,
    since: running ? iso(Date.now() - 2 * 86_400_000) : undefined,
    file: `/Users/me/.colima/${name}/colima.yaml`,
    settings: way === "odd" ? null : m.settings,
    settings_why: way === "odd" ? "ferrybox does not change /Users/me/.colima/default/colima.yaml: the memory is there twice." : way === "fixed" ? "Your job me.colima starts Colima with its own memory, so a change here would not last. Change it in /Users/me/Library/LaunchAgents/me.colima.plist." : undefined,
    in_use: m.used,
    pending: running && JSON.stringify(m.used) !== JSON.stringify(m.settings),
    starter: way === "kept" || way === "fixed" ? { own: false, label: "me.colima", file: "/Users/me/Library/LaunchAgents/me.colima.plist" } : { own: true, label: "ferrybox.colima" },
    kept: way === "kept" ? kept : undefined,
    missing: m.job && !m.job.ended ? [] : m.missing,
    job: m.job ?? null,
    open: m.open,
  }
}

const list = (): ColimaList =>
  way === "none"
    ? { supported: false, why: "ferrybox starts and stops Colima only on a Mac.", limits: { cpus: 0, memory: 0, disk: 0 }, profiles: [] }
    : { supported: true, version: "v0.10.3", limits: { cpus: 10, memory: 24, disk: 0 }, profiles: mockDocker.state() === "other" ? [] : Object.keys(all).map(profile) }

const boxes = (name: string): ColimaContainer[] =>
  name !== "default"
    ? []
    : mockDocker
        .containers()
        .filter((c) => c.state !== "stopped")
        .map((c) => ({ id: c.id, name: c.name, project: c.project, back: c.temporary ? "gone" : c.restart === "no" || c.restart === "on-failure" ? "ferrybox" : "docker", paused: c.state === "paused" || undefined }))

const say = (names: string[]) => `Not running any more: ${names.length > 1 ? `${names.slice(0, -1).join(", ")} and ${names[names.length - 1]}` : names[0]}.`

async function work(j: ColimaJob, m: Machine) {
  const end = (state: ColimaJob["state"], error?: string) => {
    for (const s of j.steps) if (s.state === "running") s.state = state === "failed" ? "failed" : "done"
    m.missing = j.containers.filter((c) => c.state !== "runs" && c.state !== "gone").map((c) => c.name)
    m.open = state !== "done"
    Object.assign(j, { state, error, ended: iso(Date.now()) })
  }
  const to = (up: boolean) => (j.profile === "default" ? mockDocker.turn(up ? "normal" : "stopped") : (testsRun = up))
  m.open = false
  for (const s of j.steps) {
    for (const o of j.steps) if (o.state === "running") o.state = "done"
    s.state = "running"
    await sleep(s.id === "starting" ? 4_000 : s.id === "stopping" ? 3_000 : 1_200)
    if (s.id === "saving") m.settings = j.to!
    if (s.id === "stopping") {
      if (way === "nostop") return end("failed", "The virtual machine did not stop. Colima says: error stopping: the disk is busy.")
      to(false)
      for (const c of j.containers) c.state = c.back === "gone" ? "gone" : "stopped"
    }
    if (s.id === "starting") {
      if (way === "nostart" && j.action === "restart") return end("failed", "The virtual machine did not start. Colima says: error starting vm: not enough memory.")
      m.used = m.settings
      to(true)
    }
    if (s.id === "containers")
      for (const [i, c] of j.containers.entries())
        if (c.state !== "gone") {
          const bad = way === "lost" && j.action === "restart" && i < 2
          c.state = bad ? "failed" : "runs"
          c.why = bad ? (i ? "It ended right after its start, with exit code 1." : "Docker says: port is already allocated.") : undefined
        }
  }
  const lost = j.containers.filter((c) => c.state === "failed").map((c) => c.name)
  if (lost.length) return end("trouble", say(lost))
  end("done")
}

function begin(name: string, action: ColimaAction, to?: ColimaSettings): Response {
  if ([...jobs.values()].some((j) => !j.ended)) return fail(409, "busy", "ferrybox is busy with Colima now. Wait until it is done.")
  const m = all[name]
  const off = !runs(name)
  const before = m.job?.containers.filter((c) => m.missing.includes(c.name)) ?? []
  if (action === "start" && !off && !before.length) return fail(409, "not_needed", "Colima runs already.")
  const ids: ColimaStep["id"][] = [
    ...(action === "start" ? [] : (["looking"] as const)),
    ...(to ? (["saving"] as const) : []),
    ...(action === "start" ? [] : (["stopping"] as const)),
    ...(action === "stop" || (action === "start" && !off) ? [] : (["starting"] as const)),
    ...(action === "stop" ? [] : (["containers", "checking"] as const)),
  ]
  const j: ColimaJob = {
    id: `v${++n}`,
    profile: name,
    action,
    state: "running",
    steps: ids.map((id) => ({ id, state: "waiting" })),
    containers: action === "start" ? before.map((c) => ({ ...c, state: "stopped", why: undefined })) : boxes(name).map((c) => ({ ...c, state: "runs" })),
    ...(to && { from: m.settings, to }),
    started: iso(Date.now()),
    ended: null,
  }
  jobs.set(j.id, j)
  m.job = j
  void work(j, m)
  return json(202, j)
}

export const colimaActivity = (): ActivityItem[] =>
  [...jobs.values()].map((j) => ({
    id: `docker-colima:${j.id}`,
    kind: "docker-colima",
    ref: j.id,
    title: `${{ start: "Start", stop: "Stop", restart: "Restart" }[j.action]} Colima`,
    detail: j.error ?? (j.ended ? "Done" : `${j.steps.filter((s) => s.state === "done").length + 1} of ${j.steps.length}`),
    state: !j.ended ? "running" : j.state === "done" ? "done" : "failed",
    started: j.started,
    updated: j.ended ?? j.started,
    link: "/docker/colima",
    actions: [],
  }))

const base = "/v1/docker/colima"

// wanted are the settings with a change, or why they can't be so.
function wanted(name: string, q: Partial<ColimaSettings>): ColimaSettings | Response {
  const p = profile(name)
  if (p.settings_why) return fail(409, way === "odd" ? "odd_file" : "fixed_by_job", p.settings_why)
  const to = { ...all[name].settings, ...q }
  if (to.disk < all[name].used.disk) return fail(400, "bad_settings", `The disk has ${all[name].used.disk} GB. It can only become larger.`)
  if (to.memory > 24) return fail(400, "bad_settings", "The memory can be 1 to 24 GB: this computer needs the rest.")
  if (to.cpus > 10) return fail(400, "bad_settings", "This computer has 10 processors.")
  return to
}

const act = (action: ColimaAction) => async (c: DockerCtx) => {
  const name = c.p.profile
  if (!all[name]) return fail(404, "not_found", `Colima has no profile "${name}" with Docker in it. A new one is made with the colima command.`)
  const { settings } = await c.body<{ settings?: Partial<ColimaSettings> }>()
  const to = settings && wanted(name, settings)
  if (to instanceof Response) return to
  if (action === "start") return begin(name, action, to)
  const key = JSON.stringify([name, action, settings])
  const token = c.url.searchParams.get("confirm")
  if (token) {
    const t = tokens.get(token)
    tokens.delete(token)
    return t?.key === key && t.until > Date.now() ? begin(name, action, to) : fail(409, "confirm_stale", "that confirmation is unknown, used or too old: ask again")
  }
  await sleep(500)
  if (!runs(name)) return fail(409, "not_running", "Colima is off. Start it instead.")
  if (way === "kept") return fail(409, "kept_by_job", kept)
  if (way === "unlisted") return fail(409, "not_listed", "ferrybox could not see which containers run, so it stops nothing: Docker did not answer in 5 seconds.")
  const confirm = `colima-${++n}`
  const until = Date.now() + 120_000
  tokens.set(confirm, { key, until })
  return json(409, { error: "This stops containers. Send the same again with ?confirm=<token>.", code: "confirm_needed", confirm, expires: iso(until), profile: name, action, containers: boxes(name), ...(to && { from: all[name].settings, to }) } satisfies ColimaQuestion & { code: string })
}

const routes: DockerRoute[] = [
  { method: "GET", pattern: base, handle: () => json(200, list()) },
  { method: "GET", pattern: `${base}/jobs/{id}`, handle: (c) => (jobs.has(c.p.id) ? json(200, jobs.get(c.p.id)) : fail(404, "not_found", "ferrybox does not know this job of Colima.")) },
  { method: "POST", pattern: `${base}/{profile}/start`, handle: act("start") },
  { method: "POST", pattern: `${base}/{profile}/stop`, handle: act("stop") },
  { method: "POST", pattern: `${base}/{profile}/restart`, handle: act("restart") },
  {
    method: "PUT",
    pattern: `${base}/{profile}/settings`,
    handle: async (c) => {
      const to = wanted(c.p.profile, await c.body<Partial<ColimaSettings>>())
      if (to instanceof Response) return to
      const from = all[c.p.profile].settings
      all[c.p.profile].settings = to
      return json(200, { from, to, restart: runs(c.p.profile) })
    },
  },
  {
    method: "DELETE",
    pattern: `${base}/{profile}/missing`,
    handle: (c) => {
      Object.assign(all[c.p.profile], { missing: [], open: false })
      return json(200, {})
    },
  },
]

export const colimaRoutes: DockerRoute[] = routes.map((r) => ({
  ...r,
  handle: (c) => {
    look(c)
    return r.handle(c)
  },
}))
