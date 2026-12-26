// Settings > Updates: which ferrybox this is, whether a newer one is out, a
// check now, and the upgrade dialog (components/upgrade-dialog.tsx). Other
// files use UpdatesSettings (pages/settings.tsx), openUpdates (the command
// box) and checkMessage (tests).

import * as React from "react"
import { CircleArrowUpIcon, ExternalLinkIcon, RefreshCwIcon } from "lucide-react"

import { useNow } from "@/components/aws-bits"
import { Facts, Failed, Nothing, Reading, Section } from "@/components/page"
import { State } from "@/components/state"
import { UpgradeDialog } from "@/components/upgrade-dialog"
import { Button } from "@/components/ui/button"
import { runAction } from "@/lib/actions"
import { request, type Status, type UpdateInfo } from "@/lib/api"
import { sentence, timeAgo, versionLabel } from "@/lib/format"
import { queryCache } from "@/lib/query"
import { navigate } from "@/lib/router"
import { pendingText } from "@/lib/update"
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

export function UpdatesSettings({ status, onUpgrade }: { status: Query<Status>; onUpgrade?: () => void }) {
  const st = status.data
  const u = st?.update
  const [checking, setChecking] = React.useState(false)
  const [dialog, setDialog] = React.useState(false)
  const upgrade = onUpgrade ?? (() => setDialog(true))
  const pending = pendingText(u)
  const now = useNow()

  const check = () => {
    setChecking(true)
    void checkForUpdates().finally(() => setChecking(false))
  }

  return (
    <Section
      title="Updates"
      note="ferrybox looks for a new release every 6 hours."
      plain
      actions={
        <>
          <Button variant="outline" onClick={check} disabled={!u || checking}>
            <RefreshCwIcon data-icon="inline-start" className={checking ? "animate-spin" : undefined} />
            Check now
          </Button>
          {u && (u.available || u.upgrading || u.available_version) && (
            <Button onClick={upgrade}>
              <CircleArrowUpIcon data-icon="inline-start" />
              {u.available && !u.upgrading ? "Upgrade…" : "Show the upgrade"}
            </Button>
          )}
        </>
      }
    >
      {!st ? (
        <Reading what="the version" />
      ) : (
        <div className="flex flex-col gap-6">
          {u?.error && <Failed title="The last check did not work" error={new Error(u.error)} />}
          {u?.restart_error && <Failed title="The new version does not start" error={new Error(u.restart_error)} />}
          {u && pending && (
            <p>
              <State tone="warn">{u.available_version ? `${versionLabel(u.available_version)} is installed` : "Upgrading"}</State>
              <span className="mt-1 block text-muted-foreground">
                {pending}. The daemon still runs {versionLabel(st.version)} until it restarts.
              </span>
            </p>
          )}
          {u?.blocked_by && u.blocked_by.length > 0 && (
            <div>
              <p>The restart waits for:</p>
              <ul className="list-disc pl-5 text-muted-foreground">
                {u.blocked_by.map((b) => (
                  <li key={b}>{sentence(b)}</li>
                ))}
              </ul>
            </div>
          )}
          <Facts
            items={[
              ["This version", versionLabel(st.version)],
              [
                "Latest version",
                <span key="l">
                  {u?.latest ? versionLabel(u.latest) : "Not known"}
                  {u?.notes_url && (
                    <a href={u.notes_url} target="_blank" rel="noreferrer" className="ml-3 inline-flex items-center gap-1 underline underline-offset-4">
                      Release notes
                      <ExternalLinkIcon className="size-3" aria-hidden="true" />
                    </a>
                  )}
                </span>,
              ],
              ["Installed with", !u ? "Not known" : u.install_method === "brew" ? "Homebrew" : "A download: upgrade by hand"],
              ["Last checked", !u ? "Never" : u.checked_at ? timeAgo(u.checked_at, now) : "Not yet"],
            ]}
          />
          {!u && <Nothing>This daemon does not check for updates. Upgrade it the way you installed it.</Nothing>}
        </div>
      )}
      {!onUpgrade && <UpgradeDialog open={dialog} onOpenChange={setDialog} />}
    </Section>
  )
}
