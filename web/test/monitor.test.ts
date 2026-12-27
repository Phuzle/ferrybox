// What the pages say of a monitored server. All of it comes from the server,
// so any figure may be missing and any name may be anything.

import { describe, expect, test } from "bun:test"

import { needsFrom } from "@/lib/needs"
import { diskText, diskTitle, diskTone, fresh, mainDisk, marksOf, momentsOf, monitorApi, monitorWords, otherDisks, othersCount, othersText, otherText, seriesOf, spansOf, timeOf, usagePath, usesOf, type MonitorDisk, type MonitorEvent, type MonitorHost } from "@/lib/monitor"

const GB = 1024 ** 3
const now = Date.parse("2026-12-26T12:00:00Z")
const ago = (min: number) => new Date(now - min * 60_000).toISOString()
const disk = (used: number, x: Partial<MonitorDisk> = {}): MonitorDisk => ({ mount: "/", size: 200 * GB, used: used * 2 * GB, ...x })
const host = (x: Partial<MonitorHost> = {}): MonitorHost => ({ host: "web", state: "ok", ...x })
const event = (kind: string, x: Partial<MonitorEvent> = {}): MonitorEvent => ({ id: 1, kind, at: ago(60), ...x })

describe("others at the same server", () => {
  const deploy = { user: "deploy", seen: ago(5) }
  test("how many, and who if it is one", () => {
    expect([undefined, null, []].map((l) => othersText(l, now))).toEqual([undefined, undefined, undefined])
    expect(othersText([deploy], now)).toBe("Also monitored by 1 other ferrybox (deploy, 5 min ago)")
    expect(othersText([deploy, { user: "ops", seen: null }, { seen: ago(9) }], now)).toBe("Also monitored by 3 other ferryboxes")
    expect(othersCount([deploy, deploy])).toBe("2 other ferryboxes")
  })
  test("an old one is named as one", () => {
    expect(othersText([{ seen: ago(5), old: true }], now)).toBe("Also monitored by 1 other ferrybox (5 min ago, an older version)")
    expect(othersText([deploy, { seen: null, old: true }], now)).toBe("Also monitored by 2 other ferryboxes (1 of them with an older version)")
  })
  test("what is not known is left out", () => {
    expect(othersText([{ seen: null }], now)).toBe("Also monitored by 1 other ferrybox")
    expect(otherText(deploy, now, "last seen ")).toBe("deploy, last seen 5 min ago")
    expect(otherText({ user: "ops", seen: "0001-01-01T00:00:00Z" }, now)).toBe("ops")
  })
  test("a user's name cannot hide text", () => {
    expect(otherText({ user: "a\u202eb", seen: null }, now)).not.toContain("\u202e")
  })
})

test("what is sent leaves the others alone unless somebody asked for more", async () => {
  const real = globalThis.fetch
  const sent: string[] = []
  globalThis.fetch = (async (url: string, init?: RequestInit) => {
    sent.push(`${init?.method} ${url} ${init?.body ?? ""}`.trim())
    return new Response(JSON.stringify(url.includes("history=") && !url.includes("confirm=") ? { confirm: "c1" } : { id: "m1" }), { status: url.includes("history=") && !url.includes("confirm=") ? 409 : 202 })
  }) as unknown as typeof fetch
  try {
    await monitorApi.on("web")
    await monitorApi.on("web", false)
    await monitorApi.off("web", true)
    await monitorApi.off("web", false, "everyone")
  } finally {
    globalThis.fetch = real
  }
  expect(sent).toEqual([
    "POST /v1/monitor/web {}",
    'POST /v1/monitor/web {"health":false}',
    "DELETE /v1/monitor/web?history=keep",
    "DELETE /v1/monitor/web?history=keep&confirm=c1",
    "DELETE /v1/monitor/web?history=remove&everyone=1",
    "DELETE /v1/monitor/web?history=remove&everyone=1&confirm=c1",
  ])
})

test("a server that does not take your rules still gives its figures", () => {
  expect([fresh(host({ state: "left" })), monitorWords(host({ state: "left", code: "no_seat" })).tone]).toEqual([true, "warn"])
})

test("a state in a word", () => {
  expect([host(), host({ state: "quiet" }), host({ state: "stopped" }), host({ state: "stopped", code: "missing" }), host({ state: "later" as never })].map((h) => monitorWords(h).word)).toEqual(["On", "Does not answer", "The probe has stopped", "The probe is gone", "Not known"])
})

