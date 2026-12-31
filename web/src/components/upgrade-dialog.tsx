import * as React from "react"
import {
  ArrowUpCircleIcon,
  CheckIcon,
  ChevronRightIcon,
  CircleIcon,
  ExternalLinkIcon,
  CopyIcon,
  RotateCwIcon,
  TriangleAlertIcon,
} from "lucide-react"

import { toast } from "sonner"

import { Cli } from "@/components/page"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Progress } from "@/components/ui/progress"
import { Spinner } from "@/components/ui/spinner"
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip"
import { copyText, runAction } from "@/lib/actions"
import type { Status } from "@/lib/api"
import { dateTime, formatUptime, fullStop } from "@/lib/format"
import { queryCache } from "@/lib/query"
import {
  badgeShown,
  brewSteps,
  terminalCommand,
  connection,
  downloadPercent,
  downloadText,
  leftText,
  loadedVersion,
  pageIdle,
  releasesURL,
  statusUpdate,
  updateApi,
  updateKeys,
  upgradePhase,
  v,
  versionChanged,
  type UpdateInfo,
  type UpdateProgress,
  type UpdateResponse,
} from "@/lib/update"
import { useQuery } from "@/lib/use-query"

// The upgrade dialog (convention 4): from the header's "Upgrade available"
// button, the command box and Settings. It says what the upgrade does and
// what it interrupts, runs brew through the daemon (POST
// /v1/update/upgrade) and shows how far it is, then waits for the daemon to
// come back as the new version and reloads the page. An install Homebrew
// did not make gets the download steps instead.
export function UpgradeDialog({
  open,
  onOpenChange,
}: {
  open: boolean
  onOpenChange: (open: boolean) => void
}) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-lg">
        {open && <UpgradeBody onClose={() => onOpenChange(false)} />}
      </DialogContent>
    </Dialog>
  )
}

