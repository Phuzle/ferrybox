import { describe, expect, test } from "bun:test"

import { looksOf, GB, MB, viewOf, type DockerView } from "../src/lib/docker"
import { alertKinds, chartOf, fixLink, growthText, possiblyText, quietText, snoozeText, stateOf, whenText, withAlerts, type AlertKind, type AlertSettings, type DockerAlert } from "../src/lib/docker-alerts"
import type { Container } from "../src/lib/docker-api"
import { invalidationsFor } from "../src/lib/query-events"

const now = new Date(2026, 5, 2, 12, 0).getTime()
const ago = (min: number) => new Date(now - min * 60_000).toISOString()
const alert = (kind: AlertKind, x: Partial<DockerAlert> = {}): DockerAlert => ({ id: 1, kind, tone: "warn", urgent: false, title: kind, body: "", at: ago(30), ended: null, told: true, snoozed: null, fix: null, ...x })

const box = (name: string, x: Partial<Container>): Container => ({ id: name, name, image: "i", state: "running", since: ago(90), restarts: 0, restart: "no", ports: [], depends_on: [], usage: null, mem_peak: 0, written: 0, ...x })
const view: DockerView = viewOf(
  { health: "healthy", since: ago(90), evidence: [], socket: "", provider: "colima", machine: { cpus: 4, cpu: 1, memory: 16 * GB, memory_used: GB, disk: 100 * GB, disk_used: 95 * GB, arch: "arm64" }, at: ago(0) },
  { health: "healthy", at: ago(0), containers: [box("web", { state: "unhealthy" }), box("a:b", { state: "unhealthy" }), box("worker", { state: "restarting" }), box("api", { log_size: 2 * GB })] }
)
const ids = (open?: DockerAlert[]) => withAlerts(looksOf(view), open).map((l) => l.id)

describe("the overview", () => {
  test("without alerts it has what it sees by itself", () => {
    expect(ids(undefined)).toEqual(["restarting:worker", "disk", "unhealthy:web", "unhealthy:a:b", "log:api"])
  })
  test("an alert stands in the place of the same thing, and links to its page", () => {
    const list = withAlerts(looksOf(view), [alert("health", { id: 7, container: "web" }), alert("disk", { id: 8, tone: "warn" }), alert("low-memory", { id: 9, tone: "bad" })])
    expect(list.map((l) => l.id)).toEqual(["alert:9", "restarting:worker", "alert:7", "alert:8", "unhealthy:a:b", "log:api"])
    expect(list[0].href).toBe("/alerts/docker%3A%3A9")
  })
  test("another container, or another kind, is not the same", () => {
    expect(ids([alert("health", { container: "api" })])).toContain("unhealthy:web")
    expect(ids([alert("crash-loop", { container: "web" })])).toContain("unhealthy:web")
  })
  test("what is snoozed is in neither", () => {
    expect(ids([alert("logs", { container: "api", snoozed: { always: true } })])).toEqual(["restarting:worker", "disk", "unhealthy:web", "unhealthy:a:b"])
  })
  test("that Docker can't be reached stands above the page already", () => {
    expect(ids([alert("connection", { tone: "bad" })])).toEqual(ids())
  })
})

describe("words", () => {
  test("states", () => {
    const word = (x: Partial<DockerAlert>) => stateOf(alert("oom", x)).word
    expect([word({ tone: "bad", urgent: true }), word({ tone: "bad" }), word({}), word({ waiting: true }), word({ ended: ago(1) })]).toEqual(["Urgent", "Broken", "Needs a look", "Not known", "Over"])
  })
  test("when", () => {
    expect(whenText(alert("oom"), now)).toBe("Started 30 min ago")
    expect(whenText(alert("oom", { ended: ago(10) }), now)).toBe("11:30, for 20 min")
  })
  test("snoozed", () => {
    expect(snoozeText(alert("health", { container: "web", snoozed: { always: true } }), now)).toBe("Never told for web")
    expect(snoozeText(alert("health", { snoozed: { until: new Date(2026, 5, 3, 8, 0).toISOString() } }), now)).toBe("Until tomorrow 08:00")
    expect(snoozeText(alert("health"), now)).toBe("")
  })
  test("quiet hours", () => {
    const s = (quiet: AlertSettings["quiet"]) => quietText({ kinds: {} as AlertSettings["kinds"], muted: [], quiet })
    expect(s({ on: true, from: "22:00", to: "08:00", urgent: true })).toBe("Quiet from 22:00 to 08:00, except for urgent ones.")
    expect(s({ on: true, from: "22:00", to: "08:00", urgent: false })).toBe("Quiet from 22:00 to 08:00.")
    expect(s({ on: false, from: "22:00", to: "08:00", urgent: true })).toBeUndefined()
  })
  test("growth and what was possibly because of it", () => {
    expect(growthText({ container: "x", from: 512 * MB, to: 6 * GB, since: ago(180), until: ago(0) })).toEqual({ amount: "512 MB to 6 GB", time: "in 3 h", limit: "It has no limit" })
    expect(possiblyText({ container: "x", at: ago(0), seconds: 1, exit: 1 })).toBe("ended 1 second later with exit code 1")
    expect(possiblyText({ container: "x", at: ago(0), seconds: 0, exit: 2 })).toBe("ended at the same moment with exit code 2")
  })
  test("all eight kinds have words", () => expect(new Set(alertKinds.map((k) => k.id)).size).toBe(8))
})

test("a fix leads to where it is", () => {
  expect(fixLink({ do: "logs", container: "a b" })?.href).toBe("/docker/containers/a%20b?tab=logs")
  expect(fixLink({ do: "cleanup" })?.href).toBe("/docker/cleanup")
  expect(fixLink({ do: "limits", container: "x" })).toBeUndefined()
  expect(fixLink({ do: "logs" })).toBeUndefined()
})

test("a chart has the unit that gives round steps", () => {
  const c = chartOf({ metric: "memory", from: ago(3), step: 60, values: [GB, null, 2 * GB], level: 16 * GB })
  expect(c).toMatchObject({ title: "Memory in use", values: [1, null, 2], level: { value: 16, label: "All there is" } })
  expect(c.to - c.from).toBe(120_000)
  expect(c.format(1.5)).toBe("1.5 GB")
  const small = chartOf({ metric: "memory", container: "x", from: ago(3), step: 20, values: [100 * MB], level: 256 * MB })
  expect([small.title, small.level?.value, small.tick(100)]).toEqual(["Memory of x", 256, "100 MB"])
  const cpu = chartOf({ metric: "cpu", container: "x", from: ago(3), step: 20, values: [95], level: 100 })
  expect([cpu.title, cpu.values[0], cpu.format(95.4)]).toEqual(["CPU of x", 95, "95%"])
})

test("a notification asks the alerts again", () => {
  expect(invalidationsFor("docker.alert")).toEqual(["/v1/docker/alerts", "/v1/docker/places", "/v1/alerts"])
})
