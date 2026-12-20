// The dashboard's query cache (dashboard convention 3): one small in-house
// store, keyed by the API path a query GETs ("/v1/aws/status",
// "/v1/aws/databases?profile=dev"). It keeps the last answer per key, so a
// page shows it at once when you navigate back and asks again in the
// background (stale-while-revalidate). Calls for a key that is already
// being fetched share that call. Mutations and daemon events invalidate
// keys, by exact key or by path prefix.
//
// Pages use it through useQuery (lib/use-query.ts) and runAction
// (lib/actions.ts); this file has no React in it, so bun test drives it.

import { request } from "@/lib/api"

export type QueryState<T> = {
  data?: T
  // error is the last fetch's failure; data stays the last good answer.
  error?: Error
  // updatedAt is when data (or error) last arrived; 0 before any answer.
  updatedAt: number
  fetching: boolean
}

export type Fetcher<T = unknown> = () => Promise<T>

// A key matcher: an exact key or a path prefix (see matches), several of
// them, or a predicate.
export type KeyMatch = string | readonly string[] | ((key: string) => boolean)

type Entry = {
  state: QueryState<unknown>
  promise?: Promise<unknown>
  // seq numbers fetches: only the latest one started may write the state.
  seq: number
  // stale: invalidated since the last answer; the next look fetches.
  stale: boolean
  // observers are the mounted users (useQuery) of the key, with the
  // fetchers the newest of them gave.
  observers: number
  fetcher?: Fetcher
  refresher?: Fetcher
  listeners: Set<() => void>
}

const empty: QueryState<never> = Object.freeze({ updatedAt: 0, fetching: false })

export type QueryCacheOptions = {
  now?: () => number
  // fetch is how a key is fetched when its user gives no fetcher: by
  // default a GET of the key, which is an API path.
  fetch?: (key: string) => Promise<unknown>
}

// matches says whether key falls under pattern: the same key, or a key
// below the pattern as a path ("/v1/aws" covers "/v1/aws/status" and
// "/v1/aws?x=1", not "/v1/awsome"). A pattern ending in "/" or "?" is a
// plain prefix.
export function matches(pattern: string, key: string): boolean {
  if (key === pattern) return true
  if (pattern.endsWith("/") || pattern.endsWith("?")) return key.startsWith(pattern)
  return key.startsWith(pattern + "/") || key.startsWith(pattern + "?")
}

function matcher(m: KeyMatch): (key: string) => boolean {
  if (typeof m === "function") return m
  const list = typeof m === "string" ? [m] : m
  return (key) => list.some((p) => matches(p, key))
}

function asError(e: unknown): Error {
  return e instanceof Error ? e : new Error(String(e))
}

export class QueryCache {
  private entries = new Map<string, Entry>()
  private all = new Set<() => void>()
  private inflight = 0
  // Refreshers of data kept outside the cache (pages still on usePoll):
  // the header's Refresh button calls them too.
  private external = new Set<() => Promise<unknown>>()
  private now: () => number
  private defaultFetch: (key: string) => Promise<unknown>

  constructor(opts: QueryCacheOptions = {}) {
    this.now = opts.now ?? Date.now
    this.defaultFetch = opts.fetch ?? ((key) => request<unknown>("GET", key))
  }

  private entry(key: string): Entry {
    let e = this.entries.get(key)
    if (!e) {
      e = { state: empty, seq: 0, stale: false, observers: 0, listeners: new Set() }
      this.entries.set(key, e)
    }
    return e
  }

  private write(e: Entry, next: Partial<QueryState<unknown>>) {
    e.state = { ...e.state, ...next }
    for (const l of [...e.listeners]) l()
    this.changed()
  }

  private changed() {
    for (const l of [...this.all]) l()
  }

  // ---- reading

  // state is key's current state; the same object until it changes, as
  // useSyncExternalStore needs.
  state<T>(key: string): QueryState<T> {
    return (this.entries.get(key)?.state ?? empty) as QueryState<T>
  }

  // data is every cached answer whose key matches, for the command box.
  data<T>(match: KeyMatch): { key: string; data: T }[] {
    const m = matcher(match)
    const out: { key: string; data: T }[] = []
    for (const [key, e] of this.entries) if (m(key) && e.state.data !== undefined) out.push({ key, data: e.state.data as T })
    return out
  }

  // inFlight is how many fetches and tracked mutations are running.
  inFlight(): number {
    return this.inflight
  }

  // activeKeys are the keys someone has on screen now.
  activeKeys(): string[] {
    return [...this.entries].filter(([, e]) => e.observers > 0).map(([k]) => k)
  }

  subscribe(key: string, cb: () => void): () => void {
    const e = this.entry(key)
    e.listeners.add(cb)
    return () => e.listeners.delete(cb)
  }

