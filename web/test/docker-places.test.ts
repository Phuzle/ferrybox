import { afterEach, describe, expect, test } from "bun:test"

import { ApiError, type HostStatus } from "../src/lib/api"
import { groupsOf, GB, imageParts, isFinished, isOff, killedOften, looksOf, MB, runningText, tally, troubleOf, viewOf, wordOf } from "../src/lib/docker"
import { alertKeys, alertPath, fixLink, kindsAt, withAlerts, withKills, type AlertList, type DockerAlert } from "../src/lib/docker-alerts"
import { containerPath, dockerKeys, placeAt, type Container, type DockerHealth, type DockerStatus } from "../src/lib/docker-api"
import { cleanupChanged, cleanupKeys } from "../src/lib/docker-cleanup"
import { atPlace, dockerLink, hasPage, lastPlace, linkPlace, onPlace, pageAt, placeIn, placeName, placeOf, rememberPlace, switched } from "../src/lib/docker-place"
import { addFailure, addPath, countText, findPlaces, hostsToAdd, placeCommands, placeLine, placesKey, placeState, sortPlaces, unknownPlace, type PlaceInfo } from "../src/lib/docker-places"
import { ruleKeys, rulePath } from "../src/lib/docker-rules"
import { thisComputer } from "../src/lib/platform"
import { QueryCache } from "../src/lib/query"

const now = Date.parse("2026-12-26T10:00:00Z")

function memory(first?: string) {
  let v: string | null = first ?? null
  return { getItem: () => v, setItem: (_: string, x: string) => void (v = x), removeItem: () => void (v = null) }
}

const real = Object.getOwnPropertyDescriptor(globalThis, "window")
const visit = (path: string) => {
  const u = new URL(path, "http://x")
  Object.defineProperty(globalThis, "window", { configurable: true, writable: true, value: { location: { pathname: u.pathname, search: u.search } } })
}
afterEach(() => {
  if (real) Object.defineProperty(globalThis, "window", real)
  else Reflect.deleteProperty(globalThis, "window")
})

describe("the place in an address", () => {
  test("it goes in and comes out, with what else is there", () => {
    expect(atPlace("shop", "/docker/containers")).toBe("/docker/containers?at=shop")
    expect(atPlace("shop", "/docker/containers?state=running")).toBe("/docker/containers?state=running&at=shop")
    expect(atPlace("", "/docker/containers?at=shop&sort=memory")).toBe("/docker/containers?sort=memory")
    expect(atPlace("", "/docker/containers")).toBe("/docker/containers")
    for (const at of ["", "shop", "a b", "x&at=y", "50%"]) expect(placeOf(atPlace(at, "/v1/docker?range=1h"))).toBe(at)
  })

  test("only Docker's pages have one, and Colima is only here", () => {
    expect(placeIn("/docker/rules/4", "?at=shop")).toBe("shop")
    expect(placeIn(alertPath(4, "shop"), "")).toBe("shop")
    expect(placeIn(alertPath(4), "")).toBe("")
    expect(placeIn("/alerts/probe%3Ashop%3Adisk", "")).toBeUndefined()
    expect(placeIn("/docker", "")).toBe("")
    expect(placeIn("/docker/colima", "?at=shop")).toBe("")
    expect(placeIn("/ssh/hosts", "?at=shop")).toBeUndefined()
    expect(placeIn("/dockers", "?at=shop")).toBeUndefined()
  })

  test("going elsewhere keeps the list and its filter, not one place's container", () => {
    expect(switched("/docker/containers", "?at=shop&state=running&q=web", "far")).toBe("/docker/containers?state=running&at=far")
    expect(switched("/docker/containers/web", "?at=shop&tab=logs", "far")).toBe("/docker/containers?at=far")
    expect(switched("/docker/rules/4", "?at=shop", "")).toBe("/docker/rules")
    expect(switched("/docker/colima", "", "shop")).toBe("/docker/overview?at=shop")
    expect(switched("/keys", "?state=x", "shop")).toBe("/docker/overview?at=shop")
    expect(switched("/docker/overview", "?new=server&host=x", "shop")).toBe("/docker/overview?at=shop")
  })

  test("the side panel's links go to the place looked at, else to the last one", () => {
    expect(linkPlace("/docker/rules", "?at=shop", "far")).toBe("shop")
    expect(linkPlace("/docker/rules", "", "far")).toBe("")
    expect(linkPlace("/keys", "", "far")).toBe("far")
    expect(dockerLink("/docker/rules", "shop")).toBe("/docker/rules?at=shop")
    expect(dockerLink("/docker/colima", "shop")).toBe("/docker/colima")
    expect(dockerLink("/ssh/hosts", "shop")).toBe("/ssh/hosts")
    expect([hasPage("/docker/colima", ""), hasPage("/docker/colima", "shop"), hasPage("/docker/rules", "shop")]).toEqual([true, false, true])
  })

  test("the last place is remembered, and storage may be off", () => {
    const store = memory()
    expect(lastPlace(store)).toBe("")
    rememberPlace("shop", store)
    expect(lastPlace(store)).toBe("shop")
    rememberPlace("", store)
    expect(lastPlace(store)).toBe("")
    const off = { getItem: () => { throw new Error("off") }, setItem: () => { throw new Error("off") }, removeItem: () => { throw new Error("off") } }
    expect(() => rememberPlace("shop", off)).not.toThrow()
    expect(lastPlace(off)).toBe("")
  })

  test("a server is called by its name, never this computer", () => {
    expect(placeName("shop")).toBe("shop")
    expect(placeName("")).toBe(thisComputer)
    expect(onPlace("shop")).toBe(" on shop")
    expect(onPlace("")).toBe("")
  })
})

