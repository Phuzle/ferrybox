// A project that ferrybox started, on the Containers page: its menu, and the
// questions before an update and a removal.

import * as React from "react"
import { CircleArrowDownIcon, EllipsisIcon, FileCodeIcon, PlayIcon, Trash2Icon } from "lucide-react"

import { Failed } from "@/components/page"
import { AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent, AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle } from "@/components/ui/alert-dialog"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu"
import { Spinner } from "@/components/ui/spinner"
import { TableBody, TableCell, TableHead, TableRow } from "@/components/ui/table"
import { runAction } from "@/lib/actions"
import { nameList } from "@/lib/docker"
import { composeAt, ownOf, type ComposeJob, type ComposeList, type OtherProject, type OwnProject, type RemoveQuestion } from "@/lib/docker-compose"
import { onPlace, pageAt } from "@/lib/docker-place"
import { plural } from "@/lib/format"
import { queryCache } from "@/lib/query"
import { setSearchParams } from "@/lib/router"
import { useComposePlace } from "@/lib/use-place"
import { useQuery } from "@/lib/use-query"
import { errorCode } from "@/lib/sync"

export type ComposeActions = {
  own: ReadonlyMap<string, OwnProject>
  others: ReadonlyMap<string, OtherProject>
  update: (p: OwnProject) => void
  start: (p: OwnProject) => void
  // volumes are ticked from the start.
  remove: (project: string, volumes?: string[]) => void
}

export const showJob = (at: string, j: ComposeJob) => {
  queryCache.set<ComposeJob>(composeAt(at).keys.job(j.id), () => j)
  // The page went on to another place meanwhile: Activity has it.
  if (pageAt() !== at) return
  setSearchParams({ job: j.id, new: undefined, edit: undefined, like: undefined }, { replace: true })
}

export function useCompose(): { compose: ComposeActions; dialogs: React.ReactNode } {
  const { at, keys, api, changed } = useComposePlace()
  const list = useQuery<ComposeList>(keys.list, { pollMs: 10_000 }).data
  const [ask, setAsk] = React.useState<{ p: OwnProject; open: boolean }>()
  const [removing, setRemoving] = React.useState<{ project: string; volumes: string[]; open: boolean; n: number }>()
  const own = React.useMemo(() => ownOf(list), [list])
  const others = React.useMemo(() => new Map(list?.others.map((p) => [p.name, p])), [list])
  const begin = async (what: () => Promise<ComposeJob>, error: string) => {
    const r = await runAction(what, { error, invalidate: changed })
    if (r.ok) showJob(at, r.value)
  }
  const compose: ComposeActions = {
    own,
    others,
    update: (p) => setAsk({ p, open: true }),
    start: (p) => void begin(() => api.start(p.name), `Could not start ${p.name}${onPlace(at)}`),
    remove: (project, volumes = []) => setRemoving((r) => ({ project, volumes, open: true, n: (r?.n ?? 0) + 1 })),
  }
  const dialogs = (
    <>
      <AlertDialog open={!!ask?.open} onOpenChange={(open) => ask && setAsk({ ...ask, open })}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle className="wrap-anywhere">Update {ask?.p.name}{onPlace(at)}?</AlertDialogTitle>
            <AlertDialogDescription>
              ferrybox downloads its images again. A service with a newer one is stopped and made anew, so it is away for a moment. Volumes stay.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction onClick={() => ask && void begin(() => api.update(ask.p.name), `Could not update ${ask.p.name}${onPlace(at)}`)}>Update</AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
      {removing && <RemoveDialog key={removing.n} project={removing.project} volumes={removing.volumes} open={removing.open} onClose={() => setRemoving({ ...removing, open: false })} />}
    </>
  )
  return { compose, dialogs }
}

const things = (q: RemoveQuestion) => JSON.stringify([q.containers, q.networks, q.volumes.map((v) => v.name)])

