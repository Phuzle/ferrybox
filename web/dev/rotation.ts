// The mock's key rotations (T-90): the routes of internal/keys/rotate, on
// the scenario's keys and hosts. A preview takes a second; each server goes
// through its steps in a few more. db-prod asks for a password first,
// staging is offline until the second try, and hosts of the user's own ssh
// config need an edit, which the mock "makes" after 8 s.

import type { ActivityItem } from "../src/lib/activity"
import type { HostsResponse } from "../src/lib/api"
import type { PreviewGroup, Rotation, RotationPreview, RotationRequest, RotationServer, ServerState } from "../src/lib/key-rotation"
import type { KeyDetail, Prompt } from "../src/lib/keys-api"
import { cli, iso, type Fixture } from "./fixtures/types"

// RotationState is the part of the mock's state used here.
type RotationState = Pick<Fixture, "status"> & { keys: KeyDetail[]; hosts: HostsResponse; prompts: Prompt[]; rotations?: Rotation[] }

type RotationCtx = {
  s: RotationState
  p: Record<string, string>
  body: <T>() => Promise<T>
  confirm: (target: string, ask: (confirm: string, expires: string) => Response) => Response | undefined
}

type RotationRoute = { method: string; pattern: string; handle: (c: RotationCtx) => Response | Promise<Response> }

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json", "Cache-Control": "no-store" } })
const fail = (status: number, error: string) => json(status, { error })
const id = () => crypto.randomUUID().replaceAll("-", "").slice(0, 12)
const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms))

const list = (s: RotationState) => (s.rotations ??= [])
const closed = (s: RotationServer) => s.state === "done" || s.state === "skipped"
const jobOf = (r: Rotation) => `key rotate ${r.old_name}`

export const rotating = (s: RotationState, key: string) => list(s).some((r) => r.state === "active" && (r.old === key || r.new === key))

type Stored = { at: number; key: string; body: RotationPreview; token: string }
const previews = new Map<string, Stored>()

function look(s: RotationState, k: KeyDetail, req: RotationRequest): RotationPreview["servers"] {
  const hosts = s.hosts.hosts.filter((h) => !h.shadowed)
  const names = new Set([...(k.hosts ?? []), ...(req.on ?? []), ...(req.scan ? hosts.map((h) => h.name) : [])])
  return [...names].map((name, i) => {
    const h = hosts.find((x) => x.name === name)
    let group: PreviewGroup = "ready"
    let detail = "a login works now"
    if (h?.hostname === "github.com") [group, detail] = ["elsewhere", "change the key in its settings page, then skip it here"]
    else if (h?.health.state === "down") [group, detail] = ["offline", "it does not answer now; resume the rotation when it is back"]
    else if (name === "db-prod") [group, detail] = ["needs-you", "ssh asks for a password there; you answer it when its turn comes"]
    else if (h?.source === "config") [group, detail] = ["needs-edit", `your own ssh config names the old key for ${name}; the old key stays there until you change it`]
    return {
      id: i + 1,
      dest: name,
      kind: group === "elsewhere" ? "elsewhere" : h ? "host" : "address",
      address: h ? `${h.user}@${h.hostname}:${h.port}${h.proxy_jump ? ` via ${h.proxy_jump}` : ""}` : name,
      hosts: h ? [{ name, source: h.source as "ferrybox" | "config", file: h.file, line: h.line }] : [],
      state: "pending",
      detail,
      attempts: 0,
      updated: iso(Date.now()),
      added: false,
      group,
    }
  })
}

function set(sv: RotationServer, state: ServerState, detail?: string) {
  Object.assign(sv, { state, detail, edited: undefined, updated: iso(Date.now()) })
}

