import * as React from "react"
import { CalendarClockIcon, CircleXIcon, HistoryIcon, InfoIcon, PauseIcon, PencilIcon, PlayIcon, ShieldQuestionIcon, Trash2Icon, TriangleAlertIcon, XIcon } from "lucide-react"

import { Field, Section } from "@/components/forward-sections"
import { Command, JobFlags, RunBadge, RunLogSection, runTook, RunsTable, SentInFull, useRunActions } from "@/components/pull-bits"
import { CommandDialog, PullJobDialog, ScheduleDialog, watchMs } from "@/components/pull-dialogs"
import { LoadError, NotHere, PageButton, PageTitle, When } from "@/components/sync-bits"
import { RetentionDialog } from "@/components/sync-dialogs"
import { UntrustedText } from "@/components/untrusted-text"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { Skeleton } from "@/components/ui/skeleton"
import { Spinner } from "@/components/ui/spinner"
import { runAction } from "@/lib/actions"
import { plural } from "@/lib/format"
import {
  canPause,
  canResume,
  connectionPath,
  connectionsPath,
  hostName,
  mergeRunLog,
  nextText,
  pullApi,
  pullCommands,
  pullJobPath,
  pullKeys,
  runProblem,
  runsAs,
  runsPath,
  runsPage,
  runTitle,
  scheduleData,
  sizeText,
  sourceKinds,
  sourceWhat,
  spanText,
  timingText,
  trouble,
  tries,
  type PullApp,
  type PullJob,
  type Run,
  type RunLog,
} from "@/lib/pulls"
import { queryCache } from "@/lib/query"
import { Link, navigate, useSearchParam } from "@/lib/router"
import { appPath, errorCode, formatBytes, jobPath, retentionText, snapshotPath, syncKeys, type SyncJob } from "@/lib/sync"
import { useQuery } from "@/lib/use-query"