// UpgradeBody is the dialog's content, mounted while it is open (its state
// starts afresh each time).
function UpgradeBody({ onClose }: { onClose: () => void }) {
  const status = useQuery<Status>(updateKeys.status, { pollMs: 2_000 })
  const [started, setStarted] = React.useState(false)
  const job = useQuery<UpdateResponse>(updateKeys.update, { pollMs: 1_000 })
  // While the daemon restarts, the last answers stand (requests fail).
  const update: UpdateInfo | undefined =
    job.data?.update ?? statusUpdate(status.data)
  const phase = upgradePhase(update, job.data?.job, started)
  const running = status.data?.version

  // The daemon answers as another version than the page came with: the
  // restart is done, so load the new dashboard.
  React.useEffect(() => {
    const loaded = loadedVersion()
    if (running && loaded && running !== loaded) window.location.reload()
  }, [running])

  const upgrade = () => {
    setStarted(true)
    return runAction(updateApi.upgrade, {
      success: "Upgrade started",
      error: "Could not start the upgrade",
      invalidate: [updateKeys.update, updateKeys.status],
    }).then((r) => {
      if (r.ok) queryCache.set(updateKeys.update, r.value)
      else setStarted(false)
      return r.ok
    })
  }

  const [stopping, setStopping] = React.useState<"" | "cancel" | "again">("")
  // cancel stops the download; with again, a new one starts once it has
  // ended (brew gets a few seconds to stop).
  const cancel = async (again: boolean) => {
    setStopping(again ? "again" : "cancel")
    setStarted(true)
    const r = await runAction(updateApi.cancel, {
      success: again ? undefined : "Upgrade cancelled",
      error: "Could not cancel the upgrade",
      invalidate: [updateKeys.update, updateKeys.status],
    })
    if (r.ok && again) {
      for (let i = 0; i < 20; i++) {
        const now = await updateApi.get().catch(() => undefined)
        if (now && !now.job?.running) break
        await new Promise((done) => setTimeout(done, 500))
      }
      await upgrade()
    }
    setStopping("")
  }

  const target = update?.latest ?? update?.available_version
  const notes = update?.notes_url ?? releasesURL
  const log = job.data?.job?.log ?? ""

  return (
    <>
      <DialogHeader>
        <DialogTitle>Upgrade ferrybox</DialogTitle>
        <DialogDescription>
          {update ? (
            <>
              {v(update.current)}
              {target && target !== update.current ? <> → {v(target)}</> : null}
              {" · "}
              <a
                href={notes}
                target="_blank"
                rel="noreferrer"
                className="underline underline-offset-4"
              >
                Release notes
              </a>
            </>
          ) : (
            "This is a development build; it does not upgrade itself."
          )}
        </DialogDescription>
      </DialogHeader>

      {update && phase === "manual" && <ManualSteps notes={notes} />}

      {update && phase === "ready" && !update.available && (
        <p className="text-sm text-muted-foreground">
          ferrybox is up to date
          {update.checked_at ? ` (checked ${dateTime(update.checked_at)})` : ""}
          .{update.error ? ` The last check failed: ${update.error}.` : ""}
        </p>
      )}

      {update && phase === "ready" && update.available && (
        <Warnings update={update} />
      )}

      {(phase === "running" || phase === "restarting") && (
        <Steps
          progress={update?.progress}
          restarting={phase === "restarting"}
          version={v(
            update?.available_version ?? job.data?.job?.installed ?? target
          )}
          waitingFor={update?.blocked_by ?? []}
        />
      )}

      {phase === "running" && (
        <Slow
          progress={update?.progress}
          busy={stopping !== ""}
          onAgain={() => void cancel(true)}
        />
      )}

      {phase === "cancelled" && !stopping && (
        <p className="text-sm text-muted-foreground">
          The upgrade was cancelled. Nothing was changed: ferrybox keeps running{" "}
          {v(update?.current)}.
        </p>
      )}

      {log &&
        (phase === "running" ||
          phase === "restarting" ||
          phase === "failed" ||
          phase === "current") && (
          <Output log={log} open={phase === "failed"} />
        )}

      {phase === "failed" && (
        <Alert variant="destructive">
          <TriangleAlertIcon />
          <AlertTitle>The upgrade failed</AlertTitle>
          <AlertDescription>
            <p>
              {fullStop(job.data?.job?.error ?? "")} ferrybox keeps running{" "}
              {v(update?.current)}.
            </p>
            <p>Start again, or run this in a terminal:</p>
            <span className="mt-1 flex items-center gap-2">
              <code className="rounded-md bg-muted px-2 py-1 font-mono text-xs text-foreground">
                {terminalCommand}
              </code>
              <Button
                size="icon"
                variant="ghost"
                className="size-7"
                aria-label="Copy the command"
                onClick={() => void copyText(terminalCommand, "command")}
              >
                <CopyIcon />
              </Button>
            </span>
          </AlertDescription>
        </Alert>
      )}

      {phase === "manual-restart" && (
        <Alert>
          <AlertTitle>{v(update?.available_version)} is installed</AlertTitle>
          <AlertDescription>
            This ferrybox does not run as its background service, so it cannot
            restart itself. Restart it to use the new version:{" "}
            <Cli args="setup" />.
          </AlertDescription>
        </Alert>
      )}

      {update?.restart_error && (
        <Alert variant="destructive">
          <TriangleAlertIcon />
          <AlertTitle>The new version does not start</AlertTitle>
          <AlertDescription>{update.restart_error}</AlertDescription>
        </Alert>
      )}

      {phase === "current" && (
        <p className="text-sm text-muted-foreground">
          Homebrew has no newer ferrybox yet (the tap can lag a release by a few
          minutes). Nothing changed.
        </p>
      )}

      <DialogFooter>
        {phase === "manual" ? (
          <>
            <Button variant="outline" onClick={onClose}>
              Close
            </Button>
            <Button asChild>
              <a href={notes} target="_blank" rel="noreferrer">
                <ExternalLinkIcon data-icon="inline-start" />
                Open the release
              </a>
            </Button>
          </>
        ) : phase === "ready" && update?.available ? (
          <>
            <Button variant="outline" onClick={onClose}>
              Cancel
            </Button>
            <Button onClick={() => void upgrade()} disabled={started}>
              {started ? (
                <Spinner data-icon="inline-start" />
              ) : (
                <ArrowUpCircleIcon data-icon="inline-start" />
              )}
              Upgrade
            </Button>
          </>
        ) : phase === "cancelled" || phase === "failed" ? (
          <>
            <Button variant="outline" onClick={onClose}>
              Close
            </Button>
            <Button onClick={() => void upgrade()} disabled={stopping !== ""}>
              <RotateCwIcon data-icon="inline-start" />
              Start again
            </Button>
          </>
        ) : (
          <>
            {phase === "running" && (
              <Button
                variant="ghost"
                onClick={() => void cancel(false)}
                disabled={!update?.progress?.cancellable || stopping !== ""}
              >
                {stopping === "cancel" && <Spinner data-icon="inline-start" />}
                Cancel upgrade
              </Button>
            )}
            <Button variant="outline" onClick={onClose}>
              {phase === "running" || phase === "restarting" ? "Hide" : "Close"}
            </Button>
          </>
        )}
      </DialogFooter>
    </>
  )
}

