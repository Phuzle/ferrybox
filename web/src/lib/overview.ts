// What the Overview counts, without React.

import type { Health, HealthState, HostsResponse, HostStatus } from "@/lib/api"
import type { Forward } from "@/lib/aws-databases"
import { needsALook, resting, runProblem, trouble, type PullApp, type Run, type Schedule } from "@/lib/pulls"
import type { SyncApp } from "@/lib/sync"
import { byTone, worstTone, type Tone } from "@/lib/tone"

const order: Record<HealthState, number> = { down: 0, slow: 1, unknown: 2, up: 3 }

// visible leaves out shadowed hosts: an earlier Host line with the same name
// wins in ssh, so they are never used (the Hosts screen hides them too).
export const visible = (data: HostsResponse): HostStatus[] => data.hosts.filter((h) => !h.shadowed)

// shownHealth is the state a host shows: one that is reached through another
// has trouble when that one has. When that one is well it is "Not checked":
// ferrybox checks only the way to it, never the host itself.
export const shownHealth = (h: HostStatus): Health => {
  const { via, jump } = h.health
  return via && jump && (jump.state === "down" || jump.state === "slow") ? jump : h.health
}

// answerMs is how fast a host answered. The daemon leaves 0 out, so a host
// that is up without a time answered in less than a millisecond.
export const answerMs = (h: Health): number | undefined => (h.state === "up" || h.state === "slow" ? (h.latency_ms ?? 0) : undefined)

// noAnswerWords says why there is no answer time.
export function noAnswerWords(hosts: HostStatus[]): string {
  if (!hosts.length) return "No hosts yet"
  return hosts.some((h) => h.health.state === "down") ? "No host answers" : "No host checked yet"
}

// byHealth sorts hosts with trouble first, then by name.
export const byHealth = (a: HostStatus, b: HostStatus) => order[shownHealth(a).state] - order[shownHealth(b).state] || a.name.localeCompare(b.name)

export function hostCounts(hosts: HostStatus[]) {
  const n: Record<HealthState, number> = { up: 0, slow: 0, down: 0, unknown: 0 }
  for (const h of hosts) n[shownHealth(h).state]++
  return n
}

// carries is how many tunnels and backups go through a host.
export const carries = (name: string, forwards: Forward[], pulls: PullApp[]) =>
  forwards.filter((f) => !f.via && f.host === name).length + pulls.filter((a) => a.host === name).reduce((n, a) => n + a.jobs.length, 0)

export function tunnelTone(f: Pick<Forward, "enabled" | "state">): Tone {
  if (!f.enabled || f.state === "off" || f.state === "starting") return "idle"
  if (f.state === "connected") return "ok"
  return f.state === "not-allowed" || f.state === "needs-tool" || f.state === "not-running" ? "bad" : "warn"
}

export function tunnelCounts(list: Forward[]) {
  const on = list.filter((f) => f.enabled && f.state !== "off")
  return { on: on.length, open: on.filter((f) => tunnelTone(f) === "ok").length, stuck: on.filter((f) => ["warn", "bad"].includes(tunnelTone(f))).length }
}

export type JobState = { app: string; job: string; tone: Tone; words: string }

// backupJobs is every job that ferrybox pulls or watches, and how it is.
export function backupJobs(pulls: PullApp[], schedules: Schedule[]): JobState[] {
  const out: JobState[] = []
  const add = (app: string, job: string, s: Schedule | undefined, last?: Run) => {
    const { late, failing } = trouble(s)
    const [tone, words]: [Tone, string] =
      last?.state === "running" ? ["ok", "Running"]
      : s && resting(s) ? ["idle", s.state === "disabled" ? "Off" : "Paused"]
      : failing || needsALook({ lastRun: last }) ? ["bad", "Failing"]
      : late ? ["warn", "Late"]
      : s?.lastGood || last?.state === "done" ? ["ok", "Up to date"]
      : ["idle", "No backup yet"]
    out.push({ app, job, tone, words })
  }
  for (const a of pulls) for (const j of a.jobs) add(a.tenant, j.job, schedules.find((s) => s.tenant === a.tenant && s.job === j.job) ?? j.schedule, j.lastRun)
  for (const s of schedules) if (!out.some((j) => j.app === s.tenant && j.job === s.job)) add(s.tenant, s.job, s)
  return out
}

