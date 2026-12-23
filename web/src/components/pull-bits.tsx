import * as React from "react"
import { ArrowDownToLineIcon, CalendarClockIcon, CopyIcon, PencilIcon, PlayIcon, XIcon } from "lucide-react"

import { Section, when } from "@/components/forward-sections"
import { HealthDot } from "@/components/health-dot"
import { When } from "@/components/sync-bits"
import { UntrustedText } from "@/components/untrusted-text"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip"
import { copyText, runAction } from "@/lib/actions"
import { elapsed } from "@/lib/activity"
import { plural } from "@/lib/format"
import {
  jobFlags,
  nextText,
  pullApi,
  pullJobPath,
  pullKeys,
  runData,
  scheduleData,
  runPath,
  runProblem,
  sourceWhat,
  timingText,
  type JobFlag,
  type PullApp,
  type PullJob,
  type Run,
  type RunLog,
  type RunState,
} from "@/lib/pulls"
import { queryCache } from "@/lib/query"
import { Link, navigate, rowLink } from "@/lib/router"
import { appPath, formatBytes, syncData } from "@/lib/sync"
import { CopyButton } from "@/pages/aws-databases"

// ---- badges

type Look = { label: string; variant: "secondary" | "destructive" | "outline"; className?: string; spin?: boolean }

const flags: Record<JobFlag, Look> = {
  "waiting-for-you": { label: "Waiting for you", variant: "outline", className: "border-status-slow text-status-slow" },
  running: { label: "Running", variant: "secondary", spin: true },
  queued: { label: "Queued", variant: "secondary" },
  retrying: { label: "Retrying", variant: "outline", className: "text-status-slow" },
  paused: { label: "Paused", variant: "outline", className: "text-muted-foreground" },
  disabled: { label: "Disabled", variant: "outline", className: "text-muted-foreground" },
  failing: { label: "Failing", variant: "destructive" },
  failed: { label: "Failed", variant: "destructive" },
  cancelled: { label: "Cancelled", variant: "outline", className: "text-muted-foreground" },
  late: { label: "Late", variant: "outline", className: "border-status-slow text-status-slow" },
  never: { label: "Never run", variant: "outline", className: "text-muted-foreground" },
  ok: { label: "OK", variant: "outline", className: "text-status-up" },
}

function LookBadge({ look }: { look: Look }) {
  return (
    <Badge variant={look.variant} className={look.className}>
      {look.spin && <Spinner className="size-3" />}
      {look.label}
    </Badge>
  )
}

export function JobFlags({ job }: { job: Pick<PullJob, "lastRun" | "schedule"> }) {
  return (
    <span className="flex flex-wrap gap-1">
      {jobFlags(job).map((f) => (
        <LookBadge key={f} look={flags[f]} />
      ))}
    </span>
  )
}

const runLooks: Record<RunState, Look> = {
  running: flags.running,
  done: { label: "Done", variant: "outline", className: "text-status-up" },
  failed: flags.failed,
  cancelled: flags.cancelled,
  interrupted: { label: "Interrupted", variant: "destructive" },
}

export function RunBadge({ run }: { run: Pick<Run, "state" | "waiting"> }) {
  return <LookBadge look={run.state === "running" && run.waiting ? flags["waiting-for-you"] : (runLooks[run.state] ?? { label: run.state, variant: "outline" })} />
}

// SentInFull marks a run without Node on the server.
export function SentInFull({ run }: { run?: Pick<Run, "mode"> }) {
  if (run?.mode !== "stream") return null
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <Badge variant="outline" tabIndex={0}>
          Sent in full
        </Badge>
      </TooltipTrigger>
      <TooltipContent className="max-w-xs">
        There is no Node or bun where the app runs, so all of its data crosses the network on every run. Only new data is stored.
      </TooltipContent>
    </Tooltip>
  )
}

// ---- commands

// Command is a command to run in a terminal. Hidden characters in it are
// written out, so what is read is what is copied.
export function Command({ text, what = "the command" }: { text: string; what?: string }) {
  return (
    <div className="flex min-w-0 items-start gap-2 rounded-md bg-muted p-3">
      <code className="min-w-0 flex-1 font-mono text-xs leading-relaxed break-words whitespace-pre-wrap">
        <UntrustedText text={text} />
      </code>
      <CopyButton text={text} label={`Copy ${what}`} what={what} />
    </div>
  )
}

// ---- actions

const name = (r: { tenant: string; job: string }) => `${r.tenant}/${r.job}`

