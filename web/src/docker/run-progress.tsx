// After "Run": how far it is, and what went wrong.

import { UntrustedText } from "@/components/untrusted-text"
import { Button } from "@/components/ui/button"
import { DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Progress } from "@/components/ui/progress"
import { Spinner } from "@/components/ui/spinner"
import { percent, size } from "@/docker/bits"
import type { LogLine } from "@/docker/run-images"
import { cn } from "@/lib/utils"

export type Failure =
  | { kind: "missing"; image: string }
  | { kind: "port"; port: string; by: string; free: string }
  | { kind: "ended"; name: string; exit: number; needs?: string; log: LogLine[] }

export type Step = { at: "form" } | { at: "download"; done: number; total?: number } | { at: "start" } | { at: "failed"; why: Failure }

export function Running({ name, image, step, onStop }: { name: string; image: string; step: Extract<Step, { at: "download" | "start" }>; onStop: () => void }) {
  const loading = step.at === "download"
  return (
    <>
      <DialogHeader>
        <DialogTitle className="pr-8 leading-snug wrap-anywhere">Running {name}</DialogTitle>
        <DialogDescription role="status" className="wrap-anywhere">{loading ? (step.total ? `Downloading ${image}` : `Looking for ${image}`) : "Starting it"}</DialogDescription>
      </DialogHeader>
      <div className="flex min-h-12 flex-auto flex-col gap-2">
        {loading && step.total ? (
          <>
            <Progress value={percent(step.done, step.total)} aria-label={`Download of ${image}`} />
            <p className="text-muted-foreground tabular-nums">{size(step.done)} of {size(step.total)}</p>
          </>
        ) : (
          <Spinner className="text-muted-foreground" />
        )}
      </div>
      <DialogFooter className="max-sm:rounded-none">
        <Button type="button" variant="outline" disabled={!loading} onClick={onStop}>
          Cancel
        </Button>
      </DialogFooter>
    </>
  )
}

function textOf(why: Failure): { title: string; body: string } {
  if (why.kind === "missing") return { title: `There is no image named ${why.image}`, body: "Check how it is written, and the version after the colon. A private image needs docker login in a terminal first." }
  if (why.kind === "port") return { title: `Port ${why.port} is taken`, body: `${why.by} uses it on this Mac, so the container was not started.` }
  return { title: `${why.name} ended at once`, body: `${why.needs ? `It needs a value for ${why.needs}.` : `Exit code ${why.exit}.`} The end of its log:` }
}

export function FailedRun({ why, onBack, onPort, onOpen }: { why: Failure; onBack: () => void; onPort: () => void; onOpen: () => void }) {
  const { title, body } = textOf(why)
  return (
    <>
      <DialogHeader role="alert">
        <DialogTitle className="pr-8 leading-snug wrap-anywhere">{title}</DialogTitle>
        <DialogDescription>{body}</DialogDescription>
      </DialogHeader>
      <div className="min-h-0 flex-auto overflow-y-auto">
        {why.kind === "ended" && (
          <div role="group" aria-label={`Log of ${why.name}`} className="rounded-lg bg-muted/40 p-3 font-mono text-xs leading-relaxed">
            {why.log.map(([level, text], i) => (
              <div key={i} className={cn("wrap-anywhere whitespace-pre-wrap", level === "error" && "text-bad-text", level === "warn" && "text-warn-text")}>
                <UntrustedText text={text} />
              </div>
            ))}
          </div>
        )}
      </div>
      <DialogFooter className="max-sm:rounded-none">
        {why.kind === "missing" && (
          <Button type="button" onClick={onBack}>
            Change the image
          </Button>
        )}
        {why.kind === "port" && (
          <>
            <Button type="button" variant="outline" onClick={onBack}>
              Back
            </Button>
            <Button type="button" onClick={onPort}>
              Run it on port {why.free}
            </Button>
          </>
        )}
        {why.kind === "ended" && (
          <>
            <Button type="button" variant="outline" onClick={onOpen}>
              Keep it and open it
            </Button>
            <Button type="button" onClick={onBack}>
              Change it and try again
            </Button>
          </>
        )}
      </DialogFooter>
    </>
  )
}
