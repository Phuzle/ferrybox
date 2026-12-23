// The timetable: rows that share one axis, with the present as a line
// through all of them. Two thirds is what was, one third what will be.

import * as React from "react"
import { cn } from "cn"

import { setSearchParams } from "@/lib/router"
import type { Schedule } from "@/lib/pulls"

import { clock, Lane, laneSpans, ticks, type LaneMark, type LaneSpan } from "../bits"
import { useRoute } from "../route"
import { jobID, ms, percent, span, tunnelTarget, uptime, type BackupJob, type SignIn, type World } from "../world"
import type { Forward } from "@/lib/aws-databases"
import type { HostStatus } from "@/lib/api"
import { rowGrid } from "./parts"

const hour = 3_600_000
const choices = [
  { h: 6, label: "6 hours" },
  { h: 24, label: "Day" },
  { h: 168, label: "Week" },
]

export type Range = { from: number; to: number; now: number; hours: number; grid: number[] }

/** useRange is the stretch of time on screen; it is in the address (?span=). */
export function useRange(now: number, fallback = 24): Range {
  const asked = Number(useRoute().params.get("span"))
  const hours = choices.some((c) => c.h === asked) ? asked : fallback
  const from = now - hours * hour
  const to = now + (hours * hour) / 2
  return { from, to, now, hours, grid: ticks(from, to) }
}

export function RangePicker({ range }: { range: Range }) {
  return (
    <div role="radiogroup" aria-label="How much time to show" className="flex rounded border border-input bg-card p-0.5">
      {choices.map((c) => (
        <button
          key={c.h}
          type="button"
          role="radio"
          aria-checked={range.hours === c.h}
          onClick={() => setSearchParams({ span: String(c.h) }, { replace: true })}
          className={cn("h-7 cursor-pointer rounded-[3px] px-2.5 text-sm font-medium text-muted-foreground outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring", range.hours === c.h && "bg-foreground text-background hover:text-background")}
        >
          {c.label}
        </button>
      ))}
    </div>
  )
}

/** Axis is the hours above the lanes, in the lanes' own column. */
export function Axis({ range, sticky = true }: { range: Range; sticky?: boolean }) {
  const x = (t: number) => (100 * (t - range.from)) / (range.to - range.from)
  const near = (range.to - range.from) * 0.07
  return (
    <div aria-hidden className={cn(rowGrid, "h-8 bg-background text-xs text-muted-foreground tabular-nums", sticky && "sticky top-24 z-20")}>
      <span className="hidden md:block" />
      <div className="relative col-span-2 h-full md:col-span-1">
        {range.grid.map((t) =>
          Math.abs(t - range.now) < near || x(t) > 96 || x(t) < 3 ? null : (
            <span key={t} className="absolute top-2 -translate-x-1/2 whitespace-nowrap" style={{ left: `${x(t)}%` }}>
              {range.hours > 24 ? new Date(t).toLocaleDateString("en-GB", { weekday: "short" }) : clock(t, t)}
            </span>
          )
        )}
        <span className="absolute top-1.5 -translate-x-1/2 rounded-[3px] bg-foreground px-1.5 font-medium text-background" style={{ left: `${x(range.now)}%` }}>
          {clock(range.now, range.now)}
        </span>
      </div>
      <span className="hidden md:block" />
      <span className="hidden md:block" />
    </div>
  )
}

const L = ({ range, ...p }: { range: Range; spans?: LaneSpan[]; marks?: LaneMark[]; label: string; className?: string }) => <Lane from={range.from} to={range.to} now={range.now} grid={range.grid} {...p} />

export function ServerLane({ host, w, range, className }: { host: HostStatus; w: World; range: Range; className?: string }) {
  const spans = w.history.data?.hosts[host.name]?.spans
  const up = uptime(spans, range.from, range.now)
  const downs = (spans ?? []).filter((s) => s.state === "down" && Date.parse(s.to ?? new Date(range.now).toISOString()) > range.from).length
  return <L range={range} className={className} spans={laneSpans(spans)} label={up === undefined ? `${host.name}: not measured` : `${host.name}: up ${percent(up)} of the time shown, down ${downs === 1 ? "once" : `${downs} times`}`} />
}

