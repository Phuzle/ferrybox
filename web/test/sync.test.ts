// Sync's pure parts (T-82): untrusted text, sizes and modes, names and
// folders, the pages' addresses, the client snippet, events and commands.

import { describe, expect, test } from "bun:test"

import { crumbsFor } from "@/components/page-breadcrumbs"
import { activityInvalidations, actionToast, itemText, kindInfo } from "@/lib/activity"
import { ApiError } from "@/lib/api"
import { needsFrom } from "@/lib/needs"
import { routeFor } from "@/lib/nav"
import { runData } from "@/lib/pulls"
import { QueryCache } from "@/lib/query"
import { changeInvalidations } from "@/lib/query-events"
import {
  appCounts,
  appNameProblem,
  clientEnv,
  downloadProblem,
  downloadURL,
  errorCode,
  formatBytes,
  forgetApp,
  jobPath,
  modeText,
  nextFolder,
  offsetParam,
  pageRange,
  pathCrumbs,
  restoreFolder,
  retentionText,
  snapshotPath,
  syncApi,
  syncCommands,
  syncKeys,
  taskPercent,
  wholeNumber,
  type SyncApp,
} from "@/lib/sync"
import { visibleParts, visibleText } from "@/lib/untrusted"

const app = (name: string, more: Partial<SyncApp> = {}): SyncApp => ({
  name,
  created: "2026-12-01T00:00:00Z",
  disabled: false,
  createJobs: true,
  jobs: 1,
  snapshots: 3,
  blobs: 9,
  storedBytes: 100,
  health: "ok",
  damagedSnapshots: 0,
  ...more,
})
const push = {
  url: "http://127.0.0.1:7320",
  receiptKeys: [
    { key: "ed25519:new", status: "active" as const, created: "" },
    { key: "ed25519:old", status: "retired" as const, created: "" },
  ],
}
const r = { app: "acme", job: "nightly", tag: "20261222T020003Z" }

describe("untrusted text", () => {
  test("writes out control, bidi and invisible characters", () => {
    expect(visibleText("two\nlines\t\x1b[31m\x00")).toBe("two\\nlines\\t\\e[31m\\0")
    expect(visibleText("invoice-\u202Efdp.exe")).toBe("invoice-\\u202Efdp.exe")
    expect(visibleText("a\u2066b\u2069c\u200Bd\uFEFF\u061C\u2028")).toBe("a\\u2066b\\u2069c\\u200Bd\\uFEFF\\u061C\\u2028")
    expect(visibleText("\u0085\u{E0041}\uD800")).toBe("\\x85\\u{E0041}\\uD800")
    expect(visibleParts("a\u202Eb").map((p) => p.name)).toEqual([undefined, "U+202E right-to-left override", undefined])
  })

  test("leaves ordinary text alone, right-to-left letters and emoji included", () => {
    for (const s of ["", "a.txt", "<b>x</b> & \"y\"", "חשבונית 2026.pdf", "日本語", "👩‍💻 notes", "é"]) expect(visibleText(s)).toBe(s)
  })

  test("shows spaces at the ends, and a joiner outside an emoji", () => {
    expect(visibleText(" a b ")).toBe("\\x20a b\\x20")
    expect(visibleText("  ")).toBe("\\x20\\x20")
    expect(visibleText("a\u200Db")).toBe("a\\u200Db")
  })

  test("activity from Sync goes through it, other kinds do not", () => {
    expect(itemText({ kind: "sync-restore" }, "a\u202Eb")).toBe("a\\u202Eb")
    expect(itemText({ kind: "forward" }, "a\nb")).toBe("a\nb")
    const item = { id: "x", kind: "sync-restore", ref: "1", title: "R\n", state: "running" as const, started: "", updated: "", actions: [] }
    expect(actionToast(item, "cancel")).toBe("Cancelled: R\\n")
  })
})

