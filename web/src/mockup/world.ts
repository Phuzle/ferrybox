// What every look shows, read once: the daemon's own routes through
// today's query cache, and the questions a screen asks of them ("what needs
// me", "what comes next"). No screen in here talks to the API by itself.

import * as React from "react"

import type { AWSProfile, AWSSSOSession, AWSStatus, HostsResponse, HostStatus } from "@/lib/api"
import type { Forward } from "@/lib/aws-databases"
import { countdown, plural, sentence, timeAgo } from "@/lib/format"
import { forwardsKeys, isKubectl, isSSM, ssmDatabase } from "@/lib/forwards"
import { hostsKeys } from "@/lib/hosts"
import { keysKeys } from "@/lib/keys"
import type { KeyList, Prompt } from "@/lib/keys-api"
import { pullKeys, resting, runProblem, type PullApp, type Run, type Schedule } from "@/lib/pulls"
import { syncKeys, type SyncApp, type SyncApps } from "@/lib/sync"
import { useQuery, type Query } from "@/lib/use-query"

import type { MockupHistory, Span } from "./history"
import { to } from "./route"

export type Tone = "ok" | "warn" | "bad" | "idle"

const allRuns = "/v1/sync/runs?limit=500"

export function useWorld() {
  const now = React.useSyncExternalStore(onTick, tick)
  return {
    now,
    hosts: useQuery<HostsResponse>(hostsKeys.list, { pollMs: 15_000 }),
    aws: useQuery<AWSStatus>("/v1/aws/status", { pollMs: 30_000 }),
    signIns: useQuery<{ sessions: AWSSSOSession[] }>("/v1/aws/sso", { pollMs: 30_000 }),
    tunnels: useQuery<{ forwards: Forward[] }>(forwardsKeys.list, { pollMs: 5_000 }),
    apps: useQuery<SyncApps>(syncKeys.apps, { pollMs: 60_000 }),
    pulls: useQuery<{ apps: PullApp[] }>(pullKeys.pulls, { pollMs: 30_000 }),
    schedules: useQuery<{ schedules: Schedule[] }>(pullKeys.schedules, { pollMs: 30_000 }),
    runs: useQuery<{ runs: Run[] }>(allRuns, { pollMs: 10_000 }),
    keys: useQuery<KeyList>(keysKeys.list, { pollMs: 60_000 }),
    prompts: useQuery<{ prompts: Prompt[] }>("/v1/prompts", { pollMs: 10_000 }),
    history: useQuery<MockupHistory>("/v1/mockup/history", { pollMs: 60_000 }),
  }
}
export type World = ReturnType<typeof useWorld>

// One clock for the page, on whole 10 seconds: every countdown moves together.
const step = 10_000
const tick = () => Math.floor(Date.now() / step) * step
function onTick(cb: () => void) {
  const id = window.setInterval(cb, 1000)
  return () => window.clearInterval(id)
}

export const ms = (iso: string | undefined) => (iso ? Date.parse(iso) : undefined)

/** firstError is what to say when none of these could be read. */
export function firstError(...qs: Query<unknown>[]): Error | undefined {
  return qs.find((q) => q.error && q.data === undefined)?.error
}
/** unread is what could not be read, by name: a screen must not say "all is well" over it. */
export function unread(w: World): { what: string; error: Error } | undefined {
  const parts: [string, Query<unknown>[]][] = [["servers", [w.hosts]], ["AWS sign-ins", [w.signIns, w.aws]], ["tunnels", [w.tunnels]], ["backups", [w.apps, w.pulls, w.schedules, w.runs]]]
  const bad = parts.filter(([, qs]) => firstError(...qs))
  return bad.length ? { what: list(bad.map(([name]) => name)), error: firstError(...bad.flatMap(([, qs]) => qs))! } : undefined
}
export const anyLoading = (...qs: Query<unknown>[]) => qs.some((q) => q.loading)

// ---- servers

export const servers = (w: World) => (w.hosts.data?.hosts ?? []).filter((h) => !h.shadowed)

export const hostTone = (h: HostStatus): Tone => ({ up: "ok", slow: "warn", down: "bad", unknown: "idle" } as const)[h.health.state]

