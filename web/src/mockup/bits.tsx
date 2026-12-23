// The small parts both directions are drawn with. A direction's own look
// (its page, section and row) is in its parts.tsx; see parts.ts.

import * as React from "react"
import { cn } from "cn"
import { CircleAlertIcon, CircleCheckIcon, CircleDashedIcon, CircleXIcon, FlaskConicalIcon, RefreshCwIcon, type LucideIcon } from "lucide-react"

import { Button } from "@/components/ui/button"
import { sentence, timeAgo } from "@/lib/format"
import { queryCache } from "@/lib/query"

import type { Span } from "./history"
import type { Tone } from "./world"

export const toneText: Record<Tone, string> = { ok: "text-ok-text", warn: "text-warn-text", bad: "text-bad-text", idle: "text-muted-foreground" }
export const toneBg: Record<Tone, string> = { ok: "bg-ok", warn: "bg-warn", bad: "bg-bad", idle: "bg-idle" }
export const toneIcon: Record<Tone, LucideIcon> = { ok: CircleCheckIcon, warn: CircleAlertIcon, bad: CircleXIcon, idle: CircleDashedIcon }

/** State is how something is: always an icon and words, never a colour alone. */
export function State({ tone, children, className }: { tone: Tone; children: React.ReactNode; className?: string }) {
  const Icon = toneIcon[tone]
  return (
    <span className={cn("inline-flex items-center gap-1.5 text-sm font-medium tabular-nums", toneText[tone], className)}>
      <Icon className="size-4 shrink-0" aria-hidden />
      {children}
    </span>
  )
}

const two = (n: number) => String(n).padStart(2, "0")
/** clock is a moment as a timetable has it: "03:00", with the day when it is not today. */
export function clock(at: number, now: number): string {
  const d = new Date(at)
  const time = `${two(d.getHours())}:${two(d.getMinutes())}`
  const days = Math.round((new Date(at).setHours(0, 0, 0, 0) - new Date(now).setHours(0, 0, 0, 0)) / 86_400_000)
  if (days === 0) return time
  if (days === 1) return `tomorrow ${time}`
  if (days === -1) return `yesterday ${time}`
  if (Math.abs(days) < 7) return `${d.toLocaleDateString("en-GB", { weekday: "short" })} ${time}`
  return d.toLocaleDateString("en-GB", { day: "numeric", month: "short" })
}
export const dayName = (at: number) => new Date(at).toLocaleDateString("en-GB", { weekday: "short", day: "numeric", month: "short" })

export function Ago({ at, now }: { at: number; now: number }) {
  const iso = new Date(at).toISOString()
  return (
    <time dateTime={iso} title={new Date(at).toLocaleString("en-GB", { dateStyle: "medium", timeStyle: "short" })}>
      {timeAgo(iso, now)}
    </time>
  )
}

// ---- time, drawn

export type LaneSpan = { from: number; to?: number; tone: Tone; title?: string; planned?: boolean }
export type LaneMark = { at: number; tone: Tone; title?: string; planned?: boolean }

export const spanTone: Record<Span["state"], Tone> = { up: "ok", slow: "warn", down: "bad", unknown: "idle" }
export const laneSpans = (spans: Span[] | undefined): LaneSpan[] => (spans ?? []).map((s) => ({ from: Date.parse(s.from), to: s.to ? Date.parse(s.to) : undefined, tone: spanTone[s.state] }))

/** ticks are round times between from and to, about n of them. */
export function ticks(from: number, to: number, n = 7): number[] {
  const hour = 3_600_000
  const step = [1, 2, 3, 6, 12, 24, 48].map((h) => h * hour).find((s) => (to - from) / s <= n) ?? 168 * hour
  const midnight = new Date(from).setHours(0, 0, 0, 0)
  const out: number[] = []
  for (let t = midnight; t < to; t += step) if (t > from) out.push(t)
  return out
}

/**
 * Lane is one thing on a time axis: bars for how long it lasted, marks for
 * what happened at one moment. What is still to come is hollow. label is the
 * whole lane in words, for who does not see it.
 */
export function Lane({ from, to, now, spans = [], marks = [], label, grid, className }: { from: number; to: number; now: number; spans?: LaneSpan[]; marks?: LaneMark[]; label: string; grid?: number[]; className?: string }) {
  const x = (t: number) => (100 * (Math.min(to, Math.max(from, t)) - from)) / (to - from)
  return (
    <div role="img" aria-label={label} className={cn("relative h-9 min-w-0 overflow-hidden", className)}>
      {grid?.map((t) => <span key={t} className="absolute inset-y-0 w-px bg-grid" style={{ left: `${x(t)}%` }} />)}
      {spans.map((s, i) => {
        const end = s.to ?? now
        if (end < from || s.from > to) return null
        const thick = s.tone === "bad" || s.tone === "warn"
        return (
          <span
            key={i}
            title={s.title}
            className={cn("absolute top-1/2 -translate-y-1/2 rounded-[2px]", thick ? "h-3.5" : "h-1.5", s.planned ? "border border-dashed border-muted-foreground bg-transparent" : toneBg[s.tone])}
            style={{ left: `${x(s.from)}%`, width: `max(2px, ${x(end) - x(s.from)}%)` }}
          />
        )
      })}
      {marks.map((m, i) =>
        m.at < from || m.at > to ? null : (
          <span
            key={i}
            title={m.title}
            className={cn("absolute top-1/2 -translate-x-1/2 -translate-y-1/2 rounded-[2px]", m.planned ? "size-2.5 border-2 border-muted-foreground bg-card" : cn(toneBg[m.tone], m.tone === "bad" ? "h-5 w-2" : "h-3 w-1.5"))}
            style={{ left: `${x(m.at)}%` }}
          />
        )
      )}
      {now > from && now < to && <span className="absolute inset-y-0 w-0.5 -translate-x-1/2 bg-foreground" style={{ left: `${x(now)}%` }} />}
    </div>
  )
}

