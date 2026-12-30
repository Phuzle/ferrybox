import { expect, test } from "bun:test"
import { appsApi } from "../src/pages/apps/api"
import { restoreDecide } from "../src/pages/apps/words"

// T-122 third c: the words of "It took place" / "It did not" follow what
// was asked. After "Go back", "it took place" means the old data is in use.
test("after Go back the decide words speak of the way back", () => {
  const d = restoreDecide({ progress: "Going back" }, "db")
  expect(d.took.action).toBe("It went back")
  expect(d.took.body).toContain("db has its data from before the swap again")
  expect(d.took.success).toContain("the data from before is in use")
  expect(d.didNot.body).toContain("db still uses the backup")
  expect(`${d.took.title} ${d.didNot.title}`).not.toContain("swap took place")
})

test("on a swap the decide words speak of the swap", () => {
  const d = restoreDecide({ progress: "Swapping" }, "db")
  expect(d.took.action).toBe("It took place")
  expect(d.took.body).toContain("db uses the backup now")
  expect(d.didNot.success).toContain("the data from before stays in use")
})

// "Throw away" after "Go back": Go answers 409 with a token; the screen
// shows it and sends the token with the yes.
test("throw away gives Go's ask back, then goes with the token", async () => {
  const real = globalThis.fetch
  const seen: string[] = []
  globalThis.fetch = ((path: string, init?: RequestInit) => {
    seen.push(`${init?.method} ${path}`)
    if (!path.includes("confirm="))
      return Promise.resolve(new Response(JSON.stringify({ error: "It was in use; what was written to it is lost.", code: "confirm_needed", confirm: "tok-1", expires: "2027-01-01T00:00:00Z" }), { status: 409 }))
    return Promise.resolve(new Response(JSON.stringify({ id: 7, service: "db", snapshot: "s1", state: "thrown_away" })))
  }) as typeof fetch
  try {
    const first = await appsApi.throwAway("shop", "production", "db", 7)
    expect(first.done).toBeUndefined()
    expect(first.asked?.confirm).toBe("tok-1")
    expect(first.asked?.error).toContain("lost")
    const then = await appsApi.throwAway("shop", "production", "db", 7, first.asked!.confirm)
    expect(then.done?.state).toBe("thrown_away")
    expect(seen[0]?.startsWith("DELETE ")).toBe(true)
    expect(seen[1]).toContain("confirm=tok-1")
  } finally {
    globalThis.fetch = real
  }
})
