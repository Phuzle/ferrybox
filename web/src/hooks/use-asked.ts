import * as React from "react"

import { setSearchParams, useSearchParam } from "@/lib/router"

// useAsked calls ask with the value of ?name= once the page is ready for
// it, and takes it out of the address: how a toast's Undo, or a row of the
// timeline, opens a page with its question asked (lib/undo).
export function useAsked(name: string, ready: boolean, ask: (value: string) => void) {
  const value = useSearchParam(name)
  const latest = React.useRef(ask)
  React.useEffect(() => {
    latest.current = ask
  })
  React.useEffect(() => {
    if (!value || !ready) return
    setSearchParams({ [name]: undefined }, { replace: true })
    latest.current(value)
  }, [name, value, ready])
}
