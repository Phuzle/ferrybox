import * as React from "react"
import { CalendarClockIcon, ChevronRightIcon, ChevronsLeftIcon } from "lucide-react"

import { EmptyPage, Learn, LearnMore } from "@/components/learn"
import { Failed, Nothing, PageHeader, Reading } from "@/components/page"
import { State } from "@/components/state"
import { NotHere, PageButton, When } from "@/components/sync-bits"
import { RetentionDialog } from "@/components/sync-dialogs"
import { SyncJobsTable } from "@/components/sync-jobs"
import { Button } from "@/components/ui/button"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { dateTime } from "@/lib/format"
import { withSearch } from "@/lib/paths"
import { Link, navigate, rowLink, useSearchParam } from "@/lib/router"
import { appsPath, errorCode, formatBytes, jobPath, retentionText, snapshotPath, snapshotsPath, syncKeys, type SnapshotList, type SyncJob } from "@/lib/sync"
import { useQuery } from "@/lib/use-query"

// SyncSnapshotsPage (/sync/snapshots) lists every backup job, or with
// ?app=&job= that job's snapshots, newest first.
export function SyncSnapshotsPage() {
  const app = useSearchParam("app")
  const job = useSearchParam("job")
  return app && job ? <JobSnapshots key={`${app}/${job}`} app={app} job={job} /> : <JobsList app={app} />
}

function useJobs() {
  return useQuery<{ jobs: SyncJob[] }>(syncKeys.jobs, { pollMs: 30_000 })
}

function JobsList({ app }: { app?: string }) {
  const q = useJobs()
  const [retention, setRetention] = React.useState<SyncJob>()
  const jobs = (q.data?.jobs ?? []).filter((j) => !app || j.tenant === app)
  return (
    <>
      <PageHeader
        title="Snapshots"
        summary={<>Every backup that you can go back to, by job. <LearnMore slug="sync/restore" what="restoring a snapshot" /></>}
        actions={
          app && (
            <Button variant="outline" asChild>
              <Link href={snapshotsPath}>Show every app</Link>
            </Button>
          )
        }
      />
      {q.error && <Failed title="Could not read the backup jobs" error={q.error} />}
      {!q.data ? (
        q.error ? null : <Reading what="the list" />
      ) : jobs.length === 0 ? (
        app ? (
          <Nothing>{app} has no backup yet</Nothing>
        ) : (
          <EmptyPage
            illustration="snapshots"
            title="Nothing to go back to yet"
            text="A snapshot is your data as it was at one moment."
            steps={["Every backup that works adds one here.", "Open it to look at its files, take one back, or see what changed.", "Old ones go by themselves. Each job says how long to keep them."]}
            action={
              <Button asChild>
                <Link href={appsPath}>Open Backups</Link>
              </Button>
            }
            guide="sync/restore"
          />
        )
      ) : (
        <SyncJobsTable jobs={jobs} showApp onRetention={setRetention} />
      )}
      <Learn page="snapshots" count={jobs.length} />
      {retention && <RetentionDialog job={retention} onClose={() => setRetention(undefined)} />}
    </>
  )
}

function JobSnapshots({ app, job }: { app: string; job: string }) {
  const after = useSearchParam("after")
  const list = useQuery<SnapshotList>(syncKeys.snapshots(app, job, after), { pollMs: 60_000 })
  const jobs = useJobs()
  const [retention, setRetention] = React.useState(false)
  const info = jobs.data?.jobs.find((j) => j.tenant === app && j.name === job)
  const code = errorCode(list.error)
  // The page started after a snapshot that is gone now (pruned): go to the
  // first page.
  const lost = !!after && code === "snapshot_unknown"
  React.useEffect(() => {
    if (lost) navigate(jobPath(app, job), { replace: true })
  }, [lost, app, job])

  if (code === "tenant_unknown" || code === "job_unknown" || code === "name_invalid")
    return (
      <NotHere title={`No job ${app}/${job}`} back="All backup jobs" href={snapshotsPath}>
        ferrybox has no such job. It may have been removed with its app.
      </NotHere>
    )
  const rows = list.data?.snapshots
  return (
    <>
      <PageHeader
        title={`${app}/${job}`}
        summary={info && retentionText(info)}
        actions={
          <>
            <Button variant="outline" disabled={!info} onClick={() => setRetention(true)}>
              <CalendarClockIcon data-icon="inline-start" />
              Retention
            </Button>
          </>
        }
      />
      {list.error && !lost && <Failed title="Could not read the snapshots" error={list.error} />}
      {!rows ? (
        list.error && !lost ? null : <Reading what="the list" />
      ) : rows.length === 0 ? (
        <Nothing>No snapshots yet: no backup of it was completed</Nothing>
      ) : (
        <>
          <Table aria-label="Snapshots">
            <TableHeader>
              <TableRow>
                <TableHead>Taken</TableHead>
                <TableHead className="hidden md:table-cell">Age</TableHead>
                <TableHead>State</TableHead>
                <TableHead className="hidden text-right sm:table-cell">Files</TableHead>
                <TableHead className="text-right">Size</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {rows.map((s, i) => {
                const href = snapshotPath({ app, job, tag: s.tag })
                return (
                  <TableRow key={s.tag} {...rowLink(href)}>
                    <TableCell className="font-medium">
                      <span className="flex items-center gap-2">
                        <Link href={href} className="hover:underline">
                          {dateTime(s.committed)}
                        </Link>
                        {!after && i === 0 && <span className="text-xs font-normal text-muted-foreground">Newest</span>}
                      </span>
                    </TableCell>
                    <TableCell className="hidden text-muted-foreground md:table-cell" title={s.tag}>
                        <When at={s.committed} />
                      </TableCell>
                    <TableCell>
                      <State tone={s.damaged ? "bad" : "ok"}>{s.damaged ? "Damaged" : "Good"}</State>
                    </TableCell>
                    <TableCell className="hidden text-right tabular-nums sm:table-cell">{s.files.toLocaleString("en-US")}</TableCell>
                    <TableCell className="text-right tabular-nums">{formatBytes(s.bytes)}</TableCell>
                  </TableRow>
                )
              })}
            </TableBody>
          </Table>
          {(after || list.data?.next) && (
            <div className="flex justify-end gap-2">
              <PageButton href={after ? jobPath(app, job) : undefined}>
                <ChevronsLeftIcon data-icon="inline-start" />
                Newest
              </PageButton>
              <PageButton href={list.data?.next ? withSearch(snapshotsPath, { app, job, after: list.data.next }) : undefined}>
                Older
                <ChevronRightIcon data-icon="inline-end" />
              </PageButton>
            </div>
          )}
        </>
      )}
      {retention && info && <RetentionDialog job={info} onClose={() => setRetention(false)} />}
    </>
  )
}
