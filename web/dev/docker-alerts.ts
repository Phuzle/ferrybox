// The mock's Docker alerts: the whole API, on made-up ones. They go with the
// containers of dev/fixtures/docker.ts, and with ?docker=<state>.
//
// ?alerts=<state> on the page's address (or MOCK_ALERTS): normal; none, not
// one yet; many, 40 open and 120 that are over; failed, they can't be read;
// slow. It stays until another one is given.

import type { DockerHealth, DockerStatus } from "../src/lib/docker-api"
import type { AlertDetail, AlertKind, AlertList, AlertSettings, AlertStep, DockerAlert } from "../src/lib/docker-alerts"
import { iso } from "./fixtures/types"
import type { DockerCtx, DockerRoute } from "./docker"
import { uneven } from "./history"

const MB = 1024 ** 2
const GB = 1024 ** 3
const min = 60_000
const hour = 60 * min
const day = 24 * hour

const states = ["normal", "none", "many", "failed", "slow"]
let state = process.env.MOCK_ALERTS ?? "normal"

const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json", "Cache-Control": "no-store" } })
const fail = (status: number, code: string, error: string) => json(status, { error, code })

// ---- what there is

type Extra = Partial<Omit<AlertDetail, "at" | "ended" | "steps">> & { steps?: [ago: number, text: string, guess?: boolean][] }

// one is an alert that began ago, and lasted; 0 is one that goes on.
function one(now: number, id: number, kind: AlertKind, ago: number, lasts: number, title: string, body: string, x: Extra = {}): AlertDetail {
  const steps: AlertStep[] = (x.steps ?? [[ago, body]]).map(([t, text, guess]) => ({ at: iso(now - t), text, ...(guess && { guess }) }))
  return {
    id, kind, title, body, tone: "warn", urgent: false, told: true, snoozed: null, fix: null, chart: null, facts: [], killed: [], growing: [], possibly: [], output: null, todo: [],
    at: iso(now - ago),
    ended: lasts ? iso(now - ago + lasts) : null,
    ...x,
    steps,
  }
}

// line rises from a to b over n steps, and ends at `to`.
function line(to: number, n: number, step: number, a: number, b: number, more: Partial<NonNullable<AlertDetail["chart"]>>): NonNullable<AlertDetail["chart"]> {
  const values = Array.from({ length: n }, (_, i) => a + (b - a) * (i / (n - 1)) ** 2 + (b - a) * 0.06 * (uneven(i * 7) - 0.5))
  return { metric: "memory", from: iso(to - n * step * 1000), step, values, ...more }
}

const limitClickhouse = { text: "Limit analytics-clickhouse to 7 GB", why: "It has no limit. The most it used in 30 days is 5.6 GB.", fix: { do: "limits", container: "analytics-clickhouse" } } as const
const limitOthers = [
  { text: "Limit test-mongo-1 to 2 GB", why: "It has no limit. The most it used in 30 days is 1.6 GB.", fix: { do: "limits", container: "test-mongo-1" } },
  { text: "Limit test-mongo-2 to 2 GB", why: "It has no limit. The most it used in 30 days is 1.5 GB.", fix: { do: "limits", container: "test-mongo-2" } },
  { text: "Limit media-minio to 1.5 GB", why: "It has no limit. The most it used in 30 days is 1.1 GB.", fix: { do: "limits", container: "media-minio" } },
] as const

