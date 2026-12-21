// Toasts for tunnel state changes the user caused (T-66): after Open
// tunnel, switching one on, or running it as another profile, the daemon
// answers at once with "starting"; how it turns out (connected, refused
// by AWS, needs a sign-in, failing) shows up a moment later in the
// forwards list. tunnelWatch.expect remembers the action; settle, run on
// each new forwards list, gives the outcome's toast once. Changes nobody asked
// for (a drop, the network) come as the daemon's own notifications.
//
// No React here, so bun test drives it.

import { forwardNoun, toolInstall, type Forward } from "@/lib/aws-databases"
import { sentence } from "@/lib/format"
import { forwardInWords } from "@/lib/forwards"

export type TunnelToast = {
  id: number
  kind: "success" | "error" | "warning"
  title: string
  description?: string
}

type Expectation = { local: string; at: number }

// expectFor is how long an action waits for its outcome; after that the
// list (and the daemon's notifications) say how it went.
export const expectFor = 60_000

// slack allows for the daemon's whole-second times.
const slack = 2_000

export class TunnelWatch {
  private pending = new Map<number, Expectation>()
  private now: () => number
  constructor(now: () => number = Date.now) {
    this.now = now
  }

  expect(id: number, local: string) {
    this.pending.set(id, { local, at: this.now() })
  }

  forget(id: number) {
    this.pending.delete(id)
  }

  // settle returns the toasts for the expected forwards that have settled
  // in forwards, and forgets them (and those waited on too long).
  settle(forwards: Forward[]): TunnelToast[] {
    const out: TunnelToast[] = []
    const now = this.now()
    for (const [id, e] of this.pending) {
      const f = forwards.find((x) => x.id === id)
      if (!f || !f.enabled || now - e.at > expectFor) {
        this.pending.delete(id)
        continue
      }
      const t = outcome(f, e)
      if (t) {
        out.push(t)
        this.pending.delete(id)
      }
    }
    return out
  }
}

const after = (iso: string | undefined, at: number) =>
  !!iso && new Date(iso).getTime() >= at - slack

// outcome is the toast for f's state, if it is one the action led to
// (newer than the action), else undefined (still starting).
// An ssh forward (T-80) is "Forward <local>" (e.local is its title, from
// the forwards screens) and says what it does in words.
function outcome(f: Forward, e: Expectation): TunnelToast | undefined {
  const ssm = f.via === "ssm"
  const kubectl = f.via === "kubectl"
  const as = ssm ? ` as ${f.host}` : ""
  // "Tunnel on <local>" (SSM), "Port-forward on <local>" (kubectl),
  // "Forward <local>" (ssh: e.local is its title).
  const noun = forwardNoun(f)
  const lead = ssm || kubectl ? `${noun[0].toUpperCase()}${noun.slice(1)} on ${e.local}` : `Forward ${e.local}`
  switch (f.state) {
    case "connected":
      if (!after(f.since, e.at)) return undefined
      return {
        id: f.id,
        kind: "success",
        title: `${lead} connected`,
        description: kubectl
          ? `${f.resource}:${f.targetPort}${f.namespace ? ` in ${f.namespace}` : ""}`
          : ssm
            ? `${f.targetHost}:${f.targetPort}${f.instance ? ` through ${f.instance}` : ""}${as}`
            : forwardInWords(f),
      }
    case "not-allowed":
      if (!after(f.lastErrorAt, e.at)) return undefined
      return {
        id: f.id,
        kind: "error",
        title: `AWS did not allow the ${noun} on ${e.local}`,
        description: f.lastError && sentence(f.lastError),
      }
    case "needs-tool": {
      if (!after(f.lastErrorAt, e.at)) return undefined
      const t = toolInstall(f)!
      return {
        id: f.id,
        kind: "error",
        title: `${lead} cannot start: ${t.tool} is not installed`,
        description: `Install it with: ${t.command}, then press Try again.`,
      }
    }
    case "needs-aws-sign-in":
      return {
        id: f.id,
        kind: "warning",
        title: `${lead} needs an AWS sign-in`,
        description: `Sign in to ${kubectl ? (f.awsProfile ?? "its AWS profile") : f.host} again; the ${noun} starts by itself then.`,
      }
    case "waiting-for-you":
      return {
        id: f.id,
        kind: "warning",
        title: `${lead} waits for you`,
        description: "ssh asked a question (a password, a host key): answer it on Home, or with fbx prompts.",
      }
    case "retrying":
    case "port-in-use":
      if (!after(f.lastErrorAt, e.at)) return undefined
      return {
        id: f.id,
        kind: "error",
        title: `${lead} could not connect`,
        description: f.lastError
          ? `${sentence(f.lastError)}. ferrybox keeps trying.`
          : "ferrybox keeps trying.",
      }
  }
  return undefined
}

// The dashboard's one watch.
export const tunnelWatch = new TunnelWatch()
