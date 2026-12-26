// The mock's projects from a compose file (/v1/docker/compose). It reads the
// few parts of a file that the page shows, in the usual way of writing them;
// it is no YAML parser and runs no docker compose.
//
// The project analytics is one that ferrybox started, wiki is one without
// containers, and the others were made elsewhere. ?program=none on the page's
// address: docker compose is not installed (or MOCK_COMPOSE=none).
//
// The name of an image decides what becomes of it, as for a run (docker.ts):
// "notfound" can't be downloaded, "crash" ends at once, "slow" stays
// unhealthy. Port 5000 is taken by a program that is no container.

import type { ActivityItem } from "../src/lib/activity"
import type { LogLine } from "../src/lib/docker-api"
import type { ComposeJob, ComposeList, ComposeRequest, Missing, Plan, PlanService, Problem, ProjectFiles, Variable } from "../src/lib/docker-compose"
import { fail, json, mockDocker, type DockerCtx, type DockerRoute } from "./docker"
import { images, made } from "./fixtures/docker"
import { iso } from "./fixtures/types"

const MB = 1024 ** 2
const hidden = "•••"
const secret = (name: string) => /pass|secret|token|key/i.test(name)

type Saved = { file: string; env: string; files: { name: string; text: string }[]; profiles: string[]; open: boolean; services: string[]; made: string; changed: string }

const analytics = `name: analytics
services:
  clickhouse:
    image: clickhouse/clickhouse-server:25.8
    ports: ["8123:8123", "9000:9000"]
    environment:
      CLICKHOUSE_PASSWORD: \${CLICKHOUSE_PASSWORD}
    volumes:
      - clickhouse:/var/lib/clickhouse
  grafana:
    image: grafana/grafana:12.1
    ports: ["3001:3000"]
    env_file: grafana.env
    depends_on: [clickhouse]
  vector:
    image: timberio/vector:0.49
    mem_limit: 256m
    depends_on: [clickhouse]
volumes:
  clickhouse: {}
`
const day = 86_400_000
const saved = new Map<string, Saved>([
  ["analytics", { file: analytics, env: "CLICKHOUSE_PASSWORD=mock-password-1\n", files: [{ name: "grafana.env", text: "GF_SERVER_ROOT_URL=http://localhost:3001\nGF_SECURITY_ADMIN_PASSWORD=mock-password-2\n" }], profiles: [], open: false, services: ["clickhouse", "grafana", "vector"], made: iso(Date.now() - 20 * day), changed: iso(Date.now() - 2 * day) }],
  ["wiki", { file: "name: wiki\nservices:\n  wiki:\n    image: nginx:alpine\n    ports: [\"8088:80\"]\n    volumes: [\"pages:/data\"]\nvolumes:\n  pages: {}\n", env: "", files: [], profiles: [], open: false, services: ["wiki"], made: iso(Date.now() - 9 * day), changed: iso(Date.now() - 9 * day) }],
])
const jobs = new Map<string, ComposeJob & { timer?: ReturnType<typeof setTimeout> }>()
const tokens = new Map<string, string>()
const volumes = new Set(["analytics_clickhouse", "wiki_pages", "shop_postgres", "shop_redis"])
let program = process.env.MOCK_COMPOSE ?? ""
let n = 0

function has(c: DockerCtx) {
  const ref = c.req.headers.get("referer")
  program = (ref && URL.canParse(ref) ? new URL(ref).searchParams.get("program") : undefined) ?? program
  return program !== "none"
}
const noProgram = "docker compose is not on this computer. ferrybox needs it to read a compose file."

const unlocked = (c: DockerCtx) => {
  const key = c.req.headers.get("Ferrybox-Terminal-Key")
  return !!key && (c.s.terminals?.keys.get(key)?.until ?? 0) > Date.now()
}

