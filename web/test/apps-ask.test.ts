import { expect, test } from "bun:test"
import { ApiError } from "../src/lib/api"
import { askThenGo, saysMore, type FirstAnswer } from "../src/pages/apps/api"

// T-116 must 5: a token is sent at once only when the first answer says no
// more than "sure?".
test("saysMore", () => {
  expect(saysMore({ confirm: "t", error: "This stops it." })).toBe(false)
  expect(saysMore({ confirm: "t", forget: true })).toBe(true)
  expect(saysMore({ confirm: "t", stays: ["its volumes"] })).toBe(true)
  expect(saysMore({ confirm: "t", warnings: ["db is kept"] })).toBe(true)
})

test("askThenGo goes, stops, and goes with the token", async () => {
  const sent: string[] = []
  const go = async (t: string) => {
    sent.push(t)
    return "done"
  }
  expect(await askThenGo(async () => ({ confirm: "a" }), go)).toEqual({ done: "done" })
  const forget: FirstAnswer = { confirm: "b", forget: true, stays: ["its containers"] }
  expect(await askThenGo(async () => forget, go)).toEqual({ asked: forget })
  expect(await askThenGo(async () => forget, go, "b")).toEqual({ done: "done" })
  expect(sent).toEqual(["a", "b"])
})

test("a second yes asked by the call with the token comes back", async () => {
  const again = { confirm: "c", code: "confirm_needed", error: "One more thing." }
  const r = await askThenGo(
    async () => ({ confirm: "a" }),
    async () => {
      throw new ApiError(409, "One more thing.", again)
    }
  )
  expect(r.asked?.confirm).toBe("c")
})