/** Spark is a measured value over time, with its lowest and highest named. */
export function Spark({ values, unit, label, className }: { values: number[]; unit: string; label: string; className?: string }) {
  if (values.length < 2) return <p className="text-sm text-muted-foreground">Not enough measured yet.</p>
  const high = Math.max(...values)
  const pts = values.map((v, i) => `${((100 * i) / (values.length - 1)).toFixed(2)},${(38 - (36 * v) / high).toFixed(2)}`).join(" ")
  return (
    <figure className={cn("flex flex-col gap-1", className)}>
      <svg viewBox="0 0 100 40" preserveAspectRatio="none" role="img" aria-label={`${label}: between ${Math.min(...values)} and ${high} ${unit}`} className="h-20 w-full overflow-visible">
        <line x1="0" x2="100" y1="38" y2="38" className="stroke-border" strokeWidth="1" vectorEffect="non-scaling-stroke" />
        <polyline points={pts} fill="none" className="stroke-ok" strokeWidth="1.75" strokeLinejoin="round" vectorEffect="non-scaling-stroke" />
      </svg>
      <figcaption className="flex justify-between text-xs text-muted-foreground tabular-nums">
        <span>{label}</span>
        <span>
          {Math.min(...values)} to {high} {unit}
        </span>
      </figcaption>
    </figure>
  )
}

export type DayBar = { id: string; tone: Tone; value: number; title: string }

/**
 * DayBars is a row of bars to pick one from, oldest first: arrow keys move.
 * A bar's height is its value; a failed one is full height and red, so it
 * is seen without knowing the scale.
 */
export function DayBars({ bars, picked, onPick, label }: { bars: DayBar[]; picked?: string; onPick: (id: string) => void; label: string }) {
  const ref = React.useRef<HTMLDivElement>(null)
  const high = Math.max(1, ...bars.map((b) => b.value))
  const at = Math.max(0, bars.findIndex((b) => b.id === picked))
  const move = (i: number) => {
    const next = bars[Math.min(bars.length - 1, Math.max(0, i))]
    if (!next) return
    onPick(next.id)
    ref.current?.querySelector<HTMLElement>(`[data-bar="${next.id}"]`)?.focus()
  }
  return (
    <div
      ref={ref}
      role="radiogroup"
      aria-label={label}
      className="flex h-24 items-stretch gap-px"
      onKeyDown={(e) => {
        const to = { ArrowLeft: at - 1, ArrowRight: at + 1, Home: 0, End: bars.length - 1 }[e.key]
        if (to === undefined) return
        e.preventDefault()
        move(to)
      }}
    >
      {bars.map((b, i) => (
        <button
          key={b.id}
          type="button"
          role="radio"
          data-bar={b.id}
          aria-checked={b.id === picked}
          aria-label={b.title}
          title={b.title}
          tabIndex={i === at ? 0 : -1}
          onClick={() => onPick(b.id)}
          className={cn("group relative flex min-w-0 flex-1 cursor-pointer items-end rounded-[2px] px-px pb-1.5 outline-none hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring", b.id === picked && "bg-accent")}
        >
          <span className={cn("w-full rounded-[2px]", toneBg[b.tone])} style={{ height: b.tone === "bad" ? "100%" : `max(3px, ${(100 * b.value) / high}%)` }} />
          {b.id === picked && <span className="absolute inset-x-0 bottom-0 h-1 bg-foreground" />}
        </button>
      ))}
    </div>
  )
}

// ---- nothing to show yet, or at all

export function Waiting({ rows = 4, what }: { rows?: number; what: string }) {
  return (
    <div role="status" className="flex flex-col divide-y divide-border">
      <span className="sr-only">Reading {what}</span>
      {Array.from({ length: rows }, (_, i) => (
        <div key={i} className="flex h-13 items-center gap-4" aria-hidden>
          <span className="h-3 w-32 animate-pulse rounded bg-secondary" />
          <span className="h-2 flex-1 animate-pulse rounded bg-secondary" />
          <span className="h-3 w-16 animate-pulse rounded bg-secondary" />
        </div>
      ))}
    </div>
  )
}

export function Failed({ what, error }: { what: string; error: Error }) {
  return (
    <div role="alert" className="flex flex-wrap items-start gap-x-4 gap-y-3 border-l-4 border-bad bg-card px-4 py-3">
      <div className="min-w-0 flex-1 basis-64">
        <p className="font-medium">Could not read {what}</p>
        <p className="text-sm break-words text-muted-foreground">{sentence(error.message)}. The rest of ferrybox keeps working.</p>
      </div>
      <Button variant="outline" onClick={() => void queryCache.refreshActive().catch(() => {})}>
        <RefreshCwIcon data-icon="inline-start" />
        Try again
      </Button>
    </div>
  )
}

export function Nothing({ title, children, action }: { title: string; children: React.ReactNode; action?: React.ReactNode }) {
  return (
    <div className="flex flex-col items-start gap-3 rounded-md border border-dashed border-input px-5 py-6">
      <div className="max-w-[58ch]">
        <p className="font-medium">{title}</p>
        <p className="text-sm text-muted-foreground">{children}</p>
      </div>
      {action}
    </div>
  )
}

/** Proposed marks what ferrybox cannot do yet. */
export function Proposed({ className }: { className?: string }) {
  return (
    <span className={cn("inline-flex items-center gap-1 rounded-[3px] border border-dashed border-current px-1.5 text-xs font-medium", className)}>
      <FlaskConicalIcon className="size-3" aria-hidden />
      Proposed
    </span>
  )
}
