import { describe, expect, test } from "bun:test"

import { itemLink } from "@/lib/activity"
import { routeFor } from "@/lib/nav"
import { needsFrom } from "@/lib/needs"
import {
  canPause,
  canResume,
  connectionNameFor,
  connectionNameProblem,
  defaultLate,
  formOf,
  jobFlags,
  knownRunTitle,
  lateProblem,
  loginProblem,
  mergeRunLog,
  needsALook,
  nextText,
  noLogin,
  parseSize,
  pausedAlerts,
  pathProblem,
  program,
  pullCommandItems,
  pullCommands,
  pullJobPath,
  pullKeys,
  runData,
  runPath,
  runProblem,
  runsPage,
  scheduleData,
  shellWord,
  sizeFlag,
  sizeProblem,
  sizeText,
  sourceProblem,
  spanText,
  targetProblem,
  timingProblem,
  timingText,
  type PullApp,
  type PullJob,
  type Run,
  type Schedule,
  withKind,
} from "@/lib/pulls"
import { QueryCache } from "@/lib/query"
import { changeInvalidations } from "@/lib/query-events"

const run = (over: Partial<Run> = {}): Run => ({
  id: 7,
  tenant: "shop",
  job: "data",
  trigger: "schedule",
  attempt: 1,
  state: "done",
  mode: "client",
  started: "2026-12-23T03:00:00Z",
  files: 1,
  bytes: 1,
  stored: 1,
  drained: 0,
  warnings: 0,
  ...over,
})
const schedule = (over: Partial<Schedule> = {}): Schedule => ({
  tenant: "shop",
  job: "data",
  kind: "daily",
  at: "03:00",
  alertAfter: 0,
  paused: false,
  state: "waiting",
  alertAfterSeconds: 172_800,
  late: false,
  failing: false,
  ...over,
})

describe("commands to copy", () => {
  test("a word is quoted unless it is plain", () => {
    expect(["shop", "/srv/a-b_c.d", "a=/x", "PG@1:2"].map(shellWord)).toEqual(["shop", "/srv/a-b_c.d", "a=/x", "PG@1:2"])
    expect(shellWord("")).toBe("''")
    expect(shellWord("~/x")).toBe("'~/x'")
    expect(shellWord("=ls")).toBe("'=ls'") // zsh expands it
    expect(shellWord("it's $(x) `y`")).toBe("'it'\\''s $(x) `y`'")
    expect(shellWord("a\nb")).toBe("'a\nb'")
  })

  test("a development build has its own name", () => {
    const cache = new QueryCache()
    expect(program(cache)).toBe("ferrybox")
    cache.set("/v1/status", { namespace: "ferrybox-dev" })
    expect(program(cache)).toBe("ferrybox-dev")
    cache.set("/v1/status", { namespace: "x; rm -rf" })
    expect(program(cache)).toBe("ferrybox")
  })

  test("looking at what runs on a host quotes for its shell too", () => {
    expect(pullCommands.look("web-1", "docker")).toBe("ssh web-1 'docker ps --format '\\''{{.Names}}'\\'''")
    expect(pullCommands.look("", "docker")).toBe("docker ps --format '{{.Names}}'")
    expect(pullCommands.look("web-1", "host")).toBeUndefined()
  })

  test("a port has no leading zeros, which would make it octal", () => {
    const form = { app: "shop", job: "data", sources: [{ kind: "postgres" as const, name: "main", what: "shop" }], login: { ...noLogin, port: "05432" }, maxSize: "" }
    expect(pullCommands.setJob(form)).toBe("ferrybox sync jobs add shop/data -postgres main=shop -port 5432")
    expect(pullCommands.setJob({ ...form, login: noLogin })).not.toContain("-port")
  })

  test("a job goes into the form and back to the same command", () => {
    const job: PullJob = {
      job: "data",
      created: "",
      maxBytes: 200 * 1024 ** 3,
      sources: [
        { kind: "folder", name: "files", path: "/srv/x y" },
        { kind: "postgres", name: "main", database: "shop", container: "db", passwordEnv: "PGPASSWORD" },
      ],
    }
    const form = formOf("shop", job)
    expect(pullCommands.setJob(form)).toBe("ferrybox sync jobs add shop/data -folder 'files=/srv/x y' -postgres main=shop -container db -password-env PGPASSWORD -max-size 200G")
    const two = { ...job, sources: [...job.sources, { kind: "mysql" as const, name: "old", database: "old" }] }
    // Each with its own login.
    expect(pullCommands.setJob(formOf("shop", two))).toBe(
      "ferrybox sync jobs add shop/data -folder 'files=/srv/x y' -postgres main=shop -mysql old=old -for main -container db -password-env PGPASSWORD -max-size 200G"
    )
    // One login, and options that only one database takes.
    const own: PullJob = {
      ...job,
      sources: [
        { kind: "mysql", name: "old", database: "old", container: "db", tool: "mariadb-dump" },
        { kind: "mongodb", name: "docs", container: "db", uriEnv: "URI", oplog: true },
      ],
    }
    expect(formOf("shop", own).login.container).toBe("db")
    expect(pullCommands.setJob(formOf("shop", own))).toBe(
      "ferrybox sync jobs add shop/data -mysql old=old -mongodb docs -container db -for old -tool mariadb-dump -for docs -uri-env URI -oplog -max-size 200G"
    )
  })

  test("another kind of source keeps nothing of the old one", () => {
    const form = formOf("shop", {
      job: "data",
      created: "",
      maxBytes: 200 * 1024 ** 3,
      sources: [
        { kind: "postgres", name: "main", database: "shop", host: "db1", user: "shop", passwordEnv: "PW" },
        { kind: "mysql", name: "old", database: "old", host: "db2", user: "root", passwordEnv: "OLD_PW", tool: "mariadb-dump" },
      ],
    })
    expect(form.sources[1].own?.host).toBe("db2")
    const sources = withKind(form.sources, 1, "postgres")
    expect(sources).toEqual([form.sources[0], { kind: "postgres", name: "postgres", what: "" }])
    sources[1].what = "new"
    expect(pullCommands.setJob({ ...form, sources })).toBe(
      "ferrybox sync jobs add shop/data -postgres main=shop -postgres postgres=new -for main -host db1 -user shop -password-env PW -max-size 200G"
    )
    // Its name is free again, those of the others are not.
    expect(withKind(withKind(form.sources, 0, "folder"), 1, "folder").map((x) => x.name)).toEqual(["files", "files-2"])
  })
})

