import * as React from "react"
import { InfoIcon, XIcon } from "lucide-react"

import { EmptyPage, Learn, LearnMore } from "@/components/learn"
import { Failed, Field, PageHeader, Reading, Section } from "@/components/page"
import { NotHere, TaskProgress, TaskStateBadge, TaskTable, useTasks, When } from "@/components/sync-bits"
import { UntrustedText } from "@/components/untrusted-text"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { copyText, runAction } from "@/lib/actions"
import { activityKeys, elapsed } from "@/lib/activity"
import { plural } from "@/lib/format"
import { queryCache } from "@/lib/query"
import { loadSteps } from "@/lib/restore"
import { Link } from "@/lib/router"
import { type FileList, type SnapshotDetail, type SnapshotRef, type SyncApps, type SyncTask, appsPath, errorCode, formatBytes, snapshotPath, snapshotsPath, syncApi, syncKeys, taskTitle, tasksPath } from "@/lib/sync"
import { visibleText } from "@/lib/untrusted"
import { useQuery } from "@/lib/use-query"
import { CopyButton } from "@/pages/aws-databases"

// SyncTasksPage (/sync/tasks) lists the restores and checks that run now or
// ended in the last hour.
export function SyncTasksPage() {
  const q = useTasks()
  const tasks = q.data?.tasks ?? []
  // Without a snapshot there is nothing to restore or check yet.
  const apps = useQuery<SyncApps>(syncKeys.apps).data?.tenants
  const nothingSaved = apps?.every((a) => a.snapshots === 0)
  return (
    <>
      <PageHeader title="Restores and checks" summary={<>What you started from a snapshot: now, and in the last hour. <LearnMore slug="sync/restore" anchor="restores-and-checks" what="restores and checks" /></>} />
      {q.error && <Failed title="Could not read the restores and checks" error={q.error} />}
      {!q.data ? (
        q.error ? null : <Reading what="the list" />
      ) : tasks.length === 0 ? (
        <EmptyPage
          illustration="tasks"
          title="Nothing is being restored or checked"
          text="A restore gets files back from a snapshot. A check reads one and looks for damage. Both can take a while, so you follow them here."
          steps={[
            nothingSaved ? "Make a first backup. Each one becomes a snapshot." : "Open a snapshot, and choose Restore to get its files back or Verify to check it.",
            nothingSaved ? "Open its snapshot, and choose Restore or Verify." : "It shows here with its progress. You can leave: it goes on without you.",
            <>
              When it is done, its page says where the files are. After an hour you find it in the{" "}
              <Link href="/timeline" className="underline decoration-muted-foreground/40 underline-offset-4 hover:decoration-current">
                Timeline
              </Link>
              .
            </>,
          ]}
          action={
            <Button asChild>
              <Link href={nothingSaved ? appsPath : snapshotsPath}>{nothingSaved ? "Open Backups" : "Open Snapshots"}</Link>
            </Button>
          }
          guide={{ slug: "sync/restore", anchor: "restores-and-checks" }}
        />
      ) : (
        <TaskTable tasks={tasks} />
      )}
      <Learn page="tasks" count={tasks.length} />
    </>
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
      <NotHere title="This restore or check is gone" back="All restores and checks" href={tasksPath}>
        Restores and checks are remembered for an hour after they end, and not across a restart of ferrybox. What a restore wrote is still in its folder.
      </NotHere>
    )
  if (!q.data)
    return q.error ? (
      <Failed title="Could not read this restore or check" error={q.error} />
    ) : <Reading what="it" />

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
    <>
      <PageHeader
        title={taskTitle(t)}
        summary={<TaskStateBadge state={t.state} />}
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
      {t.state === "failed" && <Failed title={restore ? "Not everything was restored" : "The check found a problem"} error={t.error ?? "It failed."} />}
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
        <p className="text-muted-foreground">All of it was read back, and nothing is damaged.</p>
      )}
      {!restore && t.state === "failed" && t.problemCount > 0 && (
        <p className="text-sm text-muted-foreground">The snapshot is marked damaged. The next backup sends the damaged data again if the app still has it.</p>
      )}

      {restore && t.state === "done" && t.to && <LoadDatabases task={t} to={t.to} />}

      <Section title="Details">
        <Field label="Snapshot">
          <Link href={snapshotPath({ app: t.tenant, job: t.job, tag: t.tag })} className="underline underline-offset-4">
            {t.tenant}/{t.job} <span className="font-mono text-xs">{t.tag}</span>
          </Link>
        </Field>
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
          {t.problemCount > problems.length && (
            <p className="text-sm text-muted-foreground">
              Showing {problems.length} of {plural(t.problemCount, "problem")}.
            </p>
          )}
        </Section>
      )}

      {problems.length === 0 && <Learn page="task" count={1} />}
    </>
  )
}

// LoadDatabases says how to look at the databases a restore brought back.
function LoadDatabases({ task: t, to }: { task: SyncTask; to: string }) {
  const r = { app: t.tenant, job: t.job, tag: t.tag }
  const sources = useQuery<SnapshotDetail>(syncKeys.snapshot(r)).data?.sources ?? []
  const here = sources.filter((s) => s.kind !== "folder" && (!t.path || t.path === s.name || t.path.startsWith(`${s.name}/`)))
  // A part is restored under its own name, without the folders above it.
  const cut = t.path ? t.path.lastIndexOf("/") + 1 : 0
  return here.map((s) => <LoadDatabase key={s.name} r={r} source={s} only={t.path} cut={cut} to={to} />)
}

function LoadDatabase({ r, source, only, cut, to }: { r: SnapshotRef; source: { name: string; kind: string }; only?: string; cut: number; to: string }) {
  const files = useQuery<FileList>(syncKeys.files(r, source.name)).data?.entries.filter((e) => e.type === "file") ?? []
  const file = files.length === 1 && (cut === 0 || files[0].path === only) ? files[0].path.slice(cut) : undefined
  const steps = file ? loadSteps(source.kind, to, file) : []
  if (steps.length === 0) return null
  return (
    <Section title={`Look at the database ${source.name}`} note={source.kind === "sqlite" ? undefined : "This loads it into a new, empty database on this Mac"} plain>
      <div className="border-t">
        {steps.map((c) => (
          <div key={c} className="flex items-center gap-2 border-b py-2">
            <code className="min-w-0 flex-1 font-mono text-xs wrap-anywhere">{c}</code>
            <CopyButton text={c} label={`Copy ${c}`} what="the command" />
          </div>
        ))}
      </div>
    </Section>
  )
}
