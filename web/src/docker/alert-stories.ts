// What happened, for each example alert: what the page of one tells.

import { ago, alerts, HOUR, MIN } from "@/docker/data"
import type { Values } from "@/lib/chart"

// sure: measured or in the kernel's log. Otherwise it is a guess, and says so.
export type Step = { at: number; text: string; guess?: boolean }
export type Ended = { process: string; container: string; gone?: boolean; freed: string }
export type Growing = { container: string; from: string; to: string; over: string; note: string }
// go is where the action leads; without one it is only advice.
export type Todo = { text: string; why?: string; go?: { label: string; href: string } }
export type Story = {
  // Under the title, when the alert's own line would say the time twice.
  lead?: string
  chart?: { title: string; note: string; label: string; values: Values; from: number; to: number; unit: "GB" | "MB"; level?: number }
  steps: Step[]
  ended?: { proof: string; list: Ended[] }
  growing?: { sure: string; list: Growing[] }
  // What ended just after, without proof.
  possibly?: { container: string; text: string }
  facts?: [label: string, text: string][]
  output?: { title: string; text: string }
  // The containers without a limit, with one that fits.
  limits?: boolean
  todo: Todo[]
  // What Claude would get, besides what is above.
  evidence: string
}

const at = (id: string) => alerts.find((a) => a.id === id)!.at

// curve goes through points (0 to 1, value) with a little noise.
function curve(points: [number, number][], n = 180): Values {
  let h = 11
  return Array.from({ length: n }, (_, i) => {
    const x = i / (n - 1)
    const k = Math.max(1, points.findIndex(([p]) => p >= x))
    const [x0, y0] = points[k - 1]
    const [x1, y1] = points[k]
    h = (h * 48271) % 2147483647
    return (y0 + ((y1 - y0) * (x - x0)) / (x1 - x0 || 1)) * (1 + (h / 2147483647 - 0.5) * 0.02)
  })
}

const i1 = at("i1")
const i2 = at("i2")
const i3 = at("i3")
const a1 = at("a1")
const a2 = at("a2")
const a3 = at("a3")
const a4 = at("a4")

