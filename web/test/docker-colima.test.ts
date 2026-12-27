import { describe, expect, test } from "bun:test"

import { colimaChanged, formOf, someNames, going, groupsOf, profileOf, rangeOf, readForm, sizes, stepsOf, stopsText, troubleAfter, type ColimaContainer, type ColimaJob, type ColimaList, type ColimaProfile, type ColimaQuestion } from "../src/lib/docker-colima"

const have = { cpus: 4, memory: 8, disk: 100 }
const limits = { cpus: 10, memory: 24, disk: 0 }
const profile = (x: Partial<ColimaProfile> = {}): ColimaProfile => ({ name: "default", running: true, file: "/x", settings: have, in_use: have, pending: false, starter: { own: true, label: "x" }, missing: [], job: null, open: false, ...x })
const job = (x: Partial<ColimaJob> = {}): ColimaJob => ({ id: "j1", profile: "default", action: "restart", state: "done", steps: [], containers: [], started: "2026-12-26T10:00:00Z", ended: "2026-12-26T10:01:00Z", ...x })
const box = (name: string, back: ColimaContainer["back"]): ColimaContainer => ({ id: name, name, back })
const ask = (action: ColimaQuestion["action"], ...containers: ColimaContainer[]): ColimaQuestion => ({ error: "", confirm: "t", expires: "", profile: "default", action, containers })

describe("what stops", () => {
  const some = [box("web", "docker"), box("db", "ferrybox"), box("tmp", "gone")]
  test("it is told by how it comes back, what is lost first", () => {
    expect(groupsOf(ask("restart", ...some)).map((g) => [g.title, g.list.map((c) => c.name)])).toEqual([
      ["Removed when it stops (--rm)", ["tmp"]],
      ["ferrybox starts these again", ["db"]],
      ["Start again by themselves", ["web"]],
    ])
    expect(groupsOf(ask("stop", ...some)).map((g) => g.title)).toEqual(["Removed when it stops (--rm)", "Run again when you start Colima here", "Run again whenever Colima starts"])
    expect(groupsOf(ask("stop"))).toEqual([])
  })
  test("how many", () => {
    expect([0, 1, 3].map(stopsText)).toEqual(["No container runs now.", "1 container stops.", "3 containers stop."])
  })
})

describe("the settings", () => {
  const read = (x: Partial<ReturnType<typeof formOf>>, p = profile()) => readForm({ ...formOf(have), ...x }, p, limits)
  test("only what changed is sent", () => {
    expect(read({})).toEqual({ change: {}, bad: [] })
    expect(read({ memory: "12" })).toEqual({ change: { memory: 12 }, bad: [] })
    expect(read({ memory: "12", disk: "150", cpus: "6" }).change).toEqual({ memory: 12, disk: 150, cpus: 6 })
  })
  test("what can't be is not sent", () => {
    expect(read({ memory: "25", cpus: "11", disk: "99" })).toEqual({ change: {}, bad: ["cpus", "memory", "disk"] })
    expect(read({ memory: "", cpus: "0", disk: "120.5" }).bad).toEqual(["cpus", "memory", "disk"])
  })
  test("a disk that did not grow yet can be taken back, and no further", () => {
    const p = profile({ settings: { ...have, disk: 200 } })
    expect(readForm(formOf({ ...have, disk: 100 }), p, limits)).toEqual({ change: { disk: 100 }, bad: [] })
    expect(readForm(formOf({ ...have, disk: 90 }), p, limits).bad).toEqual(["disk"])
    expect(rangeOf(p, limits).disk).toBe("100 GB or more. It can only become larger")
  })
  test("a memory of the user's own that is not whole stays", () => {
    const p = profile({ settings: { ...have, memory: 2.5 } })
    expect(readForm({ ...formOf(p.settings!), cpus: "2" }, p, limits)).toEqual({ change: { cpus: 2 }, bad: [] })
  })
  test("without known limits only the least counts", () => {
    expect(readForm({ ...formOf(have), memory: "900" }, profile(), { cpus: 0, memory: 0, disk: 0 }).bad).toEqual([])
    expect(rangeOf(profile(), { cpus: 0, memory: 0, disk: 0 }).memory).toBe("At least 1 GB")
  })
  test("in words", () => {
    expect(sizes({ cpus: 1, memory: 2.5, disk: 60 })).toBe("1 processor, 2.5 GB of memory, 60 GB of disk")
  })
})

