// Cleanup (/docker/cleanup): what Docker keeps and nothing uses, least risk
// first. Nothing goes without a list of exactly what, and a yes.

import * as React from "react"
import { ChevronDownIcon, ChevronRightIcon } from "lucide-react"

import { useNow } from "@/components/aws-bits"
import { CheckAgain } from "@/components/check-again"
import { Failed, Nothing, PageHeader, Reading } from "@/components/page"
import { SelectAllCheckbox } from "@/components/select-all-checkbox"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import { Spinner } from "@/components/ui/spinner"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { blocked, live, size } from "@/lib/docker"
import { aboutItem, amount, cleanupApi, cleanupChanged, cleanupKeys, freeWords, groupWords, isTicked, itemSize, over, progressOf, tickAll, tickedOf, whenOf, type CleanupGroup, type CleanupItem, type CleanupJob, type CleanupList, type Ticks } from "@/lib/docker-cleanup"
import { queryCache } from "@/lib/query"
import { useDocker } from "@/lib/use-docker"
import { useQuery } from "@/lib/use-query"
import { cn } from "@/lib/utils"
import { DockerPage } from "@/pages/docker/bits"
import { FreeDialog, VolumeDialog } from "@/pages/docker/cleanup-dialogs"

// Docker has to add up all it has for this, so it is asked when the page is
// opened and not by a clock.
const listAge = 10 * 60_000
const jobPoll = 1_000
// More of one kind are folded.
const many = 20

type Asked = { n: number; open: boolean; ids: string[]; job?: string }

export function DockerCleanupPage() {
  const v = useDocker()
  const keys = cleanupKeys(v.place)
  const known = !!queryCache.state<CleanupList>(keys.list).data
  const list = useQuery<CleanupList>(live(v) || known ? keys.list : null, { refresher: cleanupApi(v.place).fresh, staleMs: listAge })
  const [ticks, setTicks] = React.useState<Ticks>({})
  const [open, setOpen] = React.useState<string[]>([])
  const [volume, setVolume] = React.useState<CleanupItem>()
  const [asked, setAsked] = React.useState<Asked>()

  // The job that goes on may be from before this page was opened, or from a
  // terminal.
  const jobId = list.data?.job ?? asked?.job
  const job = useQuery<CleanupJob>(jobId ? keys.job(jobId) : null, { pollMs: jobPoll, staleMs: 0 }).data
  const going = !!jobId && !!job && !over(job)
  const ended = over(job) ? job!.id : undefined
  React.useEffect(() => {
    if (ended && list.data?.job === ended) queryCache.invalidate(cleanupChanged(v.place))
  }, [ended, list.data?.job, v.place])

  const why = blocked(v)
  const groups = list.data?.groups ?? []
  const picked = tickedOf(list.data, ticks)
  const m = v.machine
  const uses = m?.disk && m.disk_used !== undefined ? (v.place ? `${size(m.disk_used)} of the ${size(m.disk)} disk of ${v.place} are used` : `Docker uses ${size(m.disk_used)} of its ${size(m.disk)} disk`) : undefined
  const ask = (x: Pick<Asked, "ids" | "job">) => setAsked((a) => ({ ...x, n: (a?.n ?? 0) + 1, open: true }))
  const flip = (i: CleanupItem) => {
    const on = isTicked(i, ticks)
    if (!on && i.group === "volumes") setVolume(i)
    else setTicks({ ...ticks, [i.id]: !on })
  }

  return (
    <DockerPage
      v={v}
      what="what can be freed"
      header={
        <PageHeader
          title="Cleanup"
          summary={!v.loading && v.health !== "absent" && uses && (why ? `Last known: ${uses}` : uses)}
          actions={
            list.data && (
              <>
                <CheckAgain at={list.data.at} busy={list.fetching} disabled={!!why || going} onCheck={() => void list.refresh()} />
                {going ? (
                  <Button onClick={() => ask({ ids: [], job: jobId })}>
                    <Spinner data-icon="inline-start" />
                    Freeing, {progressOf(job).percent}%
                  </Button>
                ) : (
                  groups.length > 0 && (
                    <Button disabled={!!why || !picked.length} title={why} onClick={() => ask({ ids: picked.map((i) => i.id) })}>
                      {picked.length ? freeWords(picked) : "Tick what to free"}
                    </Button>
                  )
                )}
              </>
            )
          }
        />
      }
    >
      {list.error && !why && <Failed title={list.data ? "Could not read it again" : "Could not read what can be freed"} error={list.error} onRetry={() => void list.refresh()} />}
      {!list.data ? (
        why ? (
          <Nothing>What can be freed shows up here once Docker answers.</Nothing>
        ) : (
          !list.error && (
            <>
              <p className="text-muted-foreground">Docker is adding up what it keeps. This can take a while.</p>
              <Reading what="what can be freed" rows={4} />
            </>
          )
        )
      ) : groups.length === 0 ? (
        <Nothing>Nothing to free. Old images, build leftovers, stopped containers and unused volumes show up here once there are any.</Nothing>
      ) : (
        <Table aria-label="What can be freed">
          <TableHeader>
            <TableRow>
              <TableHead className="w-7">
                <span className="sr-only">Free it</span>
              </TableHead>
              <TableHead>What</TableHead>
              <TableHead className="hidden text-right sm:table-cell">Last used</TableHead>
              <TableHead className="text-right">Size</TableHead>
            </TableRow>
          </TableHeader>
          {groups.map((g) => (
            <GroupRows
              key={g.id}
              g={g}
              open={open.includes(g.id)}
              onOpen={() => setOpen((o) => (o.includes(g.id) ? o.filter((x) => x !== g.id) : [...o, g.id]))}
              disabled={!!why || going}
              ticks={ticks}
              onAll={(on) => setTicks(tickAll(g, on, ticks))}
              onFlip={flip}
            />
          ))}
        </Table>
      )}

      <VolumeDialog volume={volume} onYes={(i) => setTicks({ ...ticks, [i.id]: true })} onClose={() => setVolume(undefined)} />
      {asked && <FreeDialog key={asked.n} ids={asked.ids} job={asked.job} open={asked.open} onStarted={(id) => setAsked((a) => a && { ...a, job: id })} onClose={() => setAsked({ ...asked, open: false })} />}
    </DockerPage>
  )
}

