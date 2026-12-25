// Settings > General: the words for keep-alive and the waiting time, the
// password form's checks, the 401 of a session that was just replaced, and the
// tips' switch in this browser's storage.

import { beforeEach, describe, expect, test } from "bun:test"

import { ApiError, changePassword, request, setSignedOutHandler } from "@/lib/api"
import { oldest } from "@/lib/format"
import { durationSeconds, holdChoices, holdText, keepAliveText, keepAliveValue, newPasswordProblem, passwordAnswer, signedOutText, type KeepAlive } from "@/lib/settings"
import { hiddenTips, setTips, showHiddenTips, tipsOn } from "@/lib/tips"

const hosts = (on: number, off: number, own = 0): KeepAlive => ({
  on: Array.from({ length: on }, (_, i) => `on${i}`),
  off: Array.from({ length: off }, (_, i) => `off${i}`),
  own: Array.from({ length: own }, (_, i) => `own${i}`),
  lines: [],
  file: "",
})

describe("keep-alive", () => {
  test("says for how many hosts it is on", () => {
    expect(keepAliveText(hosts(0, 0))).toBe("No host added in ferrybox yet")
    expect(keepAliveText(hosts(3, 2))).toBe("On for 3 of 5")
    expect(keepAliveText(hosts(5, 0))).toBe("On for all 5 hosts")
    expect(keepAliveText(hosts(1, 0))).toBe("On for the one host")
    expect(keepAliveText(hosts(0, 4))).toBe("Off for all 4 hosts")
    expect(keepAliveText(hosts(0, 3, 1))).toBe("Off for 3 of 4, 1 with its own values")
    expect(keepAliveText(hosts(2, 1, 2))).toBe("On for 2 of 5, 2 with their own values")
  })

  test("neither side of the switch is on when the hosts differ", () => {
    expect(keepAliveValue(hosts(3, 2))).toBe("")
    expect(keepAliveValue(hosts(3, 0, 1))).toBe("on")
    expect(keepAliveValue(hosts(0, 3))).toBe("off")
    expect(keepAliveValue(hosts(0, 0, 1))).toBe("")
  })
})

describe("how long questions wait", () => {
  test("reads Go's durations", () => {
    expect(durationSeconds("12h")).toBe(43200)
    expect(durationSeconds("12h0m0s")).toBe(43200)
    expect(durationSeconds("1h30m")).toBe(5400)
  })

  test("says them in words", () => {
    expect(["1h", "4h", "24h", "72h", "90m", "5m"].map(holdText)).toEqual(["1 hour", "4 hours", "1 day", "3 days", "1 h 30 min", "5 min"])
  })

  test("keeps a value from config.json among the choices", () => {
    expect(holdChoices("12h0m0s")).toEqual({ value: "12h", choices: ["1h", "4h", "12h", "24h", "72h"] })
    expect(holdChoices("90m")).toEqual({ value: "90m", choices: ["1h", "90m", "4h", "12h", "24h", "72h"] })
  })
})

describe("the password form", () => {
  test("checks the new password as the daemon does", () => {
    expect(newPasswordProblem("1234567", "1234567")?.field).toBe("new")
    expect(newPasswordProblem("x".repeat(257), "x".repeat(257))?.field).toBe("new")
    expect(newPasswordProblem("12345678", "12345679")?.field).toBe("again")
    expect(newPasswordProblem("ünïcødé!", "ünïcødé!")).toBeUndefined()
    // Characters, not UTF-16 units.
    expect(newPasswordProblem("🚢".repeat(7), "🚢".repeat(7))?.field).toBe("new")
  })

  test("puts the daemon's refusal at its field", () => {
    const no = (status: number, code?: string) => passwordAnswer(new ApiError(status, "said so", { error: "said so", code }))
    expect(no(403, "password_wrong").field).toBe("current")
    expect(no(429, "password_wait").field).toBe("current")
    expect(no(400)).toEqual({ field: "new", text: "said so" })
    expect(no(409)).toEqual({ field: "form", text: "said so" })
    expect(passwordAnswer(new Error("offline")).field).toBe("form")
  })

  test("says who was signed out", () => {
    expect([0, 1, 2].map(signedOutText)).toEqual(["No other browser was signed in", "1 other browser was signed out", "2 other browsers were signed out"])
  })
})

test("a 401 while the password changes is looked at after the answer, once", async () => {
  const real = globalThis.fetch
  let finish = () => {}
  const said: string[] = []
  setSignedOutHandler(() => said.push("signed out?"))
  globalThis.fetch = ((path: string) =>
    path === "/v1/auth/password"
      ? new Promise<Response>((ok) => (finish = () => ok(new Response(`{"signed_out":0}`))))
      : Promise.resolve(new Response(`{"error":"sign in"}`, { status: 401 }))) as typeof fetch
  try {
    const change = changePassword("old one", "new one")
    await Promise.all([request("GET", "/v1/hosts"), request("GET", "/v1/status")].map((p) => p.catch(() => {})))
    expect(said).toEqual([])
    finish()
    await change
    await new Promise((r) => setTimeout(r, 0))
    expect(said).toEqual(["signed out?"])
    // The sign-in routes' own 401 is an answer.
    await request("POST", "/v1/auth/login").catch(() => {})
    await new Promise((r) => setTimeout(r, 0))
    expect(said).toHaveLength(1)
  } finally {
    globalThis.fetch = real
    setSignedOutHandler(() => {})
  }
})

describe("tips", () => {
  const kept = new Map<string, string>()
  const store = {
    get length() {
      return kept.size
    },
    key: (i: number) => [...kept.keys()][i] ?? null,
    getItem: (k: string) => kept.get(k) ?? null,
    setItem: (k: string, v: string) => void kept.set(k, v),
    removeItem: (k: string) => void kept.delete(k),
    clear: () => kept.clear(),
  } as Storage
  beforeEach(() => kept.clear())

  test("are on until switched off", () => {
    expect(tipsOn(store)).toBeTrue()
    setTips(false, store)
    expect(tipsOn(store)).toBeFalse()
    expect(kept.get("ferrybox-tips")).toBe("off")
    setTips(true, store)
    expect(tipsOn(store)).toBeTrue()
  })

  test("hidden ones come back, and nothing else goes", () => {
    kept.set("ferrybox-tips", "on").set("ferrybox-tips-hidden:keys", "1").set("theme", "dark").set("ferrybox-tips-hidden:hosts", "1")
    expect(hiddenTips(store)).toBe(2)
    showHiddenTips(store)
    expect([...kept.keys()]).toEqual(["ferrybox-tips", "theme"])
  })
})

test("oldest finds when the whole list was last checked", () => {
  expect(oldest(["2026-12-25T10:00:00Z", undefined, "2026-12-25T09:00:00+00:00"])).toBe("2026-12-25T09:00:00+00:00")
  expect(oldest([undefined])).toBeUndefined()
})
