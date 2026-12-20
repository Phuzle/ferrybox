import * as React from "react"

import { queryCache } from "@/lib/query"

export type Poll<T> = {
  data?: T
  error?: Error
  loading: boolean
  refresh: () => Promise<unknown>
}

// usePoll calls load now and every intervalMs while the tab is visible. A
// failed call keeps the last data and sets error.
//
// Pages move from usePoll to the query cache (useQuery) one by one; until
// then usePoll joins the header's in-flight spinner and Refresh button
// through the cache.
export function usePoll<T>(load: () => Promise<T>, intervalMs: number): Poll<T> {
  const [data, setData] = React.useState<T>()
  const [error, setError] = React.useState<Error>()
  const [loading, setLoading] = React.useState(true)
  const loadRef = React.useRef(load)
  React.useEffect(() => {
    loadRef.current = load
  })

  // fetchNow rejects on failure (for the header's Refresh toast); refresh
  // and the polls do not: the error is in the state.
  const fetchNow = React.useCallback(
    () =>
      queryCache.track(loadRef.current()).then(
        (d) => {
          setData(d)
          setError(undefined)
          setLoading(false)
        },
        (e: unknown) => {
          const err = e instanceof Error ? e : new Error(String(e))
          setError(err)
          setLoading(false)
          throw err
        }
      ),
    []
  )
  const refresh = React.useCallback(() => fetchNow().catch(() => {}), [fetchNow])
  const poll = refresh

  React.useEffect(() => queryCache.onRefreshAll(fetchNow), [fetchNow])

  React.useEffect(() => {
    poll()
    const id = window.setInterval(() => {
      if (document.visibilityState === "visible") poll()
    }, intervalMs)
    const onVisible = () => {
      if (document.visibilityState === "visible") poll()
    }
    document.addEventListener("visibilitychange", onVisible)
    return () => {
      window.clearInterval(id)
      document.removeEventListener("visibilitychange", onVisible)
    }
  }, [poll, intervalMs])

  return { data, error, loading, refresh }
}
