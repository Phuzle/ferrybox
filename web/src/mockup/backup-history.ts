// A backup job's past, one entry for each time: its runs, or, for an app
// that sends its own backups, its snapshots (ferrybox sees no failed ones).

import { runProblem } from "@/lib/pulls"
import { syncKeys, type SnapshotList } from "@/lib/sync"
import { useQuery } from "@/lib/use-query"

import type { BackupJob, Tone } from "./world"

export type Backup = {
  id: string
  at: number
  tone: Tone
  /** Bytes in it, and bytes that were new. */
  bytes: number
  stored?: number
  files: number
  tag?: string
  tookMs?: number
  problem?: string
  error?: string
  running?: boolean
}

/** useBackups answers newest first. */
export function useBackups(job: BackupJob | undefined): { list: Backup[]; loading: boolean; error?: Error } {
  const sent = !!job && job.host === undefined
  const snaps = useQuery<SnapshotList>(sent ? syncKeys.snapshots(job.app, job.job) : null)
  if (!job) return { list: [], loading: false }
  if (sent)
    return {
      loading: snaps.loading,
      error: snaps.data ? undefined : snaps.error,
      list: (snaps.data?.snapshots ?? []).map((s) => ({ id: s.tag, at: Date.parse(s.committed), tone: s.damaged ? "bad" : "ok", bytes: s.bytes, files: s.files, tag: s.tag, problem: s.damaged ? "Its data is damaged" : undefined })),
    }
  return {
    loading: false,
    list: job.runs.map((r) => {
      const problem = runProblem(r)
      return {
        id: String(r.id),
        at: Date.parse(r.started),
        tone: problem ? "bad" : r.state === "cancelled" ? "idle" : "ok",
        bytes: r.bytes,
        stored: r.stored,
        files: r.files,
        tag: r.tag,
        tookMs: r.ended ? Date.parse(r.ended) - Date.parse(r.started) : undefined,
        problem,
        error: r.error,
        running: r.state === "running",
      }
    }),
  }
}
