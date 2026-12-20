// Settings > Updates: which ferrybox this is, whether a newer one is out,
// and a check now.
//
// TODO(upgrade-dialog): the upgrade work replaces this file's body. Keep
// its exports, which other files use:
//   - UpdatesSettings({ status, onUpgrade }): the tab (pages/settings.tsx);
//   - openUpdates(): the command box's "Check for updates" (App.tsx).
// The "Upgrade…" button calls onUpgrade; until components/upgrade-dialog.tsx
// lands, nothing passes one and the button opens UpgradePlaceholder, which
// only shows the CLI command. Pass onUpgrade from pages/settings.tsx (see
// its TODO) and delete UpgradePlaceholder then.

import * as React from "react"
import { CircleAlertIcon, CircleArrowUpIcon, ExternalLinkIcon, InfoIcon, RefreshCwIcon } from "lucide-react"

import { Field, useNow } from "@/components/aws-bits"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card"
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Skeleton } from "@/components/ui/skeleton"
import { runAction } from "@/lib/actions"
import { request, type Status, type UpdateInfo } from "@/lib/api"
import { sentence, timeAgo, versionLabel } from "@/lib/format"
import { queryCache } from "@/lib/query"
import { navigate } from "@/lib/router"
import type { Query } from "@/lib/use-query"

const statusKey = "/v1/status"

// updatesPath is this tab's address (lib/nav settingsTabs).
const updatesPath = "/settings/updates"

// checkMessage is the toast after a check.
export function checkMessage(u: UpdateInfo): string {
  if (u.available && u.latest) return `${versionLabel(u.latest)} is available`
  return "ferrybox is up to date"
}

// checkForUpdates asks the daemon to look for a newer ferrybox now, with a
// toast, and keeps the answer in the status the dashboard already has. A
// check that ran but failed (its error) is a failure toast.
export function checkForUpdates() {
  return runAction(
    async () => {
      const u = await request<UpdateInfo>("POST", "/v1/update/check")
      if (queryCache.state<Status>(statusKey).data) {
        queryCache.set<Status>(statusKey, (old) => ({ ...(old as Status), update: u }))
      } else {
        queryCache.invalidate(statusKey)
      }
      if (u.error) throw new Error(u.error)
      return u
    },
    {
      loading: "Checking for updates…",
      success: checkMessage,
      error: "Could not check for updates",
    }
  )
}

// openUpdates is the command box's "Check for updates": this tab, and a
// check when the daemon has the update check.
export function openUpdates() {
  navigate(updatesPath)
  if (queryCache.state<Status>(statusKey).data?.update) void checkForUpdates()
}

function UpgradePlaceholder({
  open,
  onOpenChange,
  update,
}: {
  open: boolean
  onOpenChange: (open: boolean) => void
  update: UpdateInfo
}) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>Upgrade to {update.latest ? versionLabel(update.latest) : "the latest version"}</DialogTitle>
          <DialogDescription>Upgrading from the dashboard is coming. Until then, run this in a terminal.</DialogDescription>
        </DialogHeader>
        <code className="rounded-md bg-muted px-3 py-2 font-mono text-sm">
          {update.install_method === "brew" ? "brew upgrade ferrybox" : "ferrybox upgrade"}
        </code>
        <DialogFooter>
          <DialogClose asChild>
            <Button variant="outline">Close</Button>
          </DialogClose>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

export function UpdatesSettings({ status, onUpgrade }: { status: Query<Status>; onUpgrade?: () => void }) {
  const st = status.data
  const u = st?.update
  const [checking, setChecking] = React.useState(false)
  const [placeholder, setPlaceholder] = React.useState(false)
  const now = useNow()

  const check = () => {
    setChecking(true)
    void checkForUpdates().finally(() => setChecking(false))
  }

  return (
    <Card>
      <CardHeader>
        <CardTitle>Updates</CardTitle>
        <CardDescription>ferrybox looks for a new release now and then. Check now, and upgrade when one is out.</CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-4">
        {st && !u && (
          <Alert>
            <InfoIcon />
            <AlertTitle>This daemon does not check for updates</AlertTitle>
            <AlertDescription>
              A development build, or a ferrybox older than the update check. Upgrade it the way you installed it.
            </AlertDescription>
          </Alert>
        )}
        {u?.error && (
          <Alert variant="destructive">
            <CircleAlertIcon />
            <AlertTitle>The last check did not work</AlertTitle>
            <AlertDescription>{sentence(u.error)}</AlertDescription>
          </Alert>
        )}
        {u?.pending_restart && (
          <Alert>
            <CircleArrowUpIcon />
            <AlertTitle>Upgraded: restart to finish</AlertTitle>
            <AlertDescription>The daemon still runs {versionLabel(st?.version ?? u.current)} until it restarts.</AlertDescription>
          </Alert>
        )}
        <dl className="grid grid-cols-[8rem_minmax(0,1fr)] items-center gap-x-6 gap-y-3 text-sm">
          <Field label="Current version">
            {st ? <Badge variant="secondary">{versionLabel(st.version)}</Badge> : <Skeleton className="h-5 w-16" />}
          </Field>
          <Field label="Latest version">
            {!st ? (
              <Skeleton className="h-5 w-16" />
            ) : (
              <span className="flex flex-wrap items-center gap-2">
                <Badge variant={u?.available ? "default" : "outline"}>{u?.latest ? versionLabel(u.latest) : "Unknown"}</Badge>
                {u?.available && <span className="text-muted-foreground">Update available</span>}
                {u?.notes_url && (
                  <a href={u.notes_url} target="_blank" rel="noreferrer" className="inline-flex items-center gap-1 underline underline-offset-4">
                    Release notes
                    <ExternalLinkIcon className="size-3" aria-hidden="true" />
                  </a>
                )}
              </span>
            )}
          </Field>
          <Field label="Last checked">
            {!st ? (
              <Skeleton className="h-4 w-24" />
            ) : (
              <span className="text-muted-foreground">
                {!u ? "Not checked by this daemon" : u.checked_at ? timeAgo(u.checked_at, now) : "Not yet"}
              </span>
            )}
          </Field>
        </dl>
        {u?.blocked_by && u.blocked_by.length > 0 && (
          <Alert>
            <CircleAlertIcon />
            <AlertTitle>Upgrading now would stop background work</AlertTitle>
            <AlertDescription>
              <ul className="list-disc pl-4">
                {u.blocked_by.map((b) => (
                  <li key={b}>{sentence(b)}</li>
                ))}
              </ul>
            </AlertDescription>
          </Alert>
        )}
        <div className="flex flex-wrap gap-2">
          <Button variant="outline" onClick={check} disabled={!u || checking}>
            <RefreshCwIcon data-icon="inline-start" className={checking ? "animate-spin" : undefined} />
            Check for updates
          </Button>
          {u?.available && (
            <Button onClick={() => (onUpgrade ? onUpgrade() : setPlaceholder(true))}>
              <CircleArrowUpIcon data-icon="inline-start" />
              Upgrade…
            </Button>
          )}
        </div>
      </CardContent>
      {u && !onUpgrade && <UpgradePlaceholder open={placeholder} onOpenChange={setPlaceholder} update={u} />}
    </Card>
  )
}
