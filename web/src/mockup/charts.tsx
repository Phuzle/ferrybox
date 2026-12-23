// Charts, drawn by hand in SVG. Their shape is shared; their colours are the
// look's own, from CSS variables (--chart-line, --chart-fill, --chart-grid,
// --chart-rest), and each look picks its own line style.

import * as React from "react"
import { cn } from "cn"

import { clock, dayName, toneBg } from "./bits"
import type { Values } from "./metrics"
import type { Tone } from "./world"

/** useWidth measures an element, so that a chart's text is never stretched. */
export function useWidth<T extends HTMLElement>(start = 600) {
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

type P = [x: number, y: number]
/** runs splits at the gaps: a line is not drawn where nothing was measured. */
function runsOf(points: (P | null)[]): P[][] {
  const out: P[][] = [[]]
  for (const p of points) {
    if (p) out[out.length - 1].push(p)
    else if (out[out.length - 1].length) out.push([])
  }
  return out.filter((r) => r.length)
}
const n1 = (n: number) => n.toFixed(1)
function path(pts: P[], smooth: boolean, stepped?: boolean): string {
  if (pts.length === 1) return `M${n1(pts[0][0] - 1)},${n1(pts[0][1])}h2`
  if (stepped) return `M${n1(pts[0][0])},${n1(pts[0][1])}` + pts.slice(1).map((p) => `H${n1(p[0])}V${n1(p[1])}`).join("")
  if (!smooth) return "M" + pts.map((p) => `${n1(p[0])},${n1(p[1])}`).join("L")
  // Monotone cubic: it never swings past a measured value.
  const d = pts.slice(1).map((p, i) => (p[1] - pts[i][1]) / (p[0] - pts[i][0] || 1))
  const m = pts.map((_, i) => (i === 0 ? d[0] : i === pts.length - 1 ? d[i - 1] : d[i - 1] * d[i] <= 0 ? 0 : (2 * d[i - 1] * d[i]) / (d[i - 1] + d[i])))
  let s = `M${n1(pts[0][0])},${n1(pts[0][1])}`
  for (let i = 1; i < pts.length; i++) {
    const h = (pts[i][0] - pts[i - 1][0]) / 3
    s += `C${n1(pts[i - 1][0] + h)},${n1(pts[i - 1][1] + m[i - 1] * h)} ${n1(pts[i][0] - h)},${n1(pts[i][1] - m[i] * h)} ${n1(pts[i][0])},${n1(pts[i][1])}`
  }
  return s
}

/** thin makes a series lighter: the highest of every few values, so a jump is never lost. */
function thin(values: Values, most: number): Values {
  const k = Math.ceil(values.length / most)
  if (k < 2) return values
  const out: Values = []
  for (let i = values.length; i > 0; i -= k) {
    const part = values.slice(Math.max(0, i - k), i).filter((v): v is number => v !== null)
    if (!part.length) { out.unshift(null); continue }
    const avg = part.reduce((a, b) => a + b, 0) / part.length
    const top = Math.max(...part)
    out.unshift(top > avg * 1.35 ? top : avg)
  }
  return out
}

/** steps is a scale of round numbers around from..to, 3 to 6 of them. */
function steps(from: number, to: number, whole?: boolean): number[] {
  const rough = (to - from) / 4 || 1
  const p = 10 ** Math.floor(Math.log10(rough))
  const step = whole ? Math.max(1, Math.ceil(rough)) : ((rough >= 10 ? [1, 2, 2.5, 5, 10] : [1, 2, 5, 10]).find((k) => k * p >= rough) ?? 10) * p
  const out = [Math.floor(from / step) * step]
  while (out[out.length - 1] < to) out.push(out[out.length - 1] + step)
  return out
}

const HOUR = 3_600_000
export function timeTicks(from: number, to: number, n: number): { at: number; label: string }[] {
  const long = to - from
  const step = ([2, 3, 4, 6, 12, 24, 48, 168].find((h) => long / (h * HOUR) <= n) ?? 168) * HOUR
  const out: { at: number; label: string }[] = []
  const d = new Date(from)
  d.setHours(0, 0, 0, 0)
  for (let t = d.getTime(); t < to; t += step)
    if (t > from) out.push({ at: t, label: step >= 24 * HOUR ? new Date(t).toLocaleDateString("en-GB", long > 8 * 24 * HOUR ? { day: "numeric", month: "short" } : { weekday: "short" }) : `${String(new Date(t).getHours()).padStart(2, "0")}:00` })
  return out
}

export type LineChartProps = {
  values: Values
  from: number
  to: number
  /** A value in words: "38 ms". */
  format: (v: number) => string
  /** What is drawn, for who does not see it. */
  label: string
  height?: number
  smooth?: boolean
  /** For counts: flat until it changes. */
  stepped?: boolean
  points?: number
  /** A box round the plot and lines for the time, or lines for the value only. */
  grid?: "both" | "rows"
  /** Named level, such as the usual time. */
  level?: { value: number; label: string }
  bottom?: number
  tone?: Tone
  now?: number
  className?: string
}

/**
 * LineChart is one measured value over time, with its scale, its times and a
 * pointer: hover, or focus it and use the arrow keys.
 */
export function LineChart({ values, from, to, format, label, height = 180, smooth, stepped, points = 96, grid = "both", level, bottom, className, now = to }: LineChartProps) {
  const id = React.useId()
  const [ref, width] = useWidth<HTMLDivElement>()
  const [at, setAt] = React.useState<number>()
  const v = React.useMemo(() => thin(values, Math.min(points, Math.floor(width / 4))), [values, points, width])
  const real = v.filter((x): x is number => x !== null)
  if (real.length < 2) return <div ref={ref} className={cn("grid place-items-center text-[12px] text-muted-foreground", className)} style={{ height }}>Nothing measured yet</div>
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
  const words = (i: number) => `${clock(when(i), now)}: ${v[i] === null ? "no answer" : format(v[i]!)}`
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
        if (next === undefined) return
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
            <text x={pad.l - 8} y={y(r) + 3.5} textAnchor="end" className="fill-muted-foreground text-[11px] tabular-nums">{format(r).replace(/ ms$/, "")}</text>
          </g>
        ))}
        {grid === "both" && [from, ...times.map((t) => t.at), to].map((t) => <line key={t} x1={Math.round(tx(t)) + 0.5} x2={Math.round(tx(t)) + 0.5} y1={pad.t} y2={pad.t + h} stroke="var(--chart-grid)" />)}
        {times.map((t) => tx(t.at) > pad.l + 14 && tx(t.at) < pad.l + w - 14 && <text key={t.at} x={tx(t.at)} y={height - 6} textAnchor="middle" className="fill-muted-foreground text-[11px] tabular-nums">{t.label}</text>)}
        {level && <line x1={pad.l} x2={pad.l + w} y1={y(level.value)} y2={y(level.value)} stroke="var(--muted-foreground)" strokeDasharray="2 4" />}
        {lines.map((l, i) => (
          <g key={i}>
            <path d={`${path(l, !!smooth, stepped)}L${n1(l[l.length - 1][0])},${pad.t + h}L${n1(l[0][0])},${pad.t + h}Z`} fill={`url(#${id})`} />
            <path className="chart-line" d={path(l, !!smooth, stepped)} fill="none" stroke="var(--chart-line)" strokeWidth="var(--chart-width, 1.75)" strokeLinejoin="round" strokeLinecap="round" />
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
          <div className="font-medium">{v[picked] === null ? "No answer" : format(v[picked]!)}</div>
        </div>
      )}
    </div>
  )
}