// work goes on with every open server, as the engine does after a resume.
async function work(s: RotationState, r: Rotation) {
  r.running = true
  for (const sv of r.servers) {
    if (closed(sv) || sv.kind === "elsewhere") {
      if (!closed(sv)) set(sv, "elsewhere", "change the key in its settings page, then skip it here")
      continue
    }
    if (sv.state === "by-hand") continue
    const edited = sv.edited
    sv.attempts++
    sv.can_undo = false
    if (sv.dest === "staging" && sv.attempts === 1) {
      set(sv, "installing")
      await sleep(900)
      set(sv, "offline", "dial tcp 198.51.100.7:2222: connect: connection refused")
      continue
    }
    set(sv, "installing")
    if (sv.dest === "db-prod" && sv.attempts === 1) {
      const now = Date.now()
      const p: Prompt = { id: `p_${id()}`, host: sv.dest, job: jobOf(r), kind: "password", text: `${sv.address.split(" ")[0]}'s password:`, state: "waiting", created: iso(now), expires: iso(now + 120_000) }
      s.prompts.push(p)
      r.waiting = true
      while (p.state === "waiting" && Date.now() < now + 120_000 && r.state === "active") await sleep(200)
      r.waiting = false
      if (p.state !== "answered") {
        p.state = "gone"
        set(sv, "failed", "nobody answered ssh's question")
        continue
      }
    }
    await sleep(900)
    sv.added = true
    for (const st of ["proving", "switching"] as const) {
      if (r.state !== "active") break
      set(sv, st)
      await sleep(900)
    }
    if (r.state !== "active") {
      set(sv, "stopped", "stopped before the old key was removed; both keys work")
      continue
    }
    if (sv.hosts.some((h) => h.source === "config") && !edited && sv.attempts === 1) {
      set(
        sv,
        "needs-edit",
        `the new key works here. The old one stays until your ssh config no longer names it for ${sv.dest}. Its lines should be\n  IdentityFile /Users/you/.ssh/ferrybox/pubkeys/${r.new}.pub\n  IdentityAgent /Users/you/ferrybox/agent.sock\n  IdentitiesOnly yes\nThen resume. If the old key has leaked, do not wait: "keys uninstall ${r.old_name} ${sv.dest}" removes it now, and ${sv.dest} stops working until you edit it`
      )
      sv.can_undo = true
      setTimeout(() => sv.state === "needs-edit" && (sv.edited = true), 8_000)
      continue
    }
    set(sv, "removing")
    await sleep(900)
    set(sv, "done")
    for (const k of s.keys) {
      if (k.id === r.old) k.hosts = (k.hosts ?? []).filter((h) => h !== sv.dest)
      if (k.id === r.new) k.hosts = [...new Set([...(k.hosts ?? []), sv.dest])]
    }
  }
  finish(r)
}

function finish(r: Rotation) {
  r.running = false
  if (r.state === "active" && r.servers.every(closed)) Object.assign(r, { state: "finished", ended: iso(Date.now()) })
}

export function answeredRotation(s: RotationState, p: Prompt) {
  for (const r of list(s)) if (jobOf(r) === p.job) r.waiting = false
}

export function cancelRotation(s: RotationState, rid: string): Response {
  const r = list(s).find((x) => x.id === rid)
  if (!r) return fail(404, "no such rotation")
  if (r.state !== "active") return fail(409, `not now: that rotation is ${r.state}`)
  Object.assign(r, { state: "cancelled", ended: iso(Date.now()) })
  return json(202, r)
}

export function rotationActivity(s: RotationState): ActivityItem[] {
  return list(s)
    .filter((r) => r.running)
    .map((r) => ({
      id: `key-rotation:${r.id}`,
      kind: "key-rotation",
      ref: r.id,
      title: `Rotate ${r.old_name} to ${r.new_name}`,
      detail: r.waiting ? `ssh asked a question: answer it on Home or with ${cli(s, "prompts")}` : `${r.servers.filter(closed).length} of ${r.servers.length} servers done`,
      state: r.waiting ? "waiting" : "running",
      started: r.created,
      updated: r.created,
      link: `/keys/${r.old}`,
      actions: ["cancel"],
    }))
}

const change = (what: "skip" | "undo"): RotationRoute => ({
  method: "POST",
  pattern: `/v1/key-rotations/{id}/${what}`,
  handle: async (c) => {
    const { server } = await c.body<{ server?: string }>()
    const r = list(c.s).find((x) => x.id === c.p.id)
    const sv = r?.servers.find((x) => String(x.id) === server || x.dest === server)
    if (!r || !sv) return fail(404, "no such rotation")
    if (r.state !== "active" || r.running) return fail(409, `not now: that rotation is ${r.running ? "being worked on" : r.state}`)
    if (closed(sv) || (what === "undo" && !sv.can_undo)) return fail(409, `not now: nothing was changed on ${sv.dest}`)
    const text =
      what === "undo"
        ? `this puts ${sv.dest} back on the old key and removes the new one there if ferrybox added it`
        : sv.kind === "elsewhere"
          ? `this says that you changed the key at ${sv.dest} yourself`
          : `this stops counting ${sv.dest} as a server that needs the old key; nothing changes on it`
    const asked = c.confirm(`${what} ${r.id} ${sv.id} ${sv.state}`, (confirm, expires) =>
      json(409, { error: `${text}. Send the request again with ?confirm=<token>.`, confirm, expires, server: sv })
    )
    if (asked) return asked
    if (what === "skip") {
      set(sv, "skipped")
      sv.can_undo = false
      finish(r)
      return json(202, r)
    }
    r.running = true
    set(sv, "undoing")
    setTimeout(() => {
      set(sv, "undone", "back on the old key; resume rotates it again, skip leaves it so")
      Object.assign(sv, { can_undo: false, added: false })
      finish(r)
    }, 1500)
    return json(202, r)
  },
})

