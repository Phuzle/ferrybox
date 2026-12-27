import type { AWSProfile, AWSStatus, HostsResponse } from "@/lib/api"
import type { Forward } from "@/lib/aws-databases"
import { size } from "@/lib/docker"
import { countdown, plural, sentence, timeAgo } from "@/lib/format"
import type { Prompt } from "@/lib/keys-api"
import { diskFull, diskText, diskTone, monitored, usagePath, type MonitorHost } from "@/lib/monitor"
import { hostHref, profileHref, ssoHref } from "@/lib/links"
import { resting, spanText, trouble, type PullApp, type Schedule } from "@/lib/pulls"
import { appPath, type SyncApp } from "@/lib/sync"
import type { Tone } from "@/lib/tone"
import { visibleText } from "@/lib/untrusted"

export type Need = {
  key: string
  level: "error" | "warning"
  title: string
  description: string
  // command fixes it, when there is one, without the program (lib/program).
  command?: string
  // href is the screen that deals with it.
  href?: string
  // The same in as few words as a card has room for: what it is about, its
  // state and why.
  kind: "host" | "aws" | "backup" | "key"
  name: string
  state: string
  line: string
  // act is the button that deals with it here, when one does.
  act?: { kind: "check"; host: string } | { kind: "sign-in"; session: string } | { kind: "run"; app: string; job: string }
}

// What the needs are read from. A part that is missing (not read yet, or
// its read failed) adds nothing.
export type NeedSources = {
  hosts?: HostsResponse
  aws?: AWSStatus
  prompts?: Prompt[]
  apps?: SyncApp[]
  schedules?: Schedule[]
  // The pulled jobs, and the tunnels: what else stands still when a host is
  // down, and which backups ferrybox can start.
  pulls?: PullApp[]
  forwards?: Forward[]
  monitor?: MonitorHost[]
  now?: number
}

// stops adds what else stands still: "Refused, stops 1 backup, 2 tunnels".
function stops(what: string, backups: number, tunnels: number): string {
  const n = [backups && plural(backups, "backup"), tunnels && plural(tunnels, "tunnel")].filter(Boolean)
  return n.length ? `${what}, stops ${n.join(", ")}` : what
}

const sshConfig = { kind: "host", name: "SSH config" } as const

function hostNeeds(hosts: HostsResponse, pulls: PullApp[], forwards: Forward[]): Need[] {
  const out: Need[] = []
  if (hosts.config_error) {
    out.push({
      key: "config-error",
      level: "error",
      ...sshConfig,
      state: "Broken",
      line: "It does not parse",
      title: "Your SSH config does not parse",
      description: `${sentence(hosts.config_error)}. The hosts shown are from the last version that did.`,
      href: "/ssh/hosts",
    })
  }
  for (const h of hosts.hosts) {
    if (h.health.state === "down" && !h.shadowed) {
      out.push({
        key: `down-${h.name}`,
        kind: "host",
        name: h.name,
        state: "Down",
        line: stops(
          /refused/i.test(h.health.error ?? "") ? "Refused" : "No answer",
          pulls.filter((a) => a.host === h.name).reduce((n, a) => n + a.jobs.filter((j) => !j.schedule || !resting(j.schedule)).length, 0),
          forwards.filter((f) => f.enabled && !f.via && f.host === h.name).length
        ),
        act: { kind: "check", host: h.name },
        level: "error",
        title: `${h.name} is down`,
        description: h.health.error ? sentence(h.health.error) : "It does not answer on its SSH port.",
        href: hostHref(h.name),
      })
    }
  }
  if (hosts.link.problem) {
    out.push({
      key: "link-problem",
      level: "warning",
      ...sshConfig,
      state: "Check",
      line: "Some hosts are not read",
      title: "ssh reads ferrybox's hosts only in part",
      description: sentence(hosts.link.problem),
      href: "/ssh/hosts",
    })
  } else if (!hosts.link.linked && hosts.hosts.some((h) => h.source === "ferrybox")) {
    out.push({
      key: "not-linked",
      level: "warning",
      ...sshConfig,
      state: "Not linked",
      line: "ssh does not read these hosts",
      title: "ssh does not read ferrybox's hosts",
      description: "Add the Include line to ~/.ssh/config. ferrybox backs the file up first.",
      command: "hosts link",
      href: "/ssh/hosts",
    })
  }
  for (const [i, w] of (hosts.warnings ?? []).entries()) {
    out.push({
      key: `warning-${i}`,
      level: "warning",
      ...sshConfig,
      state: "Check",
      line: sentence(w),
      title: "Something in your SSH config",
      description: sentence(w),
      href: "/ssh/hosts",
    })
  }
  return out
}

