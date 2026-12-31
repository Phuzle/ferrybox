import { expect, test } from "bun:test"
import type { Restore } from "../src/pages/apps/api"
import { restoreFinding } from "../src/pages/apps/words"

// T-122 must 6: a swap whose end ferrybox did not see. Go's answer as
// backup's manager writes it.
const goSaid = "The host did not answer. Ferrybox does not know yet whether the swap took place; it asks the host again, and nothing can be done with this restore until then."
const base: Restore = { id: 3, service: "db", snapshot: "s1", state: "unknown", error: goSaid }

test("unknown says ferrybox is still finding out, in Go's words", () => {
  const f = restoreFinding(base)
  expect(f?.title).toBe("Finding out whether the swap took place")
  expect(f?.body).toBe(goSaid)
})

test("unknown on the way back names the way back; without Go's words it says why", () => {
  const f = restoreFinding({ ...base, error: undefined, progress: "Going back" })
  expect(f?.title).toBe("Finding out whether the way back took place")
  expect(f?.body).toContain("asks it again by itself")
})

test("only unknown has the finding-out words", () => {
  for (const state of ["loading", "ready", "swapped", "thrown_away", "failed"] as const) expect(restoreFinding({ ...base, state })).toBeUndefined()
})
