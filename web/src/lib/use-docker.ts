import * as React from "react"

import { dockerKeys, type ContainerList, type ContainerSetup, type ContainerDetail, type DockerStatus } from "@/lib/docker-api"
import { viewOf, type DockerView } from "@/lib/docker"
import { queryCache } from "@/lib/query"
import { useQuery } from "@/lib/use-query"

const pollMs = 5_000

export type Docker = DockerView & {
  // Set when nothing could be read at all.
  error?: Error
  refresh: () => void
}

// useDocker is how Docker is and its containers, as every Docker page reads
// them.
export function useDocker(): Docker {
  const status = useQuery<DockerStatus>(dockerKeys.status, { pollMs })
  const list = useQuery<ContainerList>(dockerKeys.containers, { pollMs })
  const view = React.useMemo(() => viewOf(status.data, list.data), [status.data, list.data])
  return {
    ...view,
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
  const [read, setRead] = React.useState<{ key?: string; setups: ReadonlyMap<string, ContainerSetup> }>({ setups: new Map() })
  React.useEffect(() => {
    let on = true
    const all = key ? key.split("\n") : []
    void Promise.allSettled(all.map((n) => queryCache.fetch<ContainerDetail>(dockerKeys.container(n)))).then((got) => {
      if (on) setRead({ key, setups: new Map(got.flatMap((g) => (g.status === "fulfilled" && g.value.setup ? [[g.value.name, g.value.setup] as const] : []))) })
    })
    return () => {
      on = false
    }
  }, [key])
  return { setups: read.setups, done: read.key === key }
}
