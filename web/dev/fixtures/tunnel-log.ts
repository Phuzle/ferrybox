// Tunnel logs and connection histories for the fixtures (T-66), written as
// the daemon writes them (sshm.Forwards: forward_log.go and
// forward_run.go): a story per forward, told step by step at given times,
// then numbered as the daemon's AUTOINCREMENT ids would be.

import type { Forward, HistoryEntry, LogLine, LogStream } from "../../src/lib/aws-databases"
import { iso } from "./types"

// noPluginMessage is the daemon's error for an SSM tunnel without
// session-manager-plugin (sshm.NeedsToolError).
export const noPluginMessage =
  "session-manager-plugin is not installed. Install it with: brew install --cask session-manager-plugin, then press Try again"

// The daemon's times: UTC with milliseconds (sshm tsLayout).
const at = (ms: number) => iso(ms)

type Line = Omit<LogLine, "id">
type Entry = Omit<HistoryEntry, "id">

export class TunnelStory {
  lines: Line[] = []
  entries: Entry[] = []
  private f: Forward
  private local: string
  private connectedAt?: number

  constructor(f: Forward) {
    this.f = f
    this.local = `localhost:${f.bindPort}`
  }

  private line(ms: number, stream: LogStream, text: string) {
    this.lines.push({ at: at(ms), stream, text })
  }

  private entry(ms: number, e: Omit<Entry, "at" | "count">) {
    const last = this.entries[this.entries.length - 1]
    if (e.event === "failed" && last?.event === "failed" && last.reason === e.reason) {
      last.count++
      last.lastAt = at(ms)
      return
    }
    this.entries.push({ ...e, at: at(ms), count: 1 })
  }

  private describe() {
    const f = this.f
    if (f.via === "kubectl")
      return `${this.local} to ${f.resource}:${f.targetPort}${f.namespace ? ` in ${f.namespace}` : ""} with kubectl, context ${f.host}`
    if (f.via !== "ssm") return `-${f.kind} ${f.bindPort}${f.kind === "D" ? "" : `:${f.targetHost}:${f.targetPort}`} through ${f.host}`
    return `${this.local} to ${f.targetHost}:${f.targetPort} through ${f.instance} as AWS profile ${f.host}${f.region ? ` in ${f.region}` : ""}`
  }

  // session is what aws and session-manager-plugin print when a session
  // opens.
  private session(ms: number) {
    const id = `me-${Math.floor(ms / 1000).toString(16)}`
    this.line(ms + 900, "stdout", `Starting session with SessionId: ${id}`)
    this.line(ms + 1000, "stdout", `Port ${this.f.bindPort} opened for sessionId ${id}.`)
    this.line(ms + 1050, "stdout", "Waiting for connections...")
  }

  starting(ms: number) {
    this.entry(ms, { event: "starting", localPort: this.f.bindPort, profile: this.f.via === "ssm" ? this.f.host : undefined })
    this.line(ms, "ferrybox", `Starting ${this.describe()}`)
    return this
  }

  connected(ms: number) {
    if (this.f.via === "ssm") this.session(ms - 1100)
    else if (this.f.via === "kubectl") {
      this.line(ms - 60, "stdout", `Forwarding from 127.0.0.1:${this.f.bindPort} -> ${this.f.targetPort}`)
      this.line(ms - 55, "stdout", `Forwarding from [::1]:${this.f.bindPort} -> ${this.f.targetPort}`)
    } else this.line(ms - 50, "stderr", `Authenticated to ${this.f.host} ([203.0.113.10]:22) using "publickey".`)
    this.entry(ms, { event: "connected", localPort: this.f.bindPort })
    this.line(ms, "ferrybox", `Connected: listening on ${this.local}`)
    this.connectedAt = ms
    return this
  }

  // client is a connection through the tunnel, as the plugin (or kubectl)
  // reports it.
  client(ms: number) {
    if (this.f.via === "kubectl") this.line(ms, "stdout", `Handling connection for ${this.f.bindPort}`)
    else this.line(ms, "stdout", `Connection accepted for session [me-${Math.floor(ms / 1000).toString(16)}]`)
    return this
  }

  dropped(ms: number, output: string[], reason: string, waitS: number) {
    for (const [i, o] of output.entries()) this.line(ms - 10 + i, "stderr", o)
    const up = this.connectedAt ? ms - this.connectedAt : 0
    this.entry(ms, { event: "dropped", reason, durationMs: up })
    this.line(ms, "ferrybox", `Dropped after ${dur(up)}: ${reason.replace(/\.$/, "")}. Trying again in ${waitS}s.`)
    this.connectedAt = undefined
    return this
  }

