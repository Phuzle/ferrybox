import * as React from "react"
import { InfoIcon, ListChecksIcon, XIcon } from "lucide-react"

import { Field, Section } from "@/components/forward-sections"
import { LoadError, NotHere, PageTitle, TaskProgress, TaskStateBadge, TaskTable, useTasks, When } from "@/components/sync-bits"
import { UntrustedText } from "@/components/untrusted-text"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty"
import { Skeleton } from "@/components/ui/skeleton"
import { Spinner } from "@/components/ui/spinner"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { copyText, runAction } from "@/lib/actions"
import { activityKeys, elapsed } from "@/lib/activity"
import { plural } from "@/lib/format"
import { queryCache } from "@/lib/query"
import { Link } from "@/lib/router"
import { errorCode, formatBytes, snapshotPath, syncApi, syncKeys, tasksPath, taskTitle, type SyncTask } from "@/lib/sync"
import { visibleText } from "@/lib/untrusted"
import { useQuery } from "@/lib/use-query"

// SyncTasksPage (/sync/tasks) lists the restores and checks that run now or
// ended in the last hour.
export function SyncTasksPage() {
  const q = useTasks()
  const tasks = q.data?.tasks ?? []
  return (
    <div className="flex flex-col gap-6">
      <PageTitle title="Tasks" summary="Restores and snapshot checks: what runs now, and what ended in the last hour. Up to 4 run at a time." />
      {q.error && <LoadError title="Could not read the tasks" error={q.error} />}
      {!q.data ? (
        q.error ? null : <Skeleton className="h-40" />
      ) : tasks.length === 0 ? (
        <Empty className="border border-dashed">
          <EmptyHeader>
            <EmptyMedia variant="icon">
              <ListChecksIcon />
            </EmptyMedia>
            <EmptyTitle>No restores or checks</EmptyTitle>
            <EmptyDescription>Start one from a snapshot's page. It stays here for an hour after it ends, or until ferrybox restarts.</EmptyDescription>
          </EmptyHeader>
        </Empty>
      ) : (
        <TaskTable tasks={tasks} />
      )}
    </div>
  )
}