describe("what the forms check", () => {
  test("names, paths and targets", () => {
    expect(connectionNameProblem("vps", ["vps"])).toContain("already")
    expect(connectionNameProblem("web-1")).toBeUndefined()
    expect(connectionNameFor("Web.Prod (EU)")).toBe("web-prod-eu")
    expect(connectionNameFor("ü")).toBe("server")
    expect(["/srv", "~/x"].map(pathProblem)).toEqual([undefined, undefined])
    expect(pathProblem("srv")).not.toBeUndefined()
    expect(pathProblem("/a\nb")).not.toBeUndefined()
    expect(targetProblem("docker", "a;b")).not.toBeUndefined()
    expect(targetProblem("host", "")).toBeUndefined()
  })

  test("a password or connection string never gets into a command", () => {
    expect(sourceProblem({ kind: "postgres", name: "main", what: "postgres://u:p@h/db" })).not.toBeUndefined()
    expect(sourceProblem({ kind: "mysql", name: "main", what: "db password=x" })).toContain("connection string")
    expect(loginProblem({ ...noLogin, passwordEnv: "hunter2!" })).toContain("never the password")
    expect(loginProblem({ ...noLogin, port: "70000" })).not.toBeUndefined()
    for (const user of ["backup:s3cret@tcp(10.0.0.5:3306)", "backup:s3cret", "backup@db"]) expect(loginProblem({ ...noLogin, user })).toContain("plain name")
    expect(loginProblem({ ...noLogin, host: "backup:s3cret@10.0.0.5" })).toContain("plain name")
    expect(loginProblem({ ...noLogin, host: "fd00::5", user: "backup" })).toBeUndefined()
    expect(loginProblem({ ...noLogin, passwordEnv: "PGPASSWORD", port: "5432" })).toBeUndefined()
  })

  test("two sources need two names", () => {
    expect(sourceProblem({ kind: "folder", name: "a", what: "/x" }, ["a", "a"])).toContain("Two sources")
  })

  test("sizes", () => {
    expect([sizeProblem(""), sizeProblem("200g"), sizeProblem("0G") !== undefined, sizeProblem("lots") !== undefined]).toEqual([undefined, undefined, true, true])
    for (const s of ["500M", "200G", "1T"]) expect(sizeFlag(parseSize(s))).toBe(s)
    expect(sizeFlag(parseSize(""))).toBe("")
    expect(sizeText(parseSize(""))).toBe("50 GiB")
  })

  test("times and the late alert", () => {
    expect(timingProblem({ kind: "daily", at: "24:00", alertAfter: 0 })).not.toBeUndefined()
    expect(timingProblem({ kind: "hours", hours: 169, alertAfter: 0 })).not.toBeUndefined()
    expect(timingProblem({ kind: "weekly", at: "03:00", weekday: "sun", alertAfter: 0 })).toBeUndefined()
    expect(lateProblem({ kind: "daily", at: "03:00", alertAfter: 24 * 3600 })).toContain("25 hours")
    expect(defaultLate({ kind: "weekly", alertAfter: 0 })).toBe(8 * 86_400)
    expect(timingText({ kind: "hours", hours: 1, alertAfter: 0 })).toBe("Every hour")
    expect(timingText({ kind: "weekly", at: "03:00", weekday: "sun", alertAfter: 0 })).toBe("Sundays at 03:00")
    expect([spanText(172_800), spanText(3600 * 25)]).toEqual(["2 days", "25 hours"])
  })
})

