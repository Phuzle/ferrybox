import * as React from "react"
import { PlusIcon } from "lucide-react"

import { EmptyPage, Learn, LearnMore } from "@/components/learn"
import { Failed, PageHeader, Reading, ShowRest } from "@/components/page"
import { State } from "@/components/state"
import { When } from "@/components/sync-bits"
import { AddAppDialog } from "@/components/sync-dialogs"
import { Button } from "@/components/ui/button"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { newBackupPath } from "@/lib/drafts"
import { backupApps, backupJobs } from "@/lib/overview"
import { pullKeys, type PullApp, type Schedule } from "@/lib/pulls"
import { Link, rowLink, setSearchParams, useSearchParam } from "@/lib/router"
import { appPath, formatBytes, syncKeys, type SyncApps } from "@/lib/sync"
import { folded } from "@/lib/tone"
import { useQuery } from "@/lib/use-query"
import { useTakesDrafts } from "@/lib/use-takes-drafts"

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
  const drafts = useTakesDrafts()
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
  const none = !!apps.data && list.length === 0
  const [more, setMore] = React.useState(false)
  const { shown, rest } = folded(list, (a) => a.tone === "ok", more)
  return (
    <>
      <PageHeader title="Backups" summary={<>What you back up. An app has jobs, such as its database and its uploads, and each job has its backups. <LearnMore slug="sync/overview" what="apps and backups" /></>} actions={!none && add} />
      {apps.error && <Failed title="Could not read the apps" error={apps.error} />}
      {!apps.data ? (
        apps.error ? null : <Reading what="the list" />
      ) : list.length === 0 ? (
        <EmptyPage
          illustration="apps"
          title="Back up your first app"
          steps={
            drafts
              ? ["Say where the app runs: on one of your hosts, or on this Mac.", "Say what to save, such as its database and its uploads, and how often.", "Approve it once in a terminal. From then on ferrybox fetches it by itself."]
              : ["Add an app. ferrybox shows its token once.", "Give the token to the ferrybox client in your app.", "Its backups arrive here, and each one becomes a snapshot."]
          }
          action={add}
          guide="sync/overview"
        />
      ) : (
        <Table aria-label="Backups">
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
      <Learn page="apps" count={list.length} />
      {adding && <AddAppDialog onClose={() => setAdding(false)} />}
    </>
  )
}