describe("no place sees another's", () => {
  const keys = (at: string) => {
    const p = placeAt(at).keys
    return [p.status, p.containers, p.container("web"), p.history("24h"), p.history("24h", "web"), p.images, p.run("7"), alertKeys(at).list, alertKeys(at).settings, alertKeys(at).one("4"), ruleKeys(at).list, ruleKeys(at).rule("4"), cleanupKeys(at).list, cleanupKeys(at).job("4")]
  }

  test("every key says whose it is", () => {
    const all = ["", "shop", "far"].flatMap(keys)
    expect(new Set(all).size).toBe(all.length)
    for (const at of ["", "shop"]) expect(keys(at).every((k) => placeOf(k) === at)).toBe(true)
    expect(keys("").some((k) => k.includes("at="))).toBe(false)
  })

  test("what changed there is asked again there, and only there", () => {
    const { changed, keys: own } = placeAt("shop")
    expect([own.status, own.containers, own.container("web")].every(changed)).toBe(true)
    expect(changed(own.history("24h", "web"))).toBe(false)
    for (const k of [...keys(""), ...keys("far")]) {
      expect(changed(k)).toBe(false)
      expect(cleanupChanged("shop")(k)).toBe(false)
    }
    expect(cleanupChanged("shop")(cleanupKeys("shop").list)).toBe(true)
  })

  test("a page's own keys follow its address", () => {
    visit("/docker/containers?at=shop")
    expect(pageAt()).toBe("shop")
    expect(dockerKeys.containers).toBe("/v1/docker/containers?at=shop")
    visit("/docker/containers")
    expect(dockerKeys.containers).toBe("/v1/docker/containers")
    visit("/ssh/hosts/shop?at=shop")
    expect(dockerKeys.status).toBe("/v1/docker")
  })

  test("links stay in their place", () => {
    for (const p of [containerPath("web", "shop"), containerPath("web", "shop", "logs"), rulePath("4", "shop"), fixLink({ do: "logs", container: "web" }, "shop")!.href, fixLink({ do: "cleanup" }, "shop")!.href]) expect(placeOf(p)).toBe("shop")
  })

  test("what is dropped is gone, and a late answer does not bring it back", async () => {
    const c = new QueryCache({ fetch: () => new Promise((r) => setTimeout(() => r("late"), 5)) })
    c.set("/v1/docker?at=shop", "old")
    c.set("/v1/docker", "mine")
    const p = c.fetch("/v1/docker?at=shop")
    c.drop((k) => placeOf(k) === "shop")
    await p
    expect(c.state("/v1/docker?at=shop").data).toBeUndefined()
    expect(c.state<string>("/v1/docker").data).toBe("mine")
  })
})

const box = (name: string, x: Partial<Container> = {}): Container => ({
  id: name, name: `shop-${name}-1`, image: `ghcr.io/shop/${name}:2026.12.4`, project: "shop", state: "running", since: "2026-12-26T08:00:00Z", restarts: 0, restart: "unless-stopped", ports: [], depends_on: [],
  usage: x.state === "stopped" ? null : { at: "2026-12-26T10:00:00Z", cpu: 1, memory: 100 * MB, net_in: 0, net_out: 0, disk_read: 0, disk_write: 0 }, mem_peak: 0, written: 0, ...x,
})
const machine = { cpus: 2, cpu: 14, memory: 4 * GB, memory_used: 2 * GB, disk: 28 * GB, disk_used: 20 * GB, arch: "amd64" }
const status = (x: Partial<DockerStatus> = {}): DockerStatus => ({ health: "healthy", since: "2026-12-26T09:00:00Z", evidence: [], socket: "/var/run/docker.sock", provider: "server", kind: "server", machine, at: "2026-12-26T10:00:00Z", ...x }) as DockerStatus
const seen = (containers: Container[], x: Partial<DockerStatus> = {}, at = "shop") => viewOf(status(x), { health: x.health ?? "healthy", at: "2026-12-26T09:30:00Z", containers }, at)