// Steps is the upgrade as a list: what is done, what runs now with how far
// it is, and what comes next.
function Steps({
  progress: p,
  restarting,
  version,
  waitingFor,
}: {
  progress: UpdateProgress | undefined
  restarting: boolean
  version: string
  waitingFor: string[]
}) {
  const now = restarting
    ? 3
    : { formula: 0, download: 1, install: 2 }[p?.step ?? "formula"]
  const percent = downloadPercent(p)
  const names = [
    "Find the new version",
    `Download ${version}`,
    "Install",
    "Restart ferrybox",
  ]
  return (
    <ol className="grid gap-3 text-sm" aria-label="Upgrade progress">
      {names.map((name, i) => {
        const state = i < now ? "done" : i === now ? "now" : "next"
        return (
          <li
            key={i}
            aria-current={state === "now" ? "step" : undefined}
            className="grid grid-cols-[1rem_1fr] gap-x-3"
          >
            <span className="flex h-5 items-center">
              {state === "done" ? (
                <CheckIcon className="size-4 text-ok-text" />
              ) : state === "now" ? (
                <Spinner />
              ) : (
                <CircleIcon className="size-4 text-muted-foreground/50" />
              )}
            </span>
            <span className="flex justify-between gap-3">
              <span
                className={
                  state === "now" ? "font-medium" : "text-muted-foreground"
                }
              >
                {name}
                {state === "done" && <span className="sr-only"> (done)</span>}
              </span>
              {state === "now" && !restarting && p && (
                <Elapsed key={p.step} since={p.since} percent={percent} />
              )}
            </span>
            {state === "now" && i === 1 && p && percent === undefined && p.connecting && (
              <span className="col-start-2 mt-1 text-xs text-muted-foreground">
                Connecting to GitHub
              </span>
            )}
            {state === "now" && i === 1 && p?.note && (
              <span className="col-start-2 mt-1 text-xs text-muted-foreground">
                {p.note}
              </span>
            )}
            {state === "now" && i === 1 && percent !== undefined && p && (
              <span className="col-start-2 mt-2 grid gap-1.5">
                <Progress
                  value={percent}
                  aria-label={`Download, ${percent}%`}
                />
                <span className="flex justify-between gap-3 text-xs text-muted-foreground tabular-nums">
                  <span>{downloadText(p)}</span>
                  <span>
                    {connection(p) === "stalled"
                      ? `nothing for ${formatUptime(p.idle_seconds ?? 0)}`
                      : leftText(p)}
                  </span>
                </span>
              </span>
            )}
            {state === "now" && i === 3 && (
              <span className="col-start-2 mt-1 text-xs text-muted-foreground">
                {waitingFor.length > 0
                  ? `As soon as these finish: ${waitingFor.join(", ")}. `
                  : ""}
                This page reloads when the new version answers.
              </span>
            )}
          </li>
        )
      })}
    </ol>
  )
}

// Elapsed is the step's percent, or how long it has run: something that
// moves even when there is nothing to count.
function Elapsed({
  since,
  percent,
}: {
  since: string
  percent: number | undefined
}) {
  const [now, setNow] = React.useState(() => Date.now())
  React.useEffect(() => {
    const id = window.setInterval(() => setNow(Date.now()), 1_000)
    return () => window.clearInterval(id)
  }, [])
  return (
    <span className="text-muted-foreground tabular-nums">
      {percent !== undefined
        ? `${percent}%`
        : formatUptime((now - Date.parse(since)) / 1000)}
    </span>
  )
}

// Slow says why the download takes long, and offers a new start when
// nothing arrives any more.
function Slow({
  progress,
  busy,
  onAgain,
}: {
  progress: UpdateProgress | undefined
  busy: boolean
  onAgain: () => void
}) {
  const state = connection(progress)
  if (state === "stalled")
    return (
      <Alert>
        <TriangleAlertIcon />
        <AlertTitle>The download has stopped moving</AlertTitle>
        <AlertDescription>
          <p>
            This happens when the network or a VPN changes on the way. A new
            start uses the connection you have now.
          </p>
          <Button size="sm" className="mt-1" onClick={onAgain} disabled={busy}>
            {busy ? (
              <Spinner data-icon="inline-start" />
            ) : (
              <RotateCwIcon data-icon="inline-start" />
            )}
            Start again
          </Button>
        </AlertDescription>
      </Alert>
    )
  return (
    <p className="text-sm text-muted-foreground">
      {state === "slow"
        ? "GitHub answers slowly on this connection; a VPN or a company proxy can be the reason. "
        : ""}
      You can close this: the upgrade goes on, and the header shows how far it
      is.
    </p>
  )
}

