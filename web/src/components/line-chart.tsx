// The dashboard's one chart (convention 11), drawn by hand in SVG. Its
// colours are the tokens --chart-line, --chart-fill and --chart-grid.

import * as React from "react"

import { clock, linePath, n1, runsOf, steps, thin, timeTicks, type Values, type Mark, type Span } from "@/lib/chart"
import { pressed } from "@/lib/shortcuts"
import type { Tone } from "@/lib/tone"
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

export type { Mark, Span }

const markInk: Record<Tone, string> = { ok: "var(--ok)", warn: "var(--warn)", bad: "var(--bad)", idle: "var(--muted-foreground)" }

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
  marks?: Mark[]
  spans?: Span[]
  // A second, quieter line on the same scale, and what the two are called.
  second?: Values
  names?: [string, string]
  // The moment pointed at, shared by all charts of a page.
  cursor?: number
  onCursor?: (at: number | undefined) => void
}

// LineChart is one measured value over time, with its scale, its times and a
// pointer: hover, or focus it and use the arrow keys.
export function LineChart({ values, from, to, format, tick = format, label, height = 180, empty = "Not enough data yet", gap = "Not known", smooth, stepped, points = 96, grid = "both", level, bottom, className, now = to, marks = [], spans = [], second, names, cursor, onCursor }: LineChartProps) {
  const id = React.useId()
  const [ref, width] = useWidth<HTMLDivElement>()
  const [own, setOwn] = React.useState<number>()
  const [over, setOver] = React.useState(false)
  const most = Math.min(points, Math.floor(width / 4))
  const v = React.useMemo(() => thin(values, most), [values, most])
  const v2 = React.useMemo(() => (second ? thin(second, most) : undefined), [second, most])
  const shared = cursor === undefined || cursor < from || cursor > to ? undefined : Math.round(((cursor - from) / (to - from)) * (v.length - 1))
  const at = onCursor ? shared : own
  const setAt = (i: number | undefined) => {
    setOwn(i)
    onCursor?.(i === undefined ? undefined : from + ((to - from) * i) / (v.length - 1))
  }
  const real = v.filter((x): x is number => x !== null)
  if (real.length < 2) return <div ref={ref} className={cn("grid place-items-center text-[12px] text-muted-foreground", className)} style={{ height }}>{empty}</div>
  const pad = { l: 44, r: 1, t: 8, b: 24 }
  const w = width - pad.l - pad.r
  const h = height - pad.t - pad.b
  const max = Math.max(...real, ...(v2 ?? []).map((n) => n ?? 0), level?.value ?? 0)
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
  const gapAt = (i: number) => (typeof gap === "string" ? gap : gap(i / (v.length - 1)))
  // What is said of a point: its values, and what happened there.
  const valueAt = (i: number) => (v[i] === null ? gapAt(i) : `${names ? `${names[0]} ` : ""}${format(v[i]!)}${names && v2 && v2[i] !== null ? `, ${names[1]} ${format(v2[i]!)}` : ""}`)
  const nearest = (i: number) => marks.filter((m) => Math.abs(tx(m.at) - x(i)) < 7).sort((a, b) => Math.abs(tx(a.at) - x(i)) - Math.abs(tx(b.at) - x(i)))[0] as Mark | undefined
  const words = (i: number) => [`${clock(when(i), now)}: ${v[i] === null ? gapAt(i).toLowerCase() : valueAt(i)}`, nearest(i)?.text].filter(Boolean).join(". ")
  const lines2 = v2 ? runsOf(v2.map((n, i) => (n === null ? null : [x(i), y(n)]))) : []
  const near = picked === undefined ? undefined : nearest(picked)
  const inSpan = picked === undefined ? undefined : spans.find((s) => when(picked) >= s.from && when(picked) <= s.to)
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
      onFocus={() => setOver(true)}
      onBlur={() => {
        setOver(false)
        setAt(undefined)
      }}
      onPointerEnter={() => setOver(true)}
      onPointerMove={(e) => move(Math.round(((e.clientX - e.currentTarget.getBoundingClientRect().left - pad.l) / w) * (v.length - 1)))}
      onPointerLeave={() => {
        setOver(false)
        setAt(undefined)
      }}
      className={cn("relative w-full touch-pan-y rounded-[4px] outline-none focus-visible:ring-2 focus-visible:ring-ring", className)}
      style={{ height }}
    >
      <svg width={width} height={height} className="absolute inset-0 overflow-visible" aria-hidden>
        <defs>
          <linearGradient id={id} x1="0" x2="0" y1="0" y2="1">
            <stop offset="0" stopColor="var(--chart-fill)" stopOpacity="var(--chart-fill-top, 0.22)" />
            <stop offset="1" stopColor="var(--chart-fill)" stopOpacity="0" />
          </linearGradient>
          <pattern id={`${id}h`} width="6" height="6" patternUnits="userSpaceOnUse" patternTransform="rotate(45)">
            <line x1="0" x2="0" y1="0" y2="6" stroke="var(--idle)" strokeWidth="1.5" strokeOpacity="0.55" />
          </pattern>
        </defs>
        {spans.map((s) => {
          const [a, b] = [Math.max(pad.l, tx(s.from)), Math.min(pad.l + w, tx(s.to))]
          if (b - a < 1) return null
          return s.kind === "hole" ? (
            <g key={s.from}>
              <rect x={a} y={pad.t} width={b - a} height={h} fill={`url(#${id}h)`} />
              {b - a > s.text.length * 6 + 16 && (
                <>
                  <rect x={(a + b) / 2 - s.text.length * 3 - 6} y={pad.t + h / 2 - 10} width={s.text.length * 6 + 12} height="20" rx="5" fill="var(--card)" />
                  <text x={(a + b) / 2} y={pad.t + h / 2 + 4} textAnchor="middle" className="fill-muted-foreground text-[11px]">{s.text}</text>
                </>
              )}
            </g>
          ) : (
            <g key={s.from}>
              <rect x={a} y={pad.t} width={b - a} height={h} fill="var(--idle)" fillOpacity="0.13" />
              <rect x={a} y={pad.t + h - 1} width={b - a} height="2.5" fill="var(--muted-foreground)" fillOpacity="0.55" />
            </g>
          )
        })}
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
        {lines2.map((l, i) => (
          <path key={i} d={linePath(l, !!smooth, stepped)} fill="none" stroke="var(--muted-foreground)" strokeWidth="1.5" strokeLinejoin="round" strokeLinecap="round" />
        ))}
        {marks.map((m) => tx(m.at) >= pad.l && tx(m.at) <= pad.l + w && (
          <g key={`${m.at}${m.text}`}>
            <line x1={tx(m.at)} x2={tx(m.at)} y1={pad.t} y2={pad.t + h} stroke={markInk[m.tone]} strokeOpacity={near === m ? 0.9 : 0.5} strokeDasharray={near === m ? undefined : "2 3"} />
            <circle cx={tx(m.at)} cy={pad.t} r={near === m ? 5 : 3.75} fill={markInk[m.tone]} stroke="var(--card)" strokeWidth="1.5" />
          </g>
        ))}
        {picked !== undefined && (
          <>
            <line x1={x(picked)} x2={x(picked)} y1={pad.t} y2={pad.t + h} stroke="var(--chart-line)" strokeOpacity="0.45" strokeDasharray="3 3" />
            {typeof value === "number" && <circle cx={x(picked)} cy={y(value)} r="4.5" fill="var(--chart-line)" stroke="var(--card)" strokeWidth="2" />}
          </>
        )}
      </svg>
      {picked !== undefined && (over || !onCursor) && (
        <div className="pointer-events-none absolute z-10 rounded-[6px] bg-[var(--tip)] px-2.5 py-1.5 text-[12px] whitespace-nowrap text-[var(--tip-text)] tabular-nums shadow-lg" style={{ top: pad.t, ...(x(picked) > width / 2 ? { right: width - x(picked) + 10 } : { left: x(picked) + 10 }) }}>
          <div className="opacity-75">{clock(when(picked), now)}</div>
          <div className="font-medium">{valueAt(picked)}</div>
          {near && <div className="mt-0.5 max-w-64 whitespace-normal wrap-anywhere">{near.text}</div>}
          {!near && inSpan?.kind === "later" && <div className="mt-0.5 opacity-75">{inSpan.text}</div>}
        </div>
      )}
    </div>
  )
}