export const stories: Record<string, Story> = {
  i1: {
    chart: { title: "Memory in use", note: "of 16 GB", label: "Memory all containers used together, in the 3 hours before it ran out", values: curve([[0, 8.1], [0.3, 8.6], [0.62, 11.4], [0.88, 15], [1, 15.8]]), from: i1 - 3 * HOUR, to: i1, unit: "GB", level: 16 },
    steps: [
      { at: i1 - 2 * HOUR, text: "analytics-clickhouse starts to grow" },
      { at: i1 - 31 * MIN, text: "Less than 3 GB left. ferrybox sends an alert" },
      { at: i1, text: "No memory left. The kernel ends 3 processes in 8 seconds" },
      { at: i1 + 12_000, text: "shop-worker stops, possibly because of this", guess: true },
      { at: i1 + 6 * MIN, text: "6 GB free again. Over" },
    ],
    growing: {
      sure: "Likely the cause. ferrybox measured the growth, but it can't prove that this alone used up the memory.",
      list: [{ container: "analytics-clickhouse", from: "1.1 GB", to: "5.4 GB", over: "2 h", note: "No limit" }],
    },
    ended: {
      proof: "Certain: it is in the kernel's own log. These were ended to free memory, which does not make them the cause.",
      list: [
        { process: "mongod", container: "test-mongo-1", freed: "1.6 GB" },
        { process: "mongod", container: "test-mongo-2", freed: "1.5 GB" },
        { process: "mongod", container: "test-mongo-3", gone: true, freed: "1.4 GB" },
      ],
    },
    possibly: { container: "shop-worker", text: "stopped 12 seconds later. The kernel's log does not name it, so this may be a coincidence." },
    limits: true,
    todo: [{ text: "Stop test containers when memory is low", why: "A rule can do this. It is off now.", go: { label: "See the rule", href: "/docker/rules/tests" } }],
    evidence: `kernel: Out of memory: Killed process 48213 (mongod) anon-rss:1677721kB
kernel: Out of memory: Killed process 48377 (mongod) anon-rss:1572864kB
kernel: Out of memory: Killed process 48590 (mongod) anon-rss:1468006kB
kernel: oom-kill:constraint=CONSTRAINT_NONE,global_oom

Containers, by memory just before:
  analytics-clickhouse  5.4 GB  no limit  CLICKHOUSE_PASSWORD=[removed]
  test-mongo-1          1.6 GB  no limit
  test-mongo-2          1.5 GB  no limit
  test-mongo-3          1.4 GB  no limit
  shop-api              0.4 GB  1 GB      DATABASE_URL=[removed]`,
  },
  i2: {
    lead: "The containers kept running.",
    steps: [
      { at: i2, text: "Docker stops answering. ferrybox asks again every 5 seconds" },
      { at: i2 + 30_000, text: "Still no answer, but Docker runs. ferrybox sends an alert" },
      { at: i2 + 16 * MIN, text: "You press Repair. The gentle fix does not help" },
      { at: i2 + 17 * MIN, text: "You agree to restart Docker. All containers stop" },
      { at: i2 + 18 * MIN, text: "Docker answers, and all 12 containers run again. Over" },
    ],
    facts: [
      ["What broke", "Only the connection from this Mac to Docker. The program that carries it had ended."],
      ["What kept running", "All 12 containers, until the restart. Apps on this Mac could not reach them."],
      ["How it was repaired", "By restarting Docker, which took 40 seconds."],
      ["Containers restored", "12 of 12. Docker would have left 3 of them off: mailpit, docs-site and docs-search. ferrybox started those."],
      ["Gap in the history", "Nothing was measured in these 18 minutes, so charts show a hole there."],
    ],
    todo: [{ text: "Let ferrybox repair this by itself next time", why: "It is off, because a repair may have to stop every container.", go: { label: "See automatic repair", href: "/docker/rules/repair" } }],
    evidence: `ping /var/run/docker.sock: no answer in 2 s (6 times in 30 s)
docker ps inside the virtual machine: 12 running
colima status: running
ssh tunnel process: not found

Repair:
  tunnel made again: ports did not answer
  restart: 40 s, 12 of 12 containers restored`,
  },
  i3: {
    chart: { title: "Memory of analytics-vector", note: "with its limit of 256 MB", label: "Memory analytics-vector used in the hour before it hit its limit", values: curve([[0, 98], [0.5, 112], [0.8, 171], [1, 256]]), from: i3 - HOUR, to: i3, unit: "MB", level: 256 },
    steps: [
      { at: i3 - 24 * MIN, text: "analytics-vector starts to grow" },
      { at: i3, text: "It reaches its limit of 256 MB. The kernel ends it" },
      { at: i3 + 3_000, text: "Docker starts it again" },
      { at: i3 + MIN, text: "It runs normally. Over" },
    ],
    ended: {
      proof: "Certain: the kernel's log names this container and its own limit. Docker as a whole had memory left.",
      list: [{ process: "vector", container: "analytics-vector", freed: "256 MB" }],
    },
    todo: [{ text: "Raise its limit to 384 MB", why: "If it needs this much on a busy day. If it keeps growing after that, it leaks.", go: { label: "Change the limit", href: "/docker/containers/analytics-vector" } }],
    evidence: `kernel: Memory cgroup out of memory: Killed process 9921 (vector) anon-rss:261120kB
kernel: oom-kill:constraint=CONSTRAINT_MEMCG

analytics-vector: limit 256 MB, usual use 96 MB, KAFKA_PASSWORD=[removed]`,
  },
  a1: {
    chart: { title: "Memory in use", note: "of 16 GB", label: "Memory all containers use together, in the last 6 hours", values: curve([[0, 8.4], [0.4, 9.1], [0.8, 11.9], [1, 12.9]]), from: ago(6 * HOUR), to: ago(0), unit: "GB", level: 16 },
    steps: [
      { at: ago(6 * HOUR), text: "analytics-clickhouse starts to grow" },
      { at: a1, text: "Less than 3.2 GB left. ferrybox sends this alert" },
    ],
    growing: {
      sure: "Measured. If it goes on like this, memory runs out in about 4 hours.",
      list: [{ container: "analytics-clickhouse", from: "1.2 GB", to: "5.6 GB", over: "6 h", note: "No limit" }],
    },
    limits: true,
    todo: [],
    evidence: `Memory: 12.9 of 16 GB in use, no swap
  analytics-clickhouse  5.6 GB  no limit  CLICKHOUSE_PASSWORD=[removed]
  test-mongo-1          1.3 GB  no limit  idle for 4 h
  test-mongo-2          1.2 GB  no limit  idle for 4 h`,
  },
  a2: {
    steps: [
      { at: a2 - 4 * MIN, text: "shop-worker stops with exit code 1" },
      { at: a2, text: "The 5th restart in a row. ferrybox sends this alert" },
      { at: ago(40_000), text: "The 9th restart. Docker keeps trying" },
    ],
    output: { title: "Its last words", text: `worker: connecting to queue "emails"
worker: error: relation "jobs" does not exist
worker: exit 1` },
    todo: [
      { text: "Look for a database change that did not run", why: "Its log says a table is missing: jobs. That is possibly the reason." },
    ],
    evidence: `shop-worker: 9 restarts in 10 min, exit code 1, DATABASE_URL=[removed]

worker: connecting to queue "emails"
worker: error: relation "jobs" does not exist
worker: exit 1`,
  },
  a3: {
    steps: [
      { at: a3 - 2 * MIN, text: "The first health check fails" },
      { at: a3, text: "The 3rd failure in a row. ferrybox sends this alert" },
      { at: a3 + MIN, text: "It fails again. The container itself still runs" },
    ],
    output: { title: "What the check said", text: `GET http://localhost:9000/minio/health/live
connection refused` },
    todo: [{ text: "Restart media-minio", why: "It runs but does not answer, so a restart is likely to help. It takes a few seconds." }],
    evidence: `media-minio: running, unhealthy, 4 failed checks, MINIO_ROOT_PASSWORD=[removed]
GET http://localhost:9000/minio/health/live: connection refused`,
  },
  a4: {
    steps: [{ at: a4, text: "The log grows past the size you set. ferrybox sends this alert" }],
    facts: [
      ["Size", "1.9 GB, about 160 MB more every day"],
      ["Limit", "None, so it grows until the disk is full"],
    ],
    todo: [{ text: "Give the log a size limit", why: "Docker sets this when it makes a container, so shop-api has to be made again. Its data stays." }],
    evidence: `shop-api: log 1.9 GB, no limit, 160 MB a day
Most frequent line (61%): GET /health 200`,
  },
}

export const outage = { at: i2, min: 18 }
