import * as React from "react"
import { ArchiveIcon, BoxesIcon, CalendarClockIcon, ChevronRightIcon, ChevronsLeftIcon } from "lucide-react"

import { Failed, PageHeader } from "@/components/page"
import { NotHere, PageButton, When } from "@/components/sync-bits"
import { RetentionDialog } from "@/components/sync-dialogs"
import { SyncJobsTable } from "@/components/sync-jobs"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty"
import { Skeleton } from "@/components/ui/skeleton"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { withSearch } from "@/lib/paths"
import { Link, navigate, rowLink, useSearchParam } from "@/lib/router"
import {
  appPath,
  appsPath,
  dateTime,
  errorCode,
  formatBytes,
  jobPath,
  retentionText,
  snapshotPath,
  snapshotsPath,
  syncKeys,
  type SnapshotList,
  type SyncJob,
} from "@/lib/sync"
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
    <div className="flex flex-col gap-6">
      <PageHeader
        title="Snapshots"
        summary="Pick a backup job to see its snapshots: browse, compare, check, download and restore them."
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
        q.error ? null : <Skeleton className="h-40" />
      ) : jobs.length === 0 ? (
        <Empty className="border border-dashed">
          <EmptyHeader>
            <EmptyMedia variant="icon">
              <ArchiveIcon />
            </EmptyMedia>
            <EmptyTitle>{app ? `${app} has no backup jobs yet` : "No backups yet"}</EmptyTitle>
            <EmptyDescription>A job appears here with an app's first backup.</EmptyDescription>
          </EmptyHeader>
          <EmptyContent>
            <Button variant="outline" asChild>
              <Link href={app ? appPath(app) : appsPath}>
                <BoxesIcon data-icon="inline-start" />
                {app ? `Open ${app}` : "Open apps"}
              </Link>
            </Button>
          </EmptyContent>
        </Empty>
      ) : (
        <SyncJobsTable jobs={jobs} showApp onRetention={setRetention} />
      )}
      {retention && <RetentionDialog job={retention} onClose={() => setRetention(undefined)} />}
    </div>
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
      <NotHere icon={ArchiveIcon} title={`No job ${app}/${job}`} back="All backup jobs" href={snapshotsPath}>
        ferrybox has no such job. It may have been removed with its app.
      </NotHere>
    )
  const rows = list.data?.snapshots
  return (
    <div className="flex flex-col gap-6">
      <PageHeader
        title={job}
        summary={
          <>
            Snapshots of <Link href={appPath(app)} className="underline underline-offset-4">{app}</Link>
            {info && ` · ${retentionText(info)}`}
          </>
        }
        actions={
          <>
            <Button variant="outline" asChild>
              <Link href={snapshotsPath}>All jobs</Link>
            </Button>
            <Button variant="outline" disabled={!info} onClick={() => setRetention(true)}>
              <CalendarClockIcon data-icon="inline-start" />
              Retention
            </Button>
          </>
        }
      />
      {list.error && !lost && <Failed title="Could not read the snapshots" error={list.error} />}
      {!rows ? (
        list.error && !lost ? null : <Skeleton className="h-40" />
      ) : rows.length === 0 ? (
        <Empty className="border border-dashed">
          <EmptyHeader>
            <EmptyMedia variant="icon">
              <ArchiveIcon />
            </EmptyMedia>
            <EmptyTitle>No snapshots yet</EmptyTitle>
            <EmptyDescription>The job is known, but no backup of it has been completed.</EmptyDescription>
          </EmptyHeader>
        </Empty>
      ) : (
        <>
          <div className="min-w-0">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>Taken</TableHead>
                  <TableHead className="hidden md:table-cell">Snapshot</TableHead>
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
                          {!after && i === 0 && <Badge variant="secondary">newest</Badge>}
                        </span>
                        <span className="text-xs font-normal text-muted-foreground">
                          <When at={s.committed} />
                        </span>
                      </TableCell>
                      <TableCell className="hidden font-mono text-xs text-muted-foreground md:table-cell">{s.tag}</TableCell>
                      <TableCell>
                        {s.damaged ? (
                          <Badge variant="destructive">Damaged</Badge>
                        ) : (
                          <Badge variant="outline" className="text-status-up">
                            Complete
                          </Badge>
                        )}
                      </TableCell>
                      <TableCell className="hidden text-right tabular-nums sm:table-cell">{s.files.toLocaleString("en-US")}</TableCell>
                      <TableCell className="text-right tabular-nums">{formatBytes(s.bytes)}</TableCell>
                    </TableRow>
                  )
                })}
              </TableBody>
            </Table>
          </div>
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
    </div>
  )
}
