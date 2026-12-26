import { describe, expect, test } from "bun:test"

import type { Container } from "../src/lib/docker-api"
import { aboutContainer, aboutProject, dockerRuleTitle, draftOf, isAbout, ranText, sameSettings, settingsOf, sparedBy, targetsOf, touches, waiting, withOf, wrong, type RulePreview, type RuleSettings } from "../src/lib/docker-rules"

const box = (name: string, x: Partial<Container> = {}): Container => ({ id: name, name, image: "i", state: "running", since: "2026-12-26T08:00:00Z", restarts: 0, restart: "no", ports: [], depends_on: [], usage: null, mem_peak: 0, written: 0, ...x })
const all = [box("web", { project: "shop" }), box("db", { project: "shop", protected: true }), box("shop"), box("t1", { temporary: true }), box("t2", { temporary: true, protected: true })]
const machine = { cpus: 6, cpu: 0, memory: 1, memory_used: 0, arch: "arm64" }

describe("a rule while it is filled in", () => {
  test("only what its kind takes is sent", () => {
    const d = { ...draftOf(), about: aboutProject("shop") }
    expect(settingsOf("schedule", d)).toEqual({ project: "shop", days: "weekdays", stop_at: "22:00", start_at: "06:00" })
    expect(settingsOf("schedule", { ...d, start_at: "" })).toEqual({ project: "shop", days: "weekdays", stop_at: "22:00" })
    expect(settingsOf("threshold", d)).toEqual({ project: "shop", of: "memory", percent: 80, minutes: 5, do: "tell", cooldown: 30 })
    expect(settingsOf("threshold", { ...d, of: "cpu", do: "limit", cores: 1.5 })).toEqual({ project: "shop", of: "cpu", percent: 80, minutes: 5, do: "limit", cores: 1.5, cooldown: 30 })
    expect(settingsOf("idle", draftOf())).toEqual({ all: true, hours: 2, cooldown: 30 })
    expect(settingsOf("tests", { ...d, low_memory: true })).toEqual({ hours: 2, low_memory: true, cooldown: 30 })
    expect(settingsOf("repair", d)).toEqual({})
    expect(settingsOf("repair", { ...d, from: "09:00", to: "18:00" })).toEqual({ from: "09:00", to: "18:00" })
  })
  test("what the daemon has comes back the same", () => {
    const kinds: [Parameters<typeof settingsOf>[0], RuleSettings][] = [
      ["schedule", { container: "web", days: "daily", stop_at: "22:30" }],
      ["schedule", { all: true, days: "weekends", stop_at: "22:30", start_at: "05:00" }],
      ["threshold", { project: "shop", of: "cpu", percent: 90, minutes: 3, do: "limit", cores: 0.5, cooldown: 45 }],
      ["tests", { hours: 3, cooldown: 30 }],
      ["repair", {}],
    ]
    for (const [kind, s] of kinds) expect(sameSettings(settingsOf(kind, draftOf(s)), s)).toBe(true)
    expect(sameSettings({ hours: 2 }, { hours: 3 })).toBe(false)
    expect(sameSettings({ hours: 2, low_memory: false }, { hours: 2 })).toBe(true)
  })
  test("memory is never limited", () => {
    const d = { ...draftOf(), of: "cpu" as const, do: "limit" as const }
    expect({ ...d, ...withOf(d, "memory") }.do).toBe("tell")
    expect({ ...d, do: "stop", ...withOf({ ...d, do: "stop" }, "memory") }.do).toBe("stop")
  })
  test("what cannot be saved", () => {
    const d = draftOf()
    expect(wrong("schedule", d)).toBeUndefined()
    expect(wrong("schedule", { ...d, start_at: "22:00" })).toContain("same time")
    expect(wrong("threshold", { ...d, of: "cpu", do: "limit", cores: 6 }, machine)).toContain("6 cores")
    expect(wrong("threshold", { ...d, of: "cpu", do: "limit", cores: 5.5 }, machine)).toBeUndefined()
    expect(wrong("repair", { ...d, from: "09:00", to: "09:00" })).toBeDefined()
    expect(wrong("repair", d)).toBeUndefined()
  })
})

describe("which containers", () => {
  const names = (kind: Parameters<typeof isAbout>[0], s: RuleSettings) => all.filter((c) => isAbout(kind, s, c)).map((c) => c.name)
  test("a project and a container of the same name are two things", () => {
    expect(names("idle", { project: "shop" })).toEqual(["web", "db"])
    expect(names("idle", { container: "shop" })).toEqual(["shop"])
    expect(names("idle", { all: true })).toHaveLength(5)
    expect(names("tests", {})).toEqual(["t1", "t2"])
    expect(names("repair", {})).toEqual([])
    expect(targetsOf(all)).toEqual({ projects: ["shop"], containers: ["db", "shop", "t1", "t2", "web"] })
    expect(draftOf({ container: "shop" }).about).toBe(aboutContainer("shop"))
  })
  test("protected ones are spared, but one can be told about them", () => {
    expect(sparedBy("idle", { project: "shop" }, all)).toEqual({ names: ["db"], all: false })
    expect(sparedBy("idle", { container: "db" }, all)).toEqual({ names: ["db"], all: true })
    expect(sparedBy("threshold", { container: "db", do: "tell" }, all)).toEqual({ names: [], all: false })
    expect(sparedBy("tests", {}, all)).toEqual({ names: ["t2"], all: false })
    expect(sparedBy("idle", { container: "gone" }, all)).toEqual({ names: [], all: false })
    expect(touches("repair", {})).toBe(false)
  })
})

test("how often it would have run", () => {
  const now = Date.parse("2026-12-26T12:00:00Z")
  const p = (x: Partial<RulePreview>): RulePreview => ({ text: "", from: "2026-12-19T12:00:00Z", measured: true, total: 0, runs: [], spared: [], note: "", ...x })
  const say = (x: Partial<RulePreview>) => ranText(p(x), () => "yesterday 09:00", now)
  expect(say({})).toBe("In the last 7 days this would not have run.")
  expect(say({ total: 1 })).toBe("In the last 7 days this would have run once.")
  expect(say({ total: 4, from: "2026-12-25T09:00:00Z" })).toBe("Since yesterday 09:00, when ferrybox began to measure, this would have run 4 times.")
  expect(say({ measured: false })).toContain("has not measured anything yet")
})

test("titles, and when rules wait", () => {
  expect(dockerRuleTitle("repair")).toBe("Automatic repair")
  expect(dockerRuleTitle("5b1e07c2a9d4")).toBe("Rule")
  expect(waiting("healthy")).toBeUndefined()
  expect(waiting("unreachable")).toContain("until Docker answers")
  expect(waiting("stopped")).toContain("turned off")
})
