// The sections of a forward's own page, shared by an SSM tunnel's (the
// database's page, /aws/databases/:id) and an ssh forward's
// (/tunnels/:id): a titled section of fields, the connection history
// and the live log (T-66, followed through the daemon's change events).
// Moved here unchanged from pages/aws-database.tsx (T-80).

import * as React from "react"
import { ArrowDownToLineIcon, CircleStopIcon, CopyIcon, PauseIcon } from "lucide-react"

import { Failed, Section } from "@/components/page"
import { State, healthTone } from "@/components/state"
import { Button } from "@/components/ui/button"
import { Skeleton } from "@/components/ui/skeleton"
import { Table, TableBody, TableCell, TableRow } from "@/components/ui/table"
import { copyText } from "@/lib/actions"
import type { HealthState } from "@/lib/api"
import {
  awsDB,
  awsDBKeys,
  logStoppedAt,
  mergeLog,
  routeMissing,
  tunnelPollMs,
  type Forward,
  type HistoryEntry,
  type HistoryEvent,
  type LogLine,
  type TunnelHistory,
  type TunnelLog,
} from "@/lib/aws-databases"
import { countdown, plural, sentence, timeAgo } from "@/lib/format"
import { queryCache } from "@/lib/query"
import { useQuery } from "@/lib/use-query"

// ---- connection history and log (T-66)

const eventLabel: Record<HistoryEvent, string> = {
  starting: "Starting",
  connected: "Connected",
  failed: "Failed",
  dropped: "Dropped",
  restarted: "Restarted",
  "not-allowed": "Not allowed",
  "needs-tool": "Plugin not installed",
  stopped: "Stopped",
  "profile-changed": "Profile changed",
}

const eventHealth: Record<HistoryEvent, HealthState> = {
  starting: "slow",
  connected: "up",
  failed: "down",
  dropped: "down",
  restarted: "slow",
  "not-allowed": "down",
  "needs-tool": "down",
  stopped: "unknown",
  "profile-changed": "unknown",
}

// when is a log or history time: the time today, else the day and time.
export function when(iso: string, seconds = false) {
  const d = new Date(iso)
  const today = new Date().toDateString() === d.toDateString()
  const time = d.toLocaleTimeString(undefined, {
    hour: "2-digit",
    minute: "2-digit",
    second: seconds ? "2-digit" : undefined,
  })
  return today
    ? time
    : `${d.toLocaleDateString(undefined, { month: "short", day: "numeric" })} ${time}`
}

// nextTry is when a retrying tunnel starts again: "next try in 40 s".
export function nextTry(iso: string) {
  const s = (new Date(iso).getTime() - Date.now()) / 1000
  return s > 1 ? `next try in ${countdown(s)}` : "trying again now"
}

function duration(ms?: number) {
  if (!ms) return undefined
  return ms < 1000 ? "under 1 s" : countdown(ms / 1000)
}

// detail is what an entry says beside its event: where, as whom, how often.
function detail(e: HistoryEntry) {
  const parts: string[] = []
  if (e.localPort && (e.event === "connected" || e.event === "starting"))
    parts.push(`localhost:${e.localPort}`)
  if (e.profile && e.event === "starting") parts.push(`as ${e.profile}`)
  if (e.count > 1)
    parts.push(
      `${e.count} times${e.lastAt ? `, last ${timeAgo(e.lastAt)}` : ""}`
    )
  return parts.join(" · ")
}

function DaemonTooOld({ what }: { what: string }) {
  return (
    <p className="text-sm text-muted-foreground">
      This daemon keeps no {what} yet: update ferrybox to see it here (fbx
      forwards ls shows the last error).
    </p>
  )
}