describe("a disk", () => {
  test("its tone is by how full it is, or how soon it will be", () => {
    expect([disk(40), disk(86), disk(93), disk(40, { full_in_days: 12 }), disk(40, { full_in_days: 2 }), disk(40, { full_in_days: null })].map(diskTone)).toEqual(["ok", "warn", "bad", "warn", "bad", "ok"])
  })
  test("in words", () => {
    expect(diskTitle(disk(93, { full_in_days: 3 }))).toBe("Disk 93% full")
    expect(diskTitle(disk(70, { mount: "/data", full_in_days: 9 }))).toBe("Disk /data full in about 9 days")
    expect(diskText(disk(93, { per_day: 7 * GB, full_in_days: 2 }))).toBe("14 GB left, and it gains 7 GB a day. Full in about 2 days.")
    expect(diskText(disk(50, { per_day: -GB }))).toBe("100 GB left.")
    expect(diskText(disk(105))).toBe("Nothing left.")
  })
  test("the one of the system comes first", () => {
    const h = host({ now: { disks: [disk(10, { mount: "/data" }), disk(20)] } })
    expect(mainDisk(h)?.mount).toBe("/")
    expect(otherDisks(h).map((d) => d.mount)).toEqual(["/data"])
    expect(mainDisk(host())).toBeUndefined()
  })
})

test("the hosts list shows nothing where nobody measured", () => {
  expect(usesOf(host()).map((u) => u.value)).toEqual([undefined, undefined, undefined])
  expect(usesOf(host({ now: { cpu: 12.4, memory: 3, memory_total: 4, disks: [disk(20), disk(91, { mount: "/data" })] } })).map((u) => [u.value, u.tone])).toEqual([[12, "ok"], [75, "ok"], [91, "bad"]])
  expect(usesOf(host({ now: { memory: 3, memory_total: 0, disks: null } })).map((u) => u.value)).toEqual([undefined, undefined, undefined])
})

test("a time that Go left empty is none", () => {
  expect([timeOf("0001-01-01T00:00:00Z"), timeOf(null), timeOf("x"), timeOf(ago(0))]).toEqual([undefined, undefined, undefined, now])
})

test("a chart begins and ends with its values", () => {
  const h = { from: ago(60), step: 60, read: [1, null, 3], write: [4, 5, 6] }
  expect(seriesOf(h, "io")).toEqual({ from: now - 3_600_000, to: now - 3_480_000, values: [1, null, 3], second: [4, 5, 6] })
  expect(seriesOf(h, "cpu").values).toEqual([])
  expect(seriesOf(undefined, "net").values).toEqual([])
})

describe("what happened", () => {
  test("the newest first, and what this dashboard does not know is left out", () => {
    const list = momentsOf([event("boot", { at: ago(300), clean: true }), event("aliens"), event("oom", { id: 2, at: ago(200), times: [ago(200), ago(20)], container: "api", limit: 512 * 1024 ** 2 }), event("gone", { id: 3, at: "no time" })], now)
    expect(list.map((m) => m.title)).toEqual(["api was ended for lack of memory 2 times", "The server restarted"])
    expect(list[0].text).toBe("It reached its own limit of 512 MB.")
    expect(marksOf(list, "memory").map((m) => m.at)).toEqual([now - 200 * 60_000, now - 20 * 60_000, now - 300 * 60_000])
    expect(marksOf(list, "disk")).toHaveLength(1)
  })
  test("a silence that goes on is a hole up to now, and one that was collected later is none", () => {
    const [open] = momentsOf([event("silent", { ended: null })], now)
    expect(spansOf([open])).toEqual([{ from: now - 3_600_000, to: now, kind: "hole", text: "Not collected yet" }])
    const [later] = momentsOf([event("later", { at: ago(120), ended: ago(60) })], now)
    expect([later.title, spansOf([later])[0].kind]).toEqual(["Out of reach for 1 h, nothing lost", "later"])
    expect(momentsOf(null, now)).toEqual([])
  })
  test("a container's name cannot hide text", () => {
    expect(momentsOf([event("gone", { container: "a\u202eb" })], now)[0].title).not.toContain("\u202e")
  })
})

describe("Home", () => {
  const needs = (h: MonitorHost) => needsFrom({ monitor: [h], now })
  test("a disk that is nearly full comes first, and leads to its month", () => {
    const [n] = needs(host({ now: { disks: [disk(94)] } }))
    expect([n.level, n.state, n.href]).toEqual(["error", "Disk 94% full", usagePath("web", { range: "30d" })])
  })
  test("one kill is for its page, more are for Home", () => {
    expect(needs(host({ containers: [{ name: "api", kills: 1 }] }))).toEqual([])
    expect(needs(host({ containers: [{ name: "api", kills: 5 }] })).map((n) => n.line)).toEqual(["api was ended 5 times"])
  })
  test("a server that is not monitored any more needs nothing", () => {
    expect(needs(host({ state: "off", now: { disks: [disk(99)] } }))).toEqual([])
    expect(needs(host({ state: "stopped" })).map((n) => n.key)).toEqual(["probe-web"])
    expect(needs(host({ state: "left", code: "no_seat" })).map((n) => n.key)).toEqual(["rules-web"])
    expect(needs(host({ state: "left", code: "shared" }))).toEqual([])
  })
})