function GroupRows({ g, open, onOpen, disabled, ticks, onAll, onFlip }: { g: CleanupGroup; open: boolean; onOpen: () => void; disabled: boolean; ticks: Ticks; onAll: (on: boolean) => void; onFlip: (i: CleanupItem) => void }) {
  const id = React.useId()
  const now = useNow()
  const [whole, setWhole] = React.useState(false)
  const words = groupWords[g.id]
  const n = g.items.filter((i) => isTicked(i, ticks)).length
  // "All" are those that it can tick.
  const free = g.items.filter((i) => !i.kept)
  const all = free.length > 0 && free.every((i) => isTicked(i, ticks))
  const shown = whole || g.items.length <= many ? g.items : g.items.slice(0, many)
  return (
    <TableBody>
      <TableRow>
        <TableCell className="py-3 align-top">
          {/* Volumes have no box for all: each is asked about by itself. */}
          {g.id !== "volumes" && <SelectAllCheckbox all={all} some={n > 0} disabled={disabled || free.length === 0} onCheckedChange={() => onAll(!all)} aria-label={`All of ${words.name}`} />}
        </TableCell>
        <TableCell className="py-3 align-top whitespace-normal">
          <button type="button" aria-expanded={open} aria-controls={id} onClick={onOpen} className="group flex items-start gap-1.5 rounded text-left outline-none focus-visible:ring-2 focus-visible:ring-ring">
            <span className="font-medium group-hover:underline group-hover:underline-offset-4">{words.name}</span>
            <span className="text-muted-foreground tabular-nums">{g.items.length}</span>
            <ChevronRightIcon aria-hidden className={cn("mt-0.5 size-4 shrink-0 text-muted-foreground transition-transform", open && "rotate-90")} />
          </button>
          <span className="mt-0.5 block text-muted-foreground">{words.risk}</span>
          {!open && n > 0 && n < g.items.length && <span className="block text-muted-foreground">{n} ticked</span>}
        </TableCell>
        <TableCell className="hidden sm:table-cell" />
        <TableCell className="py-3 text-right align-top font-medium first-letter:uppercase">{amount(g)}</TableCell>
      </TableRow>
      {/* The id has to be there for aria-controls while it is closed. */}
      {!open && <tr id={id} hidden />}
      {open &&
        shown.map((i, at) => (
          <TableRow key={i.id} id={at === 0 ? id : undefined}>
            <TableCell className="align-top" />
            <TableCell className="align-top whitespace-normal">
              <label className="flex items-start gap-3">
                <Checkbox className="mt-0.5" checked={isTicked(i, ticks)} disabled={disabled} onCheckedChange={() => onFlip(i)} aria-label={`${i.name}, ${itemSize(i)}`} />
                <span className="min-w-0">
                  <span className="wrap-anywhere">{i.name}</span>
                  <span className="mt-0.5 block text-xs wrap-anywhere text-muted-foreground">
                    {aboutItem(i)}
                    <span className="block sm:hidden">{i.used ? `Last used ${whenOf(i, now)}` : i.made && whenOf(i, now)}</span>
                  </span>
                </span>
              </label>
            </TableCell>
            <TableCell className="hidden text-right align-top text-muted-foreground sm:table-cell">{whenOf(i, now)}</TableCell>
            <TableCell className="text-right align-top">{itemSize(i)}</TableCell>
          </TableRow>
        ))}
      {open && shown.length < g.items.length && (
        <TableRow>
          <TableCell />
          <TableCell colSpan={3}>
            <Button variant="ghost" size="sm" className="-ml-2.5 text-muted-foreground" onClick={() => setWhole(true)}>
              <ChevronDownIcon data-icon="inline-start" />
              Show {g.items.length - shown.length} more, all smaller
            </Button>
          </TableCell>
        </TableRow>
      )}
    </TableBody>
  )
}
