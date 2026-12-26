import * as React from "react"

import { placesKey, sortPlaces, type PlaceList } from "@/lib/docker-places"
import { useQuery } from "@/lib/use-query"

// usePlaces are this computer's Docker and the servers', this one first. An
// older daemon has no such list: then there is none here either.
export function usePlaces(pollMs = 15_000) {
  const q = useQuery<PlaceList>(placesKey, { pollMs })
  const places = React.useMemo(() => q.data && sortPlaces(q.data.places), [q.data])
  return { ...q, places }
}