/** hostWords is a server's state in a few words: "Up, 38 ms". */
export function hostWords(h: HostStatus, w: World): string {
  const since = lastSpan(w.history.data?.hosts[h.name]?.spans)
  switch (h.health.state) {
    case "up":
      return h.health.latency_ms === undefined ? "Up" : `Up, ${h.health.latency_ms} ms`
    case "slow":
      return `Slow, ${((h.health.latency_ms ?? 0) / 1000).toFixed(1)} s`
    case "down":
      return since ? `Down for ${span(w.now - Date.parse(since.from))}` : "Down"
  }
  return "Not checked"
}

export const lastSpan = (s: Span[] | undefined) => s?.at(-1)

/** span is a length of time: "25 min", "3 h", "5 d". */
export function span(msLong: number): string {
  const m = Math.max(1, Math.round(msLong / 60_000))
  if (m < 60) return `${m} min`
  const h = Math.floor(m / 60)
  if (h < 10 && m % 60 >= 5) return `${h} h ${m % 60} min`
  return h < 48 ? `${h} h` : `${Math.round(h / 24)} d`
}

/** uptime is the share of the time the spans cover that it was up, in %. */
export function uptime(spans: Span[] | undefined, from: number, now: number): number | undefined {
  if (!spans?.length) return undefined
  let up = 0
  let known = 0
  for (const s of spans) {
    const a = Math.max(from, Date.parse(s.from))
    const b = Math.min(now, s.to ? Date.parse(s.to) : now)
    if (b <= a || s.state === "unknown") continue
    known += b - a
    if (s.state !== "down") up += b - a
  }
  return known ? (100 * up) / known : undefined
}
export const percent = (n: number) => (n >= 99.95 ? "100%" : `${n.toFixed(1)}%`)

// ---- tunnels

export const tunnelList = (w: World) => w.tunnels.data?.forwards ?? []

export function tunnelTone(f: Forward): Tone {
  if (!f.enabled || f.state === "off") return "idle"
  if (f.state === "connected") return "ok"
  return f.state === "starting" ? "idle" : f.state === "retrying" || f.state === "port-in-use" || f.state === "needs-aws-sign-in" || f.state === "waiting-for-you" ? "warn" : "bad"
}

export function tunnelWords(f: Forward, now: number): string {
  if (!f.enabled || f.state === "off") return "Off"
  switch (f.state) {
    case "connected":
      return f.since ? `Open for ${span(now - Date.parse(f.since))}` : "Open"
    case "starting":
      return "Opening"
    case "retrying":
      return "Trying again"
    case "port-in-use":
      return "Port in use"
    case "waiting-for-you":
      return "Waiting for you"
    case "needs-aws-sign-in":
      return "Needs sign-in"
    case "needs-tool":
      return "Tool missing"
    case "not-allowed":
      return "Not allowed"
  }
  return "Not running"
}

/** tunnelTarget is what a tunnel reaches, and by which way. */
export function tunnelTarget(f: Forward): { name: string; port?: number; via: string; server?: string; profile?: string } {
  if (isKubectl(f)) return { name: f.resource?.split("/")[1] ?? "service", port: f.targetPort, via: f.kubeCluster ?? f.host, profile: f.awsProfile }
  if (isSSM(f)) return { name: ssmDatabase(f) ?? f.targetHost ?? "", port: f.targetPort, via: f.host, profile: f.host }
  const local = !f.targetHost || f.targetHost === "localhost" || f.targetHost === "127.0.0.1"
  return { name: local ? f.host : f.targetHost!, port: f.targetPort, via: f.host, server: f.host }
}

// ---- AWS

export type SignIn = { session: AWSSSOSession; profiles: AWSProfile[]; tone: Tone; ends?: number; words: string }

export function signIns(w: World): SignIn[] {
  const warn = (w.aws.data?.warn_minutes_effective ?? 15) * 60_000
  return (w.signIns.data?.sessions ?? [])
    .map((session): SignIn => {
      const ends = ms(session.token.expires_at)
      const profiles = (w.aws.data?.profiles ?? []).filter((p) => p.sso_session === session.name)
      const left = ends === undefined ? undefined : ends - w.now
      const live = session.token.signed_in && (left === undefined || left > 0)
      if (!live) return { session, profiles, tone: ends ? "bad" : "idle", ends, words: ends ? `Ended ${timeAgo(new Date(ends).toISOString(), w.now)}` : "Not signed in" }
      return { session, profiles, tone: left !== undefined && left < warn ? "warn" : "ok", ends, words: left === undefined ? "Signed in" : `${countdown(left / 1000)} left` }
    })
    .sort((a, b) => (a.ends ?? Infinity) - (b.ends ?? Infinity))
}

