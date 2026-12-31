import { expect, test } from "bun:test"
import { envState } from "../src/pages/apps/words"
// Version 1 runs; a deployment of version 2 failed before the switch (image not found).
test("a live app whose last deployment stopped before the switch is not stopped", () => {
  expect(envState({ current: 1, deployment: { state: "stopped" } } as never)).not.toBe("stopped")
})