describe("what ran once", () => {
  const migrate = (x: Partial<Container> = {}) => box("migrate", { state: "stopped", exit: 0, restart: "no", since: "2026-12-26T07:59:00Z", ...x })
  const api = box("api", { depends_on: ["shop-migrate-1"] })

  test("a migration that ended well is finished: not stopped, and no trouble", () => {
    const v = seen([api, box("db"), migrate()])
    const m = v.containers[2]
    expect([isFinished(m), isOff(m), wordOf(m)]).toEqual([true, false, "Finished"])
    expect(looksOf(v)).toEqual([])
    expect(tally(v.containers)).toBe("2 running, 1 finished")
    expect(runningText(v.containers)).toBe("2 of 2 containers running, 1 finished")
    expect(groupsOf(v.containers, v.containers)).toHaveLength(1)
  })

  test("one that failed, or that somebody stopped, is stopped", () => {
    expect(wordOf(seen([api, migrate({ exit: 1 })]).containers[1])).toBe("Stopped")
    expect(wordOf(seen([api, migrate({ since: "2026-12-26T09:00:00Z" })]).containers[1])).toBe("Stopped")
    expect(wordOf(seen([api, migrate({ restart: "always" })]).containers[1])).toBe("Stopped")
    expect(wordOf(seen([migrate()]).containers[0])).toBe("Stopped")
  })

  test("what the daemon says counts", () => {
    expect(isFinished(seen([migrate({ one_shot: true })]).containers[0])).toBe(true)
    expect(isFinished(seen([api, migrate({ one_shot: false })]).containers[1])).toBe(false)
  })
})

test("an image's tag is told from its name, and from a registry's port", () => {
  expect(imageParts("ghcr.io/shop/api:2026.12.4")).toEqual({ from: "ghcr.io/shop/", name: "api", tag: "2026.12.4" })
  expect(imageParts("postgres:17-alpine")).toEqual({ from: "", name: "postgres", tag: "17-alpine" })
  expect(imageParts("localhost:5000/web")).toEqual({ from: "localhost:5000/", name: "web", tag: "" })
  expect(imageParts(`web@sha256:${"0123456789abcdef".repeat(4)}`).tag).toBe("0123456789ab")
})

describe("killed at its memory limit", () => {
  const oom = (id: number, at: string, container = "shop-web-1") => ({ id, kind: "oom", container, at, title: "", text: "", tone: "bad" }) as unknown as DockerAlert
  const alerts = (...ended: DockerAlert[]) => ({ health: "healthy", open: [], ended, ended_total: ended.length, waiting: 0 }) as AlertList

  test("again and again needs a look, once does not", () => {
    expect(killedOften(box("web", { mem_kills: 1 }))).toBe(false)
    const v = seen([box("web", { mem_kills: 4, mem_limit: 320 * MB })])
    expect(looksOf(v)[0]).toMatchObject({ tone: "warn", title: "shop-web-1 was killed for memory 4 times", body: "Killed 4 times in 7 days, at its memory limit of 320 MB", href: "/docker/containers/shop-web-1?at=shop" })
  })

  test("the alerts of the last week count where the daemon does not", () => {
    const list = alerts(oom(1, "2026-12-26T09:00:00Z"), oom(2, "2026-12-24T09:00:00Z"), oom(3, "2026-12-01T09:00:00Z"), oom(4, "2026-12-26T09:00:00Z", "shop-api-1"))
    expect(withKills([box("web"), box("api"), box("db")], list, now).map((c) => c.mem_kills)).toEqual([2, 1, undefined])
    expect(withKills([box("web", { mem_kills: 5 })], list, now)[0].mem_kills).toBe(5)
  })
})

describe("words on a server", () => {
  const local = /this (mac|computer)|colima|virtual machine/i

  test("trouble names it, says since when, and what is old", () => {
    for (const health of ["unreachable", "fault", "stopped", "no_permission"] as DockerHealth[]) {
      const t = troubleOf(seen([box("api")], { health, why: "ssh: connection timed out" }), now, "deploy")!
      expect(t.title).toContain("shop")
      expect(t.body).toMatch(/^Since .*1 h ago\./)
      expect(t.body).toContain("the last known list")
      expect(`${t.title} ${t.body}`).not.toMatch(local)
    }
    expect(troubleOf(seen([], { health: "no_permission" }), now, "deploy")!.command).toBe("sudo usermod -aG docker deploy")
    expect(troubleOf(seen([]), now)).toBeUndefined()
  })

  test("the kinds of alerts and its looks do too", () => {
    for (const k of kindsAt("shop")) expect(`${k.title} ${k.text}`).not.toMatch(local)
    for (const l of withAlerts([], [{ id: 4, kind: "disk", title: "Full", text: "", tone: "warn", at: "2026-12-26T09:00:00Z" } as unknown as DockerAlert], "shop")) expect(placeIn(l.href.split("?")[0], "")).toBe("shop")
  })
})

