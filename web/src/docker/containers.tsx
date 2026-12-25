// Containers (/docker/containers): every container by its project, trouble
// first, or by how much memory it uses.

import * as React from "react"
import { CopyIcon, EllipsisIcon, PlayIcon, PlusIcon, RotateCwIcon, SearchIcon, SquareIcon, XIcon } from "lucide-react"

import { EmptyPage } from "@/components/learn"
import { Nothing, PageHeader, ShowRest } from "@/components/page"
import { Segments } from "@/components/segments"
import { Button } from "@/components/ui/button"
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdown-menu"
import { Input } from "@/components/ui/input"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group"
import { DockerPage } from "@/docker/bits"
import { blocked, isUp, memNow, needsLook, useContainerActions, type ContainerActions } from "@/docker/container-actions"
import { ContainerRow } from "@/docker/container-row"
import type { Container } from "@/docker/data"
import { RunDialog } from "@/docker/run-new"
import { live, useDocker } from "@/docker/store"
import { copyText } from "@/lib/actions"
import { plural } from "@/lib/format"
import { setSearchParams, useSearchParam } from "@/lib/router"
import { folded } from "@/lib/tone"

type Filter = "all" | "trouble" | "running" | "stopped"
const filters: { id: Filter; name: string; has: (c: Container) => boolean }[] = [
  { id: "all", name: "All", has: () => true },
  { id: "trouble", name: "Needs a look", has: needsLook },
  { id: "running", name: "Running", has: isUp },
  { id: "stopped", name: "Stopped", has: (c) => c.state === "stopped" },
]

// Trouble first, what is off last.
const rank = (c: Container) => (c.state === "restarting" ? 0 : c.state === "unhealthy" ? 1 : needsLook(c) ? 2 : c.state === "running" ? 3 : 4)
const inOrder = (a: Container, b: Container) => rank(a) - rank(b) || a.name.localeCompare(b.name)

type Group = { id: string; name: string; kind: "project" | "test" | "none"; all: Container[]; rows: Container[] }

// groupsOf: projects, the one in trouble first, then the test containers and
// what belongs to nothing.
function groupsOf(all: Container[], rows: Container[]): Group[] {
  const groups = new Map<string, Group>()
  for (const c of all) {
    const kind = c.temporary ? "test" : c.project ? "project" : "none"
    const id = kind === "project" ? `project-${c.project}` : kind
    const g = groups.get(id) ?? { id, kind, name: kind === "project" ? c.project! : kind === "test" ? "Test containers" : "Without a project", all: [], rows: [] }
    g.all.push(c)
    if (rows.includes(c)) g.rows.push(c)
    groups.set(id, g)
  }
  const kinds = ["project", "test", "none"]
  const worst = (g: Group) => Math.min(...g.rows.map(rank))
  return [...groups.values()]
    .filter((g) => g.rows.length)
    .map((g) => ({ ...g, rows: g.rows.sort(inOrder) }))
    .sort((a, b) => kinds.indexOf(a.kind) - kinds.indexOf(b.kind) || worst(a) - worst(b) || a.name.localeCompare(b.name))
}

const example = "docker run -d --name mailpit -p 8025:8025 axllent/mailpit"

