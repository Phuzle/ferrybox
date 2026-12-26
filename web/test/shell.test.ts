// The dashboard shell's pure parts: runAction, the router's paths, the
// routes table, the command box's matching, and event invalidation.

import { describe, expect, test } from "bun:test"

import { createRunAction, type Toaster } from "@/lib/actions"
import type { NotificationKind } from "@/lib/api"
import { commandBoxHeld, holdCommandBox, onCommandBoxHold, rankCommands, registerCommandProvider, providedCommands, scoreText, type CommandItem } from "@/lib/commands"
import { detailHref, detailPrefixes, hostHref, linkPages, notificationPage, profileHref, ssoHref, tunnelHref } from "@/lib/links"
import pagesTable from "../../internal/notify/testdata/pages.json"
import { routeFor } from "@/lib/nav"
import { QueryCache } from "@/lib/query"
import { invalidationsFor } from "@/lib/query-events"
import { buildPath, matchPath, withSearch } from "@/lib/router"

function fakeToaster() {
  const shown: { kind: string; title: string; id?: string | number; description?: string }[] = []
  let n = 0
  const t: Toaster = {
    success: (title, o) => (shown.push({ kind: "success", title, ...o }), o?.id ?? ++n),
    error: (title, o) => (shown.push({ kind: "error", title, ...o }), o?.id ?? ++n),
    loading: (title, o) => (shown.push({ kind: "loading", title, ...o }), o?.id ?? ++n),
    dismiss: (id) => shown.push({ kind: "dismiss", title: "", id }),
  }
  return { t, shown }
}

describe("runAction", () => {
  test("toasts success, invalidates, and returns the value", async () => {
    const cache = new QueryCache({ fetch: async () => "x" })
    await cache.fetch("/v1/forwards")
    cache.observe("/v1/forwards")
    let fetched = 0
    cache.subscribe("/v1/forwards", () => fetched++)
    const { t, shown } = fakeToaster()
    const run = createRunAction({ toast: t, cache })
    const r = await run(async () => 42, { success: (v) => `Got ${v}`, error: "Could not", invalidate: "/v1/forwards" })
    expect(r).toEqual({ ok: true, value: 42 })
    expect(shown).toEqual([{ kind: "success", title: "Got 42", id: undefined, description: undefined }])
    expect(fetched).toBeGreaterThan(0)
  })

  test("toasts the daemon's message on failure, as a sentence", async () => {
    const cache = new QueryCache()
    const { t, shown } = fakeToaster()
    const run = createRunAction({ toast: t, cache })
    const r = await run(
      async () => {
        throw new Error("port 5432 is in use")
      },
      { success: "Done", error: "Could not open the tunnel" }
    )
    expect(r.ok).toBeFalse()
    expect(shown).toEqual([{ kind: "error", title: "Could not open the tunnel", id: undefined, description: "Port 5432 is in use" }])
  })

  test("a loading toast becomes the outcome; quiet failures stay quiet without one", async () => {
    const cache = new QueryCache()
    const { t, shown } = fakeToaster()
    const run = createRunAction({ toast: t, cache })
    await run(async () => 1, { loading: "Refreshing", success: "Refreshed", error: "x" })
    expect(shown.map((s) => [s.kind, s.title, s.id])).toEqual([
      ["loading", "Refreshing", undefined],
      ["success", "Refreshed", 1],
    ])
    shown.length = 0
    await run(
      async () => {
        throw new Error("no")
      },
      { error: "x", quiet: true }
    )
    expect(shown).toEqual([])
    // A success message may answer undefined: no toast, the loading one goes.
    await run(async () => 0, { loading: "Asking", success: () => undefined, error: "x" })
    expect(shown.map((s) => s.kind)).toEqual(["loading", "dismiss"])
  })

  test("counts as in flight while it runs", async () => {
    const cache = new QueryCache()
    const { t } = fakeToaster()
    const run = createRunAction({ toast: t, cache })
    let during = -1
    await run(
      async () => {
        await Promise.resolve()
        during = cache.inFlight()
      },
      { error: "x" }
    )
    expect(during).toBe(1)
    await new Promise((r) => setTimeout(r, 0))
    expect(cache.inFlight()).toBe(0)
  })
})