export const signInOf = (w: World, profile: string | undefined) => signIns(w).find((s) => s.profiles.some((p) => p.profile === profile))

// ---- backups

export type BackupJob = {
  app: string
  job: string
  tone: Tone
  words: string
  /** The server it comes from; "" is this Mac, undefined an app that sends its own. */
  host?: string
  schedule?: Schedule
  /** Newest first. */
  runs: Run[]
  lastGood?: number
  next?: number
  running?: Run
}

export function backupJobs(w: World): BackupJob[] {
  const pulls = w.pulls.data?.apps ?? []
  const schedules = w.schedules.data?.schedules ?? []
  const runs = w.runs.data?.runs ?? []
  const byJob = new Map<string, Run[]>()
  for (const r of runs) {
    const k = `${r.tenant}/${r.job}`
    byJob.set(k, [...(byJob.get(k) ?? []), r])
  }
  const out: BackupJob[] = []
  const add = (app: string, job: string, host: string | undefined) => {
    const schedule = schedules.find((s) => s.tenant === app && s.job === job)
    const mine = byJob.get(`${app}/${job}`) ?? []
    const running = mine.find((r) => r.state === "running")
    const lastGood = Math.max(ms(schedule?.lastGood) ?? 0, ms(mine.find((r) => r.state === "done")?.started) ?? 0) || undefined
    const last = mine[0]
    const rest = schedule && resting(schedule)
    const failed = !rest && (schedule?.failing || (last && !!runProblem(last)))
    const ago = lastGood ? timeAgo(new Date(lastGood).toISOString(), w.now) : undefined
    out.push({
      app, job, host, schedule, runs: mine, lastGood, running,
      next: rest ? undefined : ms(schedule?.next),
      tone: running ? "ok" : rest ? "idle" : failed ? "bad" : schedule?.late ? "warn" : lastGood ? "ok" : "idle",
      words: running ? "Running" : rest ? (schedule?.state === "disabled" ? "Off" : "Paused") : failed ? "Failing" : schedule?.late ? "Late" : ago ? "Up to date" : "No backup yet",
    })
  }
  for (const a of pulls) for (const j of a.jobs) add(a.tenant, j.job, a.host)
  for (const s of schedules) if (!out.some((j) => j.app === s.tenant && j.job === s.job)) add(s.tenant, s.job, undefined)
  return out
}

const rank: Record<Tone, number> = { bad: 0, warn: 1, ok: 2, idle: 3 }
export const worst = (tones: Tone[]): Tone => [...tones].sort((a, b) => rank[a] - rank[b])[0] ?? "idle"
export const byTone = <T extends { tone: Tone }>(a: T, b: T) => rank[a.tone] - rank[b.tone]

export type BackupApp = { name: string; app?: SyncApp; jobs: BackupJob[]; tone: Tone; host?: string; words: string }

export function backupApps(w: World): BackupApp[] {
  const jobs = backupJobs(w)
  return (w.apps.data?.tenants ?? [])
    .map((app): BackupApp => {
      const mine = jobs.filter((j) => j.app === app.name).sort(byTone)
      return { name: app.name, app, jobs: mine, host: mine[0]?.host, tone: worst(mine.map((j) => j.tone)), words: mine[0]?.words ?? "No backup yet" }
    })
    .sort(byTone)
}

export const jobID = (j: { app: string; job: string }) => `${j.app}/${j.job}`

// ---- what needs you

export type Need = {
  id: string
  tone: "bad" | "warn"
  title: string
  why: string
  /** The same in as few words as a row or a card has room for. */
  name: string
  kind: "server" | "aws" | "backup" | "key"
  state: string
  line: string
  /** Since when, for "how long already". */
  since?: number
  /** The screen that has all of it. */
  to: string
  /** What else is stuck because of it. */
  also: string[]
  act?: { kind: "sign-in"; session: string } | { kind: "run"; app: string; job: string } | { kind: "check"; host: string } | { kind: "answer" }
}

