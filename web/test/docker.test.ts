import { describe, expect, test } from "bun:test"

import { blocked, countUp, dockerChanged, drawn, filters, gapOf, GB, groupsOf, homeOf, live, looksOf, matches, MB, memFor, needsLook, neededBy, statesKnown, suggestMemory, troubleOf, viewOf, waves, whyOf, withActed, type DockerView } from "../src/lib/docker"
import { dockerKeys, type Container, type ContainerList, type DockerStatus, type Series } from "../src/lib/docker-api"
import { cameBack, lostPort } from "../src/lib/docker-repair"
import { ApiError } from "../src/lib/api"
import { failureOf, refusal, runFailure } from "../src/lib/docker-run"
import type { Run } from "../src/lib/docker-api"
import { thisComputer } from "../src/lib/platform"

const box = (name: string, x: Partial<Container> = {}): Container => ({
  id: name, name, image: "some/image:1", state: "running", since: "2026-12-26T08:00:00Z", restarts: 0, restart: "no", ports: [], depends_on: [],
  usage: x.state === "stopped" || x.state === "restarting" ? null : { at: "2026-12-26T10:00:00Z", cpu: 1, memory: 100 * MB, net_in: 0, net_out: 0, disk_read: 0, disk_write: 0 },
  mem_peak: 0, written: 0, ...x,
})
const machine = { cpus: 6, cpu: 14, memory: 16 * GB, memory_used: 8 * GB, disk: 100 * GB, disk_used: 50 * GB, arch: "arm64" }
const status = (x: Partial<DockerStatus> = {}): DockerStatus => ({ health: "healthy", since: "2026-12-26T09:00:00Z", evidence: [], socket: "", provider: "colima", machine, at: "2026-12-26T10:00:00Z", ...x })
const list = (containers: Container[], at = "2026-12-26T10:00:00Z"): ContainerList => ({ health: "healthy", at, containers })
const view = (s: Partial<DockerStatus> = {}, containers: Container[] = [], at?: string): DockerView => viewOf(status(s), list(containers, at))

const some = [box("web", { state: "unhealthy" }), box("db"), box("worker", { state: "restarting", restarts: 9 }), box("old", { state: "stopped", exit: 3 }), box("held", { state: "paused" })]

describe("which containers run", () => {
  test("running and unhealthy do; restarting, paused and stopped do not", () => {
    expect(countUp(some)).toBe(2)
  })
  test("the list's filter counts the same as the overview", () => {
    expect(some.filter(filters.find((f) => f.id === "running")!.has)).toHaveLength(countUp(some))
  })
})

describe("what needs a look", () => {
  test("restarting, unhealthy, near its limit and a large log", () => {
    const v = view({}, [
      ...some,
      box("near", { mem_limit: 110 * MB }),
      box("far", { mem_limit: 200 * MB }),
      box("loud", { log_size: 600 * MB }),
      box("quiet", { log_size: 100 * MB }),
    ])
    expect(looksOf(v).map((l) => l.id)).toEqual(["restarting:worker", "unhealthy:web", "memory:near", "log:loud"])
    expect(looksOf(v)[0]).toMatchObject({ tone: "bad", href: "/docker/containers/worker?tab=logs", body: "It ended and started again 9 times" })
  })
  test("Docker's disk, from 85% on", () => {
    const full = (disk_used: number) => looksOf(view({ machine: { ...machine, disk_used } })).map((l) => [l.id, l.tone])
    expect([full(84 * GB), full(85 * GB), full(95 * GB)]).toEqual([[], [["disk", "warn"]], [["disk", "bad"]]])
  })
  test("nobody knows while Docker does not answer", () => {
    expect(looksOf(view({ health: "unreachable" }, some))).toEqual([])
  })
  test("one that failed says its exit code, one that was stopped does not", () => {
    expect([whyOf(some[3]), whyOf(box("x", { state: "stopped", exit: 137 })), whyOf(box("x", { state: "stopped" }))]).toEqual(["It ended with exit code 3", "", ""])
  })
})