  // subscribeAll hears every change: any key's state, and the in-flight count.
  subscribeAll(cb: () => void): () => void {
    this.all.add(cb)
    return () => this.all.delete(cb)
  }

  // ---- fetching

  // observe registers a mounted user of key and the fetchers to use for it
  // (the newest observer's win); the returned function releases it.
  observe(key: string, fetchers: { fetcher?: Fetcher; refresher?: Fetcher } = {}): () => void {
    const e = this.entry(key)
    e.observers++
    if (fetchers.fetcher) e.fetcher = fetchers.fetcher
    if (fetchers.refresher) e.refresher = fetchers.refresher
    let released = false
    return () => {
      if (released) return
      released = true
      e.observers--
    }
  }

  // fetch asks for key now. A fetch already running is shared unless force
  // is set; then the newer call's answer wins whichever arrives last. It
  // rejects with the fetch's error (which is also kept in the state).
  fetch<T>(key: string, opts: { fetcher?: Fetcher<T>; force?: boolean } = {}): Promise<T> {
    const e = this.entry(key)
    if (e.promise && !opts.force) return e.promise as Promise<T>
    const run = (opts.fetcher ?? e.fetcher ?? (() => this.defaultFetch(key))) as Fetcher<T>
    const seq = ++e.seq
    let p: Promise<T>
    try {
      p = run()
    } catch (err) {
      p = Promise.reject(err)
    }
    const tracked = this.track(p).then(
      (data) => {
        if (seq === e.seq) {
          e.promise = undefined
          e.stale = false
          this.write(e, { data, error: undefined, updatedAt: this.now(), fetching: false })
        }
        return data
      },
      (err: unknown) => {
        if (seq === e.seq) {
          e.promise = undefined
          this.write(e, { error: asError(err), updatedAt: this.now(), fetching: false })
        }
        throw err
      }
    )
    e.promise = tracked
    if (!e.state.fetching) this.write(e, { fetching: true })
    return tracked
  }

  // revalidate fetches key in the background when it has no answer yet,
  // was invalidated, or its answer is older than maxAgeMs. Errors land in
  // the state, not here.
  revalidate(key: string, maxAgeMs = 0): void {
    const e = this.entry(key)
    if (e.promise) return
    const age = this.now() - e.state.updatedAt
    if (e.state.updatedAt === 0 || e.stale || age >= maxAgeMs) this.fetch(key).catch(() => {})
  }

  // refresh is a fetch the user asked for: it uses the key's refresher
  // (e.g. "ask AWS again, skip the daemon's own cache") when there is one.
  refresh<T>(key: string): Promise<T> {
    const e = this.entry(key)
    return this.fetch<T>(key, { fetcher: (e.refresher ?? e.fetcher) as Fetcher<T> | undefined, force: true })
  }

  // refreshActive refreshes every key on screen and the external
  // refreshers; it rejects with the first failure once all have settled.
  async refreshActive(): Promise<void> {
    const calls = [...this.activeKeys().map((k) => this.refresh(k)), ...[...this.external].map((f) => f())]
    const results = await Promise.allSettled(calls)
    const failed = results.find((r) => r.status === "rejected")
    if (failed) throw (failed as PromiseRejectedResult).reason
  }

  // onRefreshAll adds a refresher for data the cache does not hold.
  onRefreshAll(f: () => Promise<unknown>): () => void {
    this.external.add(f)
    return () => this.external.delete(f)
  }

  // ---- changing

  // invalidate marks the matching keys stale: those on screen are fetched
  // again now (in the background), the rest when next looked at.
  invalidate(match: KeyMatch): void {
    const m = matcher(match)
    for (const [key, e] of this.entries) {
      if (!m(key)) continue
      e.stale = true
      if (e.observers > 0) this.fetch(key, { force: !!e.promise }).catch(() => {})
    }
  }

  // set puts an answer in the cache (e.g. one a mutation returned).
  set<T>(key: string, data: T | ((old: T | undefined) => T)): void {
    const e = this.entry(key)
    const next = typeof data === "function" ? (data as (old: T | undefined) => T)(e.state.data as T | undefined) : data
    e.seq++ // a fetch already running would be older than this
    e.promise = undefined
    e.stale = false
    this.write(e, { data: next, error: undefined, updatedAt: this.now(), fetching: false })
  }

  // track counts p as in flight (the header's spinner) until it settles.
  track<T>(p: Promise<T>): Promise<T> {
    this.inflight++
    this.changed()
    const done = () => {
      this.inflight--
      this.changed()
    }
    p.then(done, done)
    return p
  }

  // clear forgets everything (tests; a sign-out).
  clear(): void {
    this.entries.clear()
    this.changed()
  }
}

// The dashboard's one cache.
export const queryCache = new QueryCache()