function names(ps: AWSProfile[]): string {
  const n = ps.map((p) => p.profile)
  return n.length <= 1 ? n.join("") : `${n.slice(0, -1).join(", ")} and ${n[n.length - 1]}`
}

// awsNeeds: sign-ins that have ended or end within the warning time, one
// per SSO session (its profiles share the sign-in), as the daemon's alerts.
function awsNeeds(aws: AWSStatus, forwards: Forward[], now: number): Need[] {
  const warn = aws.warn_minutes_effective * 60_000
  const bySignIn = new Map<string, { at?: number; ended: boolean; profiles: AWSProfile[]; href: string; sso?: string }>()
  for (const p of aws.profiles) {
    const iso = p.sign_in_expires ?? p.role_expires
    const at = iso ? new Date(iso).getTime() : undefined
    const ended = !!p.needs_sign_in || (at !== undefined && at <= now)
    if (!ended && (at === undefined || at - now >= warn)) continue
    const key = p.sso_session ?? p.profile
    const g = bySignIn.get(key) ?? { ended: false, profiles: [], sso: p.sso_session, href: p.sso_session ? ssoHref(p.sso_session) : profileHref(p.profile) }
    g.ended ||= ended
    if (at !== undefined && (g.at === undefined || at < g.at)) g.at = at
    g.profiles.push(p)
    bySignIn.set(key, g)
  }
  const out: Need[] = []
  for (const [key, g] of bySignIn) {
    const tunnels = forwards.filter((f) => f.enabled && (f.via === "ssm" || f.via === "kubectl") && g.profiles.some((p) => p.profile === (f.awsProfile ?? f.host))).length
    const left = countdown(((g.at ?? now) - now) / 1000)
    const about = { kind: "aws", name: key, act: g.sso ? ({ kind: "sign-in", session: g.sso } as const) : undefined } as const
    out.push(
      g.ended
        ? {
            ...about,
            state: "Signed out",
            line: stops("AWS sign-in ended", 0, tunnels),
            key: `aws-ended-${key}`,
            level: "error",
            title: `AWS sign-in ${key} has ended`,
            description: `Sign in again to use ${names(g.profiles)}.`,
            href: g.href,
          }
        : {
            ...about,
            state: "Ends soon",
            line: tunnels ? `${left} left, for ${plural(tunnels, "tunnel")}` : `${left} left`,
            key: `aws-ending-${key}`,
            level: "warning",
            title: `AWS sign-in ${key} ends in ${left}`,
            description: `Sign in again to keep using ${names(g.profiles)}.`,
            href: g.href,
          }
    )
  }
  return out
}

function promptNeeds(prompts: Prompt[]): Need[] {
  return prompts.map((p) => ({
    key: `prompt-${p.id}`,
    kind: "key",
    name: p.host,
    state: "Asks",
    line: p.kind === "password" ? "Password needed" : "Answer in a terminal",
    level: "warning",
    title: p.kind === "password" ? `${p.host} is asking for a password` : `ssh to ${p.host} is waiting for you`,
    description:
      p.kind === "password"
        ? `${sentence(p.job)} waits for it. Answer it on the Keys screen within 2 minutes of the question, or in a terminal.`
        : `${sentence(p.job)} waits for an answer in a terminal.`,
    command: p.kind === "password" ? undefined : `prompts answer ${p.id}`,
    href: "/keys",
  }))
}

// backupNeeds: apps with damaged snapshots.
function backupNeeds(apps: SyncApp[]): Need[] {
  return apps
    .filter((a) => a.damagedSnapshots > 0)
    .map((a) => ({
      key: `backup-damaged-${a.name}`,
      kind: "backup",
      name: a.name,
      state: "Damaged",
      line: plural(a.damagedSnapshots, "damaged snapshot"),
      level: "error",
      title: `Backups of ${a.name} are damaged`,
      description: `${plural(a.damagedSnapshots, "snapshot has", "snapshots have")} data that does not match its digest.`,
      href: appPath(a.name),
    }))
}

// scheduleNeeds: jobs whose scheduled backups fail, or that have no good
// backup for too long. One that does both is one need; paused jobs and
// disabled apps are none.
function scheduleNeeds(schedules: Schedule[], pulls: PullApp[], now: number): Need[] {
  const out: Need[] = []
  for (const s of schedules) {
    const { late, failing } = trouble(s)
    if (!late && !failing) continue
    const id = `${s.tenant}/${s.job}`
    const last = s.lastGood ? `The last good backup was ${timeAgo(s.lastGood, now)}` : "There is no good backup yet"
    out.push({
      key: `backup-schedule-${id}`,
      kind: "backup",
      name: id,
      state: failing ? "Failing" : "Late",
      line: s.lastGood ? `Last good ${timeAgo(s.lastGood, now)}` : "No good one yet",
      // An app that sends its backups itself is not started from here.
      act: pulls.some((a) => a.tenant === s.tenant && a.jobs.some((j) => j.job === s.job)) ? { kind: "run", app: s.tenant, job: s.job } : undefined,
      level: failing ? "error" : "warning",
      title: failing ? `Backups of ${id} fail` : `The backup of ${id} is late`,
      description: late && s.alertAfterSeconds > 0 ? `${last}; it should not be older than ${spanText(s.alertAfterSeconds)}.` : `${last}.`,
      href: appPath(s.tenant),
    })
  }
  return out
}