// SyncRunsPage lists the backups that ferrybox fetched (/sync/runs), newest
// first. With ?app= and ?job= it is that job's page: what it backs up,
// when, and its runs.
export function SyncRunsPage() {
  const app = useSearchParam("app")
  const job = useSearchParam("job")
  const before = useSearchParam("before")
  const page = before && /^\d{1,15}$/.test(before) ? before : undefined
  const q = useQuery<{ runs: Run[] }>(pullKeys.runs({ app, job, before: page }), { pollMs: 15_000 })
  const pulls = useQuery<{ apps: PullApp[] }>(pullKeys.pulls, { pollMs: 30_000 })
  const all = pulls.data?.apps.flatMap((a) => a.jobs.map((j) => `${a.tenant}/${j.job}`)) ?? []
  const one = app && job ? `${app}/${job}` : undefined
  const pulled = pulls.data?.apps.find((a) => a.tenant === app)
  const pulledJob = pulled?.jobs.find((j) => j.job === job)
  const { runs, before: older } = runsPage(q.data?.runs ?? [])
  const pageHref = (b?: string) => {
    const p = new URLSearchParams(Object.entries({ app, job, before: b }).filter((e): e is [string, string] => !!e[1]))
    return p.size ? `${runsPath}?${p}` : runsPath
  }
  const pick = (v: string) => {
    const [a, j] = v.split("/")
    navigate(j ? pullJobPath(a, j) : runsPath)
  }

  const list = (
    <>
      {q.error && <LoadError title="Could not read the runs" error={q.error} />}
      {!q.data ? (
        q.error ? null : <Skeleton className="h-40" />
      ) : runs.length === 0 ? (
        page ? (
          <p className="text-sm text-muted-foreground">No older runs.</p>
        ) : pulledJob ? (
          <p className="text-sm text-muted-foreground">It has never run. Run it now, or give it a schedule.</p>
        ) : (
          <Empty className="border border-dashed">
            <EmptyHeader>
              <EmptyMedia variant="icon">
                <HistoryIcon />
              </EmptyMedia>
              <EmptyTitle>{one ? `No runs of ${one}` : "No runs yet"}</EmptyTitle>
              <EmptyDescription>
                {one ? "Its app sends its backups by itself, or the job was removed." : "A run is one backup that ferrybox fetches from a server. Add a connection to start."}
              </EmptyDescription>
            </EmptyHeader>
            <EmptyContent>
              <Button variant="outline" asChild>
                <Link href={one ? jobPath(app!, job!) : connectionsPath}>{one ? "Its snapshots" : "Connections"}</Link>
              </Button>
            </EmptyContent>
          </Empty>
        )
      ) : (
        <RunsTable runs={runs} showJob={!one} />
      )}
      {(page || older) && (
        <div className="flex justify-end gap-2">
          <PageButton href={page ? pageHref() : undefined}>Newest</PageButton>
          <PageButton href={older && pageHref(older)}>Older</PageButton>
        </div>
      )}
    </>
  )

  if (pulled && pulledJob)
    return (
      <JobPage key={one} app={pulled} job={pulledJob}>
        <Section title="Runs" plain>
          {list}
        </Section>
      </JobPage>
    )
  return (
    <div className="flex flex-col gap-6">
      <PageTitle
        title={one ?? "Runs"}
        summary="Backups that ferrybox fetched from servers. The newest 50 of each job are kept, with their logs."
        actions={
          all.length > 0 && (
            <Select value={one && all.includes(one) ? one : "all"} onValueChange={pick}>
              <SelectTrigger aria-label="Job">
                <SelectValue />
              </SelectTrigger>
              <SelectContent position="popper" className="max-h-72">
                <SelectItem value="all">Every job</SelectItem>
                {all.map((x) => (
                  <SelectItem key={x} value={x}>
                    {x}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          )
        }
      />
      {list}
    </div>
  )
}

// JobPage is a pulled job: its state, what it backs up, when, and
// (children) its runs.
function JobPage({ app, job: j, children }: { app: PullApp; job: PullJob; children: React.ReactNode }) {
  const id = `${app.tenant}/${j.job}`
  const s = j.schedule
  const running = j.lastRun?.state === "running" ? j.lastRun : undefined
  const { busy, start, cancel } = useRunActions()
  const [open, setOpen] = React.useState<"schedule" | "edit" | "remove" | "retention">()
  const [pausing, setPausing] = React.useState(false)
  // Asked more often while a command to remove it is on screen.
  useQuery(pullKeys.pulls, { pollMs: open === "remove" ? watchMs : undefined })
  const stored = useQuery<{ jobs: SyncJob[] }>(syncKeys.jobs).data?.jobs.find((x) => x.tenant === app.tenant && x.name === j.job)
  const pause = async (paused: boolean) => {
    setPausing(true)
    await runAction(() => pullApi.pause(app.tenant, j.job, paused), {
      success: paused ? { title: `Paused ${id}`, description: "It does not run by itself, and gives no late alert." } : `Resumed ${id}`,
      error: `${id} was not ${paused ? "paused" : "resumed"}`,
      invalidate: scheduleData,
    })
    setPausing(false)
  }
  const next = s && nextText(s)
  const { late, failing } = trouble(s)
  const problem = j.lastRun && runProblem(j.lastRun)
  return (
    <div className="flex max-w-5xl flex-col gap-8">
      <PageTitle
        title={id}
        badges={
          <>
            <JobFlags job={j} />
            <SentInFull run={j.lastRun} />
          </>
        }
        summary={s ? `${timingText(s)}${next ? ` · ${next.charAt(0).toLowerCase()}${next.slice(1)}` : ""}` : "No schedule: it runs when you start it."}
        actions={
          <>
            {running ? (
              <Button variant="outline" onClick={() => void cancel(running)} disabled={!!busy}>
                {busy ? <Spinner data-icon="inline-start" /> : <XIcon data-icon="inline-start" />}
                Cancel
              </Button>
            ) : (
              <Button onClick={() => void start(app.tenant, j.job)} disabled={!!busy}>
                {busy ? <Spinner data-icon="inline-start" /> : <PlayIcon data-icon="inline-start" />}
                Run now
              </Button>
            )}
            <Button variant="outline" onClick={() => setOpen("schedule")}>
              <CalendarClockIcon data-icon="inline-start" />
              Schedule
            </Button>
            {s && (canPause(s) || canResume(s)) && (
              <Button variant="outline" onClick={() => void pause(!s.paused)} disabled={pausing}>
                {pausing ? <Spinner data-icon="inline-start" /> : s.paused ? <PlayIcon data-icon="inline-start" /> : <PauseIcon data-icon="inline-start" />}
                {s.paused ? "Resume" : "Pause"}
              </Button>
            )}
            <Button variant="outline" onClick={() => setOpen("edit")}>
              <PencilIcon data-icon="inline-start" />
              Change
            </Button>
            <Button variant="outline" className="text-destructive" onClick={() => setOpen("remove")}>
              <Trash2Icon data-icon="inline-start" />
              Remove
            </Button>
          </>
        }
      />
      {(failing || (problem && !running)) && (
        <Alert variant="destructive">
          <CircleXIcon />
          <AlertTitle>{problem ?? "Its scheduled backups fail"}</AlertTitle>
          <AlertDescription>
            {problem && j.lastRun?.error && <UntrustedText text={j.lastRun.error} className="block break-words" />}
            {failing && s?.failingSince && (
              <span className="block">
                No scheduled backup has worked since <When at={s.failingSince} />.
              </span>
            )}
          </AlertDescription>
        </Alert>
      )}
      {s && late && (
        <Alert>
          <TriangleAlertIcon className="text-status-slow" />
          <AlertTitle>Its backup is late</AlertTitle>
          <AlertDescription>
            {s.lastGood ? (
              <span>
                The last good one was <When at={s.lastGood} />. It should not be older than {spanText(s.alertAfterSeconds)}.
              </span>
            ) : (
              `There is no good one yet, after ${spanText(s.alertAfterSeconds)}.`
            )}
          </AlertDescription>
        </Alert>
      )}

      <Section title="What it backs up">
        <Field label="App">
          <Link href={appPath(app.tenant)} className="underline underline-offset-4">
            {app.tenant}
          </Link>
          , {runsAs(app)}
        </Field>
        <Field label="Connection">
          <Link href={connectionPath(app.connection)} className="underline underline-offset-4">
            {app.connection}
          </Link>{" "}
          ({hostName(app.host)})
        </Field>
        {j.sources.map((x) => (
          <Field key={x.name} label={x.name}>
            {sourceKinds[x.kind] ?? x.kind} <UntrustedText text={sourceWhat(x)} className="font-mono text-xs break-all" />
          </Field>
        ))}
        <Field label="Size limit">{sizeText(j.maxBytes)} of new data a run</Field>
        <Field label="Late alert">{!s || s.alertAfterSeconds === 0 ? "Never" : `After ${spanText(s.alertAfterSeconds)} without a good backup`}</Field>
        {s?.lastGood && (
          <Field label="Last good backup">
            <When at={s.lastGood} />
          </Field>
        )}
        <Field label="Snapshots">
          {stored ? (
            <span className="flex flex-wrap items-center gap-2">
              <Link href={jobPath(app.tenant, j.job)} className="underline underline-offset-4">
                {plural(stored.snapshots, "snapshot")}
              </Link>
              <span className="text-muted-foreground">{retentionText(stored)}</span>
              <Button variant="outline" size="xs" onClick={() => setOpen("retention")}>
                Change retention
              </Button>
            </span>
          ) : (
            "None yet. You can change how long they are kept after the first one."
          )}
        </Field>
      </Section>

      {children}

      {open === "schedule" && <ScheduleDialog app={app.tenant} job={j.job} schedule={s} onClose={() => setOpen(undefined)} />}
      {open === "edit" && <PullJobDialog app={app} old={j} onClose={() => setOpen(undefined)} />}
      {open === "retention" && stored && <RetentionDialog job={stored} onClose={() => setOpen(undefined)} />}
      {open === "remove" && (
        <CommandDialog
          title={`Remove the job ${id}?`}
          description="ferrybox stops backing it up, and forgets its schedule. Its snapshots stay."
          command={pullCommands.removeJob(app.tenant, j.job)}
          onClose={() => setOpen(undefined)}
        />
      )}
    </div>
  )
}

// useRunLog reads a run with its log: all of it first, then only the lines
// after the last one it has, each time a change event or the poll says so.
function useRunLog(id: string) {
  const key = pullKeys.log(id)
  const running = queryCache.state<RunLog>(key).data?.run.state === "running"
  return useQuery<RunLog>(key, {
    fetcher: async () => {
      const old = queryCache.state<RunLog>(key).data
      return mergeRunLog(old, await pullApi.log(id, old?.lines.at(-1)?.id))
    },
    refresher: () => pullApi.log(id),
    pollMs: running ? 3_000 : 60_000,
  })
}

// SyncRunPage (/sync/runs/:id) is one run: how it goes or ended, and its
// log.
export function SyncRunPage({ id }: { id: string }) {
  const q = useRunLog(id)
  const pulls = useQuery<{ apps: PullApp[] }>(pullKeys.pulls)
  const { busy, start, cancel } = useRunActions()

  if (errorCode(q.error) === "not_found")
    return (
      <NotHere icon={HistoryIcon} title="This run is gone" back="All runs" href={runsPath}>
        ferrybox keeps the newest 50 runs of each job. A snapshot it made is kept as long as the job's retention says.
      </NotHere>
    )
  if (!q.data)
    return q.error ? (
      <LoadError title="Could not read the run" error={q.error} />
    ) : (
      <div className="flex flex-col gap-4">
        <Skeleton className="h-10 w-64" />
        <Skeleton className="h-48 w-full" />
      </div>
    )

  const r = q.data.run
  const app = pulls.data?.apps.find((a) => a.tenant === r.tenant)
  const known = !!app?.jobs.some((j) => j.job === r.job)
  const problem = runProblem(r)
  return (
    <div className="flex max-w-5xl flex-col gap-8">
      <PageTitle
        title={runTitle(r)}
        badges={
          <>
            <RunBadge run={r} />
            <SentInFull run={r} />
          </>
        }
        summary={
          <>
            {r.state === "running" ? "Started" : "Ran"} <When at={r.started} />
            {r.trigger === "schedule" ? ", on its schedule" : ", started by you"}
          </>
        }
        actions={
          r.state === "running" ? (
            <Button variant="outline" onClick={() => void cancel(r)} disabled={!!busy}>
              {busy ? <Spinner data-icon="inline-start" /> : <XIcon data-icon="inline-start" />}
              Cancel
            </Button>
          ) : (
            known && (
              <Button variant="outline" onClick={() => void start(r.tenant, r.job)} disabled={!!busy}>
                {busy ? <Spinner data-icon="inline-start" /> : <PlayIcon data-icon="inline-start" />}
                Run again
              </Button>
            )
          )
        }
      />
      {q.error && <LoadError title="This may be out of date" error={q.error} />}
      {r.waiting && (
        <Alert>
          <ShieldQuestionIcon className="text-status-slow" />
          <AlertTitle>ssh is waiting for your answer</AlertTitle>
          <AlertDescription>
            <span>
              Answer on the <Link href="/keys">Keys page</Link>, or in a terminal:
            </span>
            <Command text={pullCommands.prompts()} />
          </AlertDescription>
        </Alert>
      )}
      {problem && (
        <Alert variant="destructive">
          <CircleXIcon />
          <AlertTitle>{problem}</AlertTitle>
          {r.error && (
            <AlertDescription>
              <UntrustedText text={r.error} className="break-words" />
            </AlertDescription>
          )}
        </Alert>
      )}
      {r.mode === "stream" && (
        <Alert>
          <InfoIcon />
          <AlertTitle>Sent in full</AlertTitle>
          <AlertDescription>There is no Node or bun where the app runs, so all of its data crosses the network on every run. Only new data is stored.</AlertDescription>
        </Alert>
      )}

      <Section title="Details">
        <Field label="Job">
          <Link href={pullJobPath(r.tenant, r.job)} className="underline underline-offset-4">
            {r.tenant}/{r.job}
          </Link>
        </Field>
        {app && (
          <Field label="Connection">
            <Link href={connectionPath(app.connection)} className="underline underline-offset-4">
              {app.connection}
            </Link>{" "}
            ({hostName(app.host)})
          </Field>
        )}
        {r.tag && (
          <Field label="Snapshot">
            <Link href={snapshotPath({ app: r.tenant, job: r.job, tag: r.tag })} className="font-mono text-xs underline underline-offset-4">
              {r.tag}
            </Link>
          </Field>
        )}
        {r.attempt > 1 && (
          <Field label="Try">
            {r.attempt} of {tries}
          </Field>
        )}
        <Field label={r.ended ? "Took" : "Running for"}>{runTook(r)}</Field>
        {r.files > 0 && (
          <Field label="Holds">
            {plural(r.files, "file")}, {formatBytes(r.bytes)}
          </Field>
        )}
        <Field label="New data stored">{formatBytes(r.stored)}</Field>
        {r.drained > 0 && <Field label="Also fetched">{plural(r.drained, "snapshot")} that waited in the app's outbox</Field>}
        {r.warnings > 0 && <Field label="Warnings">{plural(r.warnings, "warning")}: see the log</Field>}
      </Section>

      <RunLogSection log={q.data} />
    </div>
  )
}