describe("router paths", () => {
  test("matchPath reads params", () => {
    expect(matchPath("/aws/databases/:id", "/aws/databases/orders-db")).toEqual({ id: "orders-db" })
    expect(matchPath("/aws/databases/:id", "/aws/databases/orders%2Fdb/")).toEqual({ id: "orders/db" })
    expect(matchPath("/aws/databases/:id", "/aws/databases")).toBeUndefined()
    expect(matchPath("/aws/databases/:id", "/aws/databases/")).toBeUndefined()
    expect(matchPath("/aws/databases/:id", "/aws/databases/a/b")).toBeUndefined()
    expect(matchPath("/keys", "/keys")).toEqual({})
    expect(matchPath("/x/:id", "/x/%E0%A4%A")).toBeUndefined()
  })

  test("buildPath and withSearch", () => {
    expect(buildPath("/aws/databases/:id", { id: "a b/c" })).toBe("/aws/databases/a%20b%2Fc")
    expect(withSearch("/aws/databases", { profile: "dev" })).toBe("/aws/databases?profile=dev")
    expect(withSearch("/aws/databases", { profile: undefined }, "?profile=dev&kind=x")).toBe("/aws/databases?kind=x")
  })

  test("routeFor finds pages and detail pages", () => {
    expect(routeFor("/keys")?.page.path).toBe("/keys")
    expect(routeFor("/keys")?.detail).toBeUndefined()
    const r = routeFor("/aws/databases/orders")
    expect(r?.page.path).toBe("/aws/databases")
    expect(r?.params).toEqual({ id: "orders" })
    expect(r?.detail?.title(r.params)).toBe("orders")
    expect(routeFor("/nope")).toBeUndefined()
  })
})

describe("command box matching", () => {
  const items: CommandItem[] = [
    { id: "page:/keys", group: "Pages", label: "Keys" },
    { id: "page:/aws/databases", group: "Pages", label: "Databases", keywords: ["rds"] },
    { id: "act:lock", group: "Actions", label: "Lock dashboard" },
    { id: "db:orders", group: "Databases", label: "orders-prod", hint: "postgres · prod" },
    { id: "db:billing", group: "Databases", label: "billing-db", hint: "mysql · prod" },
  ]

  test("scoreText ranks exact, prefix, word start, substring, letters in order", () => {
    const s = (w: string, t: string) => scoreText(w, t)
    expect(s("keys", "keys")).toBeGreaterThan(s("key", "keys"))
    expect(s("key", "keys")).toBeGreaterThan(s("prod", "orders-prod"))
    expect(s("prod", "orders-prod")).toBeGreaterThan(s("rder", "orders-prod"))
    expect(s("rder", "orders-prod")).toBeGreaterThan(s("ordp", "orders-prod"))
    expect(s("ordp", "orders-prod")).toBeGreaterThan(0)
    expect(s("zzz", "orders-prod")).toBe(0)
  })

  test("every word must match; groups follow their best item", () => {
    const g = rankCommands(items, "prod")
    expect(g.map((x) => x.group)).toEqual(["Databases"])
    expect(g[0].items.map((i) => i.id)).toEqual(["db:orders", "db:billing"]) // label beats hint
    expect(rankCommands(items, "postgres prod")[0].items.map((i) => i.id)).toEqual(["db:orders"])
    expect(rankCommands(items, "rds")[0].items[0].id).toBe("page:/aws/databases")
    expect(rankCommands(items, "nothing-like-this")).toEqual([])
  })

  test("no query lists everything in its order, a few per group", () => {
    const g = rankCommands(items, "", { emptyLimit: 1 })
    expect(g.map((x) => [x.group, x.items.length])).toEqual([
      ["Pages", 1],
      ["Actions", 1],
      ["Databases", 1],
    ])
  })

  test("providers add items from the cache and can be removed", async () => {
    const cache = new QueryCache({ fetch: async () => ({ names: ["a", "b"] }) })
    await cache.fetch("/v1/things")
    // Other test files' modules may have registered theirs (lib/keys adds
    // actions even with an empty cache): only this test's count.
    const others = providedCommands(cache).map((i) => i.id)
    const ours = () => providedCommands(cache).filter((i) => !others.includes(i.id))
    const stop = registerCommandProvider("things", (c) =>
      c.data<{ names: string[] }>("/v1/things").flatMap(({ data }) => data.names.map((n) => ({ id: `t:${n}`, group: "Things", label: n })))
    )
    const broken = registerCommandProvider("broken", () => {
      throw new Error("bug")
    })
    expect(ours().map((i) => i.id)).toEqual(["t:a", "t:b"])
    stop()
    broken()
    expect(ours()).toEqual([])
  })
})