// monitorNeeds: disks that are nearly full, containers that are ended again
// and again, and a probe that has stopped. What is only worth a look is on
// the host's page.
function monitorNeeds(list: MonitorHost[]): Need[] {
  const out: Need[] = []
  for (const m of list.filter(monitored)) {
    const about = { kind: "host", name: m.host, href: usagePath(m.host) } as const
    for (const d of m.now?.disks ?? []) {
      const tone = diskTone(d)
      if (tone === "ok") continue
      const mount = d.mount === "/" ? "" : ` (${visibleText(d.mount)})`
      out.push({
        ...about,
        key: `disk-${m.host}-${d.mount}`,
        level: tone === "bad" ? "error" : "warning",
        state: `Disk ${diskFull(d)}% full`,
        line: diskText(d),
        title: `The disk${mount} of ${m.host} is nearly full`,
        description: diskText(d),
        href: usagePath(m.host, { range: "30d" }),
      })
    }
    for (const c of m.containers ?? []) {
      if ((c.kills ?? 0) < 2) continue
      const name = visibleText(c.name)
      out.push({ ...about, key: `oom-${m.host}-${c.name}`, level: "warning", state: "Memory", line: `${name} was ended ${c.kills} times`, title: `${name} on ${m.host} is ended for lack of memory`, description: `${c.kills} times in 24 h${c.limit ? `, at its limit of ${size(c.limit)}` : ""}.` })
    }
    if (m.state === "stopped") out.push({ ...about, key: `probe-${m.host}`, level: "warning", state: "Not monitored", line: "Its probe has stopped", title: `The probe on ${m.host} has stopped`, description: "The server answers, but nobody measures there, and it sends no alerts." })
    if (m.state === "left" && m.code === "no_seat") out.push({ ...about, key: `rules-${m.host}`, level: "warning", state: "No alerts", line: "It does not take your alert rules", title: `The probe on ${m.host} does not take your alert rules`, description: "The figures still come, but the server sends you no alerts." })
  }
  return out
}

// needsFrom lists what the user should look at, worst first.
export function needsFrom({ hosts, aws, prompts, apps, schedules, pulls = [], forwards = [], monitor, now = Date.now() }: NeedSources): Need[] {
  const all = [
    ...(prompts ? promptNeeds(prompts) : []),
    ...(hosts ? hostNeeds(hosts, pulls, forwards) : []),
    ...(monitor ? monitorNeeds(monitor) : []),
    ...(aws ? awsNeeds(aws, forwards, now) : []),
    ...(apps ? backupNeeds(apps) : []),
    ...(schedules ? scheduleNeeds(schedules, pulls, now) : []),
  ]
  // Errors first; the order within a level is kept.
  return [...all.filter((n) => n.level === "error"), ...all.filter((n) => n.level === "warning")]
}

// NeedPart is one thing the needs are read from: "nothing needs you" is only
// true once all of them are read.
export type NeedPart = { name: string; read: boolean; failed: boolean }

export const stillReading = (parts: NeedPart[]): boolean => parts.some((p) => !p.read && !p.failed)

// unreadText names what could not be read, so that "nothing needs you" does
// not cover it.
export function unreadText(parts: NeedPart[]): string {
  const names = parts.filter((p) => p.failed && !p.read).map((p) => p.name)
  if (!names.length) return ""
  const all = names.length === 1 ? names[0] : `${names.slice(0, -1).join(", ")} and ${names[names.length - 1]}`
  return `${sentence(all)} could not be read, so they are not checked here.`
}

// needsSummary is all of it in two or three words.
export function needsSummary(needs: Pick<Need, "level">[], parts: NeedPart[]): { tone: Tone; words: string } {
  const urgent = needs.filter((n) => n.level === "error").length
  if (urgent) return { tone: "bad", words: `${urgent} urgent` }
  if (needs.length) return { tone: "idle", words: `${needs.length} to look at` }
  if (stillReading(parts)) return { tone: "idle", words: "Reading the rest" }
  return { tone: "idle", words: unreadText(parts) ? "Not all could be read" : "Nothing urgent" }
}
