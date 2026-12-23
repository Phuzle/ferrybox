// The small charts beside a figure or in a row: no scale, only the shape.
// What they say is in words beside them (convention 11).

import * as React from "react"

import { clock, linePath, runsOf, thin, type Point, type Values } from "@/lib/chart"
import type { Cell } from "@/lib/history"
import type { RunBar } from "@/lib/overview"
import type { Tone } from "@/lib/tone"
import { cn } from "@/lib/utils"

const ink: Record<Tone, string> = { ok: "var(--chart-line)", warn: "var(--warn)", bad: "var(--bad)", idle: "var(--idle)" }
const fill: Record<Tone, string> = { ok: "bg-ok", warn: "bg-warn", bad: "bg-bad", idle: "bg-idle/50" }
const word: Record<Tone, string> = { ok: "up", warn: "slow", bad: "down", idle: "not known" }

// NoData stands where a chart will be: nothing is drawn that was not measured.
export const NoData = ({ className }: { className?: string }) => <span className={cn("text-xs text-muted-foreground", className)}>Not enough data yet</span>

export function Spark({ values, tone = "ok", width, height, label, className }: { values: Values; tone?: Tone; width: number; height: number; label: string; className?: string }) {
  const id = React.useId()
  const v = thin(values, 36)
  const real = v.filter((x): x is number => x !== null)
  if (real.length < 2) return null
  const lo = Math.min(...real)
  const hi = Math.max(...real)
  const room = Math.max(hi - lo, hi * 0.35) || 1
  const lines = runsOf(v.map((n, i): Point | null => (n === null ? null : [1 + ((width - 2) * i) / (v.length - 1), 2 + (height - 5) * (1 - (n - lo) / room)])))
  return (
    <svg viewBox={`0 0 ${width} ${height}`} width={width} height={height} role="img" aria-label={label} className={cn("inline-block shrink-0 align-middle", className)}>
      <defs>
        <linearGradient id={id} x1="0" x2="0" y1="0" y2="1">
          <stop offset="0" stopColor={ink[tone]} stopOpacity="0.28" />
          <stop offset="1" stopColor={ink[tone]} stopOpacity="0" />
        </linearGradient>
      </defs>
      {lines.map((l, i) => (
        <g key={i}>
          <path d={`${linePath(l, false)}L${l[l.length - 1][0]},${height}L${l[0][0]},${height}Z`} fill={`url(#${id})`} />
          <path d={linePath(l, false)} fill="none" stroke={ink[tone]} strokeWidth="1.5" strokeLinejoin="round" strokeLinecap="round" />
        </g>
      ))}
    </svg>
  )
}

// Strip is a stretch of time in equal parts, each in its worst state.
export function Strip({ cells, now, label, className }: { cells: Cell[]; now: number; label: string; className?: string }) {
  return (
    <div role="img" aria-label={label} className={cn("flex min-w-0 items-stretch gap-0.5", className)}>
      {cells.map((c) => (
        <span key={c.from} title={`${clock(c.from, now)}: ${word[c.tone]}`} className={cn("min-w-0 flex-1 rounded-full", fill[c.tone])} />
      ))}
    </div>
  )
}

// RunBars is a few backups in a row: height is what was new in it, a failed
// one is full and red.
export function RunBars({ bars, n, now, label }: { bars: RunBar[]; n: number; now: number; label: string }) {
  // Sizes differ by a thousand times between jobs, so the height is by powers.
  const size = (v: number) => Math.log10(Math.max(1, v))
  const lowest = Math.min(...bars.filter((b) => b.value > 0).map((b) => size(b.value))) - 1
  const highest = Math.max(...bars.map((b) => size(b.value)))
  const room = n - bars.length
  return (
    <svg role="img" aria-label={label} width={n * 6 - 2} height="22" className="inline-block shrink-0 align-middle">
      {Array.from({ length: room }, (_, i) => (
        <rect key={i} x={i * 6} y="20" width="4" height="2" fill="var(--idle)" opacity="0.5" />
      ))}
      {bars.map((b, i) => {
        const h = b.bad ? 22 : b.value === 0 ? 2 : Math.max(3, Math.round((20 * (size(b.value) - lowest)) / (highest - lowest || 1)))
        return (
          <rect key={b.id} x={(room + i) * 6} y={22 - h} width="4" height={h} rx="1" fill={b.bad ? "var(--bad)" : b.value === 0 ? "var(--idle)" : "var(--ok)"}>
            <title>{`${clock(b.at, now)}${b.bad ? ": failed" : ""}`}</title>
          </rect>
        )
      })}
    </svg>
  )
}