describe("words", () => {
  test("formatBytes", () => {
    expect([0, 999, 1000, 1500, 73_400_320, 999_950, 999_949_999, 5e12].map(formatBytes)).toEqual(["0 B", "999 B", "1 kB", "1.5 kB", "73.4 MB", "1 MB", "1 GB", "5 TB"])
  })

  test("modeText", () => {
    expect(modeText(493)).toBe("rwxr-xr-x")
    expect(modeText(420)).toBe("rw-r--r--")
    expect(modeText(0o4755)).toBe("rwsr-xr-x")
    expect(modeText(0o1666)).toBe("rw-rw-rwT")
  })

  test("names and numbers", () => {
    expect(appNameProblem("acme-web2")).toBeUndefined()
    expect(appNameProblem("a".repeat(63))).toBeUndefined()
    for (const bad of ["", "-a", "Acme", "a b", "a/b", "a".repeat(64), "a\n"]) expect(typeof appNameProblem(bad)).toBe("string")
    expect(wholeNumber(" 30 ", 0, 36500)).toBe(30)
    for (const bad of ["", "-1", "1.5", "1e3", "36501", "x"]) expect(wholeNumber(bad, 0, 36500)).toBeUndefined()
    expect(retentionText({ keepDays: 30, keepLast: 7 })).toBe("Keeps 30 days, and always the newest 7")
    expect(retentionText({ keepDays: 0, keepLast: 1 })).toBe("Keeps the newest")
  })

  test("restore folders", () => {
    expect(restoreFolder(r, new Date(2026, 11, 2, 5).toISOString())).toBe("~/Downloads/acme-nightly-20261202")
    expect(restoreFolder(r)).toBe("~/Downloads/acme-nightly-20261222T020003Z")
    expect(nextFolder("~/x-20261222")).toBe("~/x-20261222-2")
    expect(nextFolder("~/x-20261222-2/")).toBe("~/x-20261222-3")
    expect(nextFolder("~/x-9")).toBe("~/x-10")
  })

  test("paging", () => {
    expect(pageRange(200, 200, 1234)).toBe("201-400 of 1,234")
    expect(pageRange(0, 0, 0)).toBe("0 of 0")
    expect(["400", "450", "-1", "x", undefined].map(offsetParam)).toEqual([400, 400, 0, 0, 0])
    expect(pathCrumbs("files/a b/c")).toEqual([
      { name: "files", path: "files" },
      { name: "a b", path: "files/a b" },
      { name: "c", path: "files/a b/c" },
    ])
    expect(pathCrumbs("")).toEqual([])
  })

  test("a running task never says 100%", () => {
    expect(taskPercent({ state: "running", doneBytes: 10, totalBytes: 10 })).toBe(99)
    expect(taskPercent({ state: "running", doneBytes: 0, totalBytes: 0 })).toBe(0)
    expect(taskPercent({ state: "done", doneBytes: 0, totalBytes: 0 })).toBe(100)
    expect(taskPercent({ state: "cancelled", doneBytes: 1, totalBytes: 4 })).toBe(25)
  })

  test("appCounts: a disabled app is not healthy, a damaged one always counts", () => {
    const n = appCounts([app("a"), app("b", { disabled: true }), app("c", { health: "damaged", disabled: true }), app("d", { health: "empty" }), app("e", { health: "late" }), app("f")], new Set(["b", "f"]))
    expect(n).toEqual({ healthy: 1, damaged: 1, failing: 1, late: 1, empty: 1, disabled: 1, other: 0 })
  })
})

describe("addresses", () => {
  const evil = "files/a&b=c#d?e%2F\n\u202Ex"

  test("a path with any character survives the page's and the API's addresses", () => {
    for (const url of [snapshotPath(r, { path: evil }), syncKeys.files(r, evil), downloadURL(r, evil)]) {
      const u = new URL(url, "http://x")
      expect(u.searchParams.get("path")).toBe(evil)
      expect(u.hash).toBe("")
    }
    expect(downloadURL(r)).toBe("/v1/sync/tenants/acme/jobs/nightly/snapshots/20261222T020003Z/download")
  })

  test("the breadcrumb back to the list keeps the app and job only", () => {
    const url = new URL(snapshotPath(r, { path: "files", view: "changes" }), "http://x")
    const crumbs = crumbsFor(routeFor(url.pathname), url.search)
    expect(crumbs.map((c) => c.label)).toEqual(["Sync", "Snapshots", r.tag])
    expect(crumbs[1].href).toBe(jobPath("acme", "nightly"))
  })
})

describe("the token", () => {
  test("the snippet holds it only when given, and only active receipt keys", () => {
    expect(clientEnv("acme", push, "fbx_t")).toBe("FERRYBOX_URL=http://127.0.0.1:7320\nFERRYBOX_TENANT=acme\nFERRYBOX_TOKEN=fbx_t\nFERRYBOX_RECEIPT_KEYS=ed25519:new")
    expect(clientEnv("acme", push)).toContain("FERRYBOX_TOKEN=<the app's token>")
  })
})

