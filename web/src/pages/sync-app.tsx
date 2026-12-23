import * as React from "react"
import { BoxesIcon, KeyRoundIcon, PauseIcon, PencilIcon, PlayIcon, PlusIcon, StethoscopeIcon, Trash2Icon, TriangleAlertIcon } from "lucide-react"

import { Field, Section } from "@/components/forward-sections"
import { PullJobsTable, usePause, type PulledJob } from "@/components/pull-bits"
import { CommandDialog, PullAppDialog, PullJobDialog, ScheduleDialog, watchMs } from "@/components/pull-dialogs"
import { LoadError, NotHere, PageTitle, SyncHealthBadge, useConfirm, When } from "@/components/sync-bits"
import { ClientSnippet, RetentionDialog, RotateTokenDialog } from "@/components/sync-dialogs"
import { SyncJobsTable } from "@/components/sync-jobs"
import { Alert, AlertAction, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Skeleton } from "@/components/ui/skeleton"
import { Spinner } from "@/components/ui/spinner"
import { runAction } from "@/lib/actions"
import { plural } from "@/lib/format"
import { connectionPath, hostName, pausedAlerts, pullCommands, pullKeys, runData, runsAs, spanText, trouble, type PullApp, type Schedule } from "@/lib/pulls"
import { Link, navigate, setSearchParams, useSearchParam } from "@/lib/router"
import {
  appsPath,
  errorCode,
  forgetApp,
  formatBytes,
  integrityPath,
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
      <NotHere icon={BoxesIcon} title={`No app ${app}`} back="All apps" href={appsPath}>
        ferrybox has no app with that name. It may have been removed.
      </NotHere>
    )
  if (!q.data)
    return q.error ? (
      <LoadError title={`Could not read ${app}`} error={q.error} />
    ) : (
      <div className="flex flex-col gap-4">
        <Skeleton className="h-10 w-64" />
        <Skeleton className="h-48 w-full" />
      </div>
    )

  const { tenant: t, jobs, push } = q.data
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
    <div className="flex max-w-5xl flex-col gap-8">
      <PageTitle
        title={t.name}
        badges={
          <>
            <SyncHealthBadge health={t.health} damaged={t.damagedSnapshots} />
            {t.disabled && <Badge variant="secondary">disabled</Badge>}
          </>
        }
        summary={
          t.lastBackup ? (
            <>
              Last backup <When at={t.lastBackup} /> · {formatBytes(t.storedBytes)} on disk
            </>
          ) : (
            "No backup yet"
          )
        }
        actions={
          <>
            <Button variant="outline" onClick={() => setRotating(true)}>
              <KeyRoundIcon data-icon="inline-start" />
              Rotate token
            </Button>
            <Button variant="outline" onClick={() => void setDisabled(!t.disabled)} disabled={switching}>
              {switching ? <Spinner data-icon="inline-start" /> : t.disabled ? <PlayIcon data-icon="inline-start" /> : <PauseIcon data-icon="inline-start" />}
              {t.disabled ? "Enable" : "Disable"}
            </Button>
            <Button variant="outline" className="text-destructive" onClick={remove.open} disabled={remove.busy}>
              <Trash2Icon data-icon="inline-start" />
              Remove
            </Button>
          </>
        }
      />
      {q.error && <LoadError title="This may be out of date" error={q.error} />}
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
            Some stored data does not match its digest. The next backup sends that data again if the app still has it. <Link href={integrityPath}>See what is damaged</Link>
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

      {pulls.error && <LoadError title="Could not read what ferrybox backs up by itself" error={pulls.error} />}
      {pulled && <PulledSection key={pulled.tenant} app={pulled} />}

      <Section title={pulled ? "Snapshots by job" : "Jobs"} plain>
        {jobs.length === 0 ? (
          <p className="text-sm text-muted-foreground">{pulled ? "No backup yet." : "No jobs yet. A job appears with its first backup."}</p>
        ) : (
          <SyncJobsTable jobs={jobs} onRetention={setRetention} onAlert={(j) => (pulls.data && !pulled?.jobs.some((x) => x.job === j.name) ? () => setAlerting(j) : undefined)} />
        )}
      </Section>

      <Section title="About">
        <Field label="Added">
          <When at={t.created} />
        </Field>
        <Field label="Token made">{t.tokenCreated ? <When at={t.tokenCreated} /> : pulled ? "None: ferrybox fetches its backups" : "Unknown"}</Field>
        <Field label="New jobs">{t.createJobs ? "Its token may start new jobs" : "Its token may not start new jobs"}</Field>
        <Field label="Stored">
          {formatBytes(t.storedBytes)} in {plural(t.blobs, "blob")}, deduplicated and compressed
        </Field>
      </Section>

      {/* A pulled app without a token sends nothing itself. */}
      {(!pulled || t.tokenCreated) && (
        <Section title="Send backups" plain>
          <ClientSnippet app={t.name} push={push} />
        </Section>
      )}

      {rotating && <RotateTokenDialog app={app} onClose={() => setRotating(false)} />}
      {retention && <RetentionDialog job={retention} onClose={() => setRetention(undefined)} />}
      {alerting && <ScheduleDialog app={app} job={alerting.name} schedule={scheduleOf(alerting)} pushed onClose={() => setAlerting(undefined)} />}
      {remove.dialog}
    </div>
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
      title="Backed up by ferrybox"
      plain
      actions={
        <div className="flex flex-wrap gap-2">
          <Button size="sm" onClick={() => setOpen("job")}>
            <PlusIcon data-icon="inline-start" />
            Add job
          </Button>
          <Button size="sm" variant="outline" onClick={() => setOpen("check")}>
            <StethoscopeIcon data-icon="inline-start" />
            Check
          </Button>
          <Button size="sm" variant="outline" onClick={() => setOpen("place")}>
            <PencilIcon data-icon="inline-start" />
            Change
          </Button>
          <Button size="sm" variant="outline" onClick={() => setOpen("stop")}>
            Stop
          </Button>
        </div>
      }
    >
      <p className="text-sm text-muted-foreground">
        From{" "}
        <Link href={connectionPath(app.connection)} className="text-foreground underline underline-offset-4">
          {app.connection}
        </Link>{" "}
        ({hostName(app.host)}), {runsAs(app)}
      </p>
      {app.jobs.length === 0 ? (
        <p className="text-sm text-muted-foreground">Nothing is backed up yet: add a job to say what.</p>
      ) : (
        <PullJobsTable jobs={app.jobs.map((job) => ({ app, job }))} onSchedule={setSchedule} onEdit={setEdit} />
      )}
      {open === "job" && <PullJobDialog app={app} onClose={close} />}
      {open === "place" && <PullAppDialog old={app} onClose={close} />}
      {open === "check" && (
        <CommandDialog
          title={`Check ${app.tenant}`}
          description="Logs in to the server and looks at everything its jobs back up, without copying it. It says too whether the data has to be sent in full."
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
