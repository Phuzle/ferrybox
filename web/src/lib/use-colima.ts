import * as React from "react"

import type { DockerView } from "@/lib/docker"
import { colimaChanged, colimaKeys, going, profileOf, type ColimaList, type ColimaProfile } from "@/lib/docker-colima"
import { queryCache } from "@/lib/query"
import { useQuery } from "@/lib/use-query"

// useColima is Colima's virtual machine on this computer, as far as the page
// is about it: the one Docker runs in, or the one that is asked for.
// always: also when Docker runs elsewhere.
export function useColima(v: DockerView, o: { always?: boolean; name?: string } = {}): { list?: ColimaList; profile?: ColimaProfile } {
  const on = !v.place && !v.loading && (o.always || v.status?.provider === "colima")
  const name = o.name ?? v.status?.profile
  const last = profileOf(on ? queryCache.state<ColimaList>(colimaKeys.list).data : undefined, name)
  // Asking it runs a few programs, so not often while all is well.
  const pollMs = going(last) ? 1_000 : v.health === "healthy" && !o.always ? 30_000 : 5_000
  const list = useQuery<ColimaList>(on ? colimaKeys.list : null, { pollMs }).data
  const profile = on ? profileOf(list, name) : undefined
  const job = going(profile)?.id
  const before = React.useRef(job)
  React.useEffect(() => {
    // It ended: it may be one from a terminal.
    if (before.current && !job) queryCache.invalidate(colimaChanged)
    before.current = job
  }, [job])
  return { list, profile }
}
