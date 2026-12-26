// The dashboard's one chart (convention 11), drawn by hand in SVG. Its
// colours are the tokens --chart-line, --chart-fill and --chart-grid.

import * as React from "react"

import { clock, linePath, n1, runsOf, steps, thin, timeTicks, type Values } from "@/lib/chart"
import { pressed } from "@/lib/shortcuts"
import { cn } from "@/lib/utils"

// useWidth measures an element, so that a chart's text is never stretched.
function useWidth<T extends HTMLElement>(start = 600) {
  const ref = React.useRef<T>(null)
  const [width, setWidth] = React.useState(start)
  React.useLayoutEffect(() => {
    const el = ref.current
    if (!el) return
    const read = () => setWidth(Math.max(40, Math.floor(el.clientWidth)))
    read()
    const o = new ResizeObserver(read)
    o.observe(el)
    return () => o.disconnect()
  }, [])
  return [ref, width] as const
}

export type LineChartProps = {
  values: Values
  from: number
  to: number
  // A value in words: "38 ms".
  format: (v: number) => string
  // tick is a value on the scale, when that is shorter.
  tick?: (v: number) => string
  // What is drawn, for who does not see it.
  label: string
  height?: number
  // Shown instead of a line that nobody measured (convention 11).
  empty?: string
  // What a moment without a value was: "No answer".
  // gap is what a place without a value says; at is 0 to 1.
  gap?: string | ((at: number) => string)
  smooth?: boolean
  // For counts: flat until it changes.
  stepped?: boolean
  points?: number
  // A box round the plot and lines for the time, or lines for the value only.
  grid?: "both" | "rows"
  // Named level, such as the usual time.
  level?: { value: number; label: string }
  bottom?: number
  now?: number
  className?: string
}