function normal(now: number): AlertDetail[] {
  const oom = 9 * hour
  const vector = 2 * day + 3 * hour
  return [
    one(now, 41, "low-memory", 25 * min, 0, "Memory is running low", "3.1 GB of 16 GB left. analytics-clickhouse uses 5.6 GB and has no limit.", {
      tone: "bad", urgent: true,
      steps: [[4 * hour, "analytics-clickhouse starts to grow"], [25 * min, "Less than 3.2 GB left"], [22 * min, "ferrybox sends this alert"]],
      chart: line(now, 205, 60, 9.4 * GB, 12.9 * GB, { level: 16 * GB }),
      growing: [{ container: "analytics-clickhouse", from: 2.1 * GB, to: 5.6 * GB, since: iso(now - 4 * hour), until: iso(now - 25 * min) }],
      fix: limitClickhouse.fix,
      todo: [limitClickhouse, ...limitOthers],
    }),
    one(now, 40, "crash-loop", 8 * min, 0, "shop-worker keeps restarting", "9 restarts in 10 minutes, exit code 1.", {
      tone: "bad", container: "shop-worker",
      steps: [[8 * min, "It ends with exit code 1, and Docker starts it again"], [3 * min, "The 6th restart in 10 minutes"], [3 * min, "ferrybox sends this alert"]],
      facts: [{ label: "Exit code", text: "1" }, { label: "Restarts", text: "9 since it was started" }],
      output: { title: "Its last words", text: "starting, version 1.4.2\nconnecting to postgres://[hidden]@shop-postgres/shop\nError: relation \"jobs\" does not exist\n    at Parser.parseErrorMessage (/app/node_modules/pg-protocol/dist/parser.js:285:98)\nexit status 1" },
      fix: { do: "logs", container: "shop-worker" },
      todo: [{ text: "Read its log", why: "The reason is mostly in its last lines.", fix: { do: "logs", container: "shop-worker" } }],
    }),
    one(now, 38, "health", 50 * min, 0, "media-minio fails its health check", "4 times in a row: curl: (28) operation timed out after 5000 milliseconds.", {
      container: "media-minio",
      steps: [[50 * min, "Docker calls it unhealthy. The container itself still runs"], [50 * min, "ferrybox sends this alert"]],
      output: { title: "What the check said", text: "curl: (28) operation timed out after 5000 milliseconds" },
      fix: { do: "restart", container: "media-minio" },
      todo: [
        { text: "Restart media-minio", why: "It runs but fails its own check, so a restart may help. It is away for a few seconds.", fix: { do: "restart", container: "media-minio" } },
        { text: "Read its log", fix: { do: "logs", container: "media-minio" } },
      ],
    }),
    one(now, 35, "logs", 6 * hour, 0, "The log of shop-api is large", "It takes 1.9 GB, and has no size limit.", {
      container: "shop-api",
      steps: [[6 * hour, "The log is over 1 GB"], [6 * hour, "ferrybox sends this alert"]],
      fix: { do: "logs", container: "shop-api" },
      todo: [
        { text: "See what fills it", fix: { do: "logs", container: "shop-api" } },
        { text: "Give its log a size limit", why: "Docker sets this when it makes a container, so shop-api has to be made again. Its volumes stay.", fix: null, command: "docker run --log-opt max-size=50m --log-opt max-file=3 …" },
      ],
    }),
    one(now, 33, "oom", oom, 18 * min, "Docker ran out of memory", "The kernel ended 3 processes to free memory.", {
      tone: "bad", urgent: true, kernel: "read",
      steps: [
        [oom + 3 * hour, "analytics-clickhouse starts to grow"],
        [oom, "No memory left. The kernel ends 3 processes in 9 seconds"],
        [oom - 12_000, "shop-worker ends with exit code 1, possibly because of this", true],
        [oom - 14_000, "ferrybox sends this alert"],
        [oom - 18 * min, "5.2 GB free again. Over"],
      ],
      chart: line(now - oom, 180, 60, 8.8 * GB, 15.7 * GB, { level: 16 * GB }),
      killed: [
        { at: iso(now - oom), process: "mongod", pid: 48213, container: "test-mongo-1", memory: 1.6 * GB },
        { at: iso(now - oom + 8_000), process: "mongod", pid: 48377, container: "test-mongo-3", memory: 1.5 * GB, gone: true },
        { at: iso(now - oom + 9_000), process: "node", pid: 48401, container: "shop-web", memory: 640 * MB },
      ],
      growing: [{ container: "analytics-clickhouse", from: 1.4 * GB, to: 7.8 * GB, since: iso(now - oom - 3 * hour), until: iso(now - oom) }],
      possibly: [{ container: "shop-worker", at: iso(now - oom + 12_000), seconds: 3, exit: 1 }],
      todo: [limitClickhouse, ...limitOthers, { text: "Stop test containers when memory is low", why: "A rule can do it.", fix: { do: "rules" } }],
    }),
    one(now, 30, "connection", day + 2 * hour, 6 * min, "Docker could not be reached", "It did not answer for 6 minutes.", {
      tone: "bad", urgent: true,
      steps: [
        [day + 2 * hour, "Docker stops answering. ferrybox asks again every 5 seconds"],
        [day + 2 * hour - 30_000, "Still no answer, but Docker runs"],
        [day + 2 * hour - 30_000, "ferrybox sends this alert"],
        [day + 2 * hour - 6 * min, "Docker answers again. Over"],
      ],
      facts: [
        { label: "What broke", text: "Only the connection from this computer to Docker." },
        { label: "What was checked", text: "Docker answers on this computer: no, the socket is there, and nobody answers: connection refused. The virtual machine runs: yes, its process runs, 1 day. Docker answers inside the virtual machine: yes, asked over ssh." },
        { label: "What kept running", text: "All 12 containers that run now. They never stopped." },
        { label: "Gap in the history", text: "Nothing was measured in these 6 minutes, so charts show a hole there." },
      ],
      todo: [{ text: "Let ferrybox repair this by itself", why: "A rule can do it. It makes the connection again and restarts nothing.", fix: { do: "rules" } }],
    }),
    one(now, 27, "oom", vector, 34 * min, "analytics-vector hit its memory limit", "Its own limit of 256 MB. Docker as a whole had memory left.", {
      container: "analytics-vector", kernel: "read",
      steps: [
        [vector + 40 * min, "analytics-vector starts to grow"],
        [vector, "It reaches its limit of 256 MB. The kernel ends vector"],
        [vector - 3_000, "ferrybox sends this alert"],
        [vector - 12 * min, "It hits its limit again"],
        [vector - 34 * min, "It runs normally from here on. Over"],
      ],
      chart: line(now - vector, 180, 20, 150 * MB, 255 * MB, { container: "analytics-vector", level: 256 * MB }),
      killed: [{ at: iso(now - vector), process: "vector", pid: 9921, container: "analytics-vector", memory: 255 * MB }],
      facts: [{ label: "Limit", text: "256 MB" }],
      todo: [
        { text: "Raise its limit to 512 MB", why: "If it needs this much on a busy day. If it keeps growing after that, it leaks.", fix: { do: "limits", container: "analytics-vector" } },
        { text: "Read what it said before it ended", fix: { do: "logs", container: "analytics-vector" } },
      ],
    }),
    one(now, 22, "disk", 4 * day, 5 * hour, "Docker's disk was nearly full", "8.7 GB of 100 GB left. When it is full, containers fail to write.", {
      steps: [[4 * day, "Less than 10 GB left"], [4 * day - 2 * min, "ferrybox sends this alert"], [4 * day - 5 * hour, "29 GB free again. Over"]],
      todo: [{ text: "Free what nothing uses", why: "Old images, volumes and downloads often take the most.", fix: { do: "cleanup" } }],
    }),
    one(now, 19, "oom", 6 * day, 20 * min, "docs-search ran out of memory", "Docker says so. Whether it was its own limit or all of Docker's memory is not known.", {
      container: "docs-search", kernel: "unread",
      steps: [[6 * day, "Docker says that something in it was ended for memory"], [6 * day - 4_000, "ferrybox sends this alert"], [6 * day - 20 * min, "It runs normally from here on. Over"]],
      todo: [{ text: "Read what it said before it ended", fix: { do: "logs", container: "docs-search" } }],
    }),
    one(now, 12, "busy", 9 * day, 40 * min, "analytics-clickhouse was busy for long", "It uses 92% of all 6 cores. It has no limit.", {
      container: "analytics-clickhouse", told: false,
      steps: [[9 * day, "It uses more than 80% of its CPU"], [9 * day - 40 * min, "It uses less than 70% again. Over"]],
      chart: line(now - 9 * day + 40 * min, 100, 60, 480, 552, { metric: "cpu", container: "analytics-clickhouse", level: 600 }),
      todo: [
        { text: "Look at its log", why: "It may be stuck in a loop, or simply have much to do.", fix: { do: "logs", container: "analytics-clickhouse" } },
        { text: "Change its limits", why: "A lower CPU limit leaves more for the others, a higher one lets it finish sooner.", fix: { do: "limits", container: "analytics-clickhouse" } },
      ],
    }),
  ]
}

