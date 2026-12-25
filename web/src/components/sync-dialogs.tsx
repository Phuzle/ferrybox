import * as React from "react"
import { TriangleAlertIcon } from "lucide-react"

import { CopySecret, tooMany } from "@/components/sync-bits"
import { UntrustedText } from "@/components/untrusted-text"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Field, FieldDescription, FieldError, FieldGroup, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Spinner } from "@/components/ui/spinner"
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group"
import { errorMessage, runAction } from "@/lib/actions"
import { holdCommandBox } from "@/lib/commands"
import { dateTime, plural } from "@/lib/format"
import { queryCache } from "@/lib/query"
import { navigate } from "@/lib/router"
import {
  appNameProblem,
  clientCode,
  clientCommand,
  clientEnv,
  errorCode,
  formatBytes,
  nextFolder,
  restoreFolder,
  retentionText,
  syncApi,
  syncData,
  syncKeys,
  taskPath,
  tasksPath,
  wholeNumber,
  type RestoreAsk,
  type RetentionAsk,
  type SnapshotRef,
  type SyncJob,
  type SyncPush,
  type SyncToken,
} from "@/lib/sync"
import { undoIf } from "@/lib/undo"
import { visibleText } from "@/lib/untrusted"

function Code({ children }: { children: string }) {
  return <pre className="max-h-64 min-w-0 overflow-auto rounded-md bg-muted p-3 font-mono text-xs leading-relaxed">{children}</pre>
}

// ClientSnippet is how an app sends backups: its settings as an env file,
// and a first backup from the command line or from JavaScript. token is
// only given right after it was made.
export function ClientSnippet({ app, push, token }: { app: string; push: SyncPush; token?: string }) {
  const [how, setHow] = React.useState("cli")
  const env = clientEnv(app, push, token)
  return (
    <div className="flex min-w-0 flex-col gap-3">
      <div className="flex items-center justify-between gap-2">
        <span className="text-sm font-medium">Settings (.env)</span>
        <CopySecret text={env} what="the settings">
          Copy settings
        </CopySecret>
      </div>
      <Code>{env}</Code>
      <div className="flex items-center justify-between gap-2">
        <ToggleGroup type="single" variant="outline" size="sm" spacing={0} value={how} onValueChange={(v) => v && setHow(v)} aria-label="How to back up">
          <ToggleGroupItem value="cli">Command line</ToggleGroupItem>
          <ToggleGroupItem value="js">JavaScript</ToggleGroupItem>
        </ToggleGroup>
        <CopySecret text={how === "cli" ? clientCommand : clientCode} what={how === "cli" ? "the command" : "the code"} />
      </div>
      <Code>{how === "cli" ? clientCommand : clientCode}</Code>
      <p className="text-xs text-muted-foreground">
        {push.url} works on this Mac. From another machine, use an SSH tunnel to it or an HTTPS address. The client is on npm:
        @phuzle/ferrybox.
      </p>
    </div>
  )
}

// TokenView shows a token the one time the daemon gives it. It lives in the
// dialog's state only and is gone when the dialog closes.
function TokenView({ made, onDone }: { made: SyncToken; onDone: () => void }) {
  React.useEffect(() => holdCommandBox(), [])
  return (
    <>
      <Alert>
        <TriangleAlertIcon className="text-status-slow" />
        <AlertTitle>Copy the token now</AlertTitle>
        <AlertDescription>ferrybox keeps only its hash, so it cannot show it again. If you lose it, rotate it.</AlertDescription>
      </Alert>
      <div className="flex min-w-0 items-center gap-2">
        <code className="min-w-0 flex-1 rounded-md bg-muted px-3 py-2 font-mono text-xs break-all">{made.token}</code>
        <CopySecret text={made.token} what="the token">
          Copy token
        </CopySecret>
      </div>
      <ClientSnippet app={made.tenant.name} push={made.push} token={made.token} />
      <DialogFooter>
        <Button onClick={onDone}>I have copied it</Button>
      </DialogFooter>
    </>
  )
}