// LineChart is one measured value over time, with its scale, its times and a
// pointer: hover, or focus it and use the arrow keys.
export function LineChart({ values, from, to, format, tick = format, label, height = 180, empty = "Not enough data yet", gap = "Not known", smooth, stepped, points = 96, grid = "both", level, bottom, className, now = to }: LineChartProps) {
  const id = React.useId()
  const [ref, width] = useWidth<HTMLDivElement>()
  const [at, setAt] = React.useState<number>()
  const v = React.useMemo(() => thin(values, Math.min(points, Math.floor(width / 4))), [values, points, width])
  const real = v.filter((x): x is number => x !== null)
  if (real.length < 2) return <div ref={ref} className={cn("grid place-items-center text-[12px] text-muted-foreground", className)} style={{ height }}>{empty}</div>
  const pad = { l: 44, r: 1, t: 8, b: 24 }
  const w = width - pad.l - pad.r
  const h = height - pad.t - pad.b
  const max = Math.max(...real, level?.value ?? 0)
  const lowest = Math.min(...real)
  const from0 = bottom ?? (lowest > max * 0.6 ? lowest - (max - lowest) * 0.6 : 0)
  const rows = steps(from0, max + (max - from0) * 0.04, stepped)
  const base = rows[0]
  const top = rows[rows.length - 1]
  const x = (i: number) => pad.l + (w * i) / (v.length - 1)
  const y = (n: number) => pad.t + h - (h * (n - base)) / (top - base || 1)
  const lines = runsOf(v.map((n, i) => (n === null ? null : [x(i), y(n)])))
  const times = timeTicks(from, to, Math.max(2, Math.floor(w / 72)))
  const tx = (t: number) => pad.l + (w * (t - from)) / (to - from)
  const when = (i: number) => from + ((to - from) * i) / (v.length - 1)
  const picked = at !== undefined && at < v.length ? at : undefined
  const value = picked !== undefined ? v[picked] : undefined
  const words = (i: number) => `${clock(when(i), now)}: ${v[i] === null ? gapAt(i).toLowerCase() : format(v[i]!)}`
  const gapAt = (i: number) => (typeof gap === "string" ? gap : gap(i / (v.length - 1)))
  const move = (to: number) => setAt(Math.max(0, Math.min(v.length - 1, to)))
  return (
    <div
      ref={ref}
      role="slider"
      tabIndex={0}
      aria-label={label}
      aria-valuemin={0}
      aria-valuemax={v.length - 1}
      aria-valuenow={picked ?? v.length - 1}
      aria-valuetext={words(picked ?? v.length - 1)}
      onKeyDown={(e) => {
        const next = { ArrowLeft: (picked ?? v.length) - 1, ArrowRight: (picked ?? v.length - 2) + 1, Home: 0, End: v.length - 1 }[e.key]
        if (e.key === "Escape") setAt(undefined)
        if (next === undefined || !pressed("chart", e)) return
        e.preventDefault()
        move(next)
      }}
      onBlur={() => setAt(undefined)}
      onPointerMove={(e) => move(Math.round(((e.clientX - e.currentTarget.getBoundingClientRect().left - pad.l) / w) * (v.length - 1)))}
      onPointerLeave={() => setAt(undefined)}
      className={cn("relative w-full touch-pan-y rounded-[4px] outline-none focus-visible:ring-2 focus-visible:ring-ring", className)}
      style={{ height }}
    >
      <svg width={width} height={height} className="absolute inset-0 overflow-visible" aria-hidden>
        <defs>
          <linearGradient id={id} x1="0" x2="0" y1="0" y2="1">
            <stop offset="0" stopColor="var(--chart-fill)" stopOpacity="var(--chart-fill-top, 0.22)" />
            <stop offset="1" stopColor="var(--chart-fill)" stopOpacity="0" />
          </linearGradient>
        </defs>
        {rows.map((r, i) => (
          <g key={i}>
            <line x1={pad.l} x2={pad.l + w} y1={Math.round(y(r)) + 0.5} y2={Math.round(y(r)) + 0.5} stroke="var(--chart-grid)" />
            <text x={pad.l - 8} y={y(r) + 3.5} textAnchor="end" className="fill-muted-foreground text-[11px] tabular-nums">{tick(r)}</text>
          </g>
        ))}
        {grid === "both" && [from, ...times.map((t) => t.at), to].map((t) => <line key={t} x1={Math.round(tx(t)) + 0.5} x2={Math.round(tx(t)) + 0.5} y1={pad.t} y2={pad.t + h} stroke="var(--chart-grid)" />)}
        {times.map((t) => tx(t.at) > pad.l + 14 && tx(t.at) < pad.l + w - 14 && <text key={t.at} x={tx(t.at)} y={height - 6} textAnchor="middle" className="fill-muted-foreground text-[11px] tabular-nums">{t.label}</text>)}
        {level && <line x1={pad.l} x2={pad.l + w} y1={y(level.value)} y2={y(level.value)} stroke="var(--muted-foreground)" strokeDasharray="2 4" />}
        {lines.map((l, i) => (
          <g key={i}>
            <path d={`${linePath(l, !!smooth, stepped)}L${n1(l[l.length - 1][0])},${pad.t + h}L${n1(l[0][0])},${pad.t + h}Z`} fill={`url(#${id})`} />
            <path className="chart-line" d={linePath(l, !!smooth, stepped)} fill="none" stroke="var(--chart-line)" strokeWidth="var(--chart-width, 1.75)" strokeLinejoin="round" strokeLinecap="round" />
          </g>
        ))}
        {picked !== undefined && (
          <>
            <line x1={x(picked)} x2={x(picked)} y1={pad.t} y2={pad.t + h} stroke="var(--chart-line)" strokeOpacity="0.45" strokeDasharray="3 3" />
            {typeof value === "number" && <circle cx={x(picked)} cy={y(value)} r="4.5" fill="var(--chart-line)" stroke="var(--card)" strokeWidth="2" />}
          </>
        )}
      </svg>
      {picked !== undefined && (
        <div className="pointer-events-none absolute z-10 rounded-[6px] bg-[var(--tip)] px-2.5 py-1.5 text-[12px] whitespace-nowrap text-[var(--tip-text)] tabular-nums shadow-lg" style={{ top: pad.t, ...(x(picked) > width / 2 ? { right: width - x(picked) + 10 } : { left: x(picked) + 10 }) }}>
          <div className="opacity-75">{clock(when(picked), now)}</div>
          <div className="font-medium">{v[picked] === null ? gapAt(picked) : format(v[picked]!)}</div>
        </div>
      )}
    </div>
  )
}