describe("after a job", () => {
  test("nothing while it goes on, after a good end, or once it is settled", () => {
    expect(troubleAfter(profile())).toBeUndefined()
    expect(troubleAfter(profile({ job: job({ ended: null, state: "running" }), open: true }))).toBeUndefined()
    expect(troubleAfter(profile({ job: job({ state: "failed", error: "x" }) }))).toBeUndefined()
    expect(going(profile({ job: job() }))).toBeUndefined()
    expect(going(profile({ job: job({ ended: null }) }))?.id).toBe("j1")
  })
  test("containers that did not come back can be started", () => {
    const j = job({ state: "trouble", error: "not running any more: db and web.", containers: [{ ...box("web", "docker"), state: "failed", why: "Its port is taken." }, { ...box("db", "docker"), state: "stopped" }, { ...box("ok", "docker"), state: "runs", why: "x" }] })
    expect(troubleAfter(profile({ job: j, open: true, missing: ["db", "web"] }))).toEqual({ title: "2 containers did not come back", text: "Not running any more: db and web.", whys: [{ name: "web", why: "Its port is taken." }], start: "Start them", old: undefined })
    const one = { ...j, containers: [j.containers[0]] }
    expect(troubleAfter(profile({ job: one, open: true, missing: ["web"] }))).toMatchObject({ title: "1 container did not come back", text: "", start: "Start it" })
  })
  test("it did not start: the old settings are offered, but no smaller disk", () => {
    const j = job({ state: "failed", error: "It did not start.", from: have, to: { cpus: 4, memory: 16, disk: 200 } })
    const t = troubleAfter(profile({ running: false, job: j, open: true, missing: ["db"] }))!
    expect(t).toMatchObject({ title: "Could not restart Colima", start: "Start Colima", old: { memory: 8 } })
    expect(t.text).toBe("It did not start. Once it starts, ferrybox also starts db.")
    expect(troubleAfter(profile({ running: false, open: true, job: { ...j, to: { ...have, disk: 200 } } }))!.old).toBeUndefined()
  })
  test("it did not stop: nothing is missing, so nothing is to start", () => {
    const t = troubleAfter(profile({ open: true, job: job({ action: "stop", state: "failed", error: "it hangs" }) }))!
    expect([t.title, t.start]).toEqual(["Could not stop Colima", undefined])
  })
  test("ferrybox ended in the middle, and another profile", () => {
    expect(troubleAfter(profile({ name: "tests", open: true, job: job({ profile: "tests", state: "interrupted" }) }))!.title).toBe("ferrybox ended while it was restarting Colima (tests)")
  })
})

test("many names are a count", () => {
  expect(someNames(["a", "b"])).toBe("a and b")
  expect(someNames(["a", "b", "c", "d", "e"])).toBe("the 5 containers that ran")
})

test("the machine of a page", () => {
  const l: ColimaList = { supported: true, limits, profiles: [profile(), profile({ name: "tests" })] }
  expect(profileOf(l)?.name).toBe("default")
  expect(profileOf(l, "tests")?.name).toBe("tests")
  expect(profileOf(l, "gone")).toBeUndefined()
  expect(profileOf({ ...l, supported: false })).toBeUndefined()
})

test("steps have words, also one from a newer daemon", () => {
  const j = job({ steps: [{ id: "stopping", state: "done" }, { id: "new" as "stopping", state: "running" }] })
  expect(stepsOf(j).map((s) => s.text)).toEqual(["Stop the virtual machine", "new"])
})

test("what is asked again after it", () => {
  expect(["/v1/docker/colima", "/v1/docker", "/v1/docker/containers", "/v1/activity", "/v1/docker/places"].every(colimaChanged)).toBe(true)
  expect(colimaChanged("/v1/hosts")).toBe(false)
})
