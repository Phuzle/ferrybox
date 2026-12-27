// What the charts are drawn from: no page and no colour in here.

import type { Tone } from "@/lib/tone"

export type Values = (number | null)[]
export type Point = [x: number, y: number]
// runs splits at the gaps: a line is not drawn where nothing was measured.
export function runsOf(points: (Point | null)[]): Point[][] {
  const out: Point[][] = [[]]
  for (const p of points) {
    if (p) out[out.length - 1].push(p)
    else if (out[out.length - 1].length) out.push([])
  }
  return out.filter((r) => r.length)
}
export const n1 = (n: number) => n.toFixed(1)
export function linePath(pts: Point[], smooth: boolean, stepped?: boolean): string {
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

// thin makes a series lighter: the highest of every few values, so a jump is never lost.
export function thin(values: Values, most: number): Values {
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

// steps is a scale of round numbers around from..to, 3 to 6 of them.
export function steps(from: number, to: number, whole?: boolean): number[] {
  const rough = (to - from) / 4 || 1
  const p = 10 ** Math.floor(Math.log10(rough))
  const step = whole ? Math.max(1, Math.ceil(rough)) : ((rough >= 10 ? [1, 2, 2.5, 5, 10] : [1, 2, 5, 10]).find((k) => k * p >= rough) ?? 10) * p
  const out = [Math.floor(from / step) * step]
  while (out[out.length - 1] < to) out.push(out[out.length - 1] + step)
  return out
}

const HOUR = 3_600_000
const two = (n: number) => String(n).padStart(2, "0")
export function timeTicks(from: number, to: number, n: number): { at: number; label: string }[] {
  const long = to - from
  const step = ([0.25, 0.5, 1, 2, 3, 4, 6, 12, 24, 48, 168, 336, 672, 1344].find((h) => long / (h * HOUR) <= n) ?? 2688) * HOUR
  const out: { at: number; label: string }[] = []
  const d = new Date(from)
  d.setHours(0, 0, 0, 0)
  for (let t = d.getTime(); t < to; t += step)
    if (t > from) out.push({ at: t, label: step >= 24 * HOUR ? new Date(t).toLocaleDateString("en-GB", long > 8 * 24 * HOUR ? { day: "numeric", month: "short" } : { weekday: "short" }) : `${two(new Date(t).getHours())}:${two(new Date(t).getMinutes())}` })
  return out
}

// clock is a moment as a timetable has it: "03:00", with the day when it is not today.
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

// Mark is a moment on the chart: something happened then.
export type Mark = { at: number; tone: Tone; text: string }
// Span is a stretch of time: nobody measured (hole), or it was measured there
// and only came here later.
export type Span = { from: number; to: number; kind: "hole" | "later"; text: string }