describe("while Docker does not answer", () => {
  const now = Date.parse("2026-12-26T10:00:05Z")
  test("a list from inside the virtual machine is true, an older one is not", () => {
    const broke = { health: "unreachable", since: "2026-12-26T09:58:00Z" } as const
    expect(statesKnown(view(broke, some, "2026-12-26T09:59:30Z"))).toBe(true)
    expect(statesKnown(view(broke, some, "2026-12-26T09:57:30Z"))).toBe(false)
    expect(statesKnown(view({ health: "fault" }, some))).toBe(false)
    expect(statesKnown(view({ health: "stopped" }, some))).toBe(true)
  })
  test("it says what happened and why nothing can be done", () => {
    const v = view({ health: "unreachable", since: "2026-12-26T09:58:00Z" }, some)
    expect(live(v)).toBe(false)
    expect(blocked(v)).toBe("Actions wait until Docker answers again.")
    expect(troubleOf(v, now)).toMatchObject({ tone: "bad", title: "Docker can't be reached" })
    expect(troubleOf(v, now)!.body).toContain(`Only the connection from ${thisComputer} to Docker broke`)
    expect(troubleOf(v, now)!.body).toContain("What you see here is from ")
    expect(blocked(view({ health: "stopped" }))).toBe("Docker is turned off.")
    expect(blocked(view({ health: "stopped", evidence: [{ name: "The virtual machine runs", ok: true, detail: "" }] }))).toBe("Docker is starting.")
  })
  test("nothing is wrong when it answers, or was not asked yet", () => {
    expect(troubleOf(view())).toBeUndefined()
    expect(viewOf(undefined, undefined)).toMatchObject({ loading: true, containers: [] })
    expect(viewOf(status({ health: "checking" }), list([]))).toMatchObject({ loading: true })
    // Docker answers, and its first list is still being read.
    expect(viewOf(status({ health: "healthy" }), { ...list([]), health: "checking" })).toMatchObject({ loading: true })
    expect(viewOf(status(), list([], "0001-01-01T00:00:00Z")).at).toBeUndefined()
  })
})

describe("the list", () => {
  test("groups by project, trouble first, then tests and the rest", () => {
    const all = [box("a-ok", { project: "a" }), box("solo"), box("t", { temporary: true, project: "a" }), box("b-bad", { project: "b", state: "restarting" }), box("b-ok", { project: "b" }), box("b-off", { project: "b", state: "stopped" })]
    const g = groupsOf(all, all)
    expect(g.map((x) => [x.name, x.rows.map((c) => c.name)])).toEqual([
      ["b", ["b-bad", "b-ok", "b-off"]],
      ["a", ["a-ok"]],
      ["Test containers", ["t"]],
      ["Without a project", ["solo"]],
    ])
    const only = groupsOf(all, all.filter(needsLook))
    expect(only.map((x) => [x.name, x.rows.length, x.all.length])).toEqual([["b", 1, 3]])
  })
  test("is searched by name, project, image and port", () => {
    const c = box("web", { project: "shop", ports: [{ host: 3000, container: 80, protocol: "tcp" }, { container: 9999, protocol: "tcp" }] })
    expect(["WEB", "shop", "some/image", "3000", " "].every((q) => matches(c, q))).toBe(true)
    expect(matches(c, "9999")).toBe(false)
  })
  test("what others need starts first", () => {
    const all = [box("web", { depends_on: ["api"] }), box("api", { depends_on: ["db", "elsewhere"] }), box("db"), box("x", { depends_on: ["y"] }), box("y", { depends_on: ["x"] })]
    expect(waves(all).map((w) => w.map((c) => c.name))).toEqual([["db"], ["api"], ["web"], ["x", "y"]])
    expect(neededBy(all, ["db"]).map((c) => c.name)).toEqual(["api"])
  })
})

describe("history", () => {
  const s = (memory: (number | null)[], x: Partial<Series> = {}): Series => ({ from: "2026-12-26T10:00:00Z", step: 60, cpu: memory, memory, ...x })
  const from = Date.parse("2026-12-26T10:00:00Z")
  test("keeps its gaps, but not the step that is still going on", () => {
    expect(drawn(s([1, null, 3, null]), "memory")).toEqual({ values: [1, null, 3], from, to: from + 120_000 })
    expect(drawn(s([1, null, null]), "memory").values).toEqual([1, null])
    expect(drawn(s([1, 2]), "cpu").to).toBe(from + 60_000)
  })
  test("a gap says if it did not run, or nobody measured", () => {
    const m = s([5, 5, null, 5])
    expect(gapOf(from + 61_000, m)).toBe("It did not run")
    expect(gapOf(from + 121_000, m)).toBe("Not measured")
    expect(gapOf(from, undefined)).toBe("Not measured")
  })
})