describe("states", () => {
  test("a job's flags", () => {
    const flags = (r?: Partial<Run>, s?: Partial<Schedule>) => jobFlags({ lastRun: r && run(r), schedule: s && schedule(s) }).join()
    expect(flags()).toBe("never")
    expect(flags({})).toBe("ok")
    expect(flags({ state: "running" }, { state: "running" })).toBe("running")
    expect(flags({ state: "running", waiting: true })).toBe("waiting-for-you")
    expect(flags(undefined, { state: "queued" })).toBe("queued,never")
    expect(flags({ state: "failed" }, { state: "retrying" })).toBe("retrying")
    expect(flags({ state: "failed" }, { failing: true, late: true })).toBe("failing,late")
    expect(flags({ state: "interrupted" })).toBe("failed")
    expect(flags({}, { state: "paused" })).toBe("paused")
    expect(flags({}, { state: "disabled" })).toBe("disabled")
    expect(flags({ state: "cancelled" })).toBe("cancelled")
  })

  test("why a run failed, and what comes next", () => {
    expect(runProblem(run({ state: "failed", code: "unreachable" }))).toBe("The server could not be reached")
    expect(runProblem(run({ state: "failed", code: "new_one" }))).toBe("The backup failed")
    expect(runProblem(run({ state: "cancelled", code: "x" }))).toBeUndefined()
    const now = Date.parse("2026-12-23T00:00:00Z")
    expect(nextText(schedule({ next: "2026-12-23T03:00:00Z" }), now)).toBe("Next in 3 h")
    expect(nextText(schedule({ state: "retrying", attempt: 3, retryAt: "2026-12-23T00:10:00Z" }), now)).toBe("Try 3 of 5 in 10 min")
  })

  test("a failing or late job is one need", () => {
    const now = Date.parse("2026-12-23T00:00:00Z")
    const needs = needsFrom({
      schedules: [
        schedule(),
        schedule({ job: "a", late: true, failing: true }),
        schedule({ job: "b", late: true, lastGood: "2026-12-19T00:00:00Z" }),
      ],
      now,
    })
    expect(needs.map((n) => [n.level, n.title, n.href])).toEqual([
      ["error", "Backups of shop/a fail", "/sync/apps/shop"],
      ["warning", "The backup of shop/b is late", "/sync/apps/shop"],
    ])
    expect(needs[1].description).toContain("not be older than 2 days")
  })

  test("a paused job, or one of a disabled app, is no trouble", () => {
    for (const s of [schedule({ state: "disabled", late: true, failing: true }), schedule({ state: "paused", paused: true, late: true, failing: true }), schedule({ state: "running", paused: true, failing: true })]) {
      expect(needsFrom({ schedules: [s] })).toEqual([])
      expect(needsALook({ schedule: s, lastRun: run({ state: "failed" }) })).toBe(false)
      expect(jobFlags({ schedule: s, lastRun: run() }).filter((f) => f === "late" || f === "failing")).toEqual([])
    }
    expect(needsALook({ schedule: schedule({ failing: true }) })).toBe(true)
    expect(needsALook({ lastRun: run({ state: "failed" }) })).toBe(true)
    expect(needsALook({ lastRun: run({ state: "failed" }) }, true)).toBe(false)
    expect(needsALook({ lastRun: run() })).toBe(false)
  })

  test("a paused job without times can be resumed", () => {
    expect(canResume(schedule({ kind: "none", at: undefined, state: "paused", paused: true }))).toBe(true)
    expect(canResume(schedule())).toBe(false)
    expect([canPause(schedule()), canPause(schedule({ kind: "none", state: "none" })), canPause(schedule({ paused: true }))]).toEqual([true, false, false])
  })

  test("a paused job that its app sends is resumed on the app's page", () => {
    const paused = [schedule({ paused: true }), schedule({ job: "own", kind: "none", paused: true }), schedule({ job: "on" }), schedule({ tenant: "other", paused: true })]
    const pulls: PullApp[] = [{ tenant: "shop", connection: "vps", host: "", runtime: "host", created: "", jobs: [{ job: "data", sources: [], maxBytes: 1, created: "" }] }]
    expect(pausedAlerts(paused, pulls, "shop").map((s) => s.job)).toEqual(["own"])
    expect(pausedAlerts(paused, [], "shop").map((s) => s.job)).toEqual(["data", "own"])
    expect(pausedAlerts(paused, undefined, "shop")).toEqual([])
  })

  test("Older is there only when older runs are", () => {
    const list = (n: number) => Array.from({ length: n }, (_, i) => run({ id: 100 - i }))
    expect(pullKeys.runs()).toBe("/v1/sync/runs?limit=51")
    expect(runsPage(list(50)).before).toBeUndefined()
    const page = runsPage(list(51))
    expect([page.runs.length, page.before]).toEqual([50, "51"])
    expect(runsPage([])).toEqual({ runs: [], before: undefined })
  })

  test("a log grows, and a line never comes twice", () => {
    const line = (id: number) => ({ id, at: "", text: String(id) })
    const log = mergeRunLog({ run: run({ state: "running" }), lines: [line(1), line(2)] }, { run: run(), lines: [line(2), line(3)] })
    expect(log.lines.map((l) => l.id)).toEqual([1, 2, 3])
    expect(log.run.state).toBe("done")
  })
})

