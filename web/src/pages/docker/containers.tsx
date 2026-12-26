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
import { copyText } from "@/lib/actions"
import { blocked, filters, groupsOf, isOff, isUp, live, matches, memNow, needsLook, runningText, statesKnown, tally, type DockerView, type Group } from "@/lib/docker"
import type { Container } from "@/lib/docker-api"
import { emptyDraft } from "@/lib/docker-compose"
import { plural } from "@/lib/format"
import { setSearchParams, useSearchParam } from "@/lib/router"
import { folded } from "@/lib/tone"
import { useDocker } from "@/lib/use-docker"
import { usePlace } from "@/lib/use-place"
import { DockerPage } from "@/pages/docker/bits"
import { EditDialog } from "@/pages/docker/compose-dialog"
import { ComposeJobDialog } from "@/pages/docker/compose-job"
import { EmptyProject, MadeElsewhere, ProjectItems, showJob, useCompose, type ComposeActions } from "@/pages/docker/compose-project"
import { useContainerActions, type ContainerActions } from "@/pages/docker/container-actions"
import { ContainerRow } from "@/pages/docker/container-row"
import { RunDialog } from "@/pages/docker/run-dialog"

const example = "docker run -d --name mailpit -p 8025:8025 axllent/mailpit"

function summaryOf(v: DockerView): string | undefined {
  const n = v.containers.length
  if (v.loading || n === 0) return undefined
  if (v.health === "stopped" && !v.place) return `${plural(n, "container")}, all stopped with Docker`
  if (!statesKnown(v)) return `${v.place ? "The last known list. " : ""}Which ones run is not known. The figures are from before Docker stopped answering.`
  const looks = live(v) ? v.containers.filter(needsLook).length : 0
  return `${runningText(v.containers)}${looks ? `, ${looks} ${looks === 1 ? "needs" : "need"} a look` : ""}`
}