// While a token is on screen a click outside or Escape must not lose it.
const holdOpen = (hold: boolean) => ({
  showCloseButton: !hold,
  onInteractOutside: (e: Event) => hold && e.preventDefault(),
  onEscapeKeyDown: (e: Event) => hold && e.preventDefault(),
})

export function AddAppDialog({ onClose }: { onClose: () => void }) {
  const [name, setName] = React.useState("")
  const [problem, setProblem] = React.useState<string>()
  const [busy, setBusy] = React.useState(false)
  const [made, setMade] = React.useState<SyncToken>()
  const submit = async (e: React.FormEvent) => {
    e.preventDefault()
    const p = appNameProblem(name)
    if (p) return setProblem(p)
    setBusy(true)
    const r = await runAction(() => syncApi.addApp(name), { success: `Added ${name}`, error: `Could not add ${name}`, invalidate: syncData, quiet: true })
    setBusy(false)
    if (r.ok) setMade(r.value)
    else setProblem(errorCode(r.error) === "tenant_exists" ? `There is already an app ${name}.` : errorMessage(r.error))
  }
  return (
    <Dialog open onOpenChange={(o) => !o && !busy && !made && onClose()}>
      <DialogContent className="max-h-[calc(100svh-2rem)] overflow-y-auto sm:max-w-lg" {...holdOpen(!!made)}>
        <DialogHeader>
          <DialogTitle>{made ? `${made.tenant.name} is ready` : "Add an app"}</DialogTitle>
          <DialogDescription>
            {made ? "Give the app these settings, then run its first backup." : "An app is anything that sends backups here: it gets its own token, jobs and retention."}
          </DialogDescription>
        </DialogHeader>
        {made ? (
          <TokenView
            made={made}
            onDone={onClose}
          />
        ) : (
          <form onSubmit={submit} className="contents">
            <FieldGroup>
              <Field data-invalid={!!problem}>
                <FieldLabel htmlFor="app-name">Name</FieldLabel>
                <Input
                  id="app-name"
                  autoFocus
                  autoComplete="off"
                  spellCheck={false}
                  placeholder="acme-web"
                  value={name}
                  aria-invalid={!!problem}
                  onChange={(e) => {
                    setName(e.target.value)
                    setProblem(undefined)
                  }}
                />
                {problem ? <FieldError>{problem}</FieldError> : <FieldDescription>Lower case letters, digits and -. It cannot be changed later.</FieldDescription>}
              </Field>
            </FieldGroup>
            <DialogFooter>
              <Button type="button" variant="outline" onClick={onClose} disabled={busy}>
                Cancel
              </Button>
              <Button type="submit" disabled={busy}>
                {busy && <Spinner data-icon="inline-start" />}
                Add app
              </Button>
            </DialogFooter>
          </form>
        )}
      </DialogContent>
    </Dialog>
  )
}

export function RotateTokenDialog({ app, onClose }: { app: string; onClose: () => void }) {
  const [busy, setBusy] = React.useState(false)
  const [made, setMade] = React.useState<SyncToken>()
  const rotate = async () => {
    setBusy(true)
    const r = await runAction(() => syncApi.rotateToken(app), { success: `${app} has a new token`, error: "The token was not rotated", invalidate: syncData })
    setBusy(false)
    if (r.ok) setMade(r.value)
  }
  return (
    <Dialog open onOpenChange={(o) => !o && !busy && !made && onClose()}>
      <DialogContent className="max-h-[calc(100svh-2rem)] overflow-y-auto sm:max-w-lg" {...holdOpen(!!made)}>
        <DialogHeader>
          <DialogTitle>{made ? `New token for ${app}` : `Rotate the token of ${app}?`}</DialogTitle>
          <DialogDescription>
            {made
              ? "The old token has stopped working."
              : "The current token stops working at once: backups fail until the app has the new one. Its snapshots stay as they are."}
          </DialogDescription>
        </DialogHeader>
        {made ? (
          <TokenView made={made} onDone={onClose} />
        ) : (
          <DialogFooter>
            <Button variant="outline" onClick={onClose} disabled={busy}>
              Cancel
            </Button>
            <Button onClick={() => void rotate()} disabled={busy}>
              {busy && <Spinner data-icon="inline-start" />}
              Rotate token
            </Button>
          </DialogFooter>
        )}
      </DialogContent>
    </Dialog>
  )
}