// HistorySection is the tunnel's connection history, newest first. empty
// is what it says before the first entry.
export function HistorySection({
  f,
  empty = "Nothing yet",
}: {
  f: Forward
  empty?: string
}) {
  // Polled only while the tunnel is on; change events refresh it anyway.
  const q = useQuery<TunnelHistory>(awsDBKeys.history(f.id), {
    pollMs: tunnelPollMs(f.enabled),
  })
  const entries = q.data?.entries ?? []
  return (
    <Section title="History" plain>
      {routeMissing(q.error) ? (
        <DaemonTooOld what="connection history" />
      ) : q.error && !q.data ? (
        <Failed title="Could not be read" error={q.error} onRetry={() => void q.refresh()} />
      ) : q.loading ? (
        <Skeleton className="h-32 w-full" />
      ) : entries.length === 0 ? (
        <p className="text-sm text-muted-foreground">{empty}</p>
      ) : (
        <div className="max-h-96 overflow-y-auto">
          <Table aria-label="History">
            <TableBody>
              {entries.map((e) => (
                <TableRow key={e.id}>
                  <TableCell className="align-top">
                    <State tone={healthTone[eventHealth[e.event] ?? "unknown"]}>{e.event === "needs-tool" && f.via === "kubectl" ? "kubectl not installed" : (eventLabel[e.event] ?? e.event)}</State>
                  </TableCell>
                  <TableCell className="align-top wrap-anywhere whitespace-normal text-muted-foreground">
                    <span className="block text-xs sm:hidden">{when(e.at)}</span>
                    {[e.reason && sentence(e.reason), detail(e), duration(e.durationMs) && `up ${duration(e.durationMs)}`].filter(Boolean).join(" · ")}
                  </TableCell>
                  <TableCell className="hidden text-right align-top text-muted-foreground sm:table-cell" title={e.at}>
                    {when(e.at)}
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </div>
      )}
    </Section>
  )
}

const streamClass: Record<string, string> = {
  ferrybox: "text-primary",
  stderr: "text-status-slow",
  stdout: "text-muted-foreground",
}

// useTunnelLog reads a tunnel's log from the query cache: the newest
// lines first, then only the lines after the last one it has, each time a
// change event (or the slow poll, only while the tunnel is on) says there
// are more. Leaving the page stops both: nothing observes the key then.
function useTunnelLog(id: number, enabled: boolean) {
  const key = awsDBKeys.log(id)
  return useQuery<TunnelLog>(key, {
    fetcher: async () => {
      const old = queryCache.state<TunnelLog>(key).data
      if (!old || old.next === 0) return awsDB.log(id)
      return mergeLog(old, await awsDB.log(id, old.next))
    },
    refresher: () => awsDB.log(id),
    pollMs: tunnelPollMs(enabled),
  })
}

// LogSection is the tunnel's log, newest at the bottom. While the tunnel
// is on it follows new lines until the reader scrolls up (or pauses), and
// again once they scroll back to the bottom. Switched off, the log stops
// (T-78): no poll, the last lines stay with an end marker, no Pause or
// Follow; switched on again, it follows again by itself. title, label
// (the log's accessible name), empty (before the first line) and noun
// (the end marker's "Tunnel closed") default to an SSM tunnel's.
export function LogSection({
  f,
  noun = "tunnel",
  title = "Log",
  label = `Log of the tunnel on localhost:${f.bindPort}`,
  empty = "Nothing in the log yet",
}: {
  f: Forward
  noun?: string
  title?: string
  label?: string
  empty?: string
}) {
  const q = useTunnelLog(f.id, f.enabled)
  // The history's newest stop says when it closed (cached: the history
  // section reads the same key).
  const history = useQuery<TunnelHistory>(
    f.enabled ? null : awsDBKeys.history(f.id)
  )
  const lines = React.useMemo(() => q.data?.lines ?? [], [q.data])
  const [follow, setFollow] = React.useState(true)
  const [pausedAt, setPausedAt] = React.useState(0)
  const box = React.useRef<HTMLDivElement>(null)
  const last = lines.length ? lines[lines.length - 1].id : 0
  const closed = !f.enabled
  const stoppedAt = logStoppedAt(f.enabled, lines, history.data?.entries)

  // On again: follow again.
  const [wasOn, setWasOn] = React.useState(f.enabled)
  if (wasOn !== f.enabled) {
    setWasOn(f.enabled)
    if (f.enabled) setFollow(true)
  }

  React.useLayoutEffect(() => {
    const el = box.current
    if ((follow || closed) && el) el.scrollTop = el.scrollHeight
  }, [last, follow, closed])

  const pause = () => {
    setFollow(false)
    setPausedAt(last)
  }
  const resume = () => setFollow(true)
  const onScroll = () => {
    const el = box.current
    if (!el || closed) return
    const atBottom = el.scrollHeight - el.scrollTop - el.clientHeight < 24
    if (atBottom && !follow) resume()
    else if (!atBottom && follow) pause()
  }
  const unseen =
    follow || closed ? 0 : lines.filter((l) => l.id > pausedAt).length
  const copy = () =>
    copyText(
      lines.map((l) => `${l.at} ${l.stream.padEnd(8)} ${l.text}`).join("\n"),
      "the log"
    )

  return (
    <Section
      title={title}
      plain
      actions={
        lines.length > 0 && (
          <div className="flex items-center gap-2">
            <State tone={!closed && follow ? "ok" : "idle"} className="mr-1 text-xs">
              {closed ? "Stopped" : follow ? "Live" : "Paused"}
            </State>
            {closed ? null : follow ? (
              <Button size="sm" variant="ghost" onClick={pause}>
                <PauseIcon data-icon="inline-start" />
                Pause
              </Button>
            ) : (
              <Button size="sm" variant="ghost" onClick={resume}>
                <ArrowDownToLineIcon data-icon="inline-start" />
                {unseen > 0 ? `${plural(unseen, "new line")}` : "Follow"}
              </Button>
            )}
            <Button size="sm" variant="ghost" onClick={copy}>
              <CopyIcon data-icon="inline-start" />
              Copy log
            </Button>
          </div>
        )
      }
    >
      {routeMissing(q.error) ? (
        <DaemonTooOld what="tunnel log" />
      ) : q.error && !q.data ? (
        <Failed title="Could not be read" error={q.error} onRetry={() => void q.refresh()} />
      ) : q.loading ? (
        <Skeleton className="h-48 w-full" />
      ) : lines.length === 0 ? (
        <p className="text-sm text-muted-foreground">{empty}</p>
      ) : (
        <>
          <div
            ref={box}
            onScroll={onScroll}
            role="log"
            aria-label={label}
            tabIndex={0}
            className="max-h-[28rem] min-h-32 overflow-y-auto rounded-lg bg-muted/40 p-3 font-mono text-xs leading-relaxed"
          >
            {lines.map((l) => (
              <LogRow key={l.id} l={l} />
            ))}
            {closed && (
              <div
                role="status"
                className="mt-2 flex items-center gap-2 border-t pt-2 font-sans text-muted-foreground"
              >
                <CircleStopIcon className="size-3.5 shrink-0" />
                <span>
                  {noun.charAt(0).toUpperCase() + noun.slice(1)} closed
                  {stoppedAt && (
                    <>
                      {" "}
                      at <span title={stoppedAt}>{when(stoppedAt)}</span>
                    </>
                  )}{" "}
                  
                </span>
              </div>
            )}
          </div>
          <p className="text-xs text-muted-foreground">Secrets are hidden. The newest 500 lines of the last 30 days are kept.</p>
        </>
      )}
    </Section>
  )
}

function LogRow({ l }: { l: LogLine }) {
  return (
    <div className="flex gap-2">
      <span className="shrink-0 text-muted-foreground" title={l.at}>
        {when(l.at, true)}
      </span>
      <span
        className={`hidden w-16 shrink-0 sm:inline ${streamClass[l.stream] ?? ""}`}
      >
        {l.stream}
      </span>
      <span
        className={`min-w-0 break-words whitespace-pre-wrap ${l.stream === "ferrybox" ? "font-medium" : ""}`}
      >
        {l.text}
      </span>
    </div>
  )
}
