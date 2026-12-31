// The DNS screens: what they send and say (pages/domains).

import { afterEach, describe, expect, test } from "bun:test"

import { routeFor } from "@/lib/nav"
import { changeInvalidations } from "@/lib/query-events"
import { asks, saysNo, changeBody, zonePath, type DNSChange, type DNSRecord } from "@/pages/domains/api"
import { wantsRecord } from "@/pages/domains/add-record"
import { changeText, changeTone, differs, found, fullName, outcome, shortName, ttlChoices, ttlText, valuesOf, yesWord } from "@/pages/domains/words"

const a: DNSRecord = { name: "shop.example.com", type: "A", values: ["203.0.113.10"], ttl: 300, sum: "s1", ours: true }
const change = (more: Partial<DNSChange> = {}): DNSChange => ({ id: 1, zone: "1-a", zone_name: "example.com", name: a.name, type: "A", state: "done", can_undo: true, made: "2026-12-31T00:00:00Z", ...more })

const real = globalThis.fetch
afterEach(() => {
  globalThis.fetch = real
})

describe("asks", () => {
  const answers = (list: [number, unknown][]) => {
    const sent: { url: string; body: unknown }[] = []
    globalThis.fetch = (async (url: string | URL | Request, init?: RequestInit) => {
      sent.push({ url: String(url), body: init?.body ? JSON.parse(String(init.body)) : undefined })
      const [status, body] = list.shift()!
      return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } })
    }) as typeof fetch
    return sent
  }
  test("the first and the second question come back to be shown; nothing is sent by itself", async () => {
    const sent = answers([
      [409, { code: "confirm_needed", confirm: "one", step: 1, steps: 2 }],
      [409, { code: "confirm_again", confirm: "two", step: 2, steps: 2 }],
      [200, change()],
    ])
    const body = changeBody(a)
    const first = await asks("/v1/dns/zones/1-a/changes", body)
    expect(first.plan?.confirm).toBe("one")
    expect(sent).toHaveLength(1)
    const second = await asks("/v1/dns/zones/1-a/changes", body, "one")
    expect(second.plan?.confirm).toBe("two")
    expect(second.done).toBeUndefined()
    expect(sent).toHaveLength(2)
    expect((await asks("/v1/dns/zones/1-a/changes", body, "two")).done?.state).toBe("done")
    expect(sent.map((s) => s.url.split("?")[1])).toEqual([undefined, "confirm=one", "confirm=two"])
    expect(sent.every((s) => JSON.stringify(s.body) === JSON.stringify(body))).toBe(true)
  })
  test("a refusal is an error, not a question", async () => {
    answers([[409, { code: "changed", error: "It changed since ferrybox looked; look again." }]])
    await expect(asks("/v1/dns/zones/1-a/changes", {})).rejects.toThrow("It changed")
  })
  test("only an answer of ferrybox says that nothing was changed", async () => {
    answers([[409, { code: "changed", error: "It changed." }], [502, "<html>bad gateway</html>"]])
    expect(saysNo(await asks("/v1/dns/zones/1-a/changes", {}, "t").catch((e) => e))).toBe(true)
    expect(saysNo(await asks("/v1/dns/zones/1-a/changes", {}, "t").catch((e) => e))).toBe(false)
    globalThis.fetch = (() => Promise.reject(new TypeError("Failed to fetch"))) as unknown as typeof fetch
    expect(saysNo(await asks("/v1/dns/zones/1-a/changes", {}, "t").catch((e) => e))).toBe(false)
  })
})

test("a change names the record it saw by its sum, and sends only what the route takes", () => {
  expect(changeBody(a, { ...a, values: ["203.0.113.20"] })).toEqual({ was: { name: a.name, type: "A", sum: "s1" }, want: { name: a.name, type: "A", values: ["203.0.113.20"], ttl: 300 } })
  expect(changeBody(a)).toEqual({ was: { name: a.name, type: "A", sum: "s1" } })
  expect(changeBody(undefined, { ...a, proxied: true }).want?.proxied).toBe(true)
})

