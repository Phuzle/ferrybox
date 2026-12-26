// monitoring: the busy machine with a few more servers, whose figures
// ferrybox collects. Every name, address and figure is made up (addresses of
// the documentation ranges). What each server does is in dev/monitor.ts.

import type { HostStatus } from "../../src/lib/api"
import { busy } from "./busy"
import { day, hour, iso, min, type FixtureFn } from "./types"

// moved is x with one moment, wherever it is written, put to another one.
function moved<T>(x: T, from: number, to: number): T {
  if (x === from) return to as T
  if (x === iso(from)) return iso(to) as T
  if (Array.isArray(x)) return x.map((v) => moved(v, from, to)) as T
  if (x && typeof x === "object") return Object.fromEntries(Object.entries(x).map(([k, v]) => [k, moved(v, from, to)])) as T
  return x
}

const monitoring: FixtureFn = (now) => {
  const f = busy(now)
  // staging went silent a while ago, as its Usage tab and its alert say.
  f.past = moved(f.past, now - 25 * min, now - 5 * hour)
  f.notifications = moved(f.notifications, now - 25 * min, now - 5 * hour)
  f.past?.events.sort((a, b) => b.at - a.at)
  const base = { source: "ferrybox" as const, file: "/Users/you/.ssh/ferrybox/config", port: 22, user: "deploy", identity_files: ["/Users/you/.ssh/ferrybox/pubkeys/5e1f0a2b3c4d.pub"] }
  const up = (ms: number) => ({ state: "up" as const, latency_ms: ms, checked_at: iso(now - 20_000) })
  const more: HostStatus[] = [
    { ...base, name: "atlas", line: 40, hostname: "203.0.113.147", group: "production", health: up(33), login_check: { result: "ok", duration_ms: 290, checked_at: iso(now - 5 * hour) } },
    { ...base, name: "vault-2", line: 47, hostname: "198.51.100.71", group: "production", health: up(58) },
    { ...base, name: "edge-1", line: 54, hostname: "198.51.100.44", group: "home", health: up(24) },
    { ...base, name: "tiny", line: 61, hostname: "198.51.100.90", group: "home", health: up(61) },
  ]
  // One slow host is enough of a story here.
  for (const h of f.hosts.hosts) if (h.name === "mail") h.health = up(44)
  f.hosts.hosts.push(...more)
  more.forEach((h, i) => (f.past!.hosts[h.name] = { ms: h.health.latency_ms!, seed: 40 + i, spans: [{ from: now - 60 * day, state: "up" }] }))
  f.monitor = true
  f.dockerServers = [{ at: "atlas" }]
  return f
}

export default monitoring