// undoRetention puts a job's retention back, if it is still saved and
// nothing is given up by it: a snapshot that only the new values keep stays.
function undoRetention(job: SyncJob, saved: { keepDays: number; keepLast: number }) {
  const id = `${job.tenant}/${job.name}`
  return undoIf({
    unchanged: async () => {
      const now = (await syncApi.jobs()).jobs.find((j) => j.tenant === job.tenant && j.name === job.name)
      return now?.keepDays === saved.keepDays && now.keepLast === saved.keepLast
    },
    undo: async () => {
      const ask = await syncApi.setRetention(job.tenant, job.name, { keepDays: job.keepDays, keepLast: job.keepLast })
      if (ask) throw new Error(`The old values would give up ${plural(ask.removes.count, "snapshot")}. Change the retention itself to see which.`)
    },
    success: `Put the retention of ${id} back`,
    error: "The retention was not put back",
    invalidate: syncData,
  })
}

export function RetentionDialog({ job, onClose }: { job: SyncJob; onClose: () => void }) {
  const [days, setDays] = React.useState(String(job.keepDays))
  const [last, setLast] = React.useState(String(job.keepLast))
  const [busy, setBusy] = React.useState(false)
  const [asked, setAsked] = React.useState<RetentionAsk>()
  const [again, setAgain] = React.useState(false)
  const keepDays = wholeNumber(days, 0, 36_500)
  const keepLast = wholeNumber(last, 1, 100_000)
  // save sends the values, with the token once the person has seen what
  // goes. A token that ran out (confirm_stale) asks once more.
  const save = async (token?: string, stale = false): Promise<void> => {
    if (keepDays === undefined || keepLast === undefined) return
    setBusy(true)
    const r = await runAction(
      async () => {
        try {
          return (await syncApi.setRetention(job.tenant, job.name, { keepDays, keepLast }, token)) ?? "saved"
        } catch (e) {
          if (token && errorCode(e) === "confirm_stale") return "stale"
          throw e
        }
      },
      {
        // No Undo once snapshots are given up (a token): they do not come back.
        success: (v) =>
          v !== "saved"
            ? undefined
            : {
                title: `Saved the retention of ${job.tenant}/${job.name}`,
                undo: token ? undefined : { undo: () => void undoRetention(job, { keepDays, keepLast }) },
              },
        error: "The retention was not saved",
        invalidate: syncData,
      }
    )
    setBusy(false)
    if (!r.ok) return setAsked(undefined)
    if (r.value === "stale") return save(undefined, true)
    if (r.value === "saved") return onClose()
    setAgain(stale)
    setAsked(r.value)
  }
  if (asked) return <RetentionConfirm asked={asked} again={again} busy={busy} onBack={() => setAsked(undefined)} onSave={() => void save(asked.confirm)} onClose={onClose} />
  return (
    <Dialog open onOpenChange={(o) => !o && !busy && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <form onSubmit={(e) => {
            e.preventDefault()
            void save()
          }}
          className="contents">
          <DialogHeader>
            <DialogTitle>
              Retention of {job.tenant}/{job.name}
            </DialogTitle>
            <DialogDescription>A snapshot is kept while either rule keeps it. The newest one is always kept.</DialogDescription>
          </DialogHeader>
          <FieldGroup>
            <Field data-invalid={keepDays === undefined}>
              <FieldLabel htmlFor="keep-days">Keep for (days)</FieldLabel>
              <Input id="keep-days" inputMode="numeric" value={days} aria-invalid={keepDays === undefined} onChange={(e) => setDays(e.target.value)} />
              {keepDays === undefined ? <FieldError>A whole number from 0 to 36500.</FieldError> : <FieldDescription>0 keeps none by age.</FieldDescription>}
            </Field>
            <Field data-invalid={keepLast === undefined}>
              <FieldLabel htmlFor="keep-last">Always keep the newest</FieldLabel>
              <Input id="keep-last" inputMode="numeric" value={last} aria-invalid={keepLast === undefined} onChange={(e) => setLast(e.target.value)} />
              {keepLast === undefined ? <FieldError>A whole number from 1 to 100000.</FieldError> : <FieldDescription>However old they are.</FieldDescription>}
            </Field>
          </FieldGroup>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={onClose} disabled={busy}>
              Cancel
            </Button>
            <Button type="submit" disabled={busy || keepDays === undefined || keepLast === undefined}>
              {busy && <Spinner data-icon="inline-start" />}
              Save
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

// RetentionConfirm says which snapshots the new values give up.
function RetentionConfirm({ asked, again, busy, onBack, onSave, onClose }: { asked: RetentionAsk; again: boolean; busy: boolean; onBack: () => void; onSave: () => void; onClose: () => void }) {
  const { count, oldest, newest } = asked.removes
  return (
    <Dialog open onOpenChange={(o) => !o && !busy && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>Give up {plural(count, "snapshot")}?</DialogTitle>
          <DialogDescription>
            The next daily prune removes what the new retention of {asked.job.tenant}/{asked.job.name} no longer keeps. There is no undo.
          </DialogDescription>
        </DialogHeader>
        {again && (
          <Alert>
            <TriangleAlertIcon className="text-status-slow" />
            <AlertTitle>Confirm once more</AlertTitle>
            <AlertDescription>The question ran out, or something changed since you were asked.</AlertDescription>
          </Alert>
        )}
        <dl className="grid grid-cols-[6rem_minmax(0,1fr)] gap-x-4 gap-y-2 text-sm">
          <dt className="text-muted-foreground">Now</dt>
          <dd>{retentionText(asked.job)}</dd>
          <dt className="text-muted-foreground">New</dt>
          <dd>{retentionText(asked)}</dd>
          <dt className="text-muted-foreground">{count === 1 ? "Removes" : "Oldest"}</dt>
          <dd>{dateTime(oldest.committed)}</dd>
          {count > 1 && (
            <>
              <dt className="text-muted-foreground">Newest</dt>
              <dd>{dateTime(newest.committed)}</dd>
            </>
          )}
        </dl>
        <DialogFooter>
          <Button variant="outline" onClick={onBack} disabled={busy}>
            Back
          </Button>
          <Button variant="destructive" onClick={onSave} disabled={busy}>
            {busy && <Spinner data-icon="inline-start" />}
            Save and remove {count === 1 ? "it" : "them"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

// RestoreDialog restores a snapshot, or one folder or file of it, into a
// new folder on this Mac: first where, then what the daemon says it would
// write, then the restore's own page.
export function RestoreDialog({ snapshot, committed, path = "", onClose }: { snapshot: SnapshotRef; committed?: string; path?: string; onClose: () => void }) {
  const [to, setTo] = React.useState(() => restoreFolder(snapshot, committed))
  const [problem, setProblem] = React.useState<{ text: string; exists?: boolean }>()
  const [asked, setAsked] = React.useState<RestoreAsk>()
  const [again, setAgain] = React.useState(false)
  const [busy, setBusy] = React.useState(false)
  const body = { to: to.trim(), ...(path && { path }) }

  const failed = (e: unknown) => {
    setAsked(undefined)
    if (tooMany(e, () => navigate(tasksPath))) return
    const exists = errorCode(e) === "destination_exists"
    setProblem({ text: exists ? "That folder already exists. A restore makes a new one, so nothing is overwritten." : visibleText(errorMessage(e)), exists })
  }
  const ask = async (stale = false) => {
    setBusy(true)
    const r = await runAction(() => syncApi.askRestore(snapshot, body), { error: "Could not restore", quiet: true })
    setBusy(false)
    if (!r.ok) return failed(r.error)
    setAgain(stale)
    setAsked(r.value)
  }
  const restore = async () => {
    if (!asked) return
    setBusy(true)
    const r = await runAction(() => syncApi.restore(snapshot, body, asked.confirm), {
      success: { title: "Restoring", description: visibleText(asked.to) },
      error: "Could not restore",
      invalidate: [syncKeys.tasks, "/v1/activity"],
      quiet: true,
    })
    setBusy(false)
    if (!r.ok) return errorCode(r.error) === "confirm_stale" ? ask(true) : failed(r.error)
    queryCache.set(syncKeys.task(r.value.task.id), r.value)
    onClose()
    navigate(taskPath(r.value.task.id))
  }

  const what = path ? <UntrustedText text={path} className="font-mono text-xs break-all" /> : "Everything in the snapshot"
  return (
    <Dialog open onOpenChange={(o) => !o && !busy && onClose()}>
      <DialogContent className="max-h-[calc(100svh-2rem)] overflow-y-auto sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{asked ? "Restore this?" : `Restore from ${snapshot.app}/${snapshot.job}`}</DialogTitle>
          <DialogDescription>
            {asked ? "Nothing on this Mac is overwritten: ferrybox makes the folder." : `Snapshot ${snapshot.tag}, into a new folder on this Mac.`}
          </DialogDescription>
        </DialogHeader>
        {asked ? (
          <>
            {again && (
              <Alert>
                <TriangleAlertIcon className="text-status-slow" />
                <AlertTitle>Confirm once more</AlertTitle>
                <AlertDescription>The question ran out, or something changed since you were asked.</AlertDescription>
              </Alert>
            )}
            <dl className="grid grid-cols-[6rem_minmax(0,1fr)] gap-x-4 gap-y-2 text-sm">
              <dt className="text-muted-foreground">What</dt>
              <dd className="min-w-0">{what}</dd>
              <dt className="text-muted-foreground">Into</dt>
              <dd className="min-w-0 font-mono text-xs break-all">{visibleText(asked.to)}</dd>
              <dt className="text-muted-foreground">Writes</dt>
              <dd>
                {plural(asked.files, "file")}, {plural(asked.dirs, "folder")}
                {asked.symlinks > 0 && `, ${plural(asked.symlinks, "symlink")}`} · {formatBytes(asked.bytes)}
              </dd>
            </dl>
            {asked.snapshot.damaged && (
              <Alert variant="destructive">
                <TriangleAlertIcon />
                <AlertTitle>This snapshot is damaged</AlertTitle>
                <AlertDescription>Files whose data is damaged are left out; the restore lists them.</AlertDescription>
              </Alert>
            )}
            <DialogFooter>
              <Button variant="outline" onClick={() => setAsked(undefined)} disabled={busy}>
                Back
              </Button>
              <Button onClick={() => void restore()} disabled={busy}>
                {busy && <Spinner data-icon="inline-start" />}
                Restore
              </Button>
            </DialogFooter>
          </>
        ) : (
          <form
            className="contents"
            onSubmit={(e) => {
              e.preventDefault()
              void ask()
            }}
          >
            <FieldGroup>
              <Field>
                <FieldLabel>What</FieldLabel>
                <div className="text-sm">{what}</div>
              </Field>
              <Field data-invalid={!!problem}>
                <FieldLabel htmlFor="restore-to">New folder</FieldLabel>
                <Input
                  id="restore-to"
                  className="font-mono text-xs"
                  autoComplete="off"
                  spellCheck={false}
                  value={to}
                  aria-invalid={!!problem}
                  onChange={(e) => {
                    setTo(e.target.value)
                    setProblem(undefined)
                  }}
                />
                {problem ? (
                  <FieldError>{problem.text}</FieldError>
                ) : (
                  <FieldDescription>It must not exist yet; the folder it goes in must.</FieldDescription>
                )}
                {problem?.exists && (
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    className="w-fit!"
                    onClick={() => {
                      setTo(nextFolder(to.trim()))
                      setProblem(undefined)
                    }}
                  >
                    <span className="truncate">Use {nextFolder(to.trim())}</span>
                  </Button>
                )}
              </Field>
            </FieldGroup>
            <DialogFooter>
              <Button type="button" variant="outline" onClick={onClose} disabled={busy}>
                Cancel
              </Button>
              <Button type="submit" disabled={busy || !to.trim()}>
                {busy && <Spinner data-icon="inline-start" />}
                Continue
              </Button>
            </DialogFooter>
          </form>
        )}
      </DialogContent>
    </Dialog>
  )
}