test("names", () => {
  for (const [typed, want] of [
    ["", "example.com"],
    ["@", "example.com"],
    ["Shop", "shop.example.com"],
    ["*.shop", "*.shop.example.com"],
    ["shop.example.com.", "shop.example.com"],
    ["example.com", "example.com"],
    ["notexample.com", "notexample.com.example.com"],
  ])
    expect(fullName(typed, "example.com")).toBe(want)
  expect(shortName("example.com", "example.com")).toBe("@")
  expect(shortName("a.b.example.com", "example.com")).toBe("a.b")
  expect(valuesOf(" 10 a \n\n20 b\n")).toEqual(["10 a", "20 b"])
})

test("TTL", () => {
  expect([1, 60, 300, 3600, 7200, 86400, 90].map(ttlText)).toEqual(["Automatic", "1 minute", "5 minutes", "1 hour", "2 hours", "1 day", "90 seconds"])
  expect(ttlChoices("route53")).not.toContain(1)
  expect(ttlChoices("cloudflare")).toContain(1)
  // What is there now can stay.
  expect(ttlChoices("route53", 172800)).toContain(172800)
})

test("the second yes says so", () => {
  expect(yesWord({ was: a, want: undefined, step: 1 })).toBe("Delete the record")
  expect(yesWord({ was: a, want: undefined, step: 2 })).toBe("Yes, delete the record")
  expect(yesWord({ was: undefined, want: a, step: 1 }, true)).toBe("Put it back")
})

test("old and new: what goes and what comes", () => {
  const d = differs({ ...a, values: ["1", "2"] }, { ...a, values: ["2", "3"], ttl: 60 })
  expect([d.gone("1"), d.gone("2"), d.fresh("2"), d.fresh("3"), d.ttl, d.proxy]).toEqual([true, false, false, true, true, false])
  // Another type: everything goes, everything comes.
  const t = differs({ ...a, type: "CNAME", values: ["x"] }, { ...a, values: ["x"] })
  expect([t.gone("x"), t.fresh("x")]).toEqual([true, true])
})

test("what became of a change", () => {
  expect(outcome(change({ was: a, want: a })).title).toBe("Changed the A record of shop.example.com")
  expect(outcome(change({ was: a, want: a })).bad).toBeUndefined()
  for (const state of ["unknown", "other", "not_done"] as const) {
    const o = outcome(change({ state, error: "Why." }))
    expect(o.bad).toBe(true)
    expect(o.description).toBe("Why.")
  }
  expect(changeTone(change({ state: "unknown" }))).toBe("warn")
  expect(changeTone(change({ state: "other" }))).toBe("bad")
  expect(changeText({ want: a })).toBe("made A 203.0.113.10")
  expect(changeText({ was: a, want: { ...a, ttl: 60 } })).toBe("changed TTL 5 minutes to 1 minute")
  expect(changeText({ was: { ...a, type: "CNAME", values: ["x"] }, want: a, undo_of: 1 })).toBe("Put back: changed CNAME x to A 203.0.113.10")
})

test("search", () => {
  const rs = [a, { ...a, name: "example.com", type: "MX", values: ["10 mail.example.com"] }]
  expect(found(rs, "MAIL")).toEqual([rs[1]])
  expect(found(rs, "shop")).toEqual([rs[0]])
  expect(found(rs, " ")).toEqual(rs)
})

test("a zone has its own page, before an app's tab", () => {
  const r = routeFor(zonePath("1-0a1b2c"))
  expect(r?.detail?.pattern).toBe("/apps/domains/:zone")
  expect(r?.params.zone).toBe("1-0a1b2c")
  expect(r?.page.path).toBe("/apps/domains")
})

test("the button is there only where a record is missing or wrong", () => {
  const dns = (state: string) => ({ dns: { state } }) as Parameters<typeof wantsRecord>[0]
  expect(["missing", "wrong", "ok", "no_ports", "no_address", "unchecked"].map((s) => wantsRecord(dns(s)))).toEqual([true, true, false, false, false, false])
})

test("a DNS change asks the DNS keys again", () => {
  expect(changeInvalidations({ kind: "dns", id: 0 })).toEqual(["/v1/dns"])
})
