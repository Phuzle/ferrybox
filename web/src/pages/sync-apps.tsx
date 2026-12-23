import * as React from "react"
import { PlusIcon } from "lucide-react"

import { Failed, Nothing, PageHeader, Reading, ShowRest } from "@/components/page"
import { State } from "@/components/state"
import { When } from "@/components/sync-bits"
import { AddAppDialog } from "@/components/sync-dialogs"
import { Button } from "@/components/ui/button"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { routeMissing } from "@/lib/aws-databases"
import { draftKeys, newBackupPath } from "@/lib/drafts"
import { backupApps, backupJobs } from "@/lib/overview"
import { pullKeys, type PullApp, type Schedule } from "@/lib/pulls"
import { Link, rowLink, setSearchParams, useSearchParam } from "@/lib/router"
import { appPath, formatBytes, syncKeys, type SyncApps } from "@/lib/sync"
import { folded } from "@/lib/tone"
import { useQuery } from "@/lib/use-query"

// SyncAppsPage lists the apps that send backups (/sync/apps); a row opens
// the app's page. Adding one shows its token once.
export function SyncAppsPage() {
  // The CLI's changes send no event: a slow poll finds them.
  const apps = useQuery<SyncApps>(syncKeys.apps, { pollMs: 30_000 })
  const [adding, setAdding] = React.useState(false)
  // ?new=app opens the dialog (the command box), then leaves the address.
  const asked = useSearchParam("new")
  const [seen, setSeen] = React.useState<string>()
  if (asked !== seen) {
    setSeen(asked)
    if (asked === "app") setAdding(true)
  }
  React.useEffect(() => {
    if (asked) setSearchParams({ new: undefined }, { replace: true })
  }, [asked])

  // A daemon without drafts cannot set one up from here.
  const drafts = !routeMissing(useQuery<unknown>(draftKeys.list).error)
  const add = (
    <>
      <Button variant={drafts ? "outline" : "default"} onClick={() => setAdding(true)}>
        Add app
      </Button>
      {drafts && (
        <Button asChild>
          <Link href={newBackupPath}>
            <PlusIcon data-icon="inline-start" />
            New backup
          </Link>
        </Button>
      )}
    </>
  )
  // An app shows the state of its worst job; apps with trouble first.
  const pulls = useQuery<{ apps: PullApp[] }>(pullKeys.pulls, { pollMs: 30_000 }).data?.apps
  const schedules = useQuery<{ schedules: Schedule[] }>(pullKeys.schedules, { pollMs: 60_000 }).data?.schedules
  const list = backupApps(apps.data?.tenants ?? [], backupJobs(pulls ?? [], schedules ?? []))
  const [more, setMore] = React.useState(false)
  const { shown, rest } = folded(list, (a) => a.tone === "ok", more)
  return (
    <>
      <PageHeader title="Apps" actions={add} />
      {apps.error && <Failed title="Could not read the apps" error={apps.error} />}
      {!apps.data ? (
        apps.error ? null : <Reading what="the list" />
      ) : list.length === 0 ? (
        <Nothing>{drafts ? "No apps yet. Set up a new backup, or add an app that sends its own." : "No apps yet. Add one: its backups show here."}</Nothing>
      ) : (
        <Table aria-label="Apps">
          <TableHeader>
            <TableRow>
              <TableHead>State</TableHead>
              <TableHead>Name</TableHead>
              <TableHead>Last backup</TableHead>
              <TableHead className="hidden text-right md:table-cell">Jobs</TableHead>
              <TableHead className="hidden text-right md:table-cell">Snapshots</TableHead>
              <TableHead className="hidden text-right sm:table-cell">On disk</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {shown.map(({ app: a, tone, words }) => (
              <TableRow key={a.name} {...rowLink(appPath(a.name))}>
                <TableCell>
                  <State tone={tone}>{words}</State>
                </TableCell>
                <TableCell>
                  <Link href={appPath(a.name)} className="font-medium underline-offset-4 hover:underline">
                    {a.name}
                  </Link>
                </TableCell>
                <TableCell className="text-muted-foreground">{a.lastBackup ? <When at={a.lastBackup} /> : "Never"}</TableCell>
                <TableCell className="hidden text-right tabular-nums md:table-cell">{a.jobs}</TableCell>
                <TableCell className="hidden text-right tabular-nums md:table-cell">{a.snapshots}</TableCell>
                <TableCell className="hidden text-right tabular-nums sm:table-cell">{formatBytes(a.storedBytes)}</TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}
      <ShowRest rest={rest} what="apps that are up to date" onShow={() => setMore(true)} />
      {adding && <AddAppDialog onClose={() => setAdding(false)} />}
    </>
  )
}
