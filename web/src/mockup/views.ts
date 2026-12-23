// What a page needs beyond the lists, the same for every look: the
// navigation, one server, one backup app with the run picked in it, and the
// activity without its repeats.

import * as React from "react"
import { ArchiveIcon, CableIcon, CloudIcon, FlaskConicalIcon, HouseIcon, KeyRoundIcon, ServerIcon, SettingsIcon, type LucideIcon } from "lucide-react"

import { timingText } from "@/lib/pulls"
import { setSearchParams } from "@/lib/router"

import { useBackups, type Backup } from "./backup-history"
import { clock } from "./bits"
import { sizeText } from "./metrics"
import { proposed } from "./proposed"
import { to, useRoute } from "./route"
import { areaOf, screenOf } from "./screens"
import { backupApps, backupJobs, needs, recent, servers, signIns, span, tunnelList, type BackupJob, type Moment, type World } from "./world"

export const stateWord = { up: "Healthy", slow: "Slow", down: "Down", unknown: "Not checked" } as const
export const kindIcon: Record<string, LucideIcon> = { server: ServerIcon, aws: CloudIcon, backup: ArchiveIcon, key: KeyRoundIcon, tunnel: CableIcon }
export const kindWord: Record<string, string> = { server: "Server", tunnel: "Tunnel", aws: "AWS", backup: "Backup", key: "Key" }
export const scheduleWords = (j: BackupJob) => (j.schedule && j.schedule.kind !== "none" ? timingText(j.schedule) : j.host === undefined ? "Sent by the app" : "By hand")
export const took = (ms: number) => (ms < 90_000 ? `${Math.round(ms / 1000)} s` : span(ms))
export const inTime = (at: number, now: number) => (at - now < 60_000 ? "now" : `in ${span(at - now)}`)
export const fromWord = (j: BackupJob) => (j.host === undefined ? "itself" : j.host || "this Mac")

export type NavItem = { id: string; label: string; icon: LucideIcon; to: string; count?: number; alert?: number }

export function useNav(w: World): { groups: { title: string; items: NavItem[] }[]; current?: string } {
  const { path } = useRoute()
  const n = needs(w)
  const alert = (kind: string) => n.filter((x) => x.kind === kind).length || undefined
  const of = (v: number | undefined) => v || undefined
  return {
    current: areaOf(screenOf(path)?.id),
    groups: [
      { title: "Overview", items: [{ id: "home", label: "Home", icon: HouseIcon, to: to.home }] },
      {
        title: "Reach",
        items: [
          { id: "servers", label: "Servers", icon: ServerIcon, to: to.servers, count: of(servers(w).length), alert: alert("server") },
          { id: "tunnels", label: "Tunnels", icon: CableIcon, to: to.tunnels, count: of(tunnelList(w).length) },
          { id: "aws", label: "AWS", icon: CloudIcon, to: to.aws, count: of(signIns(w).length), alert: alert("aws") },
          { id: "keys", label: "Keys", icon: KeyRoundIcon, to: to.keys, count: of(w.keys.data?.keys.length), alert: alert("key") },
        ],
      },
      { title: "Keep", items: [{ id: "backups", label: "Backups", icon: ArchiveIcon, to: to.backups, count: of(backupApps(w).length), alert: alert("backup") }] },
      {
        title: "More",
        items: [
          { id: "proposed", label: "Proposed", icon: FlaskConicalIcon, to: to.proposals, count: proposed.length },
          { id: "settings", label: "Settings", icon: SettingsIcon, to: to.settings },
        ],
      },
    ],
  }
}

export function serverView(w: World, name: string) {
  const host = servers(w).find((h) => h.name === name)
  return {
    host,
    tunnels: tunnelList(w).filter((f) => !f.via && f.host === name),
    backups: backupJobs(w).filter((j) => j.host === name),
    behind: servers(w).filter((h) => h.proxy_jump === name),
    events: recent(w, 7 * 24).filter((m) => m.id.startsWith(`host-${name}-`)),
  }
}

export const runWords = (b: Backup, now: number) => `${clock(b.at, now)}, ${b.running ? "running" : b.problem ?? `${sizeText(b.stored ?? b.bytes)}${b.stored === undefined ? "" : " new"}`}`

export function useBackupView(w: World, name: string, show = 30) {
  const { params } = useRoute()
  const app = backupApps(w).find((a) => a.name === name)
  const job = app?.jobs.find((j) => j.job === params.get("job")) ?? app?.jobs[0]
  const { list, loading, error } = useBackups(job)
  const done = list.filter((b) => !b.running)
  const shown = done.slice(0, show)
  const [id, setID] = React.useState<string>()
  const picked = shown.find((b) => b.id === id) ?? shown[0]
  const good = done.filter((b) => b.tone === "ok")
  return {
    app,
    job,
    loading,
    error,
    /** Newest first. */
    list: done,
    shown,
    picked,
    pick: setID,
    setJob: (j: string) => {
      setID(undefined)
      setSearchParams({ job: j }, { replace: true })
    },
    good,
    lastGood: good[0],
    streak: shown.filter((b) => b.tone === "ok").length,
    bars: shown.map((b) => ({ id: b.id, at: b.at, tone: b.tone, value: b.stored ?? b.bytes, title: runWords(b, w.now) })).reverse(),
  }
}
export type BackupView = ReturnType<typeof useBackupView>

/** activity is what happened, with the same thing again and again as one entry. */
export function activity(w: World, hours: number, most: number): (Moment & { times: number })[] {
  const out: (Moment & { times: number })[] = []
  for (const m of recent(w, hours)) {
    const same = out.find((x) => x.what === m.what && x.tone === m.tone)
    if (same) same.times++
    else out.push({ ...m, times: 1 })
  }
  return out.slice(0, most)
}