function Output({ log, open }: { log: string; open: boolean }) {
  return (
    <Collapsible defaultOpen={open} key={String(open)}>
      <CollapsibleTrigger className="group flex items-center gap-1 rounded-sm text-sm text-muted-foreground outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring">
        <ChevronRightIcon className="size-4 transition-transform group-data-[state=open]:rotate-90" />
        Homebrew&apos;s output
      </CollapsibleTrigger>
      <CollapsibleContent>
        <pre className="mt-2 max-h-48 overflow-auto rounded-md bg-muted p-3 font-mono text-xs leading-relaxed whitespace-pre-wrap">
          {log}
        </pre>
      </CollapsibleContent>
    </Collapsible>
  )
}

function Warnings({ update }: { update: UpdateInfo }) {
  const busy = update.blocked_by ?? []
  return (
    <div className="grid gap-3 text-sm">
      <p>This runs, through the daemon:</p>
      <pre className="rounded-md bg-muted p-3 font-mono text-xs">
        {brewSteps.join("\n")}
      </pre>
      <ul className="grid list-disc gap-1.5 pl-5 text-muted-foreground">
        {!update.auto_restart ? (
          <li>
            ferrybox does not run as its background service, so restart it
            yourself afterwards (
            <Cli args="setup" />
            ).
          </li>
        ) : busy.length > 0 ? (
          <li>
            Then ferrybox restarts once these finish:{" "}
            <span className="text-foreground">{busy.join(", ")}</span>.
          </li>
        ) : (
          <li>
            Then ferrybox restarts into the new version, waiting first for
            sign-ins, checks and key installs that are running.
          </li>
        )}
        <li>
          Saved tunnels and forwards go down for a moment and reconnect by
          themselves.
        </li>
        <li>
          macOS may ask again to allow ferrybox&apos;s Keychain items (release
          builds are signed ad hoc): choose Always Allow.
        </li>
      </ul>
    </div>
  )
}

function ManualSteps({ notes }: { notes: string }) {
  return (
    <div className="grid gap-2 text-sm">
      <p>
        This ferrybox was not installed with Homebrew, so it does not upgrade
        itself:
      </p>
      <ol className="grid list-decimal gap-1.5 pl-5 text-muted-foreground">
        <li>
          Download the archive for this computer from{" "}
          <a
            href={notes}
            target="_blank"
            rel="noreferrer"
            className="text-foreground underline underline-offset-4"
          >
            the release
          </a>{" "}
          and check it against <code className="font-mono">checksums.txt</code>.
        </li>
        <li>Replace the ferrybox binary with the new one.</li>
        <li>
          Run <Cli args="setup" /> to restart the background service on it.
        </li>
      </ol>
    </div>
  )
}

// UpgradeButton is the header's "Upgrade available" button, shown while a
// newer release is out or an upgrade runs.
export function UpgradeButton({
  update,
  onOpen,
}: {
  update: UpdateInfo | undefined
  onOpen: () => void
}) {
  if (!badgeShown(update)) return null
  const percent = downloadPercent(update?.progress)
  const label = update?.upgrading
    ? connection(update.progress) === "stalled"
      ? "Upgrade needs a look"
      : `Upgrading…${percent === undefined ? "" : ` ${percent}%`}`
    : `Upgrade available · ${v(update?.latest)}`
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <Button variant="outline" size="sm" onClick={onOpen} aria-label={label}>
          {update?.upgrading ? (
            <Spinner data-icon="inline-start" />
          ) : (
            <ArrowUpCircleIcon data-icon="inline-start" />
          )}
          {/* Words only on a wide bar: at 1200 px they covered the app's name in the crumbs. */}
          <span className="hidden tabular-nums xl:inline">{label}</span>
        </Button>
      </TooltipTrigger>
      <TooltipContent>{label}</TooltipContent>
    </Tooltip>
  )
}

// useReloadOnUpdate reloads the page once the daemon answers as another
// version than the page came with (it was updated, and this tab still runs
// the old dashboard): at once when nothing is open or being typed, else as
// soon as that is so, with a toast to reload meanwhile.
export function useReloadOnUpdate(version: string | undefined) {
  React.useEffect(() => {
    if (!versionChanged(version)) return
    if (pageIdle(document)) {
      window.location.reload()
      return
    }
    toast.info(`ferrybox was updated to ${v(version)}`, {
      id: "ferrybox-updated",
      duration: Infinity,
      description: "Reload to use the new dashboard.",
      action: { label: "Reload", onClick: () => window.location.reload() },
    })
    const id = window.setInterval(() => {
      if (pageIdle(document)) window.location.reload()
    }, 5_000)
    return () => window.clearInterval(id)
  }, [version])
}