function many(now: number): AlertDetail[] {
  const kinds: [AlertKind, string, string][] = [
    ["crash-loop", "keeps restarting", "11 restarts in 10 minutes, exit code 137."],
    ["health", "fails its health check", "7 times in a row: connection refused."],
    ["busy", "is busy for long", "It uses 97% of its CPU limit of 1 core."],
  ]
  return Array.from({ length: 160 }, (_, i) => {
    const [kind, title, body] = kinds[i % 3]
    const name = `some-project-with-a-long-name-service-${i + 1}`
    const open = i < 40
    return one(now, 1000 - i, kind, (i + 1) * 17 * min, open ? 0 : 12 * min, `${name} ${title}`, body, { container: name, tone: kind === "crash-loop" ? "bad" : "warn", fix: open ? { do: "logs", container: name } : null })
  })
}

// broken is the one there is while Docker does not answer.
function broken(status: DockerStatus): AlertDetail {
  const now = Date.now()
  const ago = now - Date.parse(status.since)
  const fault = status.health === "fault"
  return one(now, 50, "connection", ago, 0, fault ? "Docker has stopped working" : "Docker can't be reached", fault ? "The virtual machine runs, but Docker in it does not answer." : "Only the connection broke. The containers still run.", {
    tone: "bad", urgent: true,
    steps: [
      [ago, "Docker stops answering. ferrybox asks again every 5 seconds"],
      [ago - 30_000, fault ? "Its virtual machine runs, but Docker inside it does not answer either" : "Still no answer, but Docker runs"],
      [ago - 30_000, "ferrybox sends this alert"],
    ],
    facts: [
      { label: "What broke", text: fault ? "Docker itself. To connect again will not help." : "Only the connection from this computer to Docker." },
      { label: "What still runs", text: fault ? "Nobody can tell until Docker answers." : "All containers. Programs on this computer can't reach them for now." },
      { label: "What was checked", text: status.evidence.map((e) => `${e.name}: ${e.detail.startsWith(e.ok ? "yes" : "no") ? "" : e.ok ? "yes, " : "no, "}${e.detail}.`).join(" ") },
    ],
    fix: fault ? null : { do: "repair" },
    todo: fault
      ? [
          { text: "See what Docker says inside its virtual machine", fix: null, command: "colima ssh -- systemctl status docker" },
          { text: "Start the virtual machine anew", why: "This stops every container.", fix: null, command: "colima restart" },
        ]
      : [{ text: "Repair the connection", why: "No container is restarted.", fix: { do: "repair" } }],
  })
}

