import * as React from "react"

export type Poll<T> = {
  data?: T
  error?: Error
  loading: boolean
  refresh: () => void
}

// usePoll calls load now and every intervalMs while the tab is visible. A
// failed call keeps the last data and sets error.
export function usePoll<T>(load: () => Promise<T>, intervalMs: number): Poll<T> {
  const [data, setData] = React.useState<T>()
  const [error, setError] = React.useState<Error>()
  const [loading, setLoading] = React.useState(true)
  const loadRef = React.useRef(load)
  React.useEffect(() => {
    loadRef.current = load
  })

  const refresh = React.useCallback(() => {
    loadRef.current().then(
      (d) => {
        setData(d)
        setError(undefined)
        setLoading(false)
      },
      (e: unknown) => {
        setError(e instanceof Error ? e : new Error(String(e)))
        setLoading(false)
      }
    )
  }, [])

  React.useEffect(() => {
    refresh()
    const id = window.setInterval(() => {
      if (document.visibilityState === "visible") refresh()
    }, intervalMs)
    const onVisible = () => {
      if (document.visibilityState === "visible") refresh()
    }
    document.addEventListener("visibilitychange", onVisible)
    return () => {
      window.clearInterval(id)
      document.removeEventListener("visibilitychange", onVisible)
    }
  }, [refresh, intervalMs])

  return { data, error, loading, refresh }
}