const place = (at: string, health: DockerHealth = "healthy", c = { running: 8, stopped: 1, problems: 0 }): PlaceInfo => ({ at, name: at || "This Mac", kind: at ? "server" : "local", status: status({ health }), containers: c })
const host = (name: string, x: Partial<HostStatus> = {}) => ({ name, source: "config", file: "", line: 1, hostname: "203.0.113.60", user: "deploy", port: 22, health: { state: "up" }, ...x }) as unknown as HostStatus

describe("the places", () => {
  test("each says how it is; without an answer no count is claimed", () => {
    expect(placeLine(place("shop"))).toBe("8 running")
    expect(placeLine(place("shop", "healthy", { running: 8, stopped: 0, problems: 1 }))).toBe("8 running, 1 needs a look")
    expect(placeLine(place("shop", "healthy", { running: 0, stopped: 0, problems: 0 }))).toBe("No containers")
    expect(countText(place("shop", "unreachable"))).toBe("")
    expect(placeState(place("shop", "unreachable"))).toEqual({ tone: "bad", word: "Can't be reached" })
    expect(placeState(place("shop", "no_permission"))).toEqual({ tone: "bad", word: "No permission" })
  })

  test("this computer is first, then by name, and a search finds by each word", () => {
    const list = [place("shop"), place(""), place("far")]
    expect(sortPlaces(list).map((p) => p.at)).toEqual(["", "far", "shop"])
    expect(findPlaces(list, " SH op ").map((p) => p.at)).toEqual(["shop"])
    expect(findPlaces(list, "mac").map((p) => p.at)).toEqual([""])
    expect(findPlaces(list, "")).toHaveLength(3)
  })

  test("hosts to add: no code hosts, none twice, those added last", () => {
    const hosts = [host("shop"), host("web"), host("github.com", { user: "git" }), host("api"), host("api", { shadowed: true })]
    expect(hostsToAdd(hosts, [place(""), place("shop")]).map((h) => [h.host.name, h.added])).toEqual([["api", false], ["web", false], ["shop", true]])
    expect(hostsToAdd(hosts, [], "203 we").map((h) => h.host.name)).toEqual(["web"])
  })

  test("the command box finds each server", () => {
    const c = new QueryCache()
    expect(placeCommands(c)).toEqual([])
    c.set(placesKey, { places: [place(""), place("shop")] })
    expect(placeCommands(c).map((i) => [i.label, i.href])).toEqual([["Docker on shop", "/docker/overview?at=shop"], ["Add a server to Docker", addPath()]])
  })
})

describe("why a server was not added", () => {
  const fail = (code?: string, message = "ssh said no", status = 422) => addFailure(new ApiError(status, message, code ? { error: message, code } : { error: message }), host("shop"))

  test("every code has its own title, and says what to do", () => {
    const codes = ["ssh", "needs_password", "host_key", "no_docker", "no_permission", "old_docker"]
    const all = codes.map((c) => fail(c))
    expect(new Set(all.map((f) => f.title)).size).toBe(codes.length)
    for (const f of all) {
      expect(f.title).toContain("shop")
      expect(f.text).toMatch(/try again|come back|works here/i)
    }
  })

  test("no permission: the command, the new login, and what it means", () => {
    const f = fail("no_permission")
    expect(f.command).toBe("sudo usermod -aG docker deploy")
    expect(f.text).toMatch(/log out there and in again/)
    expect(f.text).toMatch(/root/)
  })

  test("no Docker leads to server setup, and ssh's own words are kept", () => {
    expect(fail("no_docker").link?.href).toBe("/ssh/hosts/shop/setup")
    expect(fail("ssh").said).toBe("ssh said no")
    expect(fail("ssh").command).toContain("shop")
  })

  test("anything else says what the daemon said", () => {
    expect(fail(undefined, "the disk is full", 500)).toEqual({ title: "shop was not added", text: "The disk is full" })
  })

  test("a place nobody knows is told from other errors", () => {
    expect(unknownPlace(new ApiError(404, "no", { error: "no", code: "no_place" }))).toBe(true)
    expect(unknownPlace(new ApiError(404, "no", { error: "no" }))).toBe(false)
  })
})
