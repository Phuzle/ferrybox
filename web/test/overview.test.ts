import { expect, test } from "bun:test"

import type { Health, HostStatus } from "../src/lib/api"
import { answerMs, backupApps, hostCounts, noAnswerWords, shownHealth, type JobState } from "../src/lib/overview"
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