export function ContainersPage() {
  const v = useDocker()
  const all = v.containers
  const { act, dialogs } = useContainerActions(all)
  const { at } = usePlace()
  const { compose, dialogs: composeDialogs } = useCompose()
  const [draft, setDraft] = React.useState(emptyDraft)
  const [query, setQuery] = React.useState("")
  const [open, setOpen] = React.useState<string[]>([])
  const asked = useSearchParam("state")
  const project = useSearchParam("project")
  const byMemory = useSearchParam("sort") === "memory"

  // While states are not known, there is nothing to filter by.
  const known = live(v)
  const why = blocked(v)
  const filter = (known && filters.find((f) => f.id === asked)) || filters[0]
  const rows = all.filter((c) => filter.has(c) && (!project || c.project === project) && matches(c, query))
  const filtered = !!query.trim() || filter.id !== "all" || !!project
  // Projects that ferrybox has the file of, and Docker has nothing of.
  const empties = known && !filtered && !byMemory ? [...compose.own.values()].filter((p) => p.containers === 0 && !all.some((c) => c.project === p.name)) : []
  const none = all.length === 0 && !empties.length

  // They come after the other projects.
  const empty = empties.map((p) => <EmptyProject key={p.name} p={p} why={why} compose={compose} />)
  const groups = groupsOf(all, rows)
  const projects = groups.filter((g) => g.kind === "project").length

  const runButton = (
    <Button disabled={!!why} title={why} onClick={() => {
        setDraft(emptyDraft)
        setSearchParams({ new: "run", like: undefined })
      }}
    >
      <PlusIcon data-icon="inline-start" />
      Run a container
    </Button>
  )

  return (
    <DockerPage v={v} what="containers" header={<PageHeader title="Containers" summary={summaryOf(v)} actions={!v.loading && v.health !== "absent" && (!none || !known) && runButton} />}>
      {none ? (
        known && (
          <EmptyPage
            illustration="apps"
            title="Your containers will be here"
            text="A container is a program that Docker runs for you, such as a database for a project."
            steps={["Run one here, or a whole project from a compose file, or in a terminal with docker run or docker compose up.", "It shows up here by itself, with its CPU, its memory and its log."]}
            guide="docker-dashboard"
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
        )
      ) : (
        <>
          <div className="flex flex-wrap items-center gap-2">
            <div className="relative max-w-sm min-w-48 flex-1">
              <SearchIcon aria-hidden className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" />
              <Input value={query} onChange={(e) => setQuery(e.target.value)} placeholder="Search" className="pl-8" aria-label="Search containers by name, project, image or port" />
            </div>
            {known && (
              <div className="max-w-full overflow-x-auto p-0.5">
                <ToggleGroup type="single" variant="outline" size="sm" value={filter.id} onValueChange={(id) => id && setSearchParams({ state: id === "all" ? undefined : id })} aria-label="Which containers">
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
              <Segments label="Sort" value={byMemory ? "memory" : "project"} options={[{ id: "project", name: "By project" }, { id: "memory", name: "By memory" }]} onPick={(s) => setSearchParams({ sort: s === "memory" ? s : undefined })} />
            </div>
          </div>

          {rows.length === 0 && !empties.length ? (
            <Nothing>{filter.id === "trouble" && !query.trim() ? "Nothing needs a look" : "No container matches"}</Nothing>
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
                <ByMemory v={v} rows={rows} act={act} open={filtered || open.includes("memory")} onOpen={() => setOpen([...open, "memory"])} />
              ) : (
                groups.map((g, i) => (
                  // A long list opens with what needs a look; the rest folds, project by project.
                  <React.Fragment key={g.id}>
                    {i === projects && empty}
                    <GroupRows v={v} g={g} first={i === 0} act={act} compose={compose} most={all.length > 12 && known ? 1 : 12} open={filtered || open.includes(g.id)} onOpen={() => setOpen([...open, g.id])} />
                  </React.Fragment>
                ))
              )}
              {projects === groups.length && empty}
            </Table>
          )}
        </>
      )}
      {dialogs}
      {composeDialogs}
      <RunDialog v={v} draft={draft} onDraft={setDraft} />
      <EditDialog v={v} onStarted={(j) => showJob(at, j)} />
      <ComposeJobDialog
        containers={all}
        has={(p) => compose.own.has(p)}
        onNew={() => setSearchParams({ job: undefined, new: "compose" })}
        onRemove={(p, volumes) => {
          setSearchParams({ job: undefined })
          compose.remove(p, volumes)
        }}
      />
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

function ByMemory({ v, rows, act, open, onOpen }: { v: DockerView; rows: Container[]; act: ContainerActions; open: boolean; onOpen: () => void }) {
  const sorted = [...rows].sort((a, b) => memNow(b) - memNow(a) || a.name.localeCompare(b.name))
  const shown = open || sorted.length <= 15 ? sorted : sorted.slice(0, 12)
  return (
    <TableBody>
      {shown.map((c) => (
        <ContainerRow key={c.name} v={v} c={c} act={act} />
      ))}
      <Rest rest={sorted.length - shown.length} what="that use less" onShow={onOpen} />
    </TableBody>
  )
}

function GroupRows({ v, g, first, act, compose, most, open, onOpen }: { v: DockerView; g: Group; first: boolean; act: ContainerActions; compose: ComposeActions; most: number; open: boolean; onOpen: () => void }) {
  const { shown, rest } = folded(g.rows, (c) => !needsLook(c), open, most)
  const hidden = g.rows.filter((c) => !shown.includes(c))
  return (
    <TableBody>
      <TableRow className="hover:bg-transparent">
        <TableHead scope="rowgroup" colSpan={2} className={`h-auto pb-2 align-bottom text-sm whitespace-normal ${first ? "pt-3" : "pt-7"}`}>
          <span className="font-medium wrap-anywhere text-foreground">{g.name}</span>
          {statesKnown(v) && v.health !== "stopped" && (
            <span className="ml-2 whitespace-nowrap">
              {tally(g.all)}
            </span>
          )}
        </TableHead>
        <TableCell className="hidden sm:table-cell" />
        <TableCell />
        <TableCell className="hidden md:table-cell" />
        <TableCell className="h-auto w-0 py-1 text-right align-bottom">
          <GroupActions why={blocked(v)} g={g} act={act} compose={compose} />
        </TableCell>
      </TableRow>
      {shown.map((c) => (
        <ContainerRow key={c.name} v={v} c={c} act={act} />
      ))}
      <Rest rest={rest} what={hidden.every(isUp) ? "running" : "that are fine"} onShow={onOpen} />
    </TableBody>
  )
}

// GroupActions: a project's three actions, and those of its file when
// ferrybox has it. What belongs to no project has
// nothing to do together.
function GroupActions({ why, g, act, compose }: { why?: string; g: Group; act: ContainerActions; compose: ComposeActions }) {
  const on = g.all.some((c) => c.state !== "stopped")
  const own = g.kind === "project" ? compose.own.get(g.name) : undefined
  const other = g.kind === "project" ? compose.others.get(g.name) : undefined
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
        <DropdownMenuItem disabled={!!why || !g.all.some(isOff)} onSelect={() => act.startAll(g.all, g.name)}>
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
        {own && <ProjectItems p={own} why={why} compose={compose} />}
        {other && <MadeElsewhere p={other} />}
        {why && <p className="px-2 py-1.5 text-xs text-muted-foreground">{why}</p>}
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
