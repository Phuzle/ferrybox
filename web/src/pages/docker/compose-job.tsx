// A project on its way (/docker/containers?job=…): each download, each
// service, and what came of it. It goes on without this dialog.

import * as React from "react"
import { toast } from "sonner"

import { Nothing, Reading } from "@/components/page"
import { State } from "@/components/state"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Progress } from "@/components/ui/progress"
import { Spinner } from "@/components/ui/spinner"
import { runAction } from "@/lib/actions"
import { ApiError } from "@/lib/api"
import { percent, published } from "@/lib/docker"
import type { Container } from "@/lib/docker-api"
import { imageWords, jobOver, jobText, jobTitle, madeCount, madeWords, serviceWords, type ComposeJob, type JobImage, type JobService } from "@/lib/docker-compose"
import { levelOf } from "@/lib/docker-log"
import { onPlace } from "@/lib/docker-place"
import { sentence } from "@/lib/format"
import { queryCache } from "@/lib/query"
import { setSearchParams, useSearchParam } from "@/lib/router"
import { useComposePlace } from "@/lib/use-place"
import { useQuery } from "@/lib/use-query"
import { cn } from "@/lib/utils"
import { bigDialog, useLast } from "@/pages/docker/compose-dialog"

type Props = {
  containers: Container[]
  // has says whether ferrybox has the files of a project now.
  has: (project: string) => boolean
  // onNew is the form again, with what was typed.
  onNew: () => void
  onRemove: (project: string, volumes: string[]) => void
}

export function ComposeJobDialog(p: Props) {
  const id = useSearchParam("job")
  const shown = useLast(id)
  const close = () => setSearchParams({ job: undefined })
  return (
    <Dialog open={!!id} onOpenChange={(o) => !o && close()}>
      <DialogContent className={`${bigDialog} sm:max-w-xl`}>{shown && <Job key={shown} id={shown} {...p} onClose={close} />}</DialogContent>
    </Dialog>
  )
}

function Job({ id, containers, has, onNew, onRemove, onClose }: { id: string; onClose: () => void } & Props) {
  const { at, keys, api, changed } = useComposePlace()
  const key = keys.job(id)
  const over = jobOver(queryCache.state<ComposeJob>(key).data)
  const { data: job, error } = useQuery<ComposeJob>(key, { pollMs: over ? undefined : 500 })
  const [busy, setBusy] = React.useState(false)
  const done = jobOver(job)
  React.useEffect(() => {
    if (done) queryCache.invalidate(changed)
  }, [done, changed])
  // Nothing is left to look at.
  const gone = job?.state === "removed"
  const leave = React.useEffectEvent(() => {
    toast.success(`Removed ${job!.project}${onPlace(at)}`, { id: job!.id })
    onClose()
  })
  React.useEffect(() => {
    if (gone) leave()
  }, [gone])

  if (!job) {
    const lost = error instanceof ApiError && error.status === 404
    return (
      <>
        <DialogHeader>
          <DialogTitle className="pr-8 leading-snug">{lost ? "What became of it is not known" : "One moment"}</DialogTitle>
          <DialogDescription>{lost ? "ferrybox started again meanwhile. The list of containers says what is there." : "Asking how far it is"}</DialogDescription>
        </DialogHeader>
        {!lost && (error ? <Nothing>{sentence(error.message)}</Nothing> : <Reading what="how far it is" rows={3} />)}
      </>
    )
  }

  const cancel = async () => {
    setBusy(true)
    await runAction(() => api.cancel(id), { error: "Could not cancel it", invalidate: key })
    setBusy(false)
  }
  const bad = job.state === "failed" || job.state === "trouble"
  // It is over, and nobody knows how: neither a success nor a no.
  const unknown = job.state === "unknown"
  const kept = done && job.kind === "up" && has(job.project)
  const removable = kept && job.state !== "running" && madeCount(job) > 0
  const again = () => (job.kind === "up" && !has(job.project) ? onNew() : setSearchParams({ job: undefined, edit: job.project }))
  // Removing has nothing to change and try again.
  const fixable = (bad || job.state === "cancelled") && (job.kind === "up" || (job.kind === "edit" && has(job.project)))
  const images = job.images.filter((i) => job.state === "pulling" || (i.state === "failed" && i.error !== job.error))
  return (
    <>
      <DialogHeader role={bad || unknown ? "alert" : undefined}>
        <DialogTitle className="pr-8 leading-snug wrap-anywhere">{jobTitle(job, at)}</DialogTitle>
        <DialogDescription role="status" className="wrap-anywhere">
          {jobText(job)}
        </DialogDescription>
      </DialogHeader>
      <div className="-mx-4 flex min-h-12 flex-auto flex-col gap-5 overflow-y-auto px-4 py-1">
        {images.length > 0 && (
          <ul aria-label="Downloads" className="flex flex-col gap-3">
            {images.map((i) => (
              <Download key={i.image} i={i} />
            ))}
          </ul>
        )}
        {job.state !== "pulling" && job.services.length > 0 && !(job.state === "failed" && job.services.every((s) => s.state === "waiting")) && (
          <ul aria-label="Services" className="flex flex-col divide-y border-y">
            {job.services.map((s) => (
              <Service key={s.name} s={s} over={done} ports={published({ ports: containers.filter((c) => s.containers.includes(c.name)).flatMap((c) => c.ports) } as Container)} />
            ))}
          </ul>
        )}
        {job.state === "removing" && <Spinner className="text-muted-foreground" />}
        {job.notes.map((n) => (
          <p key={n} className="wrap-anywhere text-muted-foreground">
            {sentence(n)}
          </p>
        ))}
        {!done && <p className="text-muted-foreground">You can close this. It goes on, and Activity shows how far it is.</p>}
        {removable && <p className="wrap-anywhere text-muted-foreground">{madeWords(job)} made so far. {job.state === "trouble" ? "They stay until you remove them, so that you can look at them." : "They stay until you remove them."}</p>}
      </div>
      <DialogFooter className="flex-row flex-wrap justify-end max-sm:rounded-none">
        {!done ? (
          <>
            <Button type="button" variant="outline" disabled={!job.cancellable || busy} onClick={() => void cancel()}>
              {busy && <Spinner data-icon="inline-start" />}
              Cancel
            </Button>
            <Button type="button" onClick={onClose}>
              Close
            </Button>
          </>
        ) : (
          <>
            {removable && (
              <Button type="button" variant="ghost" className="mr-auto -ml-2 text-muted-foreground" onClick={() => onRemove(job.project, job.made.volumes)}>
                Remove what was made
              </Button>
            )}
            {fixable && (
              <Button type="button" variant="outline" onClick={onClose}>
                Close
              </Button>
            )}
            <Button type="button" onClick={fixable ? again : job.state === "running" ? () => setSearchParams({ job: undefined, project: job.project, state: undefined }) : onClose}>
              {fixable ? "Change it and try again" : job.state === "running" ? "Show its containers" : "Close"}
            </Button>
          </>
        )}
      </DialogFooter>
    </>
  )
}