export const toneLine: Record<Tone, string> = { ok: "var(--spark, var(--chart-line))", warn: "var(--warn)", bad: "var(--bad)", idle: "var(--idle)" }

/** Spark is a trend in a row: no scale, the figure beside it has the number. */
export function Spark({ values, tone = "ok", width = 84, height = 24, smooth, label, className, points = 28, fill = true }: { values: Values; tone?: Tone; width?: number; height?: number; smooth?: boolean; label: string; className?: string; points?: number; fill?: boolean }) {
  const id = React.useId()
  const v = thin(values, points)
  const real = v.filter((x): x is number => x !== null)
  if (real.length < 2) return <span role="img" aria-label={`${label}: nothing measured`} className={cn("inline-block border-b border-dashed border-idle align-middle", className)} style={{ width, height: height / 2 }} />
  const lo = Math.min(...real)
  const hi = Math.max(...real)
  const room = Math.max(hi - lo, hi * 0.35)
  const pts = v.map((n, i): P | null => (n === null ? null : [1 + ((width - 2) * i) / (v.length - 1), 2 + (height - 5) * (1 - (n - lo) / room)]))
  const lines = runsOf(pts)
  return (
    <svg viewBox={`0 0 ${width} ${height}`} width={width} height={height} role="img" aria-label={label} className={cn("inline-block shrink-0 align-middle", className)}>
      <defs>
        <linearGradient id={id} x1="0" x2="0" y1="0" y2="1">
          <stop offset="0" stopColor={toneLine[tone]} stopOpacity="0.28" />
          <stop offset="1" stopColor={toneLine[tone]} stopOpacity="0" />
        </linearGradient>
      </defs>
      {lines.map((l, i) => (
        <g key={i}>
          {fill && <path d={`${path(l, !!smooth)}L${n1(l[l.length - 1][0])},${height}L${n1(l[0][0])},${height}Z`} fill={`url(#${id})`} />}
          <path d={path(l, !!smooth)} fill="none" stroke={toneLine[tone]} strokeWidth="1.5" strokeLinejoin="round" strokeLinecap="round" />
        </g>
      ))}
    </svg>
  )
}

