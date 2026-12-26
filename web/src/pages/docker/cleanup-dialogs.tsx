// The questions of the Cleanup page: one for each volume, and the last one
// with exactly what goes, which then shows how it goes and what came of it.

import * as React from "react"
import { XIcon } from "lucide-react"

import { useNow } from "@/components/aws-bits"
import { Failed } from "@/components/page"
import { AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent, AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle } from "@/components/ui/alert-dialog"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Progress } from "@/components/ui/progress"
import { Spinner } from "@/components/ui/spinner"
import { runAction } from "@/lib/actions"
import { cleanupApi, cleanupKeys, freeNow, freeWords, groupWords, itemSize, over, progressOf, resultOf, whenOf, whysOf, type CleanupItem, type CleanupJob, type CleanupQuestion, type CleanupResult } from "@/lib/docker-cleanup"
import { onPlace } from "@/lib/docker-place"
import { queryCache } from "@/lib/query"
import { errorCode } from "@/lib/sync"
import { usePlace } from "@/lib/use-place"
import { useQuery } from "@/lib/use-query"
import { cn } from "@/lib/utils"

// VolumeDialog asks about one volume before it is ticked.
export function VolumeDialog({ volume, onYes, onClose }: { volume?: CleanupItem; onYes: (v: CleanupItem) => void; onClose: () => void }) {
  const { at } = usePlace()
  const now = useNow()
  // Its text stays while it closes.
  const [shown, setShown] = React.useState(volume)
  if (volume && volume !== shown) setShown(volume)
  const v = volume ?? shown
  const facts: [string, string | undefined][] = v
    ? [
        ["Size", itemSize(v)],
        v.used ? ["Last used", whenOf(v, now)] : ["Made", v.made && whenOf({ ...v, used: v.made }, now)],
        ["Project", v.project],
        ["Probably", v.probably],
      ]
    : []
  return (
    <AlertDialog open={!!volume} onOpenChange={(o) => !o && onClose()}>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle className="wrap-anywhere">Include the volume {v?.name}{onPlace(at)}?</AlertDialogTitle>
          <AlertDialogDescription>Once freed, its data cannot be brought back. Nothing goes yet: you see the whole list first.</AlertDialogDescription>
        </AlertDialogHeader>
        <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-6 gap-y-1.5 text-sm">
          {facts.map(
            ([label, value]) =>
              value && (
                <React.Fragment key={label}>
                  <dt className="text-muted-foreground">{label}</dt>
                  <dd className="wrap-anywhere">{value}</dd>
                </React.Fragment>
              )
          )}
        </dl>
        <AlertDialogFooter>
          <AlertDialogCancel>Keep it</AlertDialogCancel>
          <AlertDialogAction variant="destructive" onClick={() => v && onYes(v)}>
            Include it
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}

// FreeDialog asks the daemon what exactly goes, shows that, and follows it.
// With a job it shows that one. Closing it stops nothing.
export function FreeDialog({ ids, job: jobId, open, onStarted, onClose }: { ids: string[]; job?: string; open: boolean; onStarted: (id: string) => void; onClose: () => void }) {
  const { at } = usePlace()
  const [question, setQuestion] = React.useState<CleanupQuestion>()
  const [failed, setFailed] = React.useState<unknown>()
  const [round, setRound] = React.useState(0)
  const [starting, setStarting] = React.useState(false)
  const [again, setAgain] = React.useState(false)
  const job = useQuery<CleanupJob>(jobId ? cleanupKeys(at).job(jobId) : null, { pollMs: 1_000, staleMs: 0 }).data

  const asks = !jobId
  React.useEffect(() => {
    if (!asks) return
    let on = true
    cleanupApi(at).ask(ids).then(
      (q) => on && setQuestion(q),
      (e: unknown) => {
        if (!on) return
        setFailed(e)
        // The list was from before: read what is true now.
        if (errorCode(e) === "changed") queryCache.invalidate(cleanupKeys(at).list)
      }
    )
    return () => {
      on = false
    }
    // The ids are those it was opened with.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [round])

  const askAgain = () => {
    setQuestion(undefined)
    setFailed(undefined)
    setRound((n) => n + 1)
  }
  const run = async () => {
    setStarting(true)
    const no = await freeNow(at, ids, question!.confirm, (j) => onStarted(j.id))
    if (!no) return
    setStarting(false)
    // The question is good for two minutes: show it once more.
    if (errorCode(no) === "confirm_stale") {
      setAgain(true)
      askAgain()
    } else setFailed(no)
  }

  if (jobId) return <JobDialog job={job} open={open} onClose={onClose} />
  const lost = question?.items.filter((i) => i.final) ?? []
  const safe = question?.items.filter((i) => !i.final) ?? []
  const title = question ? freeWords(question.items) : "Free it"
  const n = question?.items.length ?? 0
  const exactly = n > 1 ? `Exactly these ${n} go.` : "Exactly this goes."
  return (
    <Dialog open={open} onOpenChange={(o) => !o && !starting && onClose()}>
      <DialogContent className="sm:max-w-lg" showCloseButton={!starting}>
        <DialogHeader>
          <DialogTitle className="pr-8 leading-snug wrap-anywhere">{title}{onPlace(at)}?</DialogTitle>
          <DialogDescription>{again ? `The question was too old, so here it is again. ${exactly}` : `${exactly} Running containers keep running.`}</DialogDescription>
        </DialogHeader>
        {failed !== undefined ? (
          <Failed title="Nothing was freed" error={failed} onRetry={errorCode(failed) === "changed" ? undefined : askAgain} />
        ) : question ? (
          <List label="What goes">
            {lost.length > 0 && <Going title="Cannot be undone" bad items={lost} />}
            {safe.length > 0 && <Going title="Docker can usually make or download these again" items={safe} />}
          </List>
        ) : (
          <p role="status" className="flex items-center gap-2 text-muted-foreground">
            <Spinner />
            Making the list
          </p>
        )}
        <DialogFooter>
          <Button variant="outline" disabled={starting} onClick={onClose}>
            {failed !== undefined ? "Close" : "Cancel"}
          </Button>
          {failed === undefined && (
            <Button variant={lost.length ? "destructive" : "default"} disabled={starting || !question} onClick={() => void run()}>
              {starting && <Spinner data-icon="inline-start" />}
              {title}
            </Button>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

function JobDialog({ job, open, onClose }: { job?: CleanupJob; open: boolean; onClose: () => void }) {
  const place = usePlace().at
  const [stopping, setStopping] = React.useState(false)
  const done = over(job)
  const said = job && done ? resultOf(job) : undefined
  const at = progressOf(job)
  const whys = job && done ? whysOf(job) : []
  const cancel = async () => {
    setStopping(true)
    const r = await runAction(() => cleanupApi(place).cancel(job!.id), { error: "Could not cancel" })
    if (!r.ok) setStopping(false)
  }
  return (
    <Dialog open={open} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle className="pr-8 leading-snug">{said ? said.title : "Freeing space"}{onPlace(place)}</DialogTitle>
          <DialogDescription>{said ? said.text : "It goes on when you close this. Cancel leaves what was not reached yet."}</DialogDescription>
        </DialogHeader>
        {!said && (
          <div className="flex flex-col gap-2">
            <Progress value={at.percent} aria-label="Freed so far" />
            <p role="status" className="wrap-anywhere text-muted-foreground tabular-nums">
              {stopping && job?.state === "freeing" ? "Finishing the one it is at" : at.text}
            </p>
          </div>
        )}
        {whys.length > 0 && (
          <List label="What is still there">
            <Whys title="Failed" bad items={whys.filter((i) => i.state === "failed")} />
            <Whys title="Skipped" items={whys.filter((i) => i.state !== "failed")} />
          </List>
        )}
        <DialogFooter>
          {said ? (
            <Button onClick={onClose}>Done</Button>
          ) : (
            <>
              <Button variant="outline" disabled={stopping || !job?.cancellable} onClick={() => void cancel()}>
                <XIcon data-icon="inline-start" />
                Cancel the rest
              </Button>
              <Button onClick={onClose}>Close</Button>
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

function List({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div tabIndex={0} role="group" aria-label={label} className="-mx-1 flex max-h-[50vh] flex-col gap-5 overflow-y-auto rounded px-1 outline-none focus-visible:ring-2 focus-visible:ring-ring">
      {children}
    </div>
  )
}

function Part({ title, bad, children }: { title: string; bad?: boolean; children: React.ReactNode }) {
  return (
    <section aria-label={title}>
      <h3 className={cn("font-medium", bad && "text-bad-text")}>{title}</h3>
      <ul className="mt-1">{children}</ul>
    </section>
  )
}

const Kind = ({ i }: { i: CleanupItem | CleanupResult }) => <span className="text-muted-foreground">{groupWords[i.group].one}</span>

function Going({ title, bad, items }: { title: string; bad?: boolean; items: CleanupItem[] }) {
  return (
    <Part title={title} bad={bad}>
      {items.map((i) => (
        <li key={i.id} className="flex items-baseline gap-3 border-b py-1.5 last:border-b-0">
          <span className="min-w-0 flex-1 wrap-anywhere">
            {i.name} <Kind i={i} />
          </span>
          <span className="shrink-0 tabular-nums">{itemSize(i)}</span>
        </li>
      ))}
    </Part>
  )
}

function Whys({ title, bad, items }: { title: string; bad?: boolean; items: CleanupResult[] }) {
  if (!items.length) return null
  return (
    <Part title={title} bad={bad}>
      {items.map((i) => (
        <li key={i.id} className="border-b py-1.5 last:border-b-0">
          <span className="block wrap-anywhere">
            {i.name} <Kind i={i} />
          </span>
          {i.why && <span className="block text-xs wrap-anywhere text-muted-foreground">{i.why}</span>}
        </li>
      ))}
    </Part>
  )
}