export function ContainersPage() {
  const s = useDocker()
  const { act, dialogs } = useContainerActions()
  const [query, setQuery] = React.useState("")
  const [open, setOpen] = React.useState<string[]>([])
  const asked = useSearchParam("state")
  const project = useSearchParam("project")
  const byMemory = useSearchParam("sort") === "memory"

  // While states are not known, there is nothing to filter by.
  const known = live(s)
  const why = blocked(s)
  const want: Filter = !known ? "all" : asked === "restarting" || asked === "unhealthy" ? "trouble" : (filters.find((f) => f.id === asked)?.id ?? "all")
  const all = s.containers
  const q = query.trim().toLowerCase()
  const rows = all
    .filter(filters.find((f) => f.id === want)!.has)
    .filter((c) => !project || c.project === project)
    .filter((c) => !q || [c.name, c.project ?? "", c.image, ...c.ports].some((v) => v.toLowerCase().includes(q)))
  const filtered = !!q || want !== "all" || !!project
  const looks = all.filter(needsLook).length

  const summary =
    s.demo === "loading" || all.length === 0 ? undefined
    : s.demo === "stopped" ? `${plural(all.length, "container")}, all stopped with Docker`
    : !known ? "Which ones run is not known. The figures are from before Docker stopped answering."
    : `${all.filter(isUp).length} of ${plural(all.length, "container")} running${looks ? `, ${looks} ${looks === 1 ? "needs" : "need"} a look` : ""}`

  const runButton = (
    <Button disabled={!!why} title={why} onClick={() => setSearchParams({ new: "run", like: undefined })}>
      <PlusIcon data-icon="inline-start" />
      Run a container
    </Button>
  )

  return (
    <DockerPage header={<PageHeader title="Containers" summary={summary} actions={(all.length > 0 || !known) && runButton} />} what="containers">
      {all.length === 0 ? (
        <EmptyPage
          illustration="apps"
          title="Your containers will be here"
          text="A container is a program that Docker runs for you, such as a database for a project."
          steps={["Run one here, or in a terminal with docker run or docker compose up.", "It shows up here by itself, with its CPU, its memory and its log.", "ferrybox tells you when one stops working or uses too much."]}
          action={
            <>
              {runButton}
              <Button variant="ghost" className="text-muted-foreground" onClick={() => void copyText(example, "a command to try")}>
                <CopyIcon data-icon="inline-start" />
                Copy a command to try
              </Button>
            </>
          }
        />
      ) : (
        <>
          <div className="flex flex-wrap items-center gap-2">
            <div className="relative max-w-sm min-w-48 flex-1">
              <SearchIcon aria-hidden className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" />
              <Input value={query} onChange={(e) => setQuery(e.target.value)} placeholder="Search" className="pl-8" aria-label="Search containers by name, project, image or port" />
            </div>
            {known && (
              <div className="max-w-full overflow-x-auto p-0.5">
                <ToggleGroup type="single" variant="outline" size="sm" value={want} onValueChange={(v) => v && setSearchParams({ state: v === "all" ? undefined : v })} aria-label="Which containers">
                  {filters.map((f) => (
                    <ToggleGroupItem key={f.id} value={f.id}>
                      {f.name} {all.filter(f.has).length}
                    </ToggleGroupItem>
                  ))}
                </ToggleGroup>
              </div>
            )}
            {project && (
              <Button variant="secondary" size="sm" onClick={() => setSearchParams({ project: undefined })} aria-label={`Only ${project}. Show all projects`}>
                Only {project}
                <XIcon data-icon="inline-end" />
              </Button>
            )}
            <div className="sm:ml-auto">
              <Segments label="Sort" value={byMemory ? "memory" : "project"} options={[{ id: "project", name: "By project" }, { id: "memory", name: "By memory" }]} onPick={(v) => setSearchParams({ sort: v === "memory" ? v : undefined })} />
            </div>
          </div>

          {rows.length === 0 ? (
            <Nothing>{want === "trouble" && !q ? "Nothing needs a look" : "No container matches"}</Nothing>
          ) : (
            <Table aria-label="Containers">
              <TableHeader>
                <TableRow>
                  <TableHead>State</TableHead>
                  <TableHead>Name</TableHead>
                  <TableHead className="hidden text-right sm:table-cell">CPU</TableHead>
                  <TableHead className="text-right">Memory</TableHead>
                  <TableHead className="hidden md:table-cell">Limit</TableHead>
                  <TableHead className="w-0">
                    <span className="sr-only">Actions</span>
                  </TableHead>
                </TableRow>
              </TableHeader>
              {byMemory ? (
                <ByMemory rows={rows} act={act} open={filtered || open.includes("memory")} onOpen={() => setOpen([...open, "memory"])} />
              ) : (
                groupsOf(all, rows).map((g, i) => (
                  // A long list opens with what needs a look; the rest folds, project by project.
                  <GroupRows key={g.id} g={g} first={i === 0} act={act} most={all.length > 12 && known ? 1 : 12} open={filtered || open.includes(g.id)} onOpen={() => setOpen([...open, g.id])} />
                ))
              )}
            </Table>
          )}
        </>
      )}
      {dialogs}
      {s.demo !== "loading" && <RunDialog />}
    </DockerPage>
  )
}