export type AppState = { app: SyncApp; tone: Tone; words: string }

// backupApps is every app with the state of its worst job, trouble first.
// The store's own word counts too: a damaged backup is bad, whatever its
// jobs say.
export function backupApps(apps: SyncApp[], jobs: JobState[]): AppState[] {
  return apps
    .map((app): AppState => {
      const mine = jobs.filter((j) => j.app === app.name)
      const tone = worstTone(mine.map((j) => j.tone))
      if (app.health === "damaged") return { app, tone: "bad", words: "Damaged" }
      if (app.disabled) return { app, tone: "idle", words: "Off" }
      if (mine.length && tone !== "idle") return { app, tone, words: mine.find((j) => j.tone === tone)!.words }
      if (app.health === "late") return { app, tone: "warn", words: "Late" }
      // Its copy is fine, but no new one is made.
      const rests = mine.find((j) => j.words !== "No backup yet")
      if (rests) return { app, tone: "idle", words: rests.words }
      if (app.health === "ok") return { app, tone: "ok", words: "Up to date" }
      return { app, tone: "idle", words: mine[0]?.words ?? "No backup yet" }
    })
    .sort((a, b) => byTone(a.tone, b.tone) || a.app.name.localeCompare(b.app.name))
}

export type RunBar = { id: string; at: number; bad: boolean; value: number }
// runBars is the newest n finished runs, oldest first: what was new in each.
export const runBars = (runs: Run[], n: number): RunBar[] =>
  runs
    .filter((r) => r.state !== "running" && r.state !== "cancelled")
    .slice(0, n)
    .reverse()
    .map((r) => ({ id: String(r.id), at: Date.parse(r.started), bad: !!runProblem(r), value: r.stored }))

// ---- what Home shows of it (nothing is drawn that has nothing to say)

export type WellSources = { hosts: HostStatus[]; tunnels: ReturnType<typeof tunnelCounts>; jobs: JobState[]; apps: SyncApp[] }

// wellWords is Home when nothing needs you: all that works, in a sentence.
// "All is well" only when something is known to work and nothing is not.
export function wellWords({ hosts, tunnels, jobs, apps }: WellSources, ago: (iso: string) => string): { title: string; text: string; well: boolean } {
  const n = hostCounts(hosts)
  const parts: string[] = []
  const answer = n.up + n.slow
  if (answer) parts.push(hosts.length === 1 ? "your host answers" : answer === hosts.length ? `all ${answer} hosts answer` : `${answer} of ${hosts.length} hosts ${answer === 1 ? "answers" : "answer"}`)
  if (tunnels.open) parts.push(tunnels.open === 1 ? "1 tunnel is open" : `${tunnels.open} tunnels are open`)
  const last = apps.map((a) => a.lastBackup ?? "").sort().at(-1)
  if (last) parts.push(`the last backup was ${ago(last)}`)
  const bare = apps.filter((a) => !a.disabled && !a.lastBackup)
  const text = parts.length > 1 ? `${parts.slice(0, -1).join(", ")} and ${parts.at(-1)}` : (parts[0] ?? "")
  const well = parts.length > 0 && !bare.length && !n.down && !n.slow && !tunnels.stuck && jobs.every((j) => j.tone === "ok" || j.tone === "idle")
  const without = bare.length === 1 ? `${bare[0].name} has no backup yet.` : bare.length ? `${bare.length} apps have no backup yet.` : ""
  return { title: well ? "All is well" : "Nothing needs you", text: [text && `${text[0].toUpperCase()}${text.slice(1)}.`, without].filter(Boolean).join(" "), well }
}