describe("limits", () => {
  test("a suggestion is a quarter over the most it used, on a round step", () => {
    expect([memFor(90 * MB), memFor(500 * MB), memFor(5.6 * GB)]).toEqual([128 * MB, 768 * MB, 7 * GB])
    expect(suggestMemory(box("x", { mem_peak: 15 * GB }), machine)).toBe(16 * GB)
    expect(suggestMemory(box("x", { usage: null }), machine)).toBeUndefined()
  })
  test("an action's answer is shown before the list has it", () => {
    const c = box("x", { mem_limit: GB })
    const a = { id: "x", name: "x", image: "", state: "stopped", since: "2026-12-26T10:01:00Z", exit: 0, restarts: 0, restart: "no", mem_limit: 0, cpu_limit: 2 } as const
    expect(withActed(c, a)).toMatchObject({ state: "stopped", usage: null, exit: 0, mem_limit: undefined, cpu_limit: 2 })
    expect(withActed(box("other"), a)).toEqual(box("other"))
  })
  test("only what an action changes is asked again", () => {
    expect([dockerKeys.status, dockerKeys.containers, dockerKeys.container("a b"), dockerKeys.history("1h"), dockerKeys.history("1h", "a"), dockerKeys.images].map(dockerChanged)).toEqual([true, true, true, false, false, false])
  })
})

test("the home folder is read from ferrybox's own paths", () => {
  expect(homeOf([undefined, "/var/run/docker.sock", "/Users/me/.colima/default/docker.sock"])).toBe("/Users/me")
  expect(homeOf(["/var/run/docker.sock"])).toBeUndefined()
})

describe("a repair", () => {
  test("says what came back", () => {
    expect(cameBack({ new_connection: true, sockets: ["s"], ports: ["127.0.0.1:3000", "[::1]:3000", "0.0.0.0:8080"], lost: [] })).toBe("Ports 3000 and 8080 work again. No container was restarted.")
    expect(cameBack({ new_connection: true, sockets: ["s"], ports: [], lost: [] })).toBe("No container was restarted.")
  })
  test("says which port did not, and why", () => {
    expect(lostPort("127.0.0.1:3001: address already in use")).toEqual({ port: "3001", why: "Address already in use" })
    expect(lostPort("something else")).toEqual({ port: "", why: "Something else" })
  })
})

describe("why it does not run", () => {
  const fix = (code: string | undefined, x: object = {}) => failureOf({ error: "why it is", code, ...x }, "db", "postgres:99")
  test("each code leads to where it can be put right", () => {
    const codes = ["port_taken", "name_taken", "image_unknown", "image_login", "image_arch", "image_rate", "image_offline", "folder_unseen", "no_folder", "refused", "no_network", "no_command", "locked", "unavailable", undefined]
    expect(codes.map((c) => fix(c).fix)).toEqual(["ports", "name", "image", "image", "image", "again", "again", "storage", "storage", "storage", "network", "command", "locked", "again", "again"])
  })
  test("a taken port comes with a free one", () => {
    expect(fix("port_taken", { port: 5432, free_port: 5433 })).toMatchObject({ title: "Port 5432 is taken", body: "Why it is. The container was not started.", port: 5432, free: 5433 })
    // One that was taken meanwhile is not named.
    expect(fix("port_taken", { free_port: 0 })).toMatchObject({ title: "A port is taken", free: undefined })
  })
  const run = (x: Partial<Run>): Run => ({ id: "1", state: "running", image: "i", name: "n", container: "c", ports: [], pull: null, started: "", ended: null, cancellable: false, exit: null, log: [], notes: [], ...x })
  test("a run that goes on, works or was cancelled has no failure", () => {
    expect((["pulling", "watching", "running", "cancelled"] as const).map((state) => runFailure(run({ state })))).toEqual([undefined, undefined, undefined, undefined])
  })
  test("one that ended has its exit code and its log", () => {
    const log = [{ stream: "stderr" as const, text: "no" }]
    expect(runFailure(run({ state: "ended", exit: 1, code: "ended", error: "It ended at once, with exit code 1.", log }))).toMatchObject({ fix: "ended", title: "n ended at once", body: "Exit code 1.", log })
    // Its command was done: no code, no error.
    expect(runFailure(run({ state: "ended", exit: 0 }))).toMatchObject({ fix: "ended", body: "Exit code 0: its command was done." })
    // Somebody removed it: there is nothing to keep or open.
    expect(runFailure(run({ state: "ended", code: "gone", error: "it was removed" }))).toMatchObject({ fix: "again" })
  })
  test("the daemon's body is kept beside its text", () => {
    expect(refusal(new ApiError(409, "taken", { error: "taken", code: "port_taken", port: 1, free_port: 2 }))).toEqual({ error: "taken", code: "port_taken", port: 1, free_port: 2 })
    expect(refusal(new Error("no answer"))).toEqual({ error: "no answer" })
  })
})
