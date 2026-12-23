// Key rotations (T-90, internal/keys/rotate): replacing a key on every
// server that uses it. Types mirror the Go structs. No React here, so bun
// test can drive it.

import { ApiError, request } from "@/lib/api"
import type { KeyDetail, KeyType } from "@/lib/keys-api"

export const rotationKeys = { list: "/v1/key-rotations" }

export type RotationState = "active" | "finished" | "cancelled"

export type ServerState =
  | "pending"
  | "installing"
  | "proving"
  | "switching"
  | "removing"
  | "undoing"
  | "ready"
  | "needs-edit"
  | "offline"
  | "failed"
  | "stopped"
  | "by-hand"
  | "elsewhere"
  | "undone"
  | "done"
  | "skipped"

export type HostRef = { name: string; source?: "ferrybox" | "config"; file?: string; line?: number }

export type RotationServer = {
  id: number
  dest: string
  kind: "host" | "address" | "jump" | "elsewhere"
  address: string
  hosts: HostRef[]
  state: ServerState
  step?: string
  detail?: string
  warning?: string
  attempts: number
  updated: string
  added: boolean
  // edited: the user's ssh config no longer names the old key, so a resume
  // can finish this server.
  edited?: boolean
  // can_undo: something was changed here that can still be put back.
  can_undo?: boolean
}

export type Rotation = {
  id: string
  old: string
  old_name: string
  new: string
  new_name: string
  state: RotationState
  created: string
  ended?: string
  servers: RotationServer[]
  running: boolean
  // waiting: an ssh of it waits for an answer (/v1/prompts).
  waiting: boolean
}

export type PreviewGroup = "ready" | "needs-edit" | "needs-you" | "offline" | "by-hand" | "not-there" | "elsewhere"

export type RotationPreview = {
  id: string
  state: "running" | "done" | "failed" | "stale"
  error?: string
  old: KeyDetail
  new?: KeyDetail
  new_type?: KeyType
  servers: (RotationServer & { group: PreviewGroup })[]
  warnings: string[]
  confirm?: string
  expires?: string
}

export type RotationRequest = { new?: string; type?: KeyType; on?: string[]; scan?: boolean }

export type RotationAsk = { error: string; confirm: string; expires: string; server: RotationServer }

const ref = (k: string) => encodeURIComponent(k)

// ask sends a change without a token: the daemon answers 409 with one, and
// changes nothing.
async function ask(id: string, what: "skip" | "undo", server: number): Promise<RotationAsk> {
  try {
    await request<Rotation>("POST", `/v1/key-rotations/${ref(id)}/${what}`, { server: String(server) })
  } catch (e) {
    if (e instanceof ApiError && e.status === 409 && e.body && typeof e.body === "object" && "confirm" in e.body) return e.body as RotationAsk
    throw e
  }
  throw new Error("the daemon did not ask to confirm")
}

export const rotationApi = {
  preview: (key: string, r: RotationRequest) => request<RotationPreview>("POST", `/v1/keys/${ref(key)}/rotation/preview`, r),
  // getPreview gives a finished preview a new token when its last ran out.
  getPreview: (id: string) => request<RotationPreview>("GET", `/v1/key-rotation-previews/${ref(id)}`),
  start: (key: string, p: RotationPreview) =>
    request<Rotation>("POST", `/v1/keys/${ref(key)}/rotation`, { preview: p.id, confirm: p.confirm ?? "" }),
  resume: (id: string) => request<Rotation>("POST", `/v1/key-rotations/${ref(id)}/resume`),
  cancel: (id: string) => request<Rotation>("POST", `/v1/key-rotations/${ref(id)}/cancel`),
  ask,
  change: (id: string, what: "skip" | "undo", server: number, token: string) =>
    request<Rotation>("POST", `/v1/key-rotations/${ref(id)}/${what}?confirm=${ref(token)}`, { server: String(server) }),
}

export type Tone = "plain" | "busy" | "good" | "you" | "bad"