// SyncTaskPage (/sync/tasks/:id) is one restore or check: how far it is,
// how it ended, and what could not be restored or was damaged.
export function SyncTaskPage({ id }: { id: string }) {
  const key = syncKeys.task(id)
  const running = queryCache.state<{ task: SyncTask }>(key).data?.task.state === "running"
  const q = useQuery<{ task: SyncTask }>(key, { pollMs: running ? 2_000 : 60_000 })
  const [cancelling, setCancelling] = React.useState(false)

  if (errorCode(q.error) === "task_unknown" && q.data?.task.state !== "done")
    return (
      <NotHere icon={ListChecksIcon} title="This task is gone" back="All tasks" href={tasksPath}>
        Restores and checks are remembered for an hour after they end, and not across a restart of ferrybox. What a restore wrote is still in its folder.
      </NotHere>
    )
  if (!q.data)
    return q.error ? (
      <LoadError title="Could not read the task" error={q.error} />
    ) : (
      <div className="flex flex-col gap-4">
        <Skeleton className="h-10 w-64" />
        <Skeleton className="h-48 w-full" />
      </div>
    )

  const t = q.data.task
  const restore = t.kind === "restore"
  const res = t.result
  const problems = res?.problems ?? []
  const cancel = async () => {
    setCancelling(true)
    await runAction(
      async () => {
        queryCache.set(activityKeys.list, await syncApi.cancel(t))
      },
      {
        success: restore ? { title: "Cancelled the restore", description: "What it wrote so far is still in its folder." } : "Cancelled the check",
        error: `The ${restore ? "restore" : "check"} was not cancelled`,
        invalidate: syncKeys.tasks,
      }
    )
    setCancelling(false)
  }

  return (
    <div className="flex max-w-5xl flex-col gap-8">
      <PageTitle
        title={taskTitle(t)}
        badges={<TaskStateBadge state={t.state} />}
        summary={
          <>
            Snapshot{" "}
            <Link href={snapshotPath({ app: t.tenant, job: t.job, tag: t.tag })} className="font-mono text-sm underline underline-offset-4">
              {t.tag}
            </Link>
          </>
        }
        actions={
          t.state === "running" && (
            <Button variant="outline" onClick={() => void cancel()} disabled={cancelling}>
              {cancelling ? <Spinner data-icon="inline-start" /> : <XIcon data-icon="inline-start" />}
              Cancel
            </Button>
          )
        }
      />
      {t.state === "running" && <TaskProgress task={t} />}
      {t.state === "failed" && <LoadError title={restore ? "Not everything was restored" : "The check found a problem"} error={t.error ?? "It failed."} />}
      {restore && (t.state === "cancelled" || t.state === "failed") && t.to && (
        <Alert>
          <InfoIcon />
          <AlertTitle>What it wrote is still there</AlertTitle>
          <AlertDescription>
            <span className="font-mono text-xs break-all">{visibleText(t.to)}</span> may hold part of the backup. Remove the folder yourself if you do not need it.
          </AlertDescription>
        </Alert>
      )}
      {!restore && t.state === "done" && (
        <p className="text-sm text-status-up">Every blob was read back and matches its digest.</p>
      )}
      {!restore && t.state === "failed" && t.problemCount > 0 && (
        <p className="text-sm text-muted-foreground">The snapshot is marked damaged. The next backup sends the damaged data again if the app still has it.</p>
      )}

      <Section title="Details">
        {restore && (
          <Field label="What">{t.path ? <UntrustedText text={t.path} className="font-mono text-xs break-all" /> : "Everything in the snapshot"}</Field>
        )}
        {t.to && (
          <Field label="Into">
            <span className="flex flex-wrap items-center gap-2">
              <span className="font-mono text-xs break-all">{visibleText(t.to)}</span>
              <Button variant="outline" size="xs" onClick={() => void copyText(t.to!, "the folder's path")}>
                Copy path
              </Button>
            </span>
          </Field>
        )}
        <Field label="Started">
          <When at={t.started} />
        </Field>
        {t.ended && (
          <Field label="Ended">
            <When at={t.ended} /> <span className="text-muted-foreground">after {elapsed(Date.parse(t.ended) - Date.parse(t.started))}</span>
          </Field>
        )}
        {t.state !== "running" && (
          <Field label={restore ? "Written" : "Read"}>
            {res
              ? `${plural(res.files, "file")}, ${plural(res.dirs, "folder")}, ${plural(res.symlinks, "symlink")} · ${formatBytes(res.bytes)}`
              : `${formatBytes(t.doneBytes)} of ${formatBytes(t.totalBytes)}`}
          </Field>
        )}
        {!!res?.setids && (
          <Field label="Permissions">
            {plural(res.setids, "file")} had setuid or setgid set: ferrybox left it off.
          </Field>
        )}
      </Section>

      {problems.length > 0 && (
        <Section title={restore ? "Not restored" : "Damaged"} plain>
          <div className="rounded-lg border">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{restore ? "Path" : "Data"}</TableHead>
                  <TableHead>Why</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {problems.map((p, i) => (
                  <TableRow key={i}>
                    <TableCell className="min-w-48 align-top break-all whitespace-normal">
                      {p.path && <UntrustedText text={p.path} />}
                      {p.blob && <span className="block font-mono text-xs text-muted-foreground">{p.blob}</span>}
                    </TableCell>
                    <TableCell className="align-top whitespace-normal">
                      <UntrustedText text={p.reason} />
                      {!!p.skipped && <span className="block text-xs text-muted-foreground">and {plural(p.skipped, "entry", "entries")} under it</span>}
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </div>
          {t.problemCount > problems.length && (
            <p className="text-sm text-muted-foreground">
              Showing {problems.length} of {plural(t.problemCount, "problem")}.
            </p>
          )}
        </Section>
      )}
    </div>
  )
}