let all = make()
let settings: AlertSettings = {
  kinds: { connection: true, "low-memory": true, oom: true, "crash-loop": true, health: true, disk: true, logs: true, busy: false, leftovers: true },
  quiet: { on: false, from: "22:00", to: "08:00", urgent: true },
  muted: [],
}

function make(): AlertDetail[] {
  return state === "none" ? [] : state === "many" ? many(Date.now()) : normal(Date.now())
}

function look(c: DockerCtx) {
  const ref = c.req.headers.get("referer")
  const want = c.url.searchParams.get("alerts") ?? (ref && URL.canParse(ref) ? new URL(ref).searchParams.get("alerts") : null)
  if (!want || want === state || !states.includes(want)) return
  state = want
  all = make()
}

// ---- the routes

const short = (a: AlertDetail): DockerAlert => ({ id: a.id, kind: a.kind, tone: a.tone, urgent: a.urgent, container: a.container, title: a.title, body: a.body, at: a.at, ended: a.ended, told: a.told, snoozed: a.snoozed, waiting: a.waiting, fix: a.fix })

// seen is an alert as it is now: a snooze ends by itself.
function seen(a: AlertDetail, health: DockerHealth): AlertDetail {
  const always = settings.muted.some((m) => m.kind === a.kind && m.container === a.container)
  const until = a.snoozed?.until && Date.parse(a.snoozed.until) > Date.now() ? { until: a.snoozed.until } : null
  return { ...a, snoozed: always ? { always } : until, waiting: (!a.ended && a.kind !== "connection" && health !== "healthy") || undefined }
}

