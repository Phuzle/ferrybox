// What one can do with a server as a whole: for now, stop looking after it.

import { EllipsisIcon, ServerIcon, Trash2Icon } from "lucide-react"

import { useConfirm } from "@/components/sync-bits"
import { Button } from "@/components/ui/button"
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu"
import { nameList } from "@/lib/docker"
import { overviewPath } from "@/lib/docker-api"
import { pageAt } from "@/lib/docker-place"
import { forgetPlace, placesApi, placesKey, type PlaceList } from "@/lib/docker-places"
import { hostPath } from "@/lib/hosts"
import { queryCache } from "@/lib/query"
import { navigate } from "@/lib/router"

export function ServerMenu({ at }: { at: string }) {
  const remove = useConfirm({
    ask: () => placesApi.askRemove(at),
    run: (token) => placesApi.remove(at, token),
    title: `Remove ${at} from Docker here?`,
    body: (q) => (
      <>
        <p>Nothing changes on {at}: its containers keep running, and it stays among your ssh hosts.</p>
        <p>What ferrybox keeps about it here is deleted: its charts, alerts and rules. This cannot be undone.</p>
        {!!q.projects?.length && <p className="wrap-anywhere">The compose {q.projects.length === 1 ? "file" : "files"} of {nameList(q.projects)} {q.projects.length === 1 ? "goes" : "go"} too. ferrybox cannot change {q.projects.length === 1 ? "this project" : "these projects"} after that.</p>}
      </>
    ),
    action: "Remove this server",
    success: `Removed ${at} from Docker here`,
    error: `Could not remove ${at}`,
    invalidate: [placesKey],
    onDone: () => {
      if (queryCache.state<PlaceList>(placesKey).data) queryCache.set<PlaceList>(placesKey, (l) => ({ places: l!.places.filter((p) => p.at !== at) }))
      const looking = pageAt() === at
      if (looking) navigate(overviewPath, { replace: true })
      forgetPlace(at)
    },
  })
  return (
    <>
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button variant="ghost" size="icon" aria-label={`More for ${at}`}>
            <EllipsisIcon />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end" className="w-auto max-w-72 min-w-52">
          <DropdownMenuItem onSelect={() => navigate(hostPath(at))}>
            <ServerIcon />
            Open its ssh host
          </DropdownMenuItem>
          <DropdownMenuSeparator />
          <DropdownMenuItem variant="destructive" disabled={remove.busy} onSelect={() => remove.open()}>
            <Trash2Icon />
            Remove this server
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
      {remove.dialog}
    </>
  )
}