// useRunActions starts a job now, and opens the run, or cancels a run.
export function useRunActions() {
  const [busy, setBusy] = React.useState<string>()
  const start = async (tenant: string, job: string) => {
    setBusy(name({ tenant, job }))
    const r = await runAction(() => pullApi.run(tenant, job), {
      success: `Backing up ${tenant}/${job}`,
      error: `${tenant}/${job} was not started`,
      invalidate: runData,
    })
    setBusy(undefined)
    if (!r.ok) return
    queryCache.set<RunLog>(pullKeys.log(r.value.id), { run: r.value, lines: [] })
    navigate(runPath(r.value.id))
  }
  const cancel = async (run: Run) => {
    setBusy(name(run))
    await runAction(() => pullApi.cancel(run.id), {
      // It may have ended by itself in the meantime.
      success: (r) => (r.state === "cancelled" ? `Cancelled the backup of ${name(run)}` : `The backup of ${name(run)} had ended already`),
      error: "The backup was not cancelled",
      invalidate: [...runData, ...syncData],
    })
    setBusy(undefined)
  }
  return { busy, start, cancel }
}

// usePause pauses a job's schedule or late alert, or resumes it.
export function usePause() {
  const [pausing, setPausing] = React.useState<string>()
  const pause = async (tenant: string, job: string, paused: boolean) => {
    const id = name({ tenant, job })
    setPausing(id)
    await runAction(() => pullApi.pause(tenant, job, paused), {
      success: paused ? { title: `Paused ${id}`, description: "It does not run by itself, and gives no late alert." } : `Resumed ${id}`,
      error: `${id} was not ${paused ? "paused" : "resumed"}`,
      invalidate: scheduleData,
    })
    setPausing(undefined)
  }
  return { pausing, pause }
}

function IconButton({ label, children, ...props }: React.ComponentProps<typeof Button> & { label: string }) {
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <Button variant="ghost" size="icon-sm" aria-label={label} {...props}>
          {children}
        </Button>
      </TooltipTrigger>
      <TooltipContent>{label}</TooltipContent>
    </Tooltip>
  )
}

// ---- tables

export type PulledJob = { app: PullApp; job: PullJob }

// PullJobsTable lists pulled jobs; a row opens the job's runs.
export function PullJobsTable({ jobs, showApp, onSchedule, onEdit }: { jobs: PulledJob[]; showApp?: boolean; onSchedule: (j: PulledJob) => void; onEdit: (j: PulledJob) => void }) {
  const { busy, start, cancel } = useRunActions()
  return (
    <div className="rounded-lg border">
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead>Job</TableHead>
            <TableHead>State</TableHead>
            <TableHead className="hidden md:table-cell">Last run</TableHead>
            <TableHead className="hidden sm:table-cell">Schedule</TableHead>
            <TableHead className="hidden xl:table-cell">What</TableHead>
            <TableHead>
              <span className="sr-only">Actions</span>
            </TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {jobs.map((x) => {
            const { app, job: j } = x
            const id = `${app.tenant}/${j.job}`
            const href = pullJobPath(app.tenant, j.job)
            const next = j.schedule && nextText(j.schedule)
            return (
              <TableRow key={id} {...rowLink(href)}>
                <TableCell className="font-medium">
                  <Link href={href} className="hover:underline">
                    {j.job}
                  </Link>
                  {showApp && (
                    <Link href={appPath(app.tenant)} className="block text-xs font-normal text-muted-foreground hover:underline">
                      {app.tenant}
                    </Link>
                  )}
                </TableCell>
                <TableCell className="whitespace-normal">
                  <span className="flex flex-wrap gap-1">
                    <JobFlags job={j} />
                    <SentInFull run={j.lastRun} />
                  </span>
                </TableCell>
                <TableCell className="hidden text-muted-foreground md:table-cell">
                  {j.lastRun ? (
                    <span className="flex flex-col items-start">
                      <Link href={runPath(j.lastRun.id)} className="hover:underline">
                        <When at={j.lastRun.started} />
                      </Link>
                      {runProblem(j.lastRun) && <span className="text-xs whitespace-normal">{runProblem(j.lastRun)}</span>}
                    </span>
                  ) : (
                    "Never"
                  )}
                </TableCell>
                <TableCell className="hidden text-muted-foreground sm:table-cell">
                  {j.schedule ? timingText(j.schedule) : "No schedule"}
                  {next && <span className="block text-xs">{next}</span>}
                </TableCell>
                <TableCell className="hidden max-w-56 truncate text-muted-foreground xl:table-cell">
                  <UntrustedText text={j.sources.map((s) => `${s.name}: ${sourceWhat(s)}`).join(", ")} />
                </TableCell>
                <TableCell>
                  <span className="flex justify-end">
                    {j.lastRun?.state === "running" ? (
                      <IconButton label={`Cancel the backup of ${id}`} disabled={busy === id} onClick={() => void cancel(j.lastRun!)}>
                        {busy === id ? <Spinner /> : <XIcon />}
                      </IconButton>
                    ) : (
                      <IconButton label={`Back up ${id} now`} disabled={busy === id} onClick={() => void start(app.tenant, j.job)}>
                        {busy === id ? <Spinner /> : <PlayIcon />}
                      </IconButton>
                    )}
                    <IconButton label={`Schedule ${id}`} onClick={() => onSchedule(x)}>
                      <CalendarClockIcon />
                    </IconButton>
                    <IconButton label={`Change ${id}`} className="hidden sm:inline-flex" onClick={() => onEdit(x)}>
                      <PencilIcon />
                    </IconButton>
                  </span>
                </TableCell>
              </TableRow>
            )
          })}
        </TableBody>
      </Table>
    </div>
  )
}

