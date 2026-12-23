import { expect, test } from "bun:test"

import type { Health, HostStatus } from "../src/lib/api"
import { hostCounts, shownHealth } from "../src/lib/overview"

const host = (health: Health) => ({ name: "db", health }) as HostStatus
const behind = (state: Health["state"]) => host({ state: "unknown", via: "web", jump: { state, latency_ms: 20 } })

test("a host behind another is never called healthy: only the way to it is checked", () => {
  expect(shownHealth(behind("up")).state).toBe("unknown")
  expect(shownHealth(behind("up")).latency_ms).toBeUndefined()
  expect(shownHealth(behind("down")).state).toBe("down")
  expect(shownHealth(behind("slow")).state).toBe("slow")
  expect(hostCounts([host({ state: "up" }), behind("up"), behind("down")])).toEqual({ up: 1, slow: 0, down: 1, unknown: 1 })
})
