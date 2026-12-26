import { describe, expect, test } from "bun:test"

import { alertCount, alertPath, behind, dockerId, dockerPart, hostsText, keyEnds, listOf, loud, matches, newRule, ruleKinds, ruleText, snoozeText, untilMorning, whereOf, wherePath, type Alert, type Rule } from "@/lib/alerts"
import type { MonitorHost } from "@/lib/monitor"
import { matchPath } from "@/lib/paths"

const now = Date.parse("2026-12-26T12:00:00Z")
const day = 86_400_000
const alert = (id: string, x: Partial<Alert> = {}): Alert => ({ id, tone: "warn", title: id, at: new Date(now).toISOString(), ...x })
const rule = (x: Partial<Rule>): Rule => ({ ...newRule([]), id: "r", ...x })

test("the ID of one of Docker's alerts has its place in it", () => {
  expect(dockerPart(dockerId(12, "web"))).toEqual({ at: "web", id: "12" })
  expect(dockerPart(dockerId(12))).toEqual({ at: "", id: "12" })
  expect(dockerPart("probe:web:disk")).toBeUndefined()
  // Through an address and back, whatever is in it.
  for (const id of [dockerId(1, "a b"), "probe:web:disk /srv/a", "backup:shop/uploads:late", "x%2F?#"]) expect(matchPath("/alerts/:id", alertPath(id))?.id).toBe(id)
})

test("the worst first; snoozed ones and those nobody can tell now do not count", () => {
  const list = { open: [alert("a"), alert("b", { tone: "bad" }), alert("c", { tone: "bad", urgent: true }), alert("d", { snoozed: { always: true } }), alert("e", { urgent: true, waiting: true })], ended: null }
  expect(loud(list).map((a) => a.id)).toEqual(["c", "b", "a", "e"])
  expect(alertCount(list)).toBe(3)
  expect(alertCount(undefined)).toBe(0)
})

test("where it is", () => {
  expect(wherePath(alert("probe:web:x", { where: "web", host: "web", by: "server" }))).toBe("/ssh/hosts/web?tab=usage")
  expect(wherePath(alert("host:web:x", { where: "web", host: "web", by: "mac" }))).toBe("/ssh/hosts/web")
  expect(wherePath(alert("backup:x", { where: "" }))).toBeUndefined()
  expect(whereOf(alert("backup:x"))).toMatch(/^This (Mac|computer)$/)
})

test("a snooze is over in the morning", () => {
  expect(untilMorning(new Date(2026, 11, 26, 22, 0))).toBe(10)
  expect(untilMorning(new Date(2026, 11, 26, 0, 30))).toBe(7.5)
  expect(snoozeText(alert("a", { snoozed: { always: true } }), now)).toBe("Never told")
  expect(snoozeText(alert("a"), now)).toBe("")
})

describe("rules", () => {
  test("each kind has its sentence, and none has a hole in it", () => {
    for (const k of ruleKinds) expect(ruleText(rule({ kind: k.kind, by: k.by, value: undefined, minutes: undefined, days: undefined, ...k.fresh }))).not.toMatch(/undefined|NaN/)
    expect(ruleText(rule({ kind: "disk", value: 80, minutes: 5 }))).toBe("Disk over 80% for 5 min")
    expect(ruleText(rule({ kind: "from-a-newer-ferrybox" }))).toBe("from-a-newer-ferrybox")
  })
  test("on which hosts", () => {
    expect([hostsText(rule({ hosts: "all" })), hostsText(rule({ hosts: [] })), hostsText(rule({ hosts: ["a", "b"] })), hostsText(rule({ hosts: ["a", "b", "c"] })), hostsText(rule({ kind: "backup" }))]).toEqual(["all hosts", "no host", "a and b", "3 hosts", "all backups"])
  })
  test("whom it would tell about now", () => {
    const hosts: MonitorHost[] = [
      { host: "web", state: "ok", now: { cpu: 97, memory: 1, memory_total: 2, disks: [{ mount: "/", size: 10, used: 9, full_in_days: 4 }] } },
      { host: "new", state: "starting" },
      { host: "old", state: "off", now: { cpu: 99 } },
    ]
    expect(matches(rule({ kind: "disk", value: 80 }), hosts)).toEqual(["web (90%)"])
    expect(matches(rule({ kind: "disk", value: 80, hosts: ["new"] }), hosts)).toEqual([])
    expect(matches(rule({ kind: "disk_soon", days: 7 }), hosts)).toEqual(["web (4 days)"])
    expect(matches(rule({ kind: "memory", value: 50 }), hosts)).toEqual([])
    expect(matches(rule({ kind: "cpu", value: 90 }), hosts)).toEqual(["web (97%)"])
    expect(matches(rule({ kind: "oom" }), hosts)).toBeUndefined()
  })
})

test("a key that ends is said two weeks before", () => {
  const ends = (ms: number) => keyEnds({ id: "c", kind: "relay", name: "Relay", ends: new Date(now + ms).toISOString() }, now)
  expect([ends(60 * day), ends(6 * day)?.text, ends(-day)?.tone]).toEqual([undefined, "Its key ends in 6 days.", "bad"])
  expect(keyEnds({ id: "c", kind: "slack", name: "Slack", ends: "0001-01-01T00:00:00Z" }, now)).toBeUndefined()
})

test("lists come by themselves or under their name", () => {
  expect([listOf([1], "rules"), listOf({ rules: [2] }, "rules"), listOf({ rules: null }, "rules"), listOf(null, "rules")]).toEqual([[1], [2], [], []])
  expect(behind({ quiet: { on: false, from: "", to: "" }, silent: false, peers: false, sending: { b: "waiting", a: "waiting", c: "old", d: "ok" } }, "waiting")).toEqual(["a", "b"])
})
