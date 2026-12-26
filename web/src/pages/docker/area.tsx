import * as React from "react"

import { rememberPlace } from "@/lib/docker-place"
import { PlaceContext } from "@/lib/use-place"

// DockerArea gives the Docker pages their place. Another place is another
// page: everything in it is mounted anew, so no dialog, tick or log goes on
// about the one before.
export function DockerArea({ at, children }: { at: string; children: React.ReactNode }) {
  React.useEffect(() => rememberPlace(at), [at])
  return (
    <PlaceContext value={at} key={at}>
      {children}
    </PlaceContext>
  )
}