/** needs lists what the user has to deal with, worst first; one cause is one entry. */
export function needs(w: World): Need[] {
  const out: Need[] = []
  const jobs = backupJobs(w)
  const tunnels = tunnelList(w).filter((f) => f.enabled)
  const down = new Set(servers(w).filter((h) => h.health.state === "down").map((h) => h.name))
  for (const p of w.prompts.data?.prompts ?? [])
    out.push({ id: `prompt-${p.id}`, tone: "bad", title: `${p.host} asks for a password`, why: `${sentence(p.job)} waits for your answer.`, name: p.host, kind: "key", state: "Asks", line: "Password needed", to: to.keys, also: [], act: { kind: "answer" } })
  for (const h of servers(w)) {
    if (!down.has(h.name)) continue
    const t = tunnels.filter((f) => !f.via && f.host === h.name).map((f) => `tunnel on port ${f.bindPort}`)
    const b = jobs.filter((j) => j.host === h.name && j.tone !== "idle").map((j) => `backup of ${jobID(j)}`)
    out.push({ id: `down-${h.name}`, tone: "bad", title: `${h.name} is down`, why: reason(h.health.error) ?? "It does not answer.", name: h.name, kind: "server", state: "Down", line: stops(/refused/i.test(h.health.error ?? "") ? "Refused" : "No answer", b.length, t.length), since: ms(lastSpan(w.history.data?.hosts[h.name]?.spans)?.from), to: to.server(h.name), also: [...b, ...t], act: { kind: "check", host: h.name } })
  }
  for (const s of signIns(w)) {
    if (s.tone !== "bad" && s.tone !== "warn") continue
    const t = tunnels.filter((f) => s.profiles.some((p) => p.profile === (f.awsProfile ?? f.host)))
    out.push({
      id: `aws-${s.session.name}`,
      tone: s.tone,
      title: s.tone === "bad" ? `AWS sign-in ${s.session.name} has ended` : `AWS sign-in ${s.session.name} ends in ${countdown(((s.ends ?? w.now) - w.now) / 1000)}`,
      why: `${s.tone === "bad" ? "It covered" : "It covers"} ${list(s.profiles.map((p) => p.profile))}.`,
      name: s.session.name,
      kind: "aws",
      state: s.tone === "bad" ? "Signed out" : "Ends soon",
      line: stops(s.tone === "bad" ? "AWS sign-in ended" : `${countdown(((s.ends ?? w.now) - w.now) / 1000)} left`, 0, t.length),
      since: s.tone === "bad" ? s.ends : undefined,
      to: to.signIn(s.session.name),
      also: t.map((f) => `tunnel on port ${f.bindPort}`),
      act: { kind: "sign-in", session: s.session.name },
    })
  }
  for (const j of jobs) {
    if (j.tone !== "bad" && j.tone !== "warn") continue
    if (j.host && down.has(j.host)) continue
    const last = j.lastGood ? `The last good one was ${timeAgo(new Date(j.lastGood).toISOString(), w.now)}.` : "There is no good one yet."
    out.push({
      id: `backup-${jobID(j)}`,
      tone: j.tone,
      title: j.tone === "bad" ? `Backup of ${jobID(j)} fails` : `Backup of ${jobID(j)} is late`,
      why: j.host === undefined ? `${last} The app sends it itself, so look there.` : last,
      name: jobID(j),
      kind: "backup",
      state: j.tone === "bad" ? "Failing" : "Late",
      line: j.lastGood ? `Last good ${timeAgo(new Date(j.lastGood).toISOString(), w.now)}` : "No good one yet",
      since: ms(j.schedule?.failingSince ?? j.schedule?.lateSince),
      to: to.backup(j.app),
      also: [],
      act: j.host === undefined ? undefined : { kind: "run", app: j.app, job: j.job },
    })
  }
  return [...out.filter((n) => n.tone === "bad"), ...out.filter((n) => n.tone === "warn")]
}

