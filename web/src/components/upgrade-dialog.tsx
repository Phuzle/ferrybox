import * as React from "react"
import {
  ArrowUpCircleIcon,
  ExternalLinkIcon,
  TriangleAlertIcon,
} from "lucide-react"

import { toast } from "sonner"

import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Spinner } from "@/components/ui/spinner"
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip"
import { runAction } from "@/lib/actions"
import type { Status } from "@/lib/api"
import { dateTime } from "@/lib/format"
import { queryCache } from "@/lib/query"
import {
  badgeShown,
  brewSteps,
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
  type UpdateResponse,
} from "@/lib/update"
import { useQuery } from "@/lib/use-query"

// The upgrade dialog (convention 4): from the header's "Upgrade available"
// button, the command box and Settings. It says what the upgrade does and
// what it interrupts, runs brew through the daemon (POST
// /v1/update/upgrade) with its output live, then waits for the daemon to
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
    void runAction(updateApi.upgrade, {
      success: "Upgrade started",
      error: "Could not start the upgrade",
      invalidate: [updateKeys.update, updateKeys.status],
    }).then((r) => {
      if (r.ok) queryCache.set(updateKeys.update, r.value)
      else setStarted(false)
    })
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
          {update.checked_at
            ? ` (checked ${dateTime(update.checked_at)})`
            : ""}
          .{update.error ? ` The last check failed: ${update.error}.` : ""}
        </p>
      )}

      {update && phase === "ready" && update.available && (
        <Warnings update={update} />
      )}

      {(phase === "running" || phase === "failed" || (started && log)) && (
        <pre className="max-h-64 overflow-auto rounded-md bg-muted p-3 font-mono text-xs leading-relaxed whitespace-pre-wrap">
          {log || "Starting brew…"}
        </pre>
      )}

      {phase === "failed" && (
        <Alert variant="destructive">
          <TriangleAlertIcon />
          <AlertTitle>The upgrade failed</AlertTitle>
          <AlertDescription>
            {job.data?.job?.error} ferrybox keeps running {v(update?.current)}.
          </AlertDescription>
        </Alert>
      )}

      {phase === "restarting" && (
        <div className="flex items-center gap-2 text-sm">
          <Spinner />
          <span>
            {v(update?.available_version ?? job.data?.job?.installed)} is
            installed. Restarting
            {update?.blocked_by?.length
              ? ` when idle (waiting for: ${update.blocked_by.join(", ")})`
              : "…"}{" "}
            The page reloads when it answers.
          </span>
        </div>
      )}

      {phase === "manual-restart" && (
        <Alert>
          <AlertTitle>{v(update?.available_version)} is installed</AlertTitle>
          <AlertDescription>
            This ferrybox does not run as its background service, so it cannot
            restart itself. Restart it to use the new version:{" "}
            <code className="font-mono">ferrybox setup</code>.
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
            <Button onClick={upgrade} disabled={started}>
              {started ? (
                <Spinner data-icon="inline-start" />
              ) : (
                <ArrowUpCircleIcon data-icon="inline-start" />
              )}
              Upgrade
            </Button>
          </>
        ) : (
          <Button variant="outline" onClick={onClose}>
            {phase === "running" || phase === "restarting" ? "Hide" : "Close"}
          </Button>
        )}
      </DialogFooter>
    </>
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
            <code className="font-mono">ferrybox setup</code>).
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
          Run <code className="font-mono">ferrybox setup</code> to restart the
          background service on it.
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
  const label = update?.upgrading
    ? "Upgrading…"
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
          <span className="hidden sm:inline">{label}</span>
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
