import { describe, expect, test } from "bun:test"

import { matches, QueryCache } from "@/lib/query"

// deferred is a promise the test settles by hand.
function deferred<T>() {
  let resolve!: (v: T) => void
  let reject!: (e: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

const tick = () => new Promise((r) => setTimeout(r, 0))

function setup() {
  let now = 1_000
  const calls: string[] = []
  const answers = new Map<string, unknown>()
  const cache = new QueryCache({
    now: () => now,
    fetch: async (key) => {
      calls.push(key)
      if (!answers.has(key)) throw new Error(`no answer for ${key}`)
      return answers.get(key)
    },
  })
  return {
    cache,
    calls,
    answers,
    advance: (ms: number) => {
      now += ms
    },
  }
}

describe("matches", () => {
  test("exact keys and path prefixes", () => {
    expect(matches("/v1/aws/status", "/v1/aws/status")).toBeTrue()
    expect(matches("/v1/aws", "/v1/aws/status")).toBeTrue()
    expect(matches("/v1/aws/databases", "/v1/aws/databases?profile=dev")).toBeTrue()
    expect(matches("/v1/aws", "/v1/awsome")).toBeFalse()
    expect(matches("/v1/aws/databases?", "/v1/aws/databases?profile=dev")).toBeTrue()
    expect(matches("/v1/aws/databases?profile=dev", "/v1/aws/databases?profile=dev2")).toBeFalse()
    expect(matches("/v1/keys/", "/v1/keys/abc")).toBeTrue()
  })
})

describe("QueryCache", () => {
  test("fetches a key with a GET of it by default and keeps the answer", async () => {
    const { cache, calls, answers } = setup()
    answers.set("/v1/status", { ok: 1 })
    expect(cache.state("/v1/status").updatedAt).toBe(0)
    expect(await cache.fetch("/v1/status")).toEqual({ ok: 1 })
    expect(calls).toEqual(["/v1/status"])
    const s = cache.state<{ ok: number }>("/v1/status")
    expect(s.data).toEqual({ ok: 1 })
    expect(s.fetching).toBeFalse()
    expect(s.updatedAt).toBe(1_000)
  })

  test("state keeps its identity until it changes", async () => {
    const { cache, answers } = setup()
    answers.set("/a", 1)
    await cache.fetch("/a")
    expect(cache.state("/a")).toBe(cache.state("/a"))
    expect(cache.state("/missing")).toBe(cache.state("/other-missing"))
  })

  test("shares a fetch already running", async () => {
    const { cache } = setup()
    const d = deferred<number>()
    let n = 0
    const fetcher = () => {
      n++
      return d.promise
    }
    const a = cache.fetch("/a", { fetcher })
    const b = cache.fetch("/a", { fetcher })
    expect(a).toBe(b)
    expect(cache.state("/a").fetching).toBeTrue()
    d.resolve(7)
    expect(await a).toBe(7)
    expect(n).toBe(1)
  })

  test("a forced fetch wins over an older one that answers later", async () => {
    const { cache } = setup()
    const old = deferred<string>()
    const fresh = deferred<string>()
    const p1 = cache.fetch("/a", { fetcher: () => old.promise })
    const p2 = cache.fetch("/a", { fetcher: () => fresh.promise, force: true })
    fresh.resolve("new")
    await p2
    old.resolve("old")
    await p1
    expect(cache.state("/a").data).toBe("new")
  })

  test("an error keeps the last data and is cleared by the next answer", async () => {
    const { cache, answers } = setup()
    answers.set("/a", "one")
    await cache.fetch("/a")
    answers.delete("/a")
    await cache.fetch("/a").catch(() => {})
    let s = cache.state("/a")
    expect(s.data).toBe("one")
    expect(s.error?.message).toBe("no answer for /a")
    answers.set("/a", "two")
    await cache.fetch("/a")
    s = cache.state("/a")
    expect(s.data).toBe("two")
    expect(s.error).toBeUndefined()
  })

  test("revalidate: stale-while-revalidate by age", async () => {
    const { cache, calls, answers, advance } = setup()
    answers.set("/a", 1)
    cache.revalidate("/a", 5_000) // no answer yet: fetch
    await tick()
    expect(calls).toHaveLength(1)
    advance(1_000)
    cache.revalidate("/a", 5_000) // fresh: nothing
    await tick()
    expect(calls).toHaveLength(1)
    advance(5_000)
    answers.set("/a", 2)
    cache.revalidate("/a", 5_000) // old: fetch, old data shown meanwhile
    expect(cache.state("/a").data).toBe(1)
    expect(cache.state("/a").fetching).toBeTrue()
    await tick()
    expect(calls).toHaveLength(2)
    expect(cache.state("/a").data).toBe(2)
  })

  test("revalidate swallows errors into the state", async () => {
    const { cache } = setup()
    cache.revalidate("/nope")
    await tick()
    expect(cache.state("/nope").error?.message).toBe("no answer for /nope")
  })

  test("invalidate fetches observed keys now and others on next look", async () => {
    const { cache, calls, answers } = setup()
    answers.set("/v1/aws/status", "s")
    answers.set("/v1/aws/databases?profile=dev", "d")
    answers.set("/v1/hosts", "h")
    await cache.fetch("/v1/aws/status")
    await cache.fetch("/v1/aws/databases?profile=dev")
    await cache.fetch("/v1/hosts")
    const release = cache.observe("/v1/aws/status")
    calls.length = 0

    cache.invalidate("/v1/aws")
    await tick()
    expect(calls).toEqual(["/v1/aws/status"]) // observed: at once
    calls.length = 0

    // The databases key is stale: revalidate fetches it whatever its age.
    cache.revalidate("/v1/aws/databases?profile=dev", 60_000)
    await tick()
    expect(calls).toEqual(["/v1/aws/databases?profile=dev"])
    calls.length = 0

    cache.revalidate("/v1/hosts", 60_000) // not invalidated
    await tick()
    expect(calls).toEqual([])
    release()
    expect(cache.activeKeys()).toEqual([])
  })

  test("invalidate during a fetch starts a new one (the old answer may predate the change)", async () => {
    const { cache } = setup()
    const old = deferred<string>()
    let n = 0
    const release = cache.observe("/a", {
      fetcher: () => {
        n++
        return n === 1 ? old.promise : Promise.resolve("after")
      },
    })
    const p = cache.fetch("/a")
    cache.invalidate("/a")
    old.resolve("before")
    await p
    await tick()
    expect(n).toBe(2)
    expect(cache.state("/a").data).toBe("after")
    release()
  })

  test("invalidate takes several keys or a predicate", async () => {
    const { cache, calls, answers } = setup()
    for (const k of ["/a", "/b", "/c"]) {
      answers.set(k, k)
      await cache.fetch(k)
      cache.observe(k)
    }
    calls.length = 0
    cache.invalidate(["/a", "/b"])
    await tick()
    expect(calls.sort()).toEqual(["/a", "/b"])
    calls.length = 0
    cache.invalidate((k) => k === "/c")
    await tick()
    expect(calls).toEqual(["/c"])
  })

  test("refresh uses the refresher, plain fetches the fetcher", async () => {
    const { cache } = setup()
    const used: string[] = []
    cache.observe("/db", {
      fetcher: async () => {
        used.push("fetcher")
        return 1
      },
      refresher: async () => {
        used.push("refresher")
        return 2
      },
    })
    await cache.fetch("/db")
    expect(await cache.refresh("/db")).toBe(2)
    expect(used).toEqual(["fetcher", "refresher"])
  })

  test("refreshActive refreshes keys on screen and external refreshers, and rejects on a failure", async () => {
    const { cache, calls, answers } = setup()
    answers.set("/on", 1)
    answers.set("/off", 1)
    await cache.fetch("/off")
    cache.observe("/on")
    let external = 0
    const stop = cache.onRefreshAll(async () => {
      external++
    })
    calls.length = 0
    await cache.refreshActive()
    expect(calls).toEqual(["/on"])
    expect(external).toBe(1)

    answers.delete("/on")
    await expect(cache.refreshActive()).rejects.toThrow("no answer for /on")
    stop()
    await cache.refreshActive().catch(() => {})
    expect(external).toBe(2)
  })

  test("counts fetches and tracked actions in flight", async () => {
    const { cache } = setup()
    const seen: number[] = []
    cache.subscribeAll(() => seen.push(cache.inFlight()))
    const d = deferred<number>()
    const a = cache.fetch("/a", { fetcher: () => d.promise })
    const m = deferred<void>()
    cache.track(m.promise)
    expect(cache.inFlight()).toBe(2)
    d.resolve(1)
    await a
    m.resolve()
    await m.promise
    await tick()
    expect(cache.inFlight()).toBe(0)
    expect(seen).toContain(2)
  })

  test("a fetcher that throws synchronously is an error, not a crash", async () => {
    const { cache } = setup()
    await expect(
      cache.fetch("/a", {
        fetcher: () => {
          throw new Error("boom")
        },
      })
    ).rejects.toThrow("boom")
    expect(cache.inFlight()).toBe(0)
    expect(cache.state("/a").error?.message).toBe("boom")
  })

  test("set writes data and beats a fetch already running", async () => {
    const { cache } = setup()
    const d = deferred<number[]>()
    const p = cache.fetch("/list", { fetcher: () => d.promise })
    cache.set<number[]>("/list", (old) => [...(old ?? []), 1])
    d.resolve([9])
    await p
    expect(cache.state("/list").data).toEqual([1])
  })

  test("subscribers hear their key only", async () => {
    const { cache, answers } = setup()
    answers.set("/a", 1)
    answers.set("/b", 1)
    let heard = 0
    const stop = cache.subscribe("/a", () => heard++)
    await cache.fetch("/b")
    expect(heard).toBe(0)
    await cache.fetch("/a")
    expect(heard).toBeGreaterThan(0)
    stop()
    const before = heard
    await cache.fetch("/a")
    expect(heard).toBe(before)
  })

  test("data lists cached answers under a prefix", async () => {
    const { cache, answers } = setup()
    answers.set("/v1/aws/databases?profile=a", "A")
    answers.set("/v1/aws/databases?profile=b", "B")
    answers.set("/v1/aws/status", "S")
    for (const k of answers.keys()) await cache.fetch(k)
    expect(cache.data<string>("/v1/aws/databases?").map((x) => x.data)).toEqual(["A", "B"])
  })
})