describe("calls", () => {
  const withFetch = async (answer: (url: string, init?: RequestInit) => Response, run: () => Promise<void>) => {
    const real = globalThis.fetch
    globalThis.fetch = ((url: string, init?: RequestInit) => Promise.resolve(answer(url, init))) as typeof fetch
    try {
      await run()
    } finally {
      globalThis.fetch = real
    }
  }

  test("the first call of a removal answers with the question; other failures reject", async () => {
    const sent: string[] = []
    await withFetch(
      (url, init) => {
        sent.push(`${init?.method} ${url}`)
        return Response.json({ error: "sure?", code: "confirm_needed", confirm: "t1", expires: "" }, { status: 409 })
      },
      async () => {
        expect((await syncApi.askRemoveSnapshot(r)).confirm).toBe("t1")
      }
    )
    expect(sent).toEqual(["DELETE /v1/sync/tenants/acme/jobs/nightly/snapshots/20261222T020003Z"])
    await withFetch(
      () => Response.json({ error: "it exists", code: "destination_exists" }, { status: 409 }),
      async () => {
        const e = await syncApi.askRestore(r, { to: "~/x" }).catch((x: unknown) => x)
        expect(errorCode(e)).toBe("destination_exists")
      }
    )
    // A daemon that just did it is a bug to show, not a question.
    await withFetch(
      () => Response.json({}),
      async () => {
        await expect(syncApi.askRemoveApp("acme")).rejects.toThrow("did not ask")
      }
    )
  })

  test("download problems have words", () => {
    for (const s of [0, 400, 401, 404, 422, 503, 500]) expect(downloadProblem(s).endsWith(".")).toBeTrue()
    expect(errorCode(new ApiError(404, "x"))).toBeUndefined()
  })
})

describe("the rest of the dashboard", () => {
  test("change events make Sync's keys stale", () => {
    expect(changeInvalidations({ kind: "sync.tenants" })).toEqual(["/v1/sync/tenants", "/v1/sync/jobs", ...runData])
    expect(changeInvalidations({ kind: "sync.snapshots" })).toEqual(["/v1/sync/tenants", "/v1/sync/jobs"])
    expect(changeInvalidations({ kind: "sync.tasks" })).toEqual(["/v1/sync/tasks", "/v1/activity"])
    expect(changeInvalidations({ kind: "sync.scrub" })).toContain("/v1/sync/scrub")
  })

  test("activity knows restores and checks", () => {
    expect(kindInfo("sync-restore").label).toBe("Restore")
    expect(kindInfo("sync-verify").label).toBe("Backup check")
    expect(activityInvalidations({ kind: "sync-verify" })).toContain("/v1/sync/tasks")
    expect(kindInfo("sync-test").label).toBe("Test restore")
    expect(activityInvalidations({ kind: "sync-test" })).toContain("/v1/sync/tests")
  })

  test("a damaged app needs you", () => {
    const needs = needsFrom({ apps: [app("a"), app("b", { health: "damaged", damagedSnapshots: 1 })] })
    expect(needs.map((n) => [n.title, n.href])).toEqual([["Backups of b are damaged", "/sync/apps/b"]])
  })

  test("the command box finds apps and jobs, each job once", () => {
    const cache = new QueryCache()
    expect(syncCommands(cache).map((i) => i.id)).toEqual(["act:new-app", "act:check-backups"])
    const job = { tenant: "acme", name: "nightly", created: "", keepDays: 1, keepLast: 1, snapshots: 2, health: "ok", damagedSnapshots: 0 }
    cache.set(syncKeys.apps, { tenants: [app("acme")], push })
    cache.set(syncKeys.jobs, { jobs: [job] })
    cache.set(syncKeys.app("acme"), { tenant: app("acme"), jobs: [job], push })
    cache.set(syncKeys.snapshots("acme", "nightly"), { snapshots: [] })
    const items = syncCommands(cache)
    expect(items.map((i) => i.id).slice(2)).toEqual(["sync-app:acme", "restore:acme", "sync-job:acme/nightly"])
    expect(items[3].href).toBe("/sync/apps/acme/restore")
    expect(items[4].href).toBe("/sync/snapshots?app=acme&job=nightly")
    forgetApp("acme", cache)
    expect(cache.state<{ tenants: SyncApp[] }>(syncKeys.apps).data?.tenants).toEqual([])
  })
})

test("lowering retention answers what would go, then sends the token", async () => {
  const real = globalThis.fetch
  const sent: string[] = []
  const ask = { error: "x", code: "confirm_needed", confirm: "tok en", keepDays: 0, keepLast: 1, removes: { count: 2 } }
  globalThis.fetch = (async (url: string) => {
    sent.push(String(url))
    return String(url).includes("confirm=") ? Response.json({ job: {} }) : Response.json(ask, { status: 409 })
  }) as unknown as typeof fetch
  try {
    const r = await syncApi.setRetention("acme", "nightly", { keepDays: 0, keepLast: 1 })
    expect(r?.removes.count).toBe(2)
    expect(await syncApi.setRetention("acme", "nightly", { keepDays: 0, keepLast: 1 }, r?.confirm)).toBe(undefined)
    expect(sent[0]).toBe("/v1/sync/tenants/acme/jobs/nightly/retention")
    expect(new URLSearchParams(sent[1].split("?")[1]).get("confirm")).toBe("tok en")
  } finally {
    globalThis.fetch = real
  }
})