/** stops adds what else stands still: "Connection refused, stops 1 backup". */
function stops(what: string, backups: number, tunnels: number): string {
  const n = [backups && plural(backups, "backup"), tunnels && plural(tunnels, "tunnel")].filter(Boolean)
  return n.length ? `${what}, stops ${n.join(", ")}` : what
}

/** reason keeps the end of a Go error, which says what happened. */
export function reason(error: string | undefined): string | undefined {
  const last = error?.split(": ").at(-1)
  return last ? `${sentence(last)}.` : undefined
}

export function list(names: string[]): string {
  return names.length < 2 ? names.join("") : `${names.slice(0, -1).join(", ")} and ${names.at(-1)}`
}

// ---- what comes next, and what just happened

export type Moment = { id: string; at: number; tone: Tone; what: string; detail: string; to: string; kind: "server" | "tunnel" | "aws" | "backup" | "key" }

export function upcoming(w: World): Moment[] {
  const out: Moment[] = []
  for (const j of backupJobs(w))
    if (j.next && j.next > w.now) out.push({ id: `next-${jobID(j)}`, at: j.next, tone: "idle", what: `Back up ${jobID(j)}`, detail: j.host ? `from ${j.host}` : "from this Mac", to: to.backup(j.app), kind: "backup" })
  for (const s of signIns(w))
    if (s.ends && s.ends > w.now) out.push({ id: `ends-${s.session.name}`, at: s.ends, tone: s.tone, what: `AWS sign-in ${s.session.name} ends`, detail: plural(s.profiles.length, "profile"), to: to.signIn(s.session.name), kind: "aws" })
  return out.sort((a, b) => a.at - b.at)
}

export function recent(w: World, hours = 24): Moment[] {
  const from = w.now - hours * 3_600_000
  const out: Moment[] = []
  for (const r of w.runs.data?.runs ?? []) {
    const at = Date.parse(r.ended ?? r.started)
    if (at < from || r.state === "running") continue
    const bad = runProblem(r)
    out.push({ id: `run-${r.id}`, at, tone: bad ? "bad" : "ok", what: `${r.tenant}/${r.job} ${bad ? "was not backed up" : "backed up"}`, detail: bad ?? "", to: to.backup(r.tenant), kind: "backup" })
  }
  for (const [name, h] of Object.entries(w.history.data?.hosts ?? {})) out.push(...changes(h.spans, from, `host-${name}`, name, to.server(name), "server"))
  for (const f of tunnelList(w)) {
    const t = tunnelTarget(f)
    out.push(...changes(w.history.data?.tunnels[f.id] ?? [], from, `tunnel-${f.id}`, `Tunnel to ${t.name}`, to.tunnels, "tunnel"))
  }
  for (const s of signIns(w))
    for (const x of w.history.data?.signIns[s.session.name] ?? []) {
      if (Date.parse(x.from) > from) out.push({ id: `in-${x.from}-${s.session.name}`, at: Date.parse(x.from), tone: "ok", what: `Signed in to AWS ${s.session.name}`, detail: "", to: to.signIn(s.session.name), kind: "aws" })
      if (x.to && Date.parse(x.to) > from) out.push({ id: `out-${x.to}-${s.session.name}`, at: Date.parse(x.to), tone: "warn", what: `AWS sign-in ${s.session.name} ended`, detail: "", to: to.signIn(s.session.name), kind: "aws" })
    }
  return out.sort((a, b) => b.at - a.at)
}

function changes(spans: Span[], from: number, id: string, name: string, path: string, kind: Moment["kind"]): Moment[] {
  return spans.flatMap((s, i): Moment[] => {
    const at = Date.parse(s.from)
    if (i === 0 || at < from || s.state === "unknown") return []
    const before = spans[i - 1]
    const again = before.state === "slow" ? "is fast again" : "came back"
    const verb = kind === "tunnel" ? { up: "opened again", slow: "is slow", down: "dropped" }[s.state] : { up: again, slow: "got slow", down: "went down" }[s.state]
    const away = s.state === "up" && before.state === "down" ? `after ${span(at - Date.parse(before.from))}` : ""
    return [{ id: `${id}-${s.from}`, at, tone: s.state === "up" ? "ok" : s.state === "slow" ? "warn" : "bad", what: `${name} ${verb}`, detail: away, to: path, kind }]
  })
}