describe("event invalidation", () => {
  test("maps notification kinds to cache keys", () => {
    expect(invalidationsFor("host.down")).toEqual(["/v1/hosts", "/v1/alerts", "/v1/monitor"])
    expect(invalidationsFor("server.alert")).toEqual(["/v1/alerts", "/v1/monitor"])
    expect(invalidationsFor("forward.dropped")).toEqual(["/v1/forwards", "/v1/activity"])
    expect(invalidationsFor("aws.session.expired")).toEqual(["/v1/aws", "/v1/forwards", "/v1/activity"])
    expect(invalidationsFor("prompt.waiting")).toEqual(["/v1/prompts"])
    expect(invalidationsFor("something.else")).toEqual([])
  })
})

describe("links", () => {
  test("a notification opens its link when the dashboard has it, else its kind's page", () => {
    // The table TestPage in internal/notify/link_test.go runs too.
    expect([...linkPages].sort()).toEqual(pagesTable.pages)
    expect([...detailPrefixes].sort()).toEqual(pagesTable.details)
    for (const c of pagesTable.cases) {
      expect({ ...c, got: notificationPage({ kind: c.kind as NotificationKind, link: c.link || undefined }) }).toEqual({ ...c, got: c.want })
    }
  })

  test("objects link to their own pages", () => {
    expect(hostHref("web prod")).toBe("/ssh/hosts/web%20prod")
    expect(profileHref("dev")).toBe("/aws/sessions/dev")
    expect(ssoHref("corp")).toBe("/aws/sso/corp")
    // The links the daemon's alerts carry open the same pages.
    for (const link of [hostHref("web prod"), profileHref("dev"), ssoHref("corp")]) {
      expect(notificationPage({ kind: "something.new" as NotificationKind, link })).toBe(link)
    }
  })

  test("a detail link falls back until the dashboard has that page", () => {
    expect(detailHref("/keys/:id", { id: "k 1" }, "/keys")).toBe("/keys/k%201")
    expect(detailHref("/nothing/:name", { name: "vps" }, "/ssh/hosts?q=vps")).toBe("/ssh/hosts?q=vps")
  })

  test("a tunnel opens its database's page", () => {
    expect(tunnelHref({ host: "dev", targetHost: "orders.abc.eu-west-1.rds.amazonaws.com" })).toBe(
      "/aws/databases/orders?profile=dev"
    )
    expect(tunnelHref({ host: "dev" })).toBe("/aws/databases?profile=dev")
  })
})

test("the command box is held closed until every hold is released", () => {
  let changes = 0
  const off = onCommandBoxHold(() => changes++)
  const a = holdCommandBox()
  const b = holdCommandBox()
  a()
  a()
  expect(commandBoxHeld()).toBe(true)
  b()
  expect(commandBoxHeld()).toBe(false)
  expect(changes).toBe(4)
  off()
  holdCommandBox()()
  expect(changes).toBe(4)
})
