import * as React from "react"

import { queryCache, type Fetcher, type QueryCache, type QueryState } from "@/lib/query"

export type QueryOptions<T> = {
  // fetcher gets the key's data; by default a GET of the key (an API path).
  fetcher?: Fetcher<T>
  // refresher is used when the user asks for fresh data (the Refresh
  // buttons), e.g. one that skips the daemon's own cache.
  refresher?: Fetcher<T>
  // pollMs asks again this often while the tab is visible.
  pollMs?: number
  // staleMs: an answer younger than this is not asked for again on mount
  // (several components mounting the same key at once). Default 2 s.
  staleMs?: number
  cache?: QueryCache
}

export type Query<T> = {
  data?: T
  error?: Error
  // loading: no answer (nor error) for this key yet.
  loading: boolean
  // fetching: a fetch for this key is running (also with cached data).
  fetching: boolean
  updatedAt: number
  // refresh asks again now (with the refresher). It does not reject: the
  // error is in the state. For a toast, run queryCache.refresh(key) in
  // runAction.
  refresh: () => Promise<T | undefined>
}

const noKey: QueryState<never> = Object.freeze({ updatedAt: 0, fetching: false })

// useQuery reads key from the query cache: cached data at once, then a
// background fetch when it is stale. A null key reads nothing (a query
// that waits on another).
export function useQuery<T>(key: string | null | undefined, opts: QueryOptions<T> = {}): Query<T> {
  const cache = opts.cache ?? queryCache
  const { pollMs, staleMs = 2_000 } = opts
  const optsRef = React.useRef(opts)
  React.useEffect(() => {
    optsRef.current = opts
  })

  const state = React.useSyncExternalStore(
    React.useCallback((cb: () => void) => (key ? cache.subscribe(key, cb) : () => {}), [cache, key]),
    () => (key ? cache.state<T>(key) : (noKey as QueryState<T>))
  )

  React.useEffect(() => {
    if (!key) return
    // Wrappers, so the newest render's fetchers are used.
    const release = cache.observe(key, {
      fetcher: optsRef.current.fetcher && (() => optsRef.current.fetcher!()),
      refresher: optsRef.current.refresher && (() => optsRef.current.refresher!()),
    })
    cache.revalidate(key, staleMs)
    const onVisible = () => {
      if (document.visibilityState === "visible") cache.revalidate(key, staleMs)
    }
    document.addEventListener("visibilitychange", onVisible)
    const id =
      pollMs !== undefined
        ? window.setInterval(() => {
            // Half the interval: two pages polling one key do not double it.
            if (document.visibilityState === "visible") cache.revalidate(key, pollMs / 2)
          }, pollMs)
        : undefined
    return () => {
      release()
      document.removeEventListener("visibilitychange", onVisible)
      window.clearInterval(id)
    }
  }, [cache, key, pollMs, staleMs])

  const refresh = React.useCallback(
    () => (key ? cache.refresh<T>(key).catch(() => undefined) : Promise.resolve(undefined)),
    [cache, key]
  )

  return {
    data: state.data,
    error: state.error,
    loading: state.data === undefined && state.error === undefined,
    fetching: state.fetching,
    updatedAt: state.updatedAt,
    refresh,
  }
}

// useInFlight is how many fetches and actions are running (the header's
// spinner).
export function useInFlight(cache: QueryCache = queryCache): number {
  return React.useSyncExternalStore(
    React.useCallback((cb: () => void) => cache.subscribeAll(cb), [cache]),
    () => cache.inFlight()
  )
}

// useCacheVersion changes whenever anything in the cache does (the command
// box lists cached objects).
export function useCacheVersion(cache: QueryCache = queryCache): number {
  const [v, setV] = React.useState(0)
  React.useEffect(() => cache.subscribeAll(() => setV((n) => n + 1)), [cache])
  return v
}