export function TunnelLane({ f, w, range }: { f: Forward; w: World; range: Range }) {
  const spans = laneSpans(w.history.data?.tunnels[f.id]?.filter((s) => s.state !== "unknown"))
  return <L range={range} spans={spans} label={`Tunnel to ${tunnelTarget(f).name}: ${spans.length ? `opened ${spans.filter((s) => s.tone === "ok").length} times` : "never open"}`} />
}

export function SignInLane({ s, w, range }: { s: SignIn; w: World; range: Range }) {
  const past = (w.history.data?.signIns[s.session.name] ?? []).map((x): LaneSpan => ({ from: Date.parse(x.from), to: ms(x.to), tone: "ok" }))
  const left: LaneSpan[] = s.ends && s.ends > range.now ? [{ from: range.now, to: s.ends, tone: s.tone, planned: true }] : []
  const gone: LaneMark[] = s.ends && s.ends <= range.now ? [{ at: s.ends, tone: "bad", title: "Ended" }] : []
  return <L range={range} spans={[...past, ...left]} marks={gone} label={`AWS sign-in ${s.session.name}: ${s.words}`} />
}

const every = (s: Schedule) => (s.kind === "hours" ? (s.hours ?? 0) : s.kind === "daily" ? 24 : s.kind === "weekly" ? 168 : 0) * hour

export function BackupLane({ job, range }: { job: BackupJob; range: Range }) {
  const marks: LaneMark[] = job.runs
    .filter((r) => r.state !== "running")
    .map((r) => ({ at: Date.parse(r.started), tone: r.state === "done" ? "ok" : r.state === "cancelled" ? "idle" : "bad", title: `${clock(Date.parse(r.started), range.now)}: ${r.state === "done" ? "backed up" : r.state}` }))
  if (job.runs.length === 0 && job.lastGood) marks.push({ at: job.lastGood, tone: "ok" })
  const step = job.schedule ? every(job.schedule) : 0
  const spans: LaneSpan[] = job.running ? [{ from: Date.parse(job.running.started), tone: "ok" }] : []
  // Marks closer than this run into each other: a bar says the same.
  const dense = step > 0 && step < (range.to - range.from) / 120
  if (dense) {
    const good = marks.filter((m) => m.tone === "ok")
    if (good.length) spans.push({ from: Math.min(...good.map((m) => m.at)), to: Math.max(...good.map((m) => m.at)), tone: "ok" })
    if (job.next) spans.push({ from: job.next, to: range.to, tone: "idle", planned: true })
  } else if (job.next) for (let t = job.next; t < range.to; t += step || Infinity) marks.push({ at: t, tone: "idle", planned: true, title: `${clock(t, range.now)}: planned` })
  const shown = marks.filter((m) => m.at >= range.from && m.at <= range.now)
  const bad = shown.filter((m) => m.tone === "bad").length
  return <L range={range} spans={spans} marks={dense ? marks.filter((m) => m.tone !== "ok") : marks} label={`${jobID(job)}: ${shown.length - bad} good and ${bad} failed backups in the time shown${job.next ? `, next ${clock(job.next, range.now)}` : ""}`} />
}

/** Legend says what the shapes are, once, under the chart. */
export function Legend() {
  const item = (mark: React.ReactNode, text: string) => (
    <span className="flex items-center gap-2">
      <span className="flex w-6 justify-center" aria-hidden>
        {mark}
      </span>
      {text}
    </span>
  )
  return (
    <p className="flex flex-wrap gap-x-5 gap-y-1 pt-3 text-sm text-muted-foreground">
      {item(<span className="h-1.5 w-6 rounded-[2px] bg-ok" />, "Working")}
      {item(<span className="h-3.5 w-6 rounded-[2px] bg-warn" />, "Slow")}
      {item(<span className="h-3.5 w-6 rounded-[2px] bg-bad" />, "Down")}
      {item(<span className="h-3 w-1.5 rounded-[2px] bg-ok" />, "Backup")}
      {item(<span className="h-5 w-2 rounded-[2px] bg-bad" />, "Failed backup")}
      {item(<span className="size-2.5 rounded-[2px] border-2 border-muted-foreground" />, "Planned")}
      {item(<span className="h-3.5 w-6 rounded-[2px] border border-dashed border-muted-foreground" />, "Signed in until")}
    </p>
  )
}

export const until = (at: number, now: number) => `in ${span(at - now)}`
