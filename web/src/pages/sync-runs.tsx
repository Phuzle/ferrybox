import * as React from "react"
import { ArchiveIcon, CalendarClockIcon, CircleXIcon, EllipsisIcon, PauseIcon, PencilIcon, PlayIcon, ShieldQuestionIcon, Trash2Icon, TriangleAlertIcon, XIcon } from "lucide-react"

import { EmptyPage, Learn, LearnMore } from "@/components/learn"
import { Details, Facts, Failed, Field, Nothing, PageHeader, Reading, Section } from "@/components/page"
import { Command, JobFlags, RunBadge, RunLogSection, runTook, RunsTable, SentInFull, usePause, useRunActions } from "@/components/pull-bits"
import { CommandDialog, PullJobDialog, ScheduleDialog, watchMs } from "@/components/pull-dialogs"
import { NotHere, PageButton, When } from "@/components/sync-bits"
import { RetentionDialog } from "@/components/sync-dialogs"
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu"
import { UntrustedText } from "@/components/untrusted-text"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { Spinner } from "@/components/ui/spinner"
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
import { type SyncJob, appPath, errorCode, formatBytes, jobPath, newJob, retentionText, snapshotPath, syncKeys } from "@/lib/sync"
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
      {q.error && <Failed title="Could not read the runs" error={q.error} />}
      {!q.data ? (
        q.error ? null : <Reading what="the list" />
      ) : runs.length === 0 ? (
        page ? (
          <Nothing>No older runs</Nothing>
        ) : pulledJob ? (
          <Nothing>It has never run. Run it now, or give it a schedule.</Nothing>
        ) : one ? (
          <Nothing>
            {`No runs of ${one}: its app sends its backups by itself, or the job was removed.`}{" "}
            <Link href={jobPath(app!, job!)} className="text-foreground underline underline-offset-4">
              Its snapshots
            </Link>
          </Nothing>
        ) : (
          <EmptyPage
            illustration="runs"
            title="No backup was fetched yet"
            text="A run is one trip: ferrybox logs in to a host, fetches what a job backs up, and brings it home."
            steps={["Add a connection to the host.", "Back up an app on it, and say what of it.", "Run the job now, or give it a schedule. Each run is then listed here, with its log."]}
            action={
              <Button asChild>
                <Link href={connectionsPath}>Open Connections</Link>
              </Button>
            }
            guide="sync/runs"
          />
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
    <>
      <PageHeader
        title={one ?? "Runs"}
        summary={!one && <>Each time ferrybox fetched a backup from a host, newest first. <LearnMore slug="sync/runs" what="runs" /></>}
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
      {!page && !one && <Learn page="runs" count={runs.length} />}
    </>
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
  const { pausing, pause } = usePause()
  // Asked more often while a command to remove it is on screen.
  useQuery(pullKeys.pulls, { pollMs: open === "remove" ? watchMs : undefined })
  const stored = useQuery<{ jobs: SyncJob[] }>(syncKeys.jobs).data?.jobs.find((x) => x.tenant === app.tenant && x.name === j.job)
  const kept = stored ?? newJob(app.tenant, j.job)
  const next = s && nextText(s)
  const { late, failing } = trouble(s)
  const problem = j.lastRun && runProblem(j.lastRun)
  return (
    <>
      <PageHeader
        title={id}
        summary={
          <span className="flex flex-wrap items-center gap-x-3">
            <JobFlags job={j} />
            <SentInFull run={j.lastRun} />
          </span>
        }
        actions={
          <>
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button variant="ghost" size="icon" aria-label="More">
                  <EllipsisIcon />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end" className="w-auto min-w-44">
                <DropdownMenuItem onSelect={() => setOpen("edit")}>
                  <PencilIcon />
                  Change
                </DropdownMenuItem>
                {s && (canPause(s) || canResume(s)) && (
                  <DropdownMenuItem disabled={!!pausing} onSelect={() => void pause(app.tenant, j.job, !s.paused)}>
                    {s.paused ? <PlayIcon /> : <PauseIcon />}
                    {s.paused ? "Resume" : "Pause"}
                  </DropdownMenuItem>
                )}
                <DropdownMenuItem onSelect={() => setOpen("retention")}>
                  <ArchiveIcon />
                  How long to keep
                </DropdownMenuItem>
                <DropdownMenuSeparator />
                <DropdownMenuItem variant="destructive" onSelect={() => setOpen("remove")}>
                  <Trash2Icon />
                  Remove
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
            <Button variant="outline" onClick={() => setOpen("schedule")}>
              <CalendarClockIcon data-icon="inline-start" />
              Schedule
            </Button>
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
      {s && late && !failing && (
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

      <Facts
        items={[
          ["Runs", s ? timingText(s) : "When you start it"],
          ["Next", next ?? "Not planned"],
          ["Last good", s?.lastGood ? <When key="g" at={s.lastGood} /> : "None"],
          [
            "Snapshots",
            stored ? (
              <Link key="s" href={jobPath(app.tenant, j.job)} className="underline underline-offset-4">
                {stored.snapshots}
              </Link>
            ) : (
              "None"
            ),
          ],
        ]}
      />

      {children}

      <Details title="What it backs up">
        <Section title="Job">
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
          <Field label="Kept">{retentionText(kept)}</Field>
        </Section>
      </Details>

      {open === "schedule" && <ScheduleDialog app={app.tenant} job={j.job} schedule={s} onClose={() => setOpen(undefined)} />}
      {open === "edit" && <PullJobDialog app={app} old={j} onClose={() => setOpen(undefined)} />}
      {open === "retention" && <RetentionDialog job={kept} onClose={() => setOpen(undefined)} />}
      {open === "remove" && (
        <CommandDialog
          title={`Remove the job ${id}?`}
          description="ferrybox stops backing it up, and forgets its schedule. Its snapshots stay."
          command={pullCommands.removeJob(app.tenant, j.job)}
          onClose={() => setOpen(undefined)}
        />
      )}
    </>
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
      <NotHere title="This run is gone" back="All runs" href={runsPath}>
        ferrybox keeps the newest 50 runs of each job. A snapshot it made is kept as long as the job's retention says.
      </NotHere>
    )
  if (!q.data)
    return q.error ? (
      <Failed title="Could not read the run" error={q.error} />
    ) : <Reading what="it" />

  const r = q.data.run
  const app = pulls.data?.apps.find((a) => a.tenant === r.tenant)
  const known = !!app?.jobs.some((j) => j.job === r.job)
  const problem = runProblem(r)
  return (
    <>
      <PageHeader
        title={runTitle(r)}
        summary={
          <span>
            <RunBadge run={r} />
            <span className="ml-3">
              {r.state === "running" ? "Started" : "Ran"} <When at={r.started} />
            {r.trigger === "schedule" ? ", on its schedule" : ", started by you"}
            </span>
          </span>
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
      {q.error && <Failed title="This may be out of date" error={q.error} />}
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
      
      <Facts
        items={[
          [r.ended ? "Took" : "Running for", runTook(r)],
          ["Holds", r.files > 0 ? `${plural(r.files, "file")}, ${formatBytes(r.bytes)}` : "Nothing yet"],
          ["New data", formatBytes(r.stored)],
          [
            "Job",
            <Link key="j" href={pullJobPath(r.tenant, r.job)} className="underline underline-offset-4">
              {r.tenant}/{r.job}
            </Link>,
          ],
          ...(r.tag
            ? ([
                [
                  "Snapshot",
                  <Link key="s" href={snapshotPath({ app: r.tenant, job: r.job, tag: r.tag })} className="underline underline-offset-4">
                    Open
                  </Link>,
                ],
              ] as [string, React.ReactNode][])
            : []),
        ]}
      />

      <RunLogSection log={q.data} />

      <Details>
        <Section title="Run">
          {app && (
            <Field label="Connection">
              <Link href={connectionPath(app.connection)} className="underline underline-offset-4">
                {app.connection}
              </Link>{" "}
              ({hostName(app.host)})
            </Field>
          )}
          {r.attempt > 1 && (
            <Field label="Try">
              {r.attempt} of {tries}
            </Field>
          )}
          {r.drained > 0 && <Field label="Also fetched">{plural(r.drained, "snapshot")} that waited in the app's outbox</Field>}
          {r.warnings > 0 && <Field label="Warnings">{plural(r.warnings, "warning")}: see the log</Field>}
          {r.tag && (
            <Field label="Snapshot">
              <span className="font-mono text-xs break-all">{r.tag}</span>
            </Field>
          )}
          {r.mode === "stream" && <Field label="Sent in full">There is no Node or bun where the app runs, so all of its data crosses the network on every run. Only new data is stored.</Field>}
        </Section>
      </Details>
    </>
  )
}