const word: Record<Tone, string> = { ok: "up", warn: "slow", bad: "down", idle: "not checked" }

/** Strip is a stretch of time in equal parts, each in its worst state. */
export function Strip({ cells, now, label, className, gap = 2, words = word, radius = 2, ok }: { cells: { from: number; tone: Tone; title?: string }[]; now?: number; label: string; className?: string; gap?: number; words?: Record<Tone, string>; radius?: number; ok?: string }) {
  return (
    <div role="img" aria-label={label} className={cn("flex h-6 w-full min-w-0 items-stretch", className)} style={{ gap }}>
      {cells.map((c, i) => (
        <span key={i} title={c.title ?? `${now === undefined ? "" : `${clock(c.from, now)}: `}${words[c.tone]}`} className={cn("min-w-0 flex-1 transition-opacity hover:opacity-60", c.tone === "ok" && ok ? ok : c.tone === "idle" ? "bg-[var(--chart-rest)]" : toneBg[c.tone])} style={{ borderRadius: radius }} />
      ))}
    </div>
  )
}

/** RunBars is a few runs in a row of a table: height is what was new, a failed one is full and red. */
export function RunBars({ bars, n = 14, label, className, color = "var(--chart-line)" }: { bars: { id: string; tone: Tone; value: number; at: number }[]; n?: number; label: string; className?: string; color?: string }) {
  const high = Math.max(1, ...bars.map((b) => b.value))
  const empty = Math.max(0, n - bars.length)
  return (
    <svg role="img" aria-label={label} width={n * 6 - 2} height="22" className={cn("inline-block shrink-0 align-middle", className)}>
      {Array.from({ length: empty }, (_, i) => <rect key={i} x={i * 6} y="20" width="4" height="2" fill="var(--chart-rest)" />)}
      {bars.map((b, i) => {
        const h = b.tone === "bad" ? 22 : b.value === 0 ? 2 : Math.max(3, Math.round((20 * b.value) / high))
        return (
          <rect key={b.id} x={(empty + i) * 6} y={22 - h} width="4" height={h} rx="1" fill={b.tone === "bad" ? "var(--bad)" : b.value === 0 ? "var(--chart-rest)" : color}>
            <title>{`${dayName(b.at)}${b.tone === "bad" ? ": failed" : ""}`}</title>
          </rect>
        )
      })}
    </svg>
  )
}

