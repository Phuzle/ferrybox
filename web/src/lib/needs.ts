import type { AWSProfile, AWSStatus, HostsResponse } from "@/lib/api"
import { countdown, plural, sentence, timeAgo } from "@/lib/format"
import type { Prompt } from "@/lib/keys-api"
import { hostHref, profileHref, ssoHref } from "@/lib/links"
import { spanText, trouble, type Schedule } from "@/lib/pulls"
import { appPath, type SyncApp } from "@/lib/sync"

export type Need = {
  key: string
  level: "error" | "warning"
  title: string
  description: string
  // command fixes it, when there is one.
  command?: string
  // href is the screen that deals with it.
  href?: string
}

// What the needs are read from. A part that is missing (not read yet, or
// its read failed) adds nothing.
export type NeedSources = {
  hosts?: HostsResponse
  aws?: AWSStatus
  prompts?: Prompt[]
  apps?: SyncApp[]
  schedules?: Schedule[]
  now?: number
}

function hostNeeds(hosts: HostsResponse): Need[] {
  const out: Need[] = []
  if (hosts.config_error) {
    out.push({
      key: "config-error",
      level: "error",
      title: "Your SSH config does not parse",
      description: `${sentence(hosts.config_error)}. The hosts shown are from the last version that did.`,
      href: "/ssh/hosts",
    })
  }
  for (const h of hosts.hosts) {
    if (h.health.state === "down" && !h.shadowed) {
      out.push({
        key: `down-${h.name}`,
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
      title: "ssh reads ferrybox's hosts only in part",
      description: sentence(hosts.link.problem),
      href: "/ssh/hosts",
    })
  } else if (!hosts.link.linked && hosts.hosts.some((h) => h.source === "ferrybox")) {
    out.push({
      key: "not-linked",
      level: "warning",
      title: "ssh does not read ferrybox's hosts",
      description: "Add the Include line to ~/.ssh/config. ferrybox backs the file up first.",
      command: "ferrybox hosts link",
      href: "/ssh/hosts",
    })
  }
  for (const [i, w] of (hosts.warnings ?? []).entries()) {
    out.push({
      key: `warning-${i}`,
      level: "warning",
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
function awsNeeds(aws: AWSStatus, now: number): Need[] {
  const warn = aws.warn_minutes_effective * 60_000
  const bySignIn = new Map<string, { at?: number; ended: boolean; profiles: AWSProfile[]; href: string }>()
  for (const p of aws.profiles) {
    const iso = p.sign_in_expires ?? p.role_expires
    const at = iso ? new Date(iso).getTime() : undefined
    const ended = !!p.needs_sign_in || (at !== undefined && at <= now)
    if (!ended && (at === undefined || at - now >= warn)) continue
    const key = p.sso_session ?? p.profile
    const g = bySignIn.get(key) ?? { ended: false, profiles: [], href: p.sso_session ? ssoHref(p.sso_session) : profileHref(p.profile) }
    g.ended ||= ended
    if (at !== undefined && (g.at === undefined || at < g.at)) g.at = at
    g.profiles.push(p)
    bySignIn.set(key, g)
  }
  const out: Need[] = []
  for (const [key, g] of bySignIn) {
    out.push(
      g.ended
        ? {
            key: `aws-ended-${key}`,
            level: "error",
            title: `AWS sign-in ${key} has ended`,
            description: `Sign in again to use ${names(g.profiles)}.`,
            href: g.href,
          }
        : {
            key: `aws-ending-${key}`,
            level: "warning",
            title: `AWS sign-in ${key} ends in ${countdown(((g.at ?? now) - now) / 1000)}`,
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
    level: "warning",
    title: p.kind === "password" ? `${p.host} is asking for a password` : `ssh to ${p.host} is waiting for you`,
    description:
      p.kind === "password"
        ? `${sentence(p.job)} waits for it. Answer it on the Keys screen within 2 minutes of the question, or in a terminal.`
        : `${sentence(p.job)} waits for an answer in a terminal.`,
    command: p.kind === "password" ? undefined : `ferrybox prompts answer ${p.id}`,
    href: "/keys",
  }))
}

// backupNeeds: apps with damaged snapshots.
function backupNeeds(apps: SyncApp[]): Need[] {
  return apps
    .filter((a) => a.damagedSnapshots > 0)
    .map((a) => ({
      key: `backup-damaged-${a.name}`,
      level: "error",
      title: `Backups of ${a.name} are damaged`,
      description: `${plural(a.damagedSnapshots, "snapshot has", "snapshots have")} data that does not match its digest.`,
      href: appPath(a.name),
    }))
}

// scheduleNeeds: jobs whose scheduled backups fail, or that have no good
// backup for too long. One that does both is one need; paused jobs and
// disabled apps are none.
function scheduleNeeds(schedules: Schedule[], now: number): Need[] {
  const out: Need[] = []
  for (const s of schedules) {
    const { late, failing } = trouble(s)
    if (!late && !failing) continue
    const id = `${s.tenant}/${s.job}`
    const last = s.lastGood ? `The last good backup was ${timeAgo(s.lastGood, now)}` : "There is no good backup yet"
    out.push({
      key: `backup-schedule-${id}`,
      level: failing ? "error" : "warning",
      title: failing ? `Backups of ${id} fail` : `The backup of ${id} is late`,
      description: late && s.alertAfterSeconds > 0 ? `${last}; it should not be older than ${spanText(s.alertAfterSeconds)}.` : `${last}.`,
      href: appPath(s.tenant),
    })
  }
  return out
}

// needsFrom lists what the user should look at, worst first.
export function needsFrom({ hosts, aws, prompts, apps, schedules, now = Date.now() }: NeedSources): Need[] {
  const all = [
    ...(prompts ? promptNeeds(prompts) : []),
    ...(hosts ? hostNeeds(hosts) : []),
    ...(aws ? awsNeeds(aws, now) : []),
    ...(apps ? backupNeeds(apps) : []),
    ...(schedules ? scheduleNeeds(schedules, now) : []),
  ]
  // Errors first; the order within a level is kept.
  return [...all.filter((n) => n.level === "error"), ...all.filter((n) => n.level === "warning")]
}