const envOf = (text: string) => new Map(text.split("\n").flatMap((l) => (/^\s*(?:export\s+)?([A-Za-z_]\w*)=(.*)$/.exec(l) ? [[RegExp.$1, RegExp.$2.replace(/^(['"])(.*)\1$/, "$2")] as const] : [])))

// hide leaves out the values that look secret.
function hide(text: string, env: boolean): [string, number] {
  let count = 0
  const out = text.split("\n").map((l) => {
    const m = env ? /^(\s*([A-Za-z_]\w*)=)(.+)$/.exec(l) : /^(\s*(?:- )?([A-Za-z_]\w*)\s*[:=]\s*)([^\s$].*)$/.exec(l)
    if (!m || !secret(m[2]) || m[3].includes("${")) return l
    count++
    return m[1] + hidden
  })
  return [out.join("\n"), count]
}
const back = (now: string, was: string, env: boolean) => {
  const [shown] = hide(was, env)
  const full = was.split("\n")
  const by = new Map(shown.split("\n").map((l, i) => [l, full[i]]))
  return now.split("\n").map((l) => (l.includes(hidden) ? (by.get(l) ?? l) : l)).join("\n")
}

type Line = { n: number; at: number; text: string }
// block are the lines under one, without it.
function block(lines: Line[], head: Line): Line[] {
  const from = lines.indexOf(head) + 1
  const end = lines.findIndex((l, i) => i >= from && l.at <= head.at)
  return lines.slice(from, end < 0 ? undefined : end)
}
const child = (lines: Line[], key: string) => lines.find((l) => l.at === Math.min(...lines.map((o) => o.at)) && l.text.startsWith(`${key}:`))
const bare = (s: string) => s.trim().replace(/^(["'])(.*)\1$/, "$2")
// listOf are the items of "key: [a, b]" or of the "- a" under it.
function listOf(lines: Line[], key: string): { n: number; text: string }[] {
  const head = child(lines, key)
  if (!head) return []
  const own = head.text.slice(key.length + 1).trim()
  if (own.startsWith("[")) return own.slice(1, own.lastIndexOf("]")).split(",").map((t) => ({ n: head.n, text: bare(t) })).filter((i) => i.text)
  if (own) return [{ n: head.n, text: bare(own) }]
  return block(lines, head).map((l) => ({ n: l.n, text: bare(l.text.replace(/^-\s*/, "").replace(/:\s*$/, "")) }))
}
const oneOf = (lines: Line[], key: string) => bare(child(lines, key)?.text.slice(key.length + 1) ?? "")

function planOf(c: DockerCtx, q: ComposeRequest): Plan {
  const lines = q.file.split("\n").map((t, i) => ({ n: i + 1, at: t.length - t.trimStart().length, text: t.trim(), tab: /^ *\t/.test(t) })).filter((l) => l.text && !l.text.startsWith("#"))
  const none: Plan = { name: "", name_from: "asked", ok: false, errors: [], refused: [], missing: [], warnings: [], variables: [], services: [], profiles: [], volumes: [], networks: [], asks_open: false }
  const tab = lines.find((l) => l.tab)
  if (tab) return { ...none, errors: [{ line: tab.n, text: "There is a character here that cannot be. YAML moves lines in with spaces, never with tabs." }] }
  const top = lines.find((l) => l.text.startsWith("services:"))
  if (!top) return { ...none, errors: [{ line: 1, text: "This is not a compose file: it needs services: with a service under it." }] }
  const under = block(lines, top)
  const heads = under.filter((l) => l.at === under[0].at)
  const wrong = lines.flatMap((l): Problem[] => (/^(imge|image_name|port|volume|enviroment)\s*:/.test(l.text) ? [{ line: l.n, text: `${l.text.split(":")[0]} is not something a compose file has.` }] : []))
  if (wrong.length) return { ...none, errors: wrong }

  const env = envOf(q.env)
  for (const [k, v] of Object.entries(q.values)) env.set(k, v)
  const vars = new Map<string, Variable>()
  for (const m of q.file.matchAll(/(?<!\$)\$\{([A-Za-z_]\w*)(?:(:?[-?])([^}]*))?\}/g)) {
    const [, name, op, rest] = m
    const required = !!op?.includes("?")
    vars.set(name, { name, set: env.has(name) || !!op?.includes("-"), required, secret: secret(name), ...(op?.includes("-") && !secret(name) && { default: rest }) })
  }
  const fillIn = (s: string) => s.replace(/\$\{([A-Za-z_]\w*)(?:(:?[-?])([^}]*))?\}/g, (_, name: string, op?: string, rest?: string) => env.get(name) ?? (op?.includes("-") ? rest! : ""))
  const own = oneOf(lines, "name")
  const firstImage = lines.find((l) => l.text.startsWith("image:"))?.text.slice(6).trim() ?? "project"
  const name = q.name || own || firstImage.split("/").pop()!.split(":")[0].replace(/[^a-z0-9_-]/g, "") || "project"
  const p: Plan = { ...none, name, name_from: q.name ? "asked" : own ? "file" : "suggested", variables: [...vars.values()].sort((a, b) => a.name.localeCompare(b.name)) }
  const list = mockDocker.containers()
  if (!q.edit && (saved.has(name) || list.some((x) => x.project === name))) p.refused.push({ code: "name_taken", text: `There is a project ${name} already. Give this one another name.` })
  if (p.variables.some((v) => v.required && !v.set)) return p

  const here = images(0).map((i) => i.name)
  const boxes = new Set(list.map((x) => x.image))
  let folder = false
  const missing = (m: Missing) => {
    const there = p.missing.find((o) => o.path === m.path)
    if (there) there.services.push(...m.services)
    else p.missing.push(m)
  }
  const on = new Set(q.profiles ?? (env.get("COMPOSE_PROFILES") ?? "").split(",").filter(Boolean))
  const seen = new Map<string, string[]>()
  for (const h of heads) {
    const svc = h.text.replace(/:.*$/, "")
    const b = block(lines, h)
    const line = (key: string) => child(b, key)?.n ?? h.n
    const image = fillIn(oneOf(b, "image"))
    const profiles = listOf(b, "profiles").map((x) => x.text)
    const s: PlanService = {
      name: svc, image, here: here.includes(image) || boxes.has(image), on: !profiles.length || profiles.some((x) => on.has(x)), profiles, containers: [`${name}-${svc}-1`],
      command: [], ports: [], mounts: [], memory: 0, cpus: Number(oneOf(b, "cpus")) || 0, restart: oneOf(b, "restart") || "no", once: false, health: !!child(b, "healthcheck"), needs: listOf(b, "depends_on").map((x) => x.text).filter((x) => !x.startsWith("condition")),
    }
    for (const x of profiles) seen.set(x, [...(seen.get(x) ?? []), svc])
    const no = (key: string, text: string, more: Partial<Problem> = {}) => p.refused.push({ line: line(key), service: svc, text, ...more })
    if (child(b, "build") && !image) missing({ path: ".", for: "build", services: [svc], can_add: false, line: line("build"), text: `${svc} is built from its source code, which ferrybox does not have. Build it in a terminal with docker compose build, and give the service an image: with the name of what was built.` })
    if (oneOf(b, "privileged") === "true") no("privileged", "ferrybox never runs a container with privileged: it could take over this computer.")
    if (oneOf(b, "network_mode") === "host") no("network_mode", "ferrybox does not run a container on the host's own network. Open the ports it needs instead.")
    const mem = /^(\d+)([mg])/i.exec(oneOf(b, "mem_limit"))
    if (mem) s.memory = Number(mem[1]) * MB * (mem[2].toLowerCase() === "g" ? 1024 : 1)
    for (const f of listOf(b, "env_file")) if (!q.files.some((x) => x.name === f.text.replace(/^\.\//, ""))) missing({ path: f.text.replace(/^\.\//, ""), for: "env_file", services: [svc], can_add: true, line: f.n, text: `${svc} reads its variables from this file, which is next to the compose file.` })
    for (const m of listOf(b, "volumes")) {
      const [from, to, mode] = fillIn(m.text).split(":")
      const read_only = mode === "ro" || undefined
      if (from.includes("docker.sock")) p.refused.push({ line: m.n, service: svc, text: `ferrybox does not give ${from} to a container: it is Docker's socket.` })
      else if (from.startsWith("./") && /\.\w+$/.test(from)) {
        const path = from.slice(2)
        if (q.files.some((x) => x.name === path)) s.mounts.push({ type: "file", source: path, target: to, read_only })
        else missing({ path, for: "file", services: [svc], can_add: true, line: m.n, text: `${svc} wants to see this file, which is next to the compose file.` })
      } else if (from.startsWith(".")) missing({ path: from.replace(/^\.\//, ""), for: "folder", services: [svc], can_add: false, line: m.n, text: `${svc} wants to see this folder next to the compose file, and ferrybox has only the file. Write the folder's whole path instead, or use a volume.` })
      else if (from.startsWith("/")) {
        folder = true
        s.mounts.push({ type: "folder", source: from, target: to, read_only })
      } else {
        s.mounts.push({ type: "volume", source: `${name}_${from}`, target: to, read_only })
        if (s.on && !p.volumes.some((v) => v.name === `${name}_${from}`)) p.volumes.push({ name: `${name}_${from}`, exists: volumes.has(`${name}_${from}`) })
      }
    }
    for (const o of listOf(b, "ports")) {
      const parts = fillIn(o.text).split(":")
      const container = Number(parts.pop())
      const host = Number(parts.pop() ?? 0)
      const all = !parts.length || parts[0] === "0.0.0.0"
      p.asks_open ||= all
      s.ports.push({ host, container, protocol: "tcp", ...(all && q.open_ports && { open: true }) })
      if (!s.on) continue
      const by = host === 5000 ? "another program" : list.find((x) => x.project !== name && x.state !== "stopped" && x.ports.some((k) => k.host === host))
      if (host && by) p.refused.push({ line: o.n, service: svc, code: "port_taken", port: host, free_port: host + 1, text: `Port ${host} of this computer is used by ${typeof by === "string" ? by : `the container ${by.name}`}. ${host + 1} is free.` })
    }
    p.services.push(s)
  }
  for (const s of p.services) s.once = heads.some((h) => block(lines, h).some((l, i, all) => l.text === `${s.name}:` && all[i + 1]?.text === "condition: service_completed_successfully"))
  p.profiles = [...seen].map(([name, services]) => ({ name, on: on.has(name), services }))
  p.networks = [`${name}_default`]
  const free = p.services.filter((s) => s.on && !s.memory).map((s) => s.name)
  if (free.length) p.warnings.push({ text: `Without a memory limit, one of these can take all there is: ${free.join(", ")}. mem_limit sets one.` })
  const fine = !p.refused.length && !p.missing.length
  if (fine && !unlocked(c) && (folder || (q.open_ports && p.asks_open))) return { ...p, locked: true }
  return { ...p, ok: fine }
}

// whole puts hidden values back, and the filled in ones into .env.
function whole(q: ComposeRequest): ComposeRequest | Response {
  const was = q.edit ? saved.get(q.name) : undefined
  if (q.edit && !was) return fail(404, "not_found", `ferrybox has no compose file of a project ${q.name}.`)
  const files = q.files.map((f) => ({ ...f, text: was ? back(f.text, was.files.find((o) => o.name === f.name)?.text ?? "", true) : f.text }))
  const file = was ? back(q.file, was.file, false) : q.file
  const env = was ? back(q.env, was.env, true) : q.env
  const odd = was && [file, env].findIndex((t) => t.includes(hidden))
  if (odd !== undefined && odd >= 0) return fail(400, "hidden_changed", `Line ${[file, env][odd].split("\n").findIndex((l) => l.includes(hidden)) + 1} of ${odd ? ".env" : "the compose file"} has a hidden value (${hidden}) and was changed. Write the value, or show the values first.`)
  return { ...q, file, env: [env.replace(/\n?$/, env ? "\n" : ""), ...Object.entries(q.values).map(([k, v]) => `${k}=${v}\n`)].join(""), files, values: {} }
}

const crash: LogLine[] = [
  { stream: "stdout", text: "starting, version 1.4.2" },
  { stream: "stderr", text: "Error: DATABASE_URL is not set" },
  { stream: "stderr", text: "exit status 1" },
]

function begin(kind: ComposeJob["kind"], project: string): ComposeJob & { timer?: ReturnType<typeof setTimeout> } {
  const j: ComposeJob = { id: (++n).toString(16).padStart(16, "0"), kind, project, state: "starting", started: iso(Date.now()), ended: null, cancellable: true, images: [], services: [], made: { containers: [], volumes: [], networks: [] }, notes: [] }
  jobs.set(j.id, j)
  return j
}
const busy = () => [...jobs.values()].some((j) => !j.ended)
const over = (j: ComposeJob, x: Partial<ComposeJob>) => void Object.assign(j, { cancellable: false, ended: iso(Date.now()), ...x })
const view = (j: ComposeJob & { timer?: unknown }): ComposeJob => {
  const { timer, ...rest } = j
  void timer
  return rest
}

function go(kind: ComposeJob["kind"], p: Plan, q: ComposeRequest): ComposeJob {
  const j = begin(kind, p.name)
  const later = (ms: number, f: () => void) => (j.timer = setTimeout(f, ms))
  const on = p.services.filter((s) => s.on)
  j.services = on.map((s) => ({ name: s.name, image: s.image, state: "waiting", containers: [], exit: null, log: [] }))
  const pull = [...new Set(on.filter((s) => kind === "update" || !s.here).map((s) => s.image))]
  j.images = pull.map((image, i) => ({ image, state: "waiting", done: 0, total: 0, layers_done: 0, layers: 0, ...(kind === "update" && i > 0 && { state: "done" }) }))
  const keep = () => {
    const was = saved.get(p.name)
    saved.set(p.name, { file: q.file, env: q.env, files: q.files, profiles: p.profiles.filter((x) => x.on).map((x) => x.name), open: q.open_ports, services: on.map((s) => s.name), made: was?.made ?? iso(Date.now()), changed: iso(Date.now()) })
    if (kind === "up") j.made.networks = [`${p.name}_default`]
    for (const v of p.volumes) {
      if (!volumes.has(v.name)) j.made.volumes.push(v.name)
      volumes.add(v.name)
    }
  }
  const settle = () => {
    const bad = j.services.filter((s) => s.state === "failed")
    if (bad.length) return over(j, { state: "trouble", error: `Not everything of ${p.name} works: ${bad.map((s) => s.name).join(", ")}.` })
    if (kind === "update") j.notes.push(pull.length > 1 ? `Newer images: ${on[0].name}.` : "There were no newer images.")
    over(j, { state: "running" })
  }
  const step = (i: number) => {
    const s = on[i]
    const r = j.services[i]
    if (!s) {
      Object.assign(j, { state: "watching", cancellable: false })
      return later(1_200, settle)
    }
    if (s.needs.some((x) => j.services.some((o) => o.name === x && o.state === "failed"))) {
      Object.assign(r, { error: `It was not started, as it waits for ${s.needs.join(", ")}.` })
      return later(100, () => step(i + 1))
    }
    r.state = "starting"
    later(700, () => {
      const box = `${p.name}-${s.name}-1`
      const old = mockDocker.containers().find((x) => x.project === p.name && x.service === s.name)
      const ended = s.image.includes("crash")
      r.containers = [old?.name ?? box]
      if (!old) {
        j.made.containers.push(box)
        mockDocker.add({ ...made(Date.now(), box, s.image, { project: p.name, service: s.name, depends_on: s.needs.map((x) => `${p.name}-${x}-1`), mem_limit: s.memory || undefined, ...((ended || s.once) && { state: "stopped" as const, exit: ended ? 1 : 0 }), setup: { mounts: s.mounts.map((m) => ({ type: m.type === "volume" ? "volume" : "bind", source: m.source, target: m.target })), networks: [{ name: `${p.name}_default` }] } }), ports: s.ports })
      } else Object.assign(old, { state: "running", image: s.image, since: iso(Date.now()) })
      if (ended) Object.assign(r, { state: "failed", exit: 1, error: "It ended with exit code 1.", log: crash })
      else if (s.image.includes("slow")) Object.assign(r, { state: "failed", error: "Its health check still says no.", log: [{ stream: "stdout", text: "waiting for the database" }] })
      else if (s.once) Object.assign(r, { state: "done", exit: 0 })
      else if (s.health) {
        r.state = "checking"
        return later(1_500, () => {
          r.state = "running"
          step(i + 1)
        })
      } else r.state = "running"
      later(200, () => step(i + 1))
    })
  }
  const load = () => {
    const i = j.images.find((x) => x.state !== "done")
    if (!i) {
      j.state = "starting"
      keep()
      return step(0)
    }
    if (i.image.includes("notfound")) {
      Object.assign(i, { state: "failed", error: `There is no image ${i.image}.` })
      return over(j, { state: "failed", code: "image_unknown", error: `There is no image ${i.image}.` })
    }
    Object.assign(i, { state: "pulling", total: 90 * MB, layers: 5, done: Math.min(90 * MB, i.done + 11 * MB) })
    i.layers_done = Math.floor((i.done / i.total) * 5)
    if (i.done === i.total) i.state = "done"
    later(250, load)
  }
  if (j.images.length) {
    j.state = "pulling"
    later(500, load)
  } else {
    keep()
    later(300, () => step(0))
  }
  return view(j)
}

export const cancelCompose = (id: string) => {
  const j = jobs.get(id)
  if (!j?.cancellable) return false
  clearTimeout(j.timer)
  over(j, { state: "cancelled" })
  return true
}

export const composeActivity = (): ActivityItem[] =>
  [...jobs.values()].map((j) => ({
    id: `docker-compose:${j.id}`,
    kind: "docker-compose",
    ref: j.id,
    title: `${{ up: "Start", edit: "Change", update: "Update", start: "Start", remove: "Remove" }[j.kind]} ${j.project}`,
    detail: j.error ?? { pulling: "Downloading", removing: "Stopping and removing it", running: "It runs" }[j.state as string] ?? "Starting",
    state: j.state === "failed" || j.state === "trouble" ? "failed" : j.state === "cancelled" ? "stopped" : j.ended ? "done" : "running",
    started: j.started,
    updated: j.ended ?? j.started,
    link: j.state === "removed" ? "/docker/containers" : `/docker/containers?project=${j.project}&job=${j.id}`,
    actions: j.cancellable ? ["cancel"] : [],
  }))

const once = (kind: "update" | "start") => (c: DockerCtx) => {
  const off = mockDocker.away()
  if (off) return off
  const s = saved.get(c.p.name)
  if (!s) return fail(404, "not_found", `ferrybox has no compose file of a project ${c.p.name}.`)
  if (busy()) return fail(409, "busy", "ferrybox starts another project now. Try again when that is done.")
  const q: ComposeRequest = { name: c.p.name, file: s.file, env: s.env, files: s.files, values: {}, profiles: s.profiles, open_ports: s.open, edit: true }
  return json(202, go(kind, { ...planOf(c, q), ok: true }, q))
}

export const composeRoutes: DockerRoute[] = [
  {
    method: "GET",
    pattern: "/v1/docker/compose",
    handle: (c) => {
      const list = mockDocker.containers()
      const others = [...new Set(list.flatMap((x) => (x.project && !saved.has(x.project) ? [x.project] : [])))].sort()
      return json(200, {
        program: has(c) ? { ok: true, version: "5.8.1", path: "/opt/homebrew/bin/docker-compose" } : { ok: false, why: noProgram, install: "brew install docker-compose" },
        projects: [...saved].map(([name, s]) => ({ name, made: s.made, changed: s.changed, profiles: s.profiles, open_ports: s.open, services: s.services, files: s.files.map((f) => f.name), containers: mockDocker.away() ? -1 : list.filter((x) => x.project === name).length })),
        others: others.map((name) => ({ name, folder: `/Users/me/Devs/${name}`, files: [`/Users/me/Devs/${name}/docker-compose.yml`] })),
        job: [...jobs.values()].find((j) => !j.ended)?.id,
      } satisfies ComposeList)
    },
  },
  {
    method: "POST",
    pattern: "/v1/docker/compose/check",
    handle: async (c) => {
      const off = mockDocker.away()
      if (off) return off
      if (!has(c)) return fail(424, "no_compose", noProgram)
      const asked = await c.body<ComposeRequest>()
      const q = whole(asked)
      if (q instanceof Response) return q
      await new Promise((r) => setTimeout(r, 400))
      const p = planOf(c, q)
      if (!p.ok) return json(200, p)
      const confirm = crypto.randomUUID()
      tokens.set(confirm, JSON.stringify(asked))
      return json(200, { ...p, confirm, expires: iso(Date.now() + 120_000) } satisfies Plan)
    },
  },
  {
    method: "POST",
    pattern: "/v1/docker/compose/up",
    handle: async (c) => {
      const asked = await c.body<ComposeRequest>()
      const token = c.url.searchParams.get("confirm") ?? ""
      if (tokens.get(token) !== JSON.stringify(asked)) return fail(409, "confirm_stale", "It is not what was checked, or that was too long ago. Check it again.")
      tokens.delete(token)
      if (busy()) return fail(409, "busy", "ferrybox starts another project now. Try again when that is done.")
      const q = whole(asked) as ComposeRequest
      const p = planOf(c, q)
      return json(202, go(q.edit ? "edit" : "up", p, q))
    },
  },
  {
    method: "GET",
    pattern: "/v1/docker/compose/projects/{name}",
    handle: (c) => {
      const s = saved.get(c.p.name)
      if (!s) return fail(404, "not_found", `ferrybox has no compose file of a project ${c.p.name}.`)
      const show = c.url.searchParams.get("show") === "1"
      if (show && !unlocked(c)) return fail(423, "locked", "To see passwords and keys, type your dashboard password.")
      let count = 0
      const text = (t: string, env: boolean) => {
        if (show) return t
        const [out, k] = hide(t, env)
        count += k
        return out
      }
      const out = { file: text(s.file, false), env: text(s.env, true), files: s.files.map((f) => ({ ...f, text: text(f.text, true) })) }
      return json(200, { name: c.p.name, made: s.made, changed: s.changed, profiles: s.profiles, open_ports: s.open, services: s.services, ...out, hidden: count, folder: `/Users/me/ferrybox/docker/compose/local/${c.p.name}` } satisfies ProjectFiles)
    },
  },
  { method: "POST", pattern: "/v1/docker/compose/projects/{name}/update", handle: once("update") },
  { method: "POST", pattern: "/v1/docker/compose/projects/{name}/start", handle: once("start") },
  {
    method: "DELETE",
    pattern: "/v1/docker/compose/projects/{name}",
    handle: (c) => {
      const off = mockDocker.away()
      if (off) return off
      const name = c.p.name
      if (!saved.has(name)) return fail(404, "not_found", `ferrybox has no compose file of a project ${name}.`)
      const boxes = mockDocker.containers().filter((x) => x.project === name)
      const goes = c.url.searchParams.getAll("volume")
      const what = JSON.stringify([name, boxes.map((x) => x.id), goes])
      const token = c.url.searchParams.get("confirm")
      if (!token) {
        const confirm = crypto.randomUUID()
        tokens.set(confirm, what)
        return fail(409, "confirm_needed", `this removes ${name}. Send the request again with ?confirm=<token>.`, { confirm, expires: iso(Date.now() + 120_000), project: name, containers: boxes.map((x) => x.name), networks: [`${name}_default`], volumes: [...volumes].filter((v) => v.startsWith(`${name}_`)).map((v) => ({ name: v, goes: goes.includes(v) })) })
      }
      if (tokens.get(token) !== what) return fail(409, "confirm_stale", "It is not what was asked about, or that was too long ago.")
      tokens.delete(token)
      if (busy()) return fail(409, "busy", "ferrybox starts another project now. Try again when that is done.")
      const j = begin("remove", name)
      Object.assign(j, { state: "removing", cancellable: false })
      setTimeout(() => {
        boxes.forEach((x) => mockDocker.remove(x.id))
        goes.forEach((v) => volumes.delete(v))
        saved.delete(name)
        over(j, { state: "removed" })
      }, 1_500)
      return json(202, view(j))
    },
  },
  {
    method: "GET",
    pattern: "/v1/docker/compose/jobs/{id}",
    handle: (c) => {
      const j = jobs.get(c.p.id)
      return j ? json(200, view(j)) : fail(404, "not_found", "ferrybox does not know this job. It forgets them when it starts again.")
    },
  },
  { method: "POST", pattern: "/v1/docker/compose/jobs/{id}/cancel", handle: (c) => (cancelCompose(c.p.id) ? json(200, view(jobs.get(c.p.id)!)) : fail(409, "too_late", "It is all started by now. Remove the project instead.")) },
]
