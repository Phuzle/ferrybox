// The tips under a short list (lib/tips): when they show and which.

import { beforeEach, describe, expect, test } from "bun:test"

import type { HostStatus } from "@/lib/api"
import { QueryCache } from "@/lib/query"
import { hiddenTips, hideTips, knowFrom, learnPages, setTips, shortList, showHiddenTips, tipsFor, tipsHidden, tipsKey, tipsOn, tipsShow, unhideTips, type Know } from "@/lib/tips"

const texts = (page: Parameters<typeof tipsFor>[0], know: Know = {}) => tipsFor(page, know).map((t) => t.text)
const host = (over: Partial<HostStatus>) => ({ name: "web", source: "ferrybox", hostname: "203.0.113.10", identity_files: [], ...over }) as HostStatus

describe("the band", () => {
  test("shows under a short list, not under none or a long one", () => {
    const show = (count: number) => tipsShow({ count, on: true, hidden: false })
    expect(show(0)).toBeFalse()
    expect(show(1)).toBeTrue()
    expect(show(shortList)).toBeTrue()
    expect(show(shortList + 1)).toBeFalse()
  })

  test("not when it is hidden or tips are off", () => {
    expect(tipsShow({ count: 2, on: true, hidden: true })).toBeFalse()
    expect(tipsShow({ count: 2, on: false, hidden: false })).toBeFalse()
  })
})

describe("the tips", () => {
  test("every page has one to three, whatever is known", () => {
    for (const page of learnPages)
      for (const know of [{}, { hosts: [], apps: 0, snapshots: 0, connections: [], pulls: [], schedules: [], profiles: 0, forwards: 0 }]) {
        expect(tipsFor(page, know).length).toBeGreaterThan(0)
        expect(tipsFor(page, know).length).toBeLessThan(4)
      }
  })

  test("no em dash, and each ends as a sentence", () => {
    for (const page of learnPages)
      for (const t of texts(page)) {
        expect(t.includes("—")).toBeFalse()
        expect(t.endsWith(".")).toBeTrue()
      }
  })

  test("a host without a key comes first on Keys", () => {
    expect(texts("keys", { hosts: [host({ name: "db", identity_files: [] })] })[0]).toContain("db")
    expect(texts("keys", { hosts: [host({ name: "db", identity_files: ["~/.ssh/id"] })] }).some((t) => t.includes("db"))).toBeFalse()
    // Not read yet: nothing is claimed.
    expect(texts("keys").some((t) => t.startsWith("No key"))).toBeFalse()
  })

  test("an app without a backup is told to make one", () => {
    expect(texts("apps", { apps: 1, snapshots: 0 })[0]).toContain("first backup")
    expect(texts("apps", { apps: 1, snapshots: 4 }).some((t) => t.includes("first backup"))).toBeFalse()
  })

  test("nothing read is nothing known", () => {
    const know = knowFrom(new QueryCache())
    expect(Object.values(know).every((v) => v === undefined)).toBeTrue()
  })
})

describe("kept in the browser", () => {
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

  test("on until turned off", () => {
    expect(tipsOn(store)).toBeTrue()
    setTips(false, store)
    expect(kept.get(tipsKey)).toBe("off")
    expect(tipsOn(store)).toBeFalse()
  })

  test("hide is for one page, with a way back", () => {
    hideTips("keys", store)
    hideTips("runs", store)
    hideTips("keys", store)
    expect(hiddenTips(store)).toBe(2)
    expect(tipsHidden("keys", store)).toBeTrue()
    // "key" is another page than "keys".
    expect(tipsHidden("key", store)).toBeFalse()
    unhideTips("keys", store)
    expect(tipsHidden("keys", store)).toBeFalse()
    expect(tipsHidden("runs", store)).toBeTrue()
  })

  test("all of them come back at once, and nothing else goes", () => {
    kept.set("theme", "dark")
    setTips(true, store)
    hideTips("keys", store)
    showHiddenTips(store)
    expect([...kept.keys()]).toEqual(["theme", tipsKey])
  })

  test("a browser that keeps nothing shows them", () => {
    const blocked = new Proxy({} as Storage, {
      get() {
        throw new Error("SecurityError")
      },
    })
    expect(tipsOn(blocked)).toBeTrue()
    expect(tipsHidden("keys", blocked)).toBeFalse()
    hideTips("keys", blocked)
    setTips(false, blocked)
  })
})