export const rotationRoutes: RotationRoute[] = [
  {
    method: "POST",
    pattern: "/v1/keys/{ref}/rotation/preview",
    handle: async (c) => {
      const k = c.s.keys.find((x) => x.id === c.p.ref || x.name === c.p.ref)
      if (!k) return fail(404, `no such ferrybox key: ${c.p.ref}`)
      if (rotating(c.s, k.id)) return fail(409, `not now: ${k.name} is in a rotation that is not finished`)
      const req = await c.body<RotationRequest>()
      const bad = req.on?.find((x) => x.startsWith("-"))
      if (bad) return fail(400, `bad request: "${bad}" is not a host or address`)
      const to = req.new ? c.s.keys.find((x) => x.id === req.new || x.name === req.new) : undefined
      if (req.new && !to) return fail(404, `no such ferrybox key: ${req.new}`)
      const servers = look(c.s, k, req)
      const body: RotationPreview = {
        id: id(),
        state: "running",
        old: k,
        new: to,
        new_type: to ? undefined : (req.type ?? "ed25519"),
        servers,
        warnings: servers.some((x) => x.group === "elsewhere") ? ["code hosts keep keys in their own settings: add the new key there before you remove the old one"] : [],
      }
      previews.set(body.id, { at: Date.now(), key: k.id, body, token: id() })
      return json(202, { ...body, servers: [], warnings: [] })
    },
  },
  {
    method: "GET",
    pattern: "/v1/key-rotation-previews/{id}",
    handle: (c) => {
      const p = previews.get(c.p.id)
      if (!p) return fail(404, "no such preview")
      if (Date.now() < p.at + 1200) return json(200, { ...p.body, servers: [], warnings: [] })
      return json(200, { ...p.body, state: "done", confirm: p.token, expires: iso(Date.now() + 300_000) })
    },
  },
  {
    method: "POST",
    pattern: "/v1/keys/{ref}/rotation",
    handle: async (c) => {
      const { preview, confirm } = await c.body<{ preview?: string; confirm?: string }>()
      const p = previews.get(preview ?? "")
      if (!p || p.token !== confirm) return fail(409, "that confirmation is unknown, used, expired or for something else: ask again")
      if (rotating(c.s, p.key)) return fail(409, "not now: that key is in a rotation that is not finished")
      previews.delete(p.body.id)
      const old = p.body.old
      let to = p.body.new
      if (!to) {
        to = { ...old, id: id(), name: `${old.name}-2`, type: p.body.new_type!, location: "store", path: undefined, encrypted: false, hosts: [], created: iso(Date.now()), fingerprint: `SHA256:mock${id()}${id()}` }
        c.s.keys.push(to)
      }
      const r: Rotation = {
        id: id(),
        old: old.id,
        old_name: old.name,
        new: to.id,
        new_name: to.name,
        state: "active",
        created: iso(Date.now()),
        // eslint-disable-next-line @typescript-eslint/no-unused-vars
        servers: p.body.servers.map(({ group, detail, ...x }) => x),
        running: true,
        waiting: false,
      }
      list(c.s).unshift(r)
      void work(c.s, r)
      return json(202, r)
    },
  },
  { method: "GET", pattern: "/v1/key-rotations", handle: (c) => json(200, { rotations: list(c.s) }) },
  {
    method: "GET",
    pattern: "/v1/key-rotations/{id}",
    handle: (c) => {
      const r = list(c.s).find((x) => x.id === c.p.id)
      return r ? json(200, r) : fail(404, "no such rotation")
    },
  },
  {
    method: "POST",
    pattern: "/v1/key-rotations/{id}/resume",
    handle: (c) => {
      const r = list(c.s).find((x) => x.id === c.p.id)
      if (!r) return fail(404, "no such rotation")
      if (r.state !== "active" || r.running) return fail(409, `not now: that rotation is ${r.running ? "being worked on" : r.state}`)
      void work(c.s, r)
      return json(202, r)
    },
  },
  { method: "POST", pattern: "/v1/key-rotations/{id}/cancel", handle: (c) => cancelRotation(c.s, c.p.id) },
  change("skip"),
  change("undo"),
]
