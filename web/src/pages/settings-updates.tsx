import * as React from "react"
import { ArrowUpCircleIcon, RefreshCwIcon } from "lucide-react"

import { UpgradeDialog } from "@/components/upgrade-dialog"
import { Button } from "@/components/ui/button"
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card"
import { runAction } from "@/lib/actions"
import type { Status } from "@/lib/api"
import { timeAgo } from "@/lib/format"
import {
  pendingText,
  releasesURL,
  statusUpdate,
  updateApi,
  updateKeys,
  v,
} from "@/lib/update"
import { useQuery } from "@/lib/use-query"

// UpdatesSettings is Settings' Updates section: the version that runs, the
// latest release, a check now, and the upgrade dialog.
export function UpdatesSettings() {
  const status = useQuery<Status>(updateKeys.status)
  const update = statusUpdate(status.data)
  const [open, setOpen] = React.useState(false)
  const [checking, setChecking] = React.useState(false)

  const check = () => {
    setChecking(true)
    void runAction(updateApi.check, {
      success: (u) =>
        u.error
          ? { title: "Could not check for updates", description: u.error }
          : u.available
            ? `ferrybox ${v(u.latest)} is available`
            : `ferrybox ${v(u.current)} is up to date`,
      error: "Could not check for updates",
      invalidate: [updateKeys.status, updateKeys.update],
    }).finally(() => setChecking(false))
  }

  const rows: [string, React.ReactNode][] = update
    ? [
        ["Running", v(update.current)],
        [
          "Latest release",
          update.latest ? (
            <a
              href={update.notes_url ?? releasesURL}
              target="_blank"
              rel="noreferrer"
              className="underline underline-offset-4"
            >
              {v(update.latest)}
            </a>
          ) : (
            "not checked yet"
          ),
        ],
        [
          "Last checked",
          update.checked_at
            ? timeAgo(update.checked_at)
            : update.error
              ? `failed: ${update.error}`
              : "not yet",
        ],
        [
          "Installed with",
          update.install_method === "brew"
            ? "Homebrew (upgrades itself)"
            : "a download (upgrade by hand)",
        ],
      ]
    : []
  const pending = pendingText(update)

  return (
    <Card>
      <CardHeader>
        <CardTitle>Updates</CardTitle>
        <CardDescription>
          ferrybox checks GitHub for a new release every 6 hours. After brew
          upgrade, it restarts itself into the new version once nothing is
          running.
        </CardDescription>
      </CardHeader>
      <CardContent className="grid gap-4">
        {!status.data ? null : !update ? (
          <p className="text-sm text-muted-foreground">
            This is a development build ({v(status.data.version)}); it does not
            check for or install updates.
          </p>
        ) : (
          <>
            <dl className="grid grid-cols-[max-content_1fr] gap-x-6 gap-y-2 text-sm">
              {rows.map(([k, val]) => (
                <React.Fragment key={k}>
                  <dt className="text-muted-foreground">{k}</dt>
                  <dd>{val}</dd>
                </React.Fragment>
              ))}
            </dl>
            {pending && <p className="text-sm">{pending}</p>}
            <div className="flex flex-wrap gap-2">
              <Button variant="outline" onClick={check} disabled={checking}>
                <RefreshCwIcon
                  data-icon="inline-start"
                  className={checking ? "animate-spin" : undefined}
                />
                Check now
              </Button>
              <Button
                onClick={() => setOpen(true)}
                variant={update.available ? "default" : "outline"}
              >
                <ArrowUpCircleIcon data-icon="inline-start" />
                {update.available
                  ? `Upgrade to ${v(update.latest)}`
                  : "Upgrade…"}
              </Button>
            </div>
          </>
        )}
      </CardContent>
      <UpgradeDialog open={open} onOpenChange={setOpen} />
    </Card>
  )
}