  failed(ms: number, output: string[], reason: string, waitS: number, attempt: number) {
    this.line(ms - 1500, "ferrybox", `Starting again (try ${attempt})`)
    for (const [i, o] of output.entries()) this.line(ms - 10 + i, "stderr", o)
    this.entry(ms, { event: "failed", reason })
    this.line(ms, "ferrybox", `Could not connect: ${reason.replace(/\.$/, "")}. Trying again in ${waitS}s.`)
    return this
  }

  restarted(ms: number, why: string) {
    const up = this.connectedAt ? ms - this.connectedAt : 0
    this.entry(ms, { event: "restarted", reason: why, durationMs: up })
    this.line(ms, "ferrybox", `Starting again: ${why}`)
    this.connectedAt = undefined
    return this
  }

  notAllowed(ms: number, awsSaid: string, reason: string) {
    this.line(ms - 20, "stderr", "")
    this.line(ms - 10, "stderr", `aws: [ERROR]: ${awsSaid}`)
    this.entry(ms, { event: "not-allowed", reason })
    this.line(ms, "ferrybox", `Not allowed by AWS: ${reason} Not retried until it is changed or switched on again.`)
    return this
  }

  needsTool(ms: number, reason: string) {
    this.entry(ms, { event: "needs-tool", reason })
    this.line(ms, "ferrybox", `Cannot start: ${reason}. Not retried until it is switched on again.`)
    return this
  }

  stopped(ms: number, reason: string) {
    const up = this.connectedAt ? ms - this.connectedAt : 0
    this.entry(ms, { event: "stopped", reason, durationMs: up || undefined })
    this.line(ms, "ferrybox", `Stopped: ${reason}${up ? ` (connected for ${dur(up)})` : ""}`)
    this.connectedAt = undefined
    return this
  }

  profileChanged(ms: number, from: string, to: string) {
    this.entry(ms, { event: "profile-changed", profile: to, reason: `from ${from} to ${to}, from the dashboard` })
    this.line(ms, "ferrybox", `Profile changed: from ${from} to ${to}, from the dashboard`)
    return this
  }
}

// dur is Go's rounded duration, as the daemon's lines print it.
function dur(ms: number) {
  let s = Math.round(ms / 1000)
  const h = Math.floor(s / 3600)
  s -= h * 3600
  const m = Math.floor(s / 60)
  s -= m * 60
  return h ? `${h}h${m}m${s}s` : m ? `${m}m${s}s` : `${s}s`
}

// collect numbers the stories' lines and entries as the daemon would (one
// sequence each, in time order across forwards) and answers them by
// forward id: lines oldest first, entries newest first. Empty lines are
// dropped, as the daemon does.
export function collect(stories: Record<number, TunnelStory>) {
  const lines = Object.entries(stories).flatMap(([id, s]) =>
    s.lines.filter((l) => l.text !== "").map((l) => ({ id: Number(id), l }))
  )
  const entries = Object.entries(stories).flatMap(([id, s]) => s.entries.map((e) => ({ id: Number(id), e })))
  lines.sort((a, b) => a.l.at.localeCompare(b.l.at))
  entries.sort((a, b) => a.e.at.localeCompare(b.e.at))
  const logs: Record<number, LogLine[]> = {}
  const history: Record<number, HistoryEntry[]> = {}
  lines.forEach(({ id, l }, i) => (logs[id] ??= []).push({ ...l, id: i + 1 }))
  entries.forEach(({ id, e }, i) => (history[id] ??= []).unshift({ ...e, id: i + 1 }))
  return { logs, history }
}

// What aws says when an SSM session cannot reach the instance, and when
// the SSO sign-in has expired (as the fake aws in internal/sshm's tests).
export const awsLines = {
  notConnected: (instance: string) => [
    "",
    `An error occurred (TargetNotConnected) when calling the StartSession operation: ${instance} is not connected.`,
  ],
  expired: ["", "Error when retrieving token from sso: Token has expired and refresh failed"],
  // kubectl port-forward losing its pod, and failing to find it.
  podGone: (pod: string) => [`E1220 10:00:00.000000   4242 portforward.go:413] an error occurred forwarding 18080 -> 80: error forwarding port 80 to pod ${pod}, uid : container not running`],
  noEndpoints: (svc: string) => [`error: unable to forward port because pod is not running. Current status=Pending (service ${svc})`],
  websocketDrop: ["Exiting session with sessionId: me-dropped.", "Cannot perform start session: read tcp 10.0.0.2:50612->52.95.120.8:443: read: connection reset by peer"],
}
