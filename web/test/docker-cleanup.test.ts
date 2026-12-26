import { describe, expect, test } from "bun:test"

import { ApiError } from "../src/lib/api"
import { GB, looksOf, MB, viewOf } from "../src/lib/docker"
import { aboutItem, amount, cleanupChanged, followed, freeWords, isTicked, progressOf, resultOf, sumOf, tickAll, tickedOf, whenOf, whysOf, type CleanupGroup, type CleanupItem, type CleanupJob, type CleanupList, type CleanupResult } from "../src/lib/docker-cleanup"

const item = (id: string, group: CleanupItem["group"], x: Partial<CleanupItem> = {}): CleanupItem => ({ id, group, name: id, size: 100 * MB, final: group === "containers" || group === "volumes", ...x })
const groupOf = (id: CleanupGroup["id"], ...items: CleanupItem[]): CleanupGroup => ({ id, size: 0, items })
const images = groupOf("images", item("web", "images", { about: true }), item("own", "images", { kept: "Part of ferrybox" }))
const stopped = groupOf("containers", item("old", "containers"), item("guard", "containers", { kept: "Protected" }))
const volumes = groupOf("volumes", item("data", "volumes"), item("more", "volumes"))
const list: CleanupList = { at: "2026-12-26T10:00:00Z", groups: [groupOf("cache", item("steps", "cache", { about: true })), images, stopped, volumes] }
const ids = (l: CleanupItem[]) => l.map((i) => i.id)

describe("what is ticked", () => {
  test("at first only what Docker can make again, and nothing that is kept", () => {
    expect(ids(tickedOf(list, {}))).toEqual(["steps", "web"])
    expect(tickedOf(undefined, {})).toEqual([])
  })
  test("all of a group is never what is kept", () => {
    expect(ids(tickedOf(list, tickAll(stopped, true, {})))).toEqual(["steps", "web", "old"])
    expect(ids(tickedOf(list, tickAll(images, true, {})))).toEqual(["steps", "web"])
  })
  test("volumes never go by all, and all can be taken away again", () => {
    expect(tickAll(volumes, true, {})).toEqual({})
    expect(ids(tickedOf(list, tickAll(volumes, false, { data: true })))).toEqual(["steps", "web"])
  })
  test("what is kept goes when it is ticked by itself", () => {
    expect(isTicked(stopped.items[1], { guard: true })).toBe(true)
    expect(ids(tickedOf(list, tickAll(stopped, false, { guard: true })))).not.toContain("guard")
  })
})

describe("sizes", () => {
  test("a sum with one that is about is about", () => {
    expect(amount(sumOf(tickedOf(list, {})))).toBe("about 200 MB")
    expect(freeWords(stopped.items)).toBe("Free 200 MB")
    expect(freeWords([item("x", "volumes", { size: 2 * GB }), item("y", "volumes", { size: 0, unknown: true })])).toBe("Free about 2 GB")
    expect(freeWords([item("y", "volumes", { size: 0, unknown: true })])).toBe("Free 1 item")
  })
})

describe("one item", () => {
  const now = Date.parse("2026-12-26T10:00:00Z")
  test("made is not called used", () => {
    expect(whenOf(item("x", "images", { made: "2026-12-24T10:00:00Z" }), now)).toBe("Made 2 d ago")
    expect(whenOf(item("x", "cache", { used: "2026-12-24T10:00:00Z", made: "2026-12-01T10:00:00Z" }), now)).toBe("2 d ago")
    expect(whenOf(item("x", "volumes"), now)).toBe("Not known")
  })
  test("a guess says so", () => {
    expect(aboutItem(item("x", "volumes", { probably: "a PostgreSQL database", project: "shop" }))).toBe("Probably a PostgreSQL database. Project shop")
    expect(aboutItem(item("x", "containers", { kept: "Protected", note: "From web:2" }))).toBe("Protected: it stays unless you tick it here. From web:2")
    expect(aboutItem(item("x", "volumes"))).toBe("")
  })
})

const result = (name: string, state: CleanupResult["state"], why?: string): CleanupResult => ({ id: name, group: "images", name, size: 0, state, why })
const job = (x: Partial<CleanupJob>): CleanupJob => ({ id: "j", state: "done", items: [], size: 0, freed: 0, measured: true, started: "", ended: "2026-12-26T10:00:00Z", cancellable: false, ...x })

describe("a job", () => {
  test("how far it is", () => {
    expect(progressOf(undefined).percent).toBe(0)
    expect(progressOf(job({ state: "freeing", items: [result("a", "removed"), result("b", "freeing"), result("c", "waiting"), result("d", "waiting")] }))).toEqual({ text: "2 of 4: b", percent: 25 })
    expect(progressOf(job({ state: "measuring" })).percent).toBe(100)
  })
  test("what came of it", () => {
    expect(resultOf(job({ freed: 3 * GB, items: [result("a", "removed")] }))).toEqual({ title: "Freed 3 GB", text: "1 removed.", good: true })
    expect(resultOf(job({ freed: 3 * GB, measured: false, state: "cancelled", items: [result("a", "removed"), result("b", "left")] }))).toEqual({ title: "Freed about 3 GB", text: "Cancelled. 1 removed, 1 not reached.", good: false })
    expect(resultOf(job({ state: "failed", error: "Docker stopped answering.", items: [result("a", "failed", "no")] }))).toEqual({ title: "Nothing was freed", text: "1 failed. Docker stopped answering.", good: false })
  })
  test("what is still there, with the reason", () => {
    expect(whysOf(job({ items: [result("a", "removed"), result("b", "skipped", "It is in use now."), result("c", "failed", "no"), result("d", "left")] })).map((i) => i.name)).toEqual(["b", "c"])
  })
  test("is followed to its end, over a look that fails", async () => {
    const answers = [job({ ended: null }), new Error("no network"), job({ ended: null }), job({ freed: 7 })]
    const get = async () => {
      const a = answers.shift()!
      if (a instanceof Error) throw a
      return a
    }
    expect((await followed("j", get, async () => {})).freed).toBe(7)
  })
  test("one that the daemon forgot is not said to have failed", async () => {
    let asked = 0
    const get = async () => {
      asked++
      throw new ApiError(404, "no such cleanup")
    }
    const said = await followed("j", get, async () => {}).catch((e: Error) => e.message)
    expect(asked).toBe(1)
    expect(said).toContain("not known how it ended")
  })
})

test("after it, the list, the containers and the disk are asked again, not the histories", () => {
  expect(["/v1/docker/cleanup", "/v1/docker", "/v1/docker/containers", "/v1/activity"].every(cleanupChanged(""))).toBe(true)
  expect(["/v1/docker/cleanup/jobs/j", "/v1/docker/containers/web/history?range=1h", "/v1/docker/history?range=1h"].some(cleanupChanged(""))).toBe(false)
})

test("a full disk leads to the cleanup", () => {
  const machine = { cpus: 6, cpu: 14, memory: 16 * GB, memory_used: 8 * GB, disk: 100 * GB, disk_used: 90 * GB, arch: "arm64" }
  const v = viewOf({ health: "healthy", since: "", evidence: [], socket: "", provider: "colima", machine, at: "" }, { health: "healthy", at: "2026-12-26T10:00:00Z", containers: [] })
  expect(looksOf(v).map((l) => l.href)).toEqual(["/docker/cleanup"])
})
