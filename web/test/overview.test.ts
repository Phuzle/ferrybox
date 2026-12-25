import { expect, test } from "bun:test"

import type { Health, HostStatus } from "../src/lib/api"
import { answerMs, backupApps, hostCounts, noAnswerWords, shownHealth, wellWords, type JobState } from "../src/lib/overview"
import type { SyncApp } from "../src/lib/sync"

const host = (health: Health) => ({ name: "db", health }) as HostStatus
const behind = (state: Health["state"]) => host({ state: "unknown", via: "web", jump: { state, latency_ms: 20 } })

test("the daemon leaves 0 ms out: a host that is up still answered", () => {
  expect(answerMs({ state: "up" })).toBe(0)
  expect(answerMs({ state: "slow", latency_ms: 900 })).toBe(900)
  expect(answerMs({ state: "down" })).toBeUndefined()
  expect(answerMs({ state: "unknown" })).toBeUndefined()
})

test("a host behind another is never called healthy: only the way to it is checked", () => {
  expect(shownHealth(behind("up")).state).toBe("unknown")
  expect(shownHealth(behind("up")).latency_ms).toBeUndefined()
  expect(shownHealth(behind("down")).state).toBe("down")
  expect(shownHealth(behind("slow")).state).toBe("slow")
  expect(hostCounts([host({ state: "up" }), behind("up"), behind("down")])).toEqual({ up: 1, slow: 0, down: 1, unknown: 1 })
})

test("an app that is paused is not called up to date", () => {
  const app = (health: string) => ({ name: "shop", health, disabled: false }) as SyncApp
  const job = (words: string, tone: JobState["tone"] = "idle"): JobState => ({ app: "shop", job: words, tone, words })
  const words = (jobs: JobState[], health = "ok") => backupApps([app(health)], jobs).map((a) => [a.tone, a.words])[0]
  expect(words([job("Paused")])).toEqual(["idle", "Paused"])
  expect(words([job("No backup yet"), job("Off")])).toEqual(["idle", "Off"])
  expect(words([job("Paused"), job("Up to date", "ok")])).toEqual(["ok", "Up to date"])
  // Its other jobs send their own: they are not in the list.
  expect(words([job("No backup yet")])).toEqual(["ok", "Up to date"])
  expect(words([job("Paused")], "damaged")).toEqual(["bad", "Damaged"])
})

test("no answer time is not always a host that does not answer", () => {
  expect(noAnswerWords([])).toBe("No hosts yet")
  expect(noAnswerWords([host({ state: "unknown" })])).toBe("No host checked yet")
  expect(noAnswerWords([host({ state: "unknown" }), host({ state: "down" })])).toBe("No host answers")
})

test("when nothing needs you, Home says what works, and never more than is known", () => {
  const up = host({ state: "up" })
  const calm = { hosts: [up], tunnels: { on: 0, open: 0, stuck: 0 }, jobs: [], apps: [] }
  const say = (s: Partial<Parameters<typeof wellWords>[0]>) => wellWords({ ...calm, ...s }, () => "2 h ago")
  expect(say({})).toEqual({ title: "All is well", text: "Your host answers.", well: true })
  expect(say({ hosts: [up, up, up], tunnels: { on: 2, open: 2, stuck: 0 }, apps: [{ lastBackup: "2026-01-02" }] as SyncApp[] }).text).toBe("All 3 hosts answer, 2 tunnels are open and the last backup was 2 h ago.")
  expect(say({ hosts: [up, host({ state: "unknown" })] }).text).toBe("1 of 2 hosts answers.")
  // Nothing is known to work.
  expect(say({ hosts: [host({ state: "unknown" })] })).toEqual({ title: "Nothing needs you", text: "", well: false })
  // An app that was never backed up is told, and is not "well".
  expect(say({ apps: [{ name: "blog" }] as SyncApp[] })).toEqual({ title: "Nothing needs you", text: "Your host answers. blog has no backup yet.", well: false })
  // A slow host, a stuck tunnel or a late backup is no "need", but not well.
  expect(say({ hosts: [up, host({ state: "slow" })] }).well).toBeFalse()
  expect(say({ tunnels: { on: 1, open: 0, stuck: 1 } }).well).toBeFalse()
  expect(say({ jobs: [{ app: "shop", job: "db", tone: "bad", words: "Failing" }] }).well).toBeFalse()
})