function Download({ i }: { i: JobImage }) {
  return (
    <li className="flex flex-col gap-1.5">
      <div className="flex flex-wrap justify-between gap-x-4">
        <span className="min-w-0 font-mono text-xs leading-5 wrap-anywhere">{i.image}</span>
        <span className={cn("wrap-anywhere tabular-nums", i.state === "failed" ? "text-bad-text" : "text-muted-foreground")}>{imageWords(i)}</span>
      </div>
      {i.state !== "failed" && <Progress value={i.state === "done" ? 100 : i.total ? percent(i.done, i.total) : 0} aria-label={`Download of ${i.image}`} />}
    </li>
  )
}

function Service({ s, over, ports }: { s: JobService; over: boolean; ports: string[] }) {
  const w = serviceWords[s.state]
  const waits = !over && ["starting", "checking", "waiting"].includes(s.state)
  return (
    <li className="flex flex-col gap-2 py-2.5">
      <div className="flex flex-wrap items-baseline justify-between gap-x-4">
        <span className="min-w-0 wrap-anywhere">
          <span className="font-medium">{s.name}</span>
          {over && s.state === "running" && ports.length > 0 && <span className="ml-2 text-muted-foreground tabular-nums">on port {ports.join(", ")}</span>}
        </span>
        <State tone={w.tone} spin={waits && s.state !== "waiting"}>
          {over && s.state === "waiting" ? "Not started" : w.word}
        </State>
      </div>
      {s.error && <p className="wrap-anywhere text-muted-foreground">{s.error}</p>}
      {s.log.length > 0 && (
        <div role="group" aria-label={`The end of the log of ${s.name}`} className="max-h-48 overflow-y-auto rounded-lg bg-muted/40 p-3 font-mono text-xs leading-relaxed">
          {s.log.map((l, i) => {
            const level = levelOf(l.text)
            return (
              <div key={i} className={cn("wrap-anywhere whitespace-pre-wrap", level === "error" && "text-bad-text", level === "warn" && "text-warn-text")}>
                {l.text}
              </div>
            )
          })}
        </div>
      )}
    </li>
  )
}