function now(status: DockerStatus): AlertDetail[] {
  const off = status.health === "unreachable" || status.health === "fault"
  return [...(off ? [broken(status)] : []), ...all].map((a) => seen(a, status.health))
}

const clockLike = /^([01]\d|2[0-3]):[0-5]\d$/

// alertRoutesFor: status is how Docker is now, as the page asked for it.
export function alertRoutesFor(status: () => DockerStatus): DockerRoute[] {
  const routes: DockerRoute[] = [
    {
      method: "GET",
      pattern: "/v1/docker/alerts",
      handle: (c) => {
        const st = status()
        const list = now(st)
        const ended = list.filter((a) => a.ended).sort((a, b) => Date.parse(b.ended!) - Date.parse(a.ended!))
        return json(200, {
          health: st.health,
          open: list.filter((a) => !a.ended && !a.waiting).map(short),
          ended: ended.slice(0, Number(c.url.searchParams.get("ended") ?? 50)).map(short),
          ended_total: ended.length,
          waiting: list.filter((a) => a.waiting).length,
        } satisfies AlertList)
      },
    },
    { method: "GET", pattern: "/v1/docker/alerts/settings", handle: () => json(200, settings) },
    {
      method: "PUT",
      pattern: "/v1/docker/alerts/settings",
      handle: async (c) => {
        const q = await c.body<AlertSettings>()
        if (!clockLike.test(q.quiet.from) || !clockLike.test(q.quiet.to)) return fail(400, "bad_request", "Quiet hours are from and to a time like 22:00.")
        settings = { ...settings, ...q }
        return json(200, settings)
      },
    },
    {
      method: "GET",
      pattern: "/v1/docker/alerts/{id}",
      handle: (c) => {
        const a = now(status()).find((x) => String(x.id) === c.p.id)
        return a ? json(200, a) : fail(404, "not_found", "There is no alert with this number. ferrybox keeps them for a year.")
      },
    },
    {
      method: "POST",
      pattern: "/v1/docker/alerts/{id}/snooze",
      handle: async (c) => {
        const a = all.find((x) => String(x.id) === c.p.id)
        if (!a) return fail(404, "not_found", "There is no alert with this number. ferrybox keeps them for a year.")
        if (a.ended) return fail(409, "over", "This alert is over.")
        const how = (await c.body<{ for: string }>()).for
        const eight = new Date()
        eight.setDate(eight.getDate() + 1)
        if (how === "always") settings = { ...settings, muted: [...settings.muted, { kind: a.kind, container: a.container! }] }
        else a.snoozed = { until: iso(how === "tomorrow" ? eight.setHours(8, 0, 0, 0) : Date.now() + hour) }
        return json(200, short(seen(a, status().health)))
      },
    },
    {
      method: "POST",
      pattern: "/v1/docker/alerts/{id}/wake",
      handle: (c) => {
        const a = all.find((x) => String(x.id) === c.p.id)
        if (!a) return fail(404, "not_found", "There is no alert with this number. ferrybox keeps them for a year.")
        a.snoozed = null
        settings = { ...settings, muted: settings.muted.filter((m) => m.kind !== a.kind || m.container !== a.container) }
        return json(200, short(seen(a, status().health)))
      },
    },
  ]
  return routes.map((r) => ({
    ...r,
    handle: async (c) => {
      look(c)
      if (state === "slow") await new Promise((done) => setTimeout(done, 60_000))
      if (state === "failed") return fail(500, "failed", "The alerts could not be read or saved.")
      return r.handle(c)
    },
  }))
}
