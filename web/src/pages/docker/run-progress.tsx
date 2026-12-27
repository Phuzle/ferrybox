// After "Run": how far it is, the password when it needs one, and what went
// wrong.

import * as React from "react"

import { Cli } from "@/components/page"
import { Button } from "@/components/ui/button"
import { DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Field, FieldError, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Progress } from "@/components/ui/progress"
import { Spinner } from "@/components/ui/spinner"
import { errorMessage } from "@/lib/actions"
import { percent, size } from "@/lib/docker"
import type { Run } from "@/lib/docker-api"
import { levelOf } from "@/lib/docker-log"
import type { Failure, Fix } from "@/lib/docker-run"
import { passwordProblem } from "@/lib/server-setup"
import { terminals } from "@/lib/terminals"
import { cn } from "@/lib/utils"

function doing(run: Run | undefined, image: string): string {
  if (!run) return "Starting it"
  if (run.state === "pulling") return run.pull?.total ? `Downloading ${image}` : `Looking for ${image}`
  return run.state === "watching" ? "It started. Waiting a moment to see that it stays up" : "Starting it"
}

export function Running({ name, image, run, busy, onStop }: { name: string; image: string; run?: Run; busy: boolean; onStop: () => void }) {
  const pull = run?.state === "pulling" && run.pull?.total ? run.pull : undefined
  return (
    <>
      <DialogHeader>
        <DialogTitle className="pr-8 leading-snug wrap-anywhere">Running {name}</DialogTitle>
        <DialogDescription role="status" className="wrap-anywhere">{doing(run, image)}</DialogDescription>
      </DialogHeader>
      <div className="flex min-h-12 flex-auto flex-col gap-2">
        {pull ? (
          <>
            <Progress value={percent(pull.done, pull.total)} aria-label={`Download of ${image}`} />
            <p className="text-muted-foreground tabular-nums">{size(pull.done)} of {size(pull.total)}</p>
          </>
        ) : (
          <Spinner className="text-muted-foreground" />
        )}
        {run && <p className="text-muted-foreground">You can close this. It goes on, and Activity shows how far it is.</p>}
      </div>
      <DialogFooter className="max-sm:rounded-none">
        <Button type="button" variant="outline" disabled={!run?.cancellable || busy} onClick={onStop}>
          Cancel
        </Button>
      </DialogFooter>
    </>
  )
}

const change: Partial<Record<Fix, string>> = {
  image: "Change the image",
  name: "Change the name",
  ports: "Change the port",
  storage: "Change it",
  network: "Change the network",
  command: "Change the command",
}

export function FailedRun({ why, busy, onBack, onPort, onAgain, onOpen }: { why: Failure; busy: boolean; onBack: () => void; onPort: () => void; onAgain: () => void; onOpen: () => void }) {
  const ended = why.fix === "ended"
  const other = why.fix === "ports" && !!why.port && !!why.free
  return (
    <>
      <DialogHeader role="alert">
        <DialogTitle className="pr-8 leading-snug wrap-anywhere">{why.title}</DialogTitle>
        <DialogDescription className="wrap-anywhere">
          {why.body}
          {ended && (why.log.length > 0 ? " The end of its log:" : " It wrote no log.")}
        </DialogDescription>
      </DialogHeader>
      <div className="min-h-0 flex-auto overflow-y-auto">
        {ended && why.log.length > 0 && (
          <div role="group" aria-label="The end of its log" className="rounded-lg bg-muted/40 p-3 font-mono text-xs leading-relaxed">
            {why.log.map((l, i) => {
              const level = levelOf(l.text)
              return (
                <div key={i} className={cn("wrap-anywhere whitespace-pre-wrap", level === "error" && "text-bad-text", level === "warn" && "text-warn-text")}>
                  {l.text}
                </div>
              )
            })}
          </div>
        )}
      </div>
      <DialogFooter className="max-sm:rounded-none">
        {ended ? (
          <>
            <Button type="button" variant="outline" disabled={busy} onClick={onOpen}>
              Keep it and open it
            </Button>
            <Button type="button" disabled={busy} onClick={onBack}>
              {busy && <Spinner data-icon="inline-start" />}
              Change it and try again
            </Button>
          </>
        ) : why.fix === "again" || other ? (
          <>
            <Button type="button" variant="outline" onClick={onBack}>
              Back
            </Button>
            <Button type="button" onClick={other ? onPort : onAgain}>
              {other ? `Run it on port ${why.free}` : "Try again"}
            </Button>
          </>
        ) : (
          <Button type="button" onClick={onBack}>
            {change[why.fix]}
          </Button>
        )}
      </DialogFooter>
    </>
  )
}

// UnlockRun asks for the dashboard password, as the terminals do. It is here
// while it is typed; sending it empties the field.
export function UnlockRun({ why, action = "Unlock and run", onBack, onUnlocked }: { why: Pick<Failure, "title" | "body">; action?: string; onBack: () => void; onUnlocked: () => void }) {
  const id = React.useId()
  const [password, setPassword] = React.useState("")
  const [busy, setBusy] = React.useState(false)
  const [wrong, setWrong] = React.useState<{ text: string; command?: string }>()
  const send = async (e: React.FormEvent) => {
    e.preventDefault()
    if (busy || !password) return // an empty one counts as a wrong try
    setPassword("")
    setBusy(true)
    try {
      await terminals.unlock(password)
    } catch (e) {
      setWrong(passwordProblem(e) ?? { text: errorMessage(e) })
      document.getElementById(id)?.focus()
      return setBusy(false)
    }
    onUnlocked()
  }
  return (
    <form onSubmit={(e) => void send(e)} className="contents">
      <DialogHeader>
        <DialogTitle className="pr-8 leading-snug">{why.title}</DialogTitle>
        <DialogDescription>{why.body}</DialogDescription>
      </DialogHeader>
      <Field data-invalid={!!wrong} className="flex-auto">
        <FieldLabel htmlFor={id}>Dashboard password</FieldLabel>
        <Input id={id} type="password" autoComplete="current-password" autoFocus readOnly={busy} value={password} onChange={(e) => setPassword(e.target.value)} aria-invalid={wrong ? true : undefined} aria-describedby={wrong && `${id}-why`} />
        {wrong && (
          <FieldError id={`${id}-why`}>
            {wrong.text}
            {wrong.command && (
              <>
                {" "}
                <Cli args={wrong.command} />, then type it here.
              </>
            )}
          </FieldError>
        )}
      </Field>
      <DialogFooter className="max-sm:rounded-none">
        <Button type="button" variant="outline" disabled={busy} onClick={onBack}>
          Back
        </Button>
        <Button type="submit" disabled={busy || !password}>
          {busy && <Spinner data-icon="inline-start" />}
          {action}
        </Button>
      </DialogFooter>
    </form>
  )
}