export const runTook = (r: Run, now = Date.now()) => elapsed((r.ended ? Date.parse(r.ended) : now) - Date.parse(r.started))

// RunsTable lists runs; a row opens the run's page. With showJob they are
// of more than one job.
export function RunsTable({ runs, showJob }: { runs: Run[]; showJob?: boolean }) {
  return (
    <div className="rounded-lg border">
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead>Run</TableHead>
            <TableHead>State</TableHead>
            <TableHead>Started</TableHead>
            <TableHead className="hidden sm:table-cell">Took</TableHead>
            <TableHead className="hidden md:table-cell">By</TableHead>
            <TableHead className="hidden text-right lg:table-cell">Files</TableHead>
            <TableHead className="hidden text-right md:table-cell">New data</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {runs.map((r) => (
            <TableRow key={r.id} {...rowLink(runPath(r.id))}>
              <TableCell className="font-medium">
                <Link href={runPath(r.id)} className="hover:underline">
                  {showJob ? name(r) : `#${r.id}`}
                </Link>
              </TableCell>
              <TableCell className="whitespace-normal">
                <span className="flex flex-wrap gap-1">
                  <RunBadge run={r} />
                  <SentInFull run={r} />
                </span>
                {runProblem(r) && <span className="mt-0.5 hidden text-xs text-muted-foreground sm:block">{runProblem(r)}</span>}
              </TableCell>
              <TableCell className="text-muted-foreground">
                <When at={r.started} />
              </TableCell>
              <TableCell className="hidden text-muted-foreground tabular-nums sm:table-cell">{runTook(r)}</TableCell>
              <TableCell className="hidden text-muted-foreground md:table-cell">
                {r.trigger === "schedule" ? "Schedule" : "You"}
                {r.attempt > 1 && `, try ${r.attempt}`}
              </TableCell>
              <TableCell className="hidden text-right tabular-nums lg:table-cell">{r.files > 0 ? r.files.toLocaleString("en-US") : ""}</TableCell>
              <TableCell className="hidden text-right tabular-nums md:table-cell">{r.stored > 0 ? formatBytes(r.stored) : ""}</TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
    </div>
  )
}

// ---- the log

// RunLogSection is a run's log, newest at the bottom. While the backup runs
// it follows new lines until the reader scrolls up, and again once they are
// back at the bottom.
export function RunLogSection({ log }: { log: RunLog }) {
  const { run, lines } = log
  const live = run.state === "running"
  const [follow, setFollow] = React.useState(true)
  const [seen, setSeen] = React.useState(0)
  const box = React.useRef<HTMLDivElement>(null)
  const last = lines.at(-1)?.id ?? 0
  React.useLayoutEffect(() => {
    const el = box.current
    if (follow && el) el.scrollTop = el.scrollHeight
  }, [last, follow])
  const onScroll = () => {
    const el = box.current
    if (!el) return
    const atBottom = el.scrollHeight - el.scrollTop - el.clientHeight < 24
    if (follow && !atBottom) setSeen(last)
    if (atBottom !== follow) setFollow(atBottom)
  }
  const unseen = follow ? 0 : lines.filter((l) => l.id > seen).length
  return (
    <Section
      title="Log"
      plain
      actions={
        lines.length > 0 && (
          <div className="flex items-center gap-2">
            {live && (
              <Badge variant="outline" className="gap-1.5">
                <HealthDot state={follow ? "up" : "unknown"} />
                {follow ? "Live" : "Paused"}
              </Badge>
            )}
            {live && !follow && (
              <Button size="sm" variant="outline" onClick={() => setFollow(true)}>
                <ArrowDownToLineIcon data-icon="inline-start" />
                {unseen > 0 ? plural(unseen, "new line") : "Follow"}
              </Button>
            )}
            <Button size="sm" variant="outline" onClick={() => void copyText(lines.map((l) => `${l.at} ${l.text}`).join("\n"), "the log")}>
              <CopyIcon data-icon="inline-start" />
              Copy log
            </Button>
          </div>
        )
      }
    >
      {lines.length === 0 ? (
        <p className="text-sm text-muted-foreground">{live ? "Nothing in the log yet." : "This run left no log."}</p>
      ) : (
        <div
          ref={box}
          onScroll={onScroll}
          role="log"
          aria-label={`Log of ${name(run)} #${run.id}`}
          tabIndex={0}
          className="max-h-[28rem] min-h-32 overflow-y-auto rounded-lg border bg-muted/40 p-3 font-mono text-xs leading-relaxed"
        >
          {lines.map((l) => (
            <div key={l.id} className="flex gap-2">
              <span className="shrink-0 text-muted-foreground" title={l.at}>
                {when(l.at, true)}
              </span>
              <span className="min-w-0 break-words whitespace-pre-wrap">
                <UntrustedText text={l.text} />
              </span>
            </div>
          ))}
        </div>
      )}
    </Section>
  )
}
