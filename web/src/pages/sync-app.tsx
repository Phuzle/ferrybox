import * as React from "react"
import { ArchiveRestoreIcon, EllipsisIcon, KeyRoundIcon, PauseIcon, PencilIcon, PlayIcon, PlusIcon, SquareIcon, StethoscopeIcon, Trash2Icon, TriangleAlertIcon } from "lucide-react"

import { Learn } from "@/components/learn"
import { Details, Facts, Failed, Field, Nothing, PageHeader, Reading, Section } from "@/components/page"
import { PullJobsTable, usePause, type PulledJob } from "@/components/pull-bits"
import { CommandDialog, PullAppDialog, PullJobDialog, ScheduleDialog, watchMs } from "@/components/pull-dialogs"
import { State } from "@/components/state"
import { NotHere, useConfirm, When } from "@/components/sync-bits"
import { ClientSnippet, RetentionDialog, RotateTokenDialog } from "@/components/sync-dialogs"
import { SyncJobsTable } from "@/components/sync-jobs"
import { Alert, AlertAction, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu"
import { Spinner } from "@/components/ui/spinner"
import { runAction } from "@/lib/actions"
import { plural } from "@/lib/format"
import { backupApps, backupJobs } from "@/lib/overview"
import { connectionPath, pausedAlerts, pullCommands, pullKeys, runData, runsAs, spanText, trouble, type PullApp, type Schedule } from "@/lib/pulls"
import { lastTest, testKeys, testPath, testState, testsPath, type TestSchedules } from "@/lib/restore-tests"
import { Link, navigate, setSearchParams, useSearchParam } from "@/lib/router"
import {
  appsPath,
  errorCode,
  forgetApp,
  formatBytes,
  integrityPath,
  restorePath,
  syncApi,
  syncData,
  syncKeys,
  type RemoveAppAsk,
  type SyncAppDetail,
  type SyncJob,
} from "@/lib/sync"
import { useQuery } from "@/lib/use-query"

// SyncAppPage is one app's page (/sync/apps/:app): its jobs with their
// retention, its token, and how to send backups.
export function SyncAppPage({ app }: { app: string }) {
  const q = useQuery<SyncAppDetail>(syncKeys.app(app), { pollMs: 30_000 })
  const [rotating, setRotating] = React.useState(false)
  const [retention, setRetention] = React.useState<SyncJob>()
  const [switching, setSwitching] = React.useState(false)
  const pulls = useQuery<{ apps: PullApp[] }>(pullKeys.pulls, { pollMs: 30_000 })
  const schedules = useQuery<{ schedules: Schedule[] }>(pullKeys.schedules, { pollMs: 60_000 }).data?.schedules
  const tests = useQuery<TestSchedules>(testKeys.schedules, { pollMs: 60_000 }).data?.apps.find((a) => a.tenant === app)
  const pulled = pulls.data?.apps.find((a) => a.tenant === app)
  const { pausing, pause } = usePause()
  const [alerting, setAlerting] = React.useState<SyncJob>()
  const scheduleOf = (j: SyncJob) => schedules?.find((s) => s.tenant === j.tenant && s.job === j.name)
  const remove = useConfirm<RemoveAppAsk>({
    ask: () => syncApi.askRemoveApp(app),
    run: (token) => syncApi.removeApp(app, token),
    title: `Remove ${app}?`,
    body: ({ tenant: t }) => (
      <>
        <p>
          {t.snapshots === 0
            ? "It has no snapshots. Its token stops working."
            : `Its ${plural(t.jobs, "job")} and ${plural(t.snapshots, "snapshot")} (${formatBytes(t.storedBytes)} on disk) are deleted, and its token stops working.`}
        </p>
        <p>There is no undo. To only stop its backups, disable it instead.</p>
      </>
    ),
    action: "Remove app and backups",
    success: `Removed ${app}`,
    error: `${app} was not removed`,
    invalidate: [...syncData, ...runData],
    onDone: () => {
      navigate(appsPath)
      forgetApp(app)
    },
  })

  if (errorCode(q.error) === "tenant_unknown" || errorCode(q.error) === "name_invalid")
    return (
      <NotHere title={`No app ${app}`} back="All apps" href={appsPath}>
        ferrybox has no app with that name. It may have been removed.
      </NotHere>
    )
  if (!q.data)
    return q.error ? (
      <Failed title={`Could not read ${app}`} error={q.error} />
    ) : <Reading what="it" />

  const { tenant: t, jobs, push } = q.data
  const [{ tone, words }] = backupApps([t], backupJobs(pulls.data?.apps ?? [], schedules ?? []))
  const test = tests && lastTest(tests)
  const sends = !pulled || !!t.tokenCreated
  // A pulled job's own page and badge say it; this is for the rest.
  const late = (schedules ?? []).filter((s) => s.tenant === app && trouble(s).late && !pulled?.jobs.some((j) => j.job === s.job))
  const setDisabled = async (disabled: boolean) => {
    setSwitching(true)
    await runAction(() => syncApi.setDisabled(app, disabled), {
      success: disabled ? { title: `Disabled ${app}`, description: "Its backups are refused; its snapshots stay." } : `Enabled ${app}`,
      error: `${app} was not ${disabled ? "disabled" : "enabled"}`,
      invalidate: [...syncData, ...runData],
    })
    setSwitching(false)
  }

  return (
    <>
      <PageHeader
        title={t.name}
        summary={<State tone={tone}>{words}</State>}
        actions={
          <>
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button variant="ghost" size="icon" aria-label="More">
                  <EllipsisIcon />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end" className="w-auto min-w-44">
                <DropdownMenuItem onSelect={() => setRotating(true)}>
                  <KeyRoundIcon />
                  Rotate token
                </DropdownMenuItem>
                <DropdownMenuItem disabled={switching} onSelect={() => void setDisabled(!t.disabled)}>
                  {t.disabled ? <PlayIcon /> : <PauseIcon />}
                  {t.disabled ? "Enable" : "Disable"}
                </DropdownMenuItem>
                <DropdownMenuSeparator />
                <DropdownMenuItem variant="destructive" disabled={remove.busy} onSelect={() => remove.open()}>
                  <Trash2Icon />
                  Remove
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
            {t.snapshots > 0 && (
              <Button variant="outline" asChild>
                <Link href={restorePath(t.name)}>
                  <ArchiveRestoreIcon data-icon="inline-start" />
                  Restore
                </Link>
              </Button>
            )}
            {pulled && (
              <Button onClick={() => setSearchParams({ new: "job" }, { replace: true })}>
                <PlusIcon data-icon="inline-start" />
                Add job
              </Button>
            )}
          </>
        }
      />
      {q.error && <Failed title="This may be out of date" error={q.error} />}
      <Facts
        items={[
          ["Last backup", t.lastBackup ? <When key="l" at={t.lastBackup} /> : "Never"],
          ["Snapshots", String(t.snapshots)],
          ["On disk", formatBytes(t.storedBytes)],
          ...(tests
            ? ([
                [
                  "Test restore",
                  <Link key="t" href={test ? testPath(test.id) : testsPath} className="underline-offset-4 hover:underline">
                    {test ? <State tone={testState(test).tone}>{testState(test).words}</State> : "Never"}
                  </Link>,
                ],
              ] as [string, React.ReactNode][])
            : []),
        ]}
      />
      {t.disabled && (
        <Alert>
          <PauseIcon />
          <AlertTitle>Disabled</AlertTitle>
          <AlertDescription>ferrybox refuses this app's backups and reads. Its snapshots stay, and you can still restore them here.</AlertDescription>
        </Alert>
      )}
      {t.damagedSnapshots > 0 && (
        <Alert variant="destructive">
          <TriangleAlertIcon />
          <AlertTitle>{plural(t.damagedSnapshots, "snapshot is", "snapshots are")} damaged</AlertTitle>
          <AlertDescription>
            Some stored data is damaged on disk. The next backup sends that data again if the app still has it. <Link href={integrityPath}>See what is damaged</Link>
          </AlertDescription>
        </Alert>
      )}

      {late.map((s) => (
        <Alert key={s.job}>
          <TriangleAlertIcon className="text-status-slow" />
          <AlertTitle>
            The backup of {s.tenant}/{s.job} is late
          </AlertTitle>
          <AlertDescription>
            <span>
              {s.lastGood ? (
                <>
                  The last good one was <When at={s.lastGood} />. It should not be older than {spanText(s.alertAfterSeconds)}.
                </>
              ) : (
                `There is no good one yet, after ${spanText(s.alertAfterSeconds)}.`
              )}
            </span>
          </AlertDescription>
        </Alert>
      ))}

      {pausedAlerts(schedules, pulls.data?.apps, app).map((s) => (
        <Alert key={s.job}>
          <PauseIcon />
          <AlertTitle>
            The late alert of {s.tenant}/{s.job} is paused
          </AlertTitle>
          <AlertDescription>Its app can still send backups, but ferrybox does not tell you when they stop coming.</AlertDescription>
          <AlertAction>
            <Button size="sm" variant="outline" onClick={() => void pause(s.tenant, s.job, false)} disabled={!!pausing}>
              {pausing === `${s.tenant}/${s.job}` && <Spinner data-icon="inline-start" />}
              Resume
            </Button>
          </AlertAction>
        </Alert>
      ))}

      {pulls.error && <Failed title="Could not read what ferrybox backs up by itself" error={pulls.error} />}
      {pulled && <PulledSection key={pulled.tenant} app={pulled} />}

      <Section title={pulled ? "Snapshots" : "Jobs"} plain>
        {jobs.length === 0 ? (
          <Nothing>{pulled ? "No backup yet" : "None yet. A job appears with its first backup."}</Nothing>
        ) : (
          <SyncJobsTable jobs={jobs} onRetention={setRetention} onAlert={(j) => (pulls.data && !pulled?.jobs.some((x) => x.job === j.name) ? () => setAlerting(j) : undefined)} />
        )}
      </Section>

      {sends && !t.lastBackup && (
        <Section title="Send backups" plain>
          <ClientSnippet app={t.name} push={push} />
        </Section>
      )}

      <Details>
        <Section title="App">
          <Field label="Added">
            <When at={t.created} />
          </Field>
          <Field label="Token made">{t.tokenCreated ? <When at={t.tokenCreated} /> : pulled ? "None: ferrybox fetches its backups" : "Unknown"}</Field>
          <Field label="New jobs">{t.createJobs ? "Its token may start new jobs" : "Its token may not start new jobs"}</Field>
          <Field label="Stored">
            {formatBytes(t.storedBytes)} in {plural(t.blobs, "part")}, each kept once and compressed
          </Field>
        </Section>
        {/* A pulled app without a token sends nothing itself. */}
        {sends && t.lastBackup && (
          <Section title="Send backups" plain>
            <ClientSnippet app={t.name} push={push} />
          </Section>
        )}
      </Details>

      <Learn page="app" count={Math.max(1, jobs.length)} />

      {rotating && <RotateTokenDialog app={app} onClose={() => setRotating(false)} />}
      {retention && <RetentionDialog job={retention} onClose={() => setRetention(undefined)} />}
      {alerting && <ScheduleDialog app={app} job={alerting.name} schedule={scheduleOf(alerting)} pushed onClose={() => setAlerting(undefined)} />}
      {remove.dialog}
    </>
  )
}

// PulledSection is what ferrybox fetches of an app by itself: from where,
// and its jobs.
function PulledSection({ app }: { app: PullApp }) {
  const [open, setOpen] = React.useState<"job" | "place" | "check" | "stop">()
  const [schedule, setSchedule] = React.useState<PulledJob>()
  const [edit, setEdit] = React.useState<PulledJob>()
  useQuery(pullKeys.pulls, { pollMs: open === "stop" ? watchMs : undefined })
  // ?new=job opens the dialog (after an app was added), then leaves the
  // address.
  const asked = useSearchParam("new")
  const [seen, setSeen] = React.useState<string>()
  if (asked !== seen) {
    setSeen(asked)
    if (asked === "job") setOpen("job")
  }
  React.useEffect(() => {
    if (asked) setSearchParams({ new: undefined }, { replace: true })
  }, [asked])
  const close = () => setOpen(undefined)
  return (
    <Section
      title="Jobs"
      note={
        <>
          from{" "}
          <Link href={connectionPath(app.connection)} className="underline-offset-4 hover:text-foreground hover:underline">
            {app.connection}
          </Link>
          , {runsAs(app)}
        </>
      }
      plain
      actions={
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button variant="ghost" size="icon-sm" aria-label="More for these jobs">
              <EllipsisIcon />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" className="w-auto min-w-44">
            <DropdownMenuItem onSelect={() => setOpen("check")}>
              <StethoscopeIcon />
              Check
            </DropdownMenuItem>
            <DropdownMenuItem onSelect={() => setOpen("place")}>
              <PencilIcon />
              Change where it runs
            </DropdownMenuItem>
            <DropdownMenuSeparator />
            <DropdownMenuItem variant="destructive" onSelect={() => setOpen("stop")}>
              <SquareIcon />
              Stop backing it up
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      }
    >
      {app.jobs.length === 0 ? (
        <Nothing>Nothing is backed up yet: add a job to say what</Nothing>
      ) : (
        <PullJobsTable jobs={app.jobs.map((job) => ({ app, job }))} onSchedule={setSchedule} onEdit={setEdit} />
      )}
      {open === "job" && <PullJobDialog app={app} onClose={close} />}
      {open === "place" && <PullAppDialog old={app} onClose={close} />}
      {open === "check" && (
        <CommandDialog
          title={`Check ${app.tenant}`}
          description="Logs in to the host and looks at everything its jobs back up, without copying it. It says too whether the data has to be sent in full."
          command={pullCommands.check(app.tenant)}
          onClose={close}
        />
      )}
      {open === "stop" && (
        <CommandDialog
          title={`Stop backing up ${app.tenant}?`}
          description="ferrybox forgets where the app runs, its jobs and their schedules. The app and its snapshots stay."
          command={pullCommands.removeApp(app.tenant)}
          onClose={close}
        />
      )}
      {schedule && <ScheduleDialog app={app.tenant} job={schedule.job.job} schedule={schedule.job.schedule} onClose={() => setSchedule(undefined)} />}
      {edit && <PullJobDialog app={edit.app} old={edit.job} onClose={() => setEdit(undefined)} />}
    </Section>
  )
}
