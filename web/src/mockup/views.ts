// What a page needs beyond the lists: one server, one backup app, and the
// activity without its repeats.

import { ArchiveIcon, CableIcon, CloudIcon, KeyRoundIcon, ServerIcon, type LucideIcon } from "lucide-react"

import { timingText } from "@/lib/pulls"
import { setSearchParams } from "@/lib/router"

import { useBackups } from "./backup-history"
import { useRoute } from "./route"
import { backupApps, backupJobs, recent, servers, span, tunnelList, type BackupJob, type Moment, type World } from "./world"

export const stateWord = { up: "Healthy", slow: "Slow", down: "Down", unknown: "Not checked" } as const
export const kindIcon: Record<string, LucideIcon> = { server: ServerIcon, aws: CloudIcon, backup: ArchiveIcon, key: KeyRoundIcon, tunnel: CableIcon }
export const scheduleWords = (j: BackupJob) => (j.schedule && j.schedule.kind !== "none" ? timingText(j.schedule) : j.host === undefined ? "Sent by the app" : "By hand")
export const took = (ms: number) => (ms < 90_000 ? `${Math.round(ms / 1000)} s` : span(ms))
export const inTime = (at: number, now: number) => (at - now < 60_000 ? "now" : `in ${span(at - now)}`)
export const fromWord = (j: BackupJob) => (j.host === undefined ? "the app" : j.host || "this Mac")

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

export function useBackupView(w: World, name: string, show = 30) {
  const { params } = useRoute()
  const app = backupApps(w).find((a) => a.name === name)
  const job = app?.jobs.find((j) => j.job === params.get("job")) ?? app?.jobs[0]
  const { list, loading, error } = useBackups(job)
  const done = list.filter((b) => !b.running)
  return {
    app,
    job,
    loading,
    error,
    /** Newest first. */
    shown: done.slice(0, show),
    more: done.length > show,
    lastGood: done.find((b) => b.tone === "ok"),
    setJob: (j: string) => setSearchParams({ job: j }, { replace: true }),
  }
}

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