function Rest({ rest, what, onShow }: { rest: number; what: string; onShow: () => void }) {
  if (rest <= 0) return null
  return (
    <TableRow className="hover:bg-transparent">
      <TableCell colSpan={2} className="py-1 [&>button]:mt-0 [&>button]:-ml-2">
        <ShowRest rest={rest} what={what} onShow={onShow} />
      </TableCell>
    </TableRow>
  )
}

function ByMemory({ rows, act, open, onOpen }: { rows: Container[]; act: ContainerActions; open: boolean; onOpen: () => void }) {
  const sorted = [...rows].sort((a, b) => memNow(b) - memNow(a) || a.name.localeCompare(b.name))
  const shown = open || sorted.length <= 15 ? sorted : sorted.slice(0, 12)
  return (
    <TableBody>
      {shown.map((c) => (
        <ContainerRow key={c.name} c={c} act={act} />
      ))}
      <Rest rest={sorted.length - shown.length} what="that use less" onShow={onOpen} />
    </TableBody>
  )
}

function GroupRows({ g, first, act, most, open, onOpen }: { g: Group; first: boolean; act: ContainerActions; most: number; open: boolean; onOpen: () => void }) {
  const s = useDocker()
  const { shown, rest } = folded(g.rows, (c) => !needsLook(c), open, most)
  const hidden = g.rows.filter((c) => !shown.includes(c))
  const up = g.all.filter(isUp).length
  return (
    <TableBody>
      <TableRow className="hover:bg-transparent">
        <TableHead scope="rowgroup" colSpan={2} className={`h-auto pb-2 align-bottom text-sm whitespace-normal ${first ? "pt-3" : "pt-7"}`}>
          <span className="font-medium wrap-anywhere text-foreground">{g.name}</span>
          {live(s) && <span className="ml-2 whitespace-nowrap">{up} of {g.all.length} running</span>}
        </TableHead>
        <TableCell className="hidden sm:table-cell" />
        <TableCell />
        <TableCell className="hidden md:table-cell" />
        <TableCell className="h-auto w-0 py-1 text-right align-bottom">
          <GroupActions g={g} act={act} />
        </TableCell>
      </TableRow>
      {shown.map((c) => (
        <ContainerRow key={c.name} c={c} act={act} />
      ))}
      <Rest rest={rest} what={hidden.every(isUp) ? "running" : "that are fine"} onShow={onOpen} />
    </TableBody>
  )
}

// GroupActions: a project's three actions. What belongs to no project has
// nothing to do together.
function GroupActions({ g, act }: { g: Group; act: ContainerActions }) {
  const why = blocked(useDocker())
  const on = g.all.some((c) => c.state !== "stopped")
  if (g.kind === "none") return null
  if (g.kind === "test")
    return on ? (
      <Button variant="ghost" size="sm" className="-ml-12 text-muted-foreground" disabled={!!why} title={why} onClick={() => act.stopAll(g.all, "the test containers", false)}>
        <SquareIcon data-icon="inline-start" />
        Stop all
      </Button>
    ) : null
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button variant="ghost" size="icon-sm" aria-label={`Actions for the project ${g.name}`}>
          <EllipsisIcon />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="w-auto max-w-64 min-w-44">
        <DropdownMenuItem disabled={!!why || !g.all.some((c) => c.state === "stopped")} onSelect={() => act.startAll(g.all, g.name)}>
          <PlayIcon />
          Start all
        </DropdownMenuItem>
        <DropdownMenuItem disabled={!!why || !on} onSelect={() => act.stopAll(g.all, g.name, true)}>
          <SquareIcon />
          Stop all
        </DropdownMenuItem>
        <DropdownMenuItem disabled={!!why || !on} onSelect={() => act.restartAll(g.all, g.name)}>
          <RotateCwIcon />
          Restart
        </DropdownMenuItem>
        {why && <p className="px-2 py-1.5 text-xs text-muted-foreground">{why}</p>}
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
