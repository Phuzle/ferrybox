// Made-up history of one container, for its chart.

import { DAY, GB, HOUR, MIN, series, type Container } from "@/docker/data"
import type { DockerState } from "@/docker/store"
import type { Values } from "@/lib/chart"

export type Range = "1h" | "24h" | "7d" | "30d"
export const ranges: { id: Range; name: string }[] = [
  { id: "1h", name: "1 h" },
  { id: "24h", name: "24 h" },
  { id: "7d", name: "7 d" },
  { id: "30d", name: "30 d" },
]
export const rangeMs: Record<Range, number> = { "1h": HOUR, "24h": DAY, "7d": 7 * DAY, "30d": 30 * DAY }
// Few enough points that a phone draws each one, so no gap is averaged away.
const count: Record<Range, number> = { "1h": 60, "24h": 72, "7d": 84, "30d": 84 }

// When Docker could not be reached (alert i2), for 18 minutes.
export const outage = { id: "i2", ago: 2 * DAY + 3 * HOUR, minutes: 18 }

const climbing = (c: Container) => c.name === "analytics-clickhouse" && !!c.why
// usualMem is the most it needed before it began to climb; none when it did not.
export const usualMem = (c: Container): number | undefined => (climbing(c) ? 1.3 * GB : undefined)
// cpuPeak is the most CPU in 30 days, in percent of one core.
export const cpuPeak = (c: Container) => Math.round((c.cpu || 4) * 2.4 + 12)

export type Metric = "memory" | "cpu"

export function historyOf(c: Container, metric: Metric, range: Range, to: number, s: DockerState): { values: Values; gap: (at: number) => string } {
  const n = count[range]
  const long = rangeMs[range]
  const from = to - long
  const time = (i: number) => from + (long * i) / (n - 1)
  const end = metric === "memory" ? c.mem || c.memPeak * 0.6 : c.cpu || 4
  const usual = metric === "memory" && climbing(c) ? 1.2 * GB : end
  const at = (to - outage.ago - from) / long
  const half = 0.6 / (n - 1)
  const hole = range === "7d" ? ([at - half, at + half] as [number, number]) : undefined
  // Docker stopped answering 2 minutes ago, or was turned off 20 minutes ago.
  const lost = s.demo === "stopped" ? 20 * MIN : s.demo === "unreachable" || s.demo === "fault" ? 2 * MIN : 0
  const known = to - lost
  const offSince = c.state === "stopped" && s.demo !== "stopped" ? c.since : c.state === "restarting" ? to - 10 * MIN : Infinity
  const firstRun = c.created ?? (c.temporary && c.state === "running" ? c.since : 0)
  const values = series(`${c.name}-${metric}-${range}`, usual, { n, noise: metric === "cpu" ? 0.3 : 0.05, gap: hole }).map((v, i) => {
    const t = time(i)
    if (v === null || (lost && t > known) || t > offSince || t < firstRun) return null
    if (range === "30d" && metric === "memory" && i === Math.round(n * 0.62) && !climbing(c)) return c.memPeak
    return usual === end ? v : v + (end - usual) * Math.max(0, Math.min(1, (t - (to - 6 * HOUR)) / (6 * HOUR)))
  })
  const gap = (x: number) => {
    const t = from + long * x
    if (lost && t > known) return s.demo === "stopped" ? "Docker was turned off" : "Docker did not answer"
    if (t > offSince || t < firstRun) return "It did not run"
    return `Not known, Docker could not be reached for ${outage.minutes} min`
  }
  return { values, gap }
}