// RemoveDialog shows exactly what goes. The volumes stay unless they are
// ticked, and the daemon is asked once more with those that are.
function RemoveDialog({ project, volumes, open, onClose }: { project: string; volumes: string[]; open: boolean; onClose: () => void }) {
  const id = React.useId()
  const { at, api, changed } = useComposePlace()
  const [question, setQuestion] = React.useState<RemoveQuestion>()
  const [failed, setFailed] = React.useState<unknown>()
  const [ticked, setTicked] = React.useState(volumes)
  const [again, setAgain] = React.useState(false)
  const [busy, setBusy] = React.useState(false)
  const [round, setRound] = React.useState(0)
  React.useEffect(() => {
    let on = true
    api.askRemove(project, []).then(
      (q) => on && setQuestion(q),
      (e: unknown) => on && setFailed(e)
    )
    return () => {
      on = false
    }
  }, [api, project, round])

  const list = question?.volumes ?? []
  const go = list.filter((v) => ticked.includes(v.name)).map((v) => v.name)
  const run = async () => {
    setBusy(true)
    try {
      const now = await api.askRemove(project, go)
      if (things(now) !== things(question!)) {
        setQuestion(now)
        setAgain(true)
        return setBusy(false)
      }
      const job = await api.remove(project, go, now.confirm)
      onClose()
      showJob(at, job)
      queryCache.invalidate(changed)
    } catch (e) {
      if (errorCode(e) === "confirm_stale") {
        setAgain(true)
        setRound((n) => n + 1)
      } else setFailed(e)
      setBusy(false)
    }
  }
  return (
    <AlertDialog open={open} onOpenChange={(o) => !o && !busy && onClose()}>
      <AlertDialogContent className="data-[size=default]:sm:max-w-lg">
        <AlertDialogHeader>
          <AlertDialogTitle className="wrap-anywhere">Remove {project}{onPlace(at)}?</AlertDialogTitle>
          <AlertDialogDescription>{again ? "Something changed since you were asked. Look once more: " : ""}This cannot be undone. ferrybox forgets its compose file too.</AlertDialogDescription>
        </AlertDialogHeader>
        {failed ? (
          <Failed title="Nothing was removed" error={failed} onRetry={() => { setFailed(undefined); setQuestion(undefined); setRound(round + 1) }} />
        ) : question ? (
          <div className="flex max-h-[50svh] flex-col gap-4 overflow-y-auto text-sm">
            <p className="wrap-anywhere">{question.containers.length ? `${plural(question.containers.length, "container")}: ${nameList(question.containers)}` : "It has no containers now."}</p>
            {list.length > 0 && (
              <fieldset className="flex flex-col gap-2.5">
                <legend className="mb-2">{list.length === 1 ? "Its volume stays, unless you tick it:" : "Its volumes stay, unless you tick them:"}</legend>
                {list.map((v, i) => (
                  <div key={v.name} className="flex items-start gap-3">
                    <Checkbox id={`${id}-${i}`} className="mt-0.5" disabled={busy} checked={ticked.includes(v.name)} onCheckedChange={(on) => setTicked(on === true ? [...ticked, v.name] : ticked.filter((n) => n !== v.name))} />
                    <label htmlFor={`${id}-${i}`} className="min-w-0 wrap-anywhere">
                      {v.name}
                    </label>
                  </div>
                ))}
              </fieldset>
            )}
            {go.length > 0 && <p role="status" className="border-l-3 border-bad bg-bad-soft px-4 py-3 wrap-anywhere">All data in {nameList(go)} goes for good.</p>}
          </div>
        ) : (
          <p role="status" className="flex items-center gap-2 text-sm text-muted-foreground">
            <Spinner />
            Looking what it has
          </p>
        )}
        <AlertDialogFooter>
          <AlertDialogCancel disabled={busy}>{failed ? "Close" : "Cancel"}</AlertDialogCancel>
          {!failed && (
            <AlertDialogAction
              variant="destructive"
              disabled={busy || !question}
              onClick={(e) => {
                e.preventDefault()
                void run()
              }}
            >
              {busy && <Spinner data-icon="inline-start" />}
              {go.length ? `Remove with ${plural(go.length, "volume")}` : "Remove"}
            </AlertDialogAction>
          )}
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}

// ProjectItems are the parts of a project's menu that need its file.
export function ProjectItems({ p, why, compose }: { p: OwnProject; why?: string; compose: ComposeActions }) {
  return (
    <>
      <DropdownMenuSeparator />
      <DropdownMenuItem onSelect={() => setSearchParams({ edit: p.name })}>
        <FileCodeIcon />
        Edit file
      </DropdownMenuItem>
      <DropdownMenuItem disabled={!!why} onSelect={() => compose.update(p)}>
        <CircleArrowDownIcon />
        Update
      </DropdownMenuItem>
      <DropdownMenuSeparator />
      <DropdownMenuItem variant="destructive" disabled={!!why} onSelect={() => compose.remove(p.name)}>
        <Trash2Icon />
        Remove project
      </DropdownMenuItem>
    </>
  )
}

// MadeElsewhere says where the file of another project is. ferrybox never
// starts, updates or changes one: only its own script may know what the file
// needs.
export function MadeElsewhere({ p }: { p: OtherProject }) {
  const file = p.files.length ? p.files.join(", ") : p.folder
  return (
    <>
      <DropdownMenuSeparator />
      <p className="max-w-64 px-2 py-1.5 text-xs wrap-anywhere text-muted-foreground">{file ? `Started elsewhere, from ${file}. ` : "Started elsewhere with docker compose. "}ferrybox does not change its file or its versions.</p>
    </>
  )
}

// EmptyProject is one that ferrybox has the file of, and no containers.
export function EmptyProject({ p, why, compose }: { p: OwnProject; why?: string; compose: ComposeActions }) {
  return (
    <TableBody>
      <TableRow className="hover:bg-transparent">
        <TableHead scope="rowgroup" colSpan={2} className="h-auto pt-7 pb-2 align-bottom text-sm whitespace-normal">
          <span className="font-medium wrap-anywhere text-foreground">{p.name}</span>
          <span className="ml-2">no containers now</span>
        </TableHead>
        <TableCell className="hidden sm:table-cell" />
        <TableCell />
        <TableCell className="hidden md:table-cell" />
        <TableCell className="h-auto w-0 py-1 text-right align-bottom">
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button variant="ghost" size="icon-sm" aria-label={`Actions for the project ${p.name}`}>
                <EllipsisIcon />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end" className="w-auto max-w-64 min-w-44">
              <DropdownMenuItem disabled={!!why} onSelect={() => compose.start(p)}>
                <PlayIcon />
                Start
              </DropdownMenuItem>
              <ProjectItems p={p} why={why} compose={compose} />
              {why && <p className="px-2 py-1.5 text-xs text-muted-foreground">{why}</p>}
            </DropdownMenuContent>
          </DropdownMenu>
        </TableCell>
      </TableRow>
    </TableBody>
  )
}