describe("pages and events", () => {
  test("a run and a connection have a page", () => {
    expect(routeFor("/sync/runs/7")?.params).toEqual({ id: "7" })
    expect(routeFor("/sync/connections/vps")?.params).toEqual({ name: "vps" })
    expect(pullJobPath("shop", "data")).toBe("/sync/runs?app=shop&job=data")
    const cache = new QueryCache()
    expect(knownRunTitle("7", cache)).toBe("Run 7")
    cache.set(pullKeys.log("7"), { run: run(), lines: [] })
    expect(knownRunTitle("7", cache)).toBe("shop/data #7")
  })

  test("an activity item of a run opens it", () => {
    const item = { id: "sync-pull:7", kind: "sync-pull", title: "", state: "done", started: "" } as unknown as Parameters<typeof itemLink>[0]
    expect(itemLink(item)).toBe(runPath(7))
  })

  test("change events reach the runs and schedules", () => {
    expect(changeInvalidations({ kind: "sync.runs" })).toEqual(runData)
    expect(changeInvalidations({ kind: "sync.schedules" })).toEqual(scheduleData)
  })

  test("the command box finds connections and pulled jobs", () => {
    const cache = new QueryCache()
    cache.set(pullKeys.connections, { connections: [{ name: "vps", host: "", created: "", apps: 1 }] })
    cache.set(pullKeys.pulls, { apps: [{ tenant: "shop", connection: "vps", host: "", runtime: "host", created: "", jobs: [{ job: "data", sources: [], maxBytes: 1, created: "" }] }] })
    expect(pullCommandItems(cache).map((i) => i.href)).toEqual(["/sync/connections?new=connection", "/sync/runs", "/sync/connections/vps", "/sync/runs?app=shop&job=data"])
  })
})
