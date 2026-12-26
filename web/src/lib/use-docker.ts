import * as React from "react"

import { type ContainerList, type ContainerSetup, type ContainerDetail, type DockerStatus } from "@/lib/docker-api"
import { viewOf, type DockerView } from "@/lib/docker"
import { withKills } from "@/lib/docker-alerts"
import { unknownPlace } from "@/lib/docker-places"
import { queryCache } from "@/lib/query"
import { useAlerts } from "@/lib/use-docker-alerts"
import { usePlace } from "@/lib/use-place"
import { useQuery } from "@/lib/use-query"

const pollMs = 5_000

export type Docker = DockerView & {
  // Set when nothing could be read at all.
  error?: Error
  // The server in the address is none of those here.
  unknown?: boolean
  refresh: () => void
}

// useDocker is how Docker is and its containers at the page's place, as
// every Docker page reads them.
export function useDocker(): Docker {
  const { at, keys } = usePlace()
  const status = useQuery<DockerStatus>(keys.status, { pollMs })
  const list = useQuery<ContainerList>(keys.containers, { pollMs })
  const alerts = useAlerts().data
  const view = React.useMemo(() => {
    const v = viewOf(status.data, list.data, at)
    return { ...v, containers: withKills(v.containers, alerts) }
  }, [status.data, list.data, alerts, at])
  return {
    ...view,
    // Also with an answer from before: it may have been removed since.
    unknown: !!at && (unknownPlace(status.error) || unknownPlace(list.error)),
    error: (status.data ? undefined : status.error) ?? (list.data ? undefined : list.error),
    refresh: () => {
      void status.refresh()
      void list.refresh()
    },
  }
}

// useSetups reads how each container was made, once: which volumes and
// networks there are is told nowhere else. done: all that could be read is.
export function useSetups(names: string[]): { setups: ReadonlyMap<string, ContainerSetup>; done: boolean } {
  const key = names.join("\n")
  const { keys } = usePlace()
  const [read, setRead] = React.useState<{ key?: string; setups: ReadonlyMap<string, ContainerSetup> }>({ setups: new Map() })
  React.useEffect(() => {
    let on = true
    const all = key ? key.split("\n") : []
    void Promise.allSettled(all.map((n) => queryCache.fetch<ContainerDetail>(keys.container(n)))).then((got) => {
      if (on) setRead({ key, setups: new Map(got.flatMap((g) => (g.status === "fulfilled" && g.value.setup ? [[g.value.name, g.value.setup] as const] : []))) })
    })
    return () => {
      on = false
    }
  }, [key, keys])
  return { setups: read.setups, done: read.key === key }
}