const states: Record<ServerState, { label: string; tone: Tone }> = {
  pending: { label: "Waiting its turn", tone: "plain" },
  installing: { label: "Adding the new key", tone: "busy" },
  proving: { label: "Testing the new key", tone: "busy" },
  switching: { label: "Updating your hosts", tone: "busy" },
  removing: { label: "Removing the old key", tone: "busy" },
  undoing: { label: "Undoing", tone: "busy" },
  ready: { label: "New key works", tone: "plain" },
  "needs-edit": { label: "Needs your edit", tone: "you" },
  offline: { label: "Can't be reached", tone: "you" },
  failed: { label: "Failed", tone: "bad" },
  stopped: { label: "Stopped", tone: "you" },
  "by-hand": { label: "Do it by hand", tone: "you" },
  elsewhere: { label: "Change it there", tone: "you" },
  undone: { label: "Back on the old key", tone: "plain" },
  done: { label: "Done", tone: "good" },
  skipped: { label: "Skipped", tone: "plain" },
}

export function serverState(s: Pick<RotationServer, "state" | "edited">): { label: string; tone: Tone } {
  if (s.state === "needs-edit" && s.edited) return { label: "Ready to finish", tone: "good" }
  return states[s.state] ?? { label: s.state, tone: "plain" }
}

const groups: Record<PreviewGroup, { label: string; tone: Tone }> = {
  ready: { label: "Ready", tone: "good" },
  "needs-edit": { label: "Needs your edit", tone: "you" },
  "needs-you": { label: "Needs you", tone: "you" },
  offline: { label: "Can't be reached", tone: "you" },
  "by-hand": { label: "Do it by hand", tone: "you" },
  "not-there": { label: "Not there", tone: "plain" },
  elsewhere: { label: "Change it there", tone: "you" },
}

export function previewGroup(g: PreviewGroup): { label: string; tone: Tone } {
  return groups[g] ?? { label: g, tone: "plain" }
}

export const isClosed = (s: Pick<RotationServer, "state">) => s.state === "done" || s.state === "skipped"

export function progress(r: Pick<Rotation, "servers">): { done: number; total: number } {
  return { done: r.servers.filter(isClosed).length, total: r.servers.length }
}

// rotationOf is the rotation a key's page shows: the active one it is part
// of (as the old or the new key), else its newest. The list is newest first.
export function rotationOf(list: Rotation[] | undefined, key: string): Rotation | undefined {
  const mine = (list ?? []).filter((r) => r.old === key || r.new === key)
  return mine.find((r) => r.state === "active") ?? mine[0]
}

// pollFor is how often to ask for the rotations: often while ferrybox works
// on one, and soon enough after the user's edit to say it can be finished.
export function pollFor(list: Rotation[] | undefined): number {
  if (list?.some((r) => r.running)) return 1_000
  if (list?.some((r) => r.state === "active" && r.servers.some((s) => s.state === "needs-edit" && !s.edited))) return 3_000
  return 10_000
}

// canRotateTo says which keys may replace old: ferrybox must be able to
// sign with them by itself.
export function canRotateTo(k: Pick<KeyDetail, "id" | "location">, old: string): boolean {
  return k.id !== old && (k.location === "store" || k.location === "file")
}

// otherNames are the names besides dest that lead to a server.
export const otherNames = (s: Pick<RotationServer, "dest" | "hosts">) => s.hosts.map((h) => h.name).filter((n) => n !== s.dest)

// shortAddress leaves out a long ProxyCommand.
export function shortAddress(a: string): string {
  const [to, via] = a.split(" via ", 2)
  if (via === undefined) return to
  return `${to} via ${via.length > 30 ? "a command" : via}`
}

// splitServers reads the "other servers" field: names separated by spaces,
// commas or lines.
export const splitServers = (s: string) => [...new Set(s.split(/[\s,]+/).filter(Boolean))]

// askText is what a change does, without the API's own instructions.
export function askText(a: Pick<RotationAsk, "error">): string {
  const s = a.error.split(". Send the request again")[0].trim()
  return s.charAt(0).toUpperCase() + s.slice(1) + "."
}
