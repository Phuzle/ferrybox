import * as React from "react"
import { CalendarClockIcon, ChevronLeftIcon, ChevronRightIcon, RotateCcwIcon } from "lucide-react"

import { Button } from "@/components/ui/button"
import { useIsMobile } from "@/hooks/use-mobile"
import { sentence } from "@/lib/format"
import { hostName, timingText } from "@/lib/pulls"
import { formatBytes } from "@/lib/sync"

import { RunButton } from "../actions"
import { useBackups, type Backup } from "../backup-history"
import { Ago, clock, DayBars, dayName, Failed, Nothing, State, Waiting } from "../bits"
import { useOpen } from "../dialogs"
import { ProposedLinks } from "../proposed/links"
import { Go, to } from "../route"
import { backupApps, jobID, span, useWorld, type BackupJob } from "../world"
import { aParts } from "./parts"
import { Axis, BackupLane, RangePicker, until, useRange } from "./timeline"

const { Page, Section, Row } = aParts

const from = (j: BackupJob) => (j.host === undefined ? "Sent by the app itself" : `From ${hostName(j.host)}`)

export function Backups() {
  const w = useWorld()
  const range = useRange(w.now, 168)
  const apps = backupApps(w)
  const error = w.apps.data ? undefined : w.apps.error
  const size = apps.reduce((n, a) => n + (a.app?.storedBytes ?? 0), 0)
  return (
    <Page title="Backups" lead={apps.length ? `${formatBytes(size)} of ${apps.length} apps, kept on this Mac.` : "Copies of your apps' files and databases, kept on this Mac."} actions={<RangePicker range={range} />}>
      {error ? (
        <Failed what="the backups" error={error} />
      ) : w.apps.loading || w.schedules.loading ? (
        <Waiting rows={7} what="backups" />
      ) : apps.length === 0 ? (
        <Nothing title="Nothing is backed up yet">Pick a server and say which folders and databases to fetch. The first backup is full; later ones only carry what changed.</Nothing>
      ) : (
        <div className="flex flex-col">
          <Axis range={range} />
          <Section title="Every job" note="Worst first">
            {apps.flatMap((a) =>
              a.jobs.map((j) => (
                <Row
                  key={jobID(j)}
                  to={to.backup(a.name)}
                  title={jobID(j)}
                  detail={from(j)}
                  middle={<BackupLane job={j} range={range} />}
                  state={
                    <span className="flex flex-col">
                      <State tone={j.tone}>{j.words}</State>
                      <span className="text-sm text-muted-foreground tabular-nums">{j.next ? `Next ${until(j.next, w.now)}` : j.lastGood ? <Ago at={j.lastGood} now={w.now} /> : null}</span>
                    </span>
                  }
                  actions={j.host !== undefined && j.schedule?.state !== "disabled" && !j.running ? <RunButton app={j.app} job={j.job} variant="outline" /> : undefined}
                />
              ))
            )}
          </Section>
        </div>
      )}
      <ProposedLinks area="backups" />
    </Page>
  )
}

export function BackupApp({ name }: { name: string }) {
  const w = useWorld()
  const a = backupApps(w).find((x) => x.name === name)
  const up = { to: to.backups, label: "Backups" }
  if (!a || w.schedules.loading)
    return (
      <Page title={name} up={up}>
        {w.apps.loading || (a && w.schedules.loading) ? <Waiting what={name} /> : w.apps.error ? <Failed what={name} error={w.apps.error} /> : <Nothing title="ferrybox has no backups of it">The app may have been removed.</Nothing>}
      </Page>
    )
  return (
    <Page
      title={name}
      up={up}
      lead={
        <span className="flex flex-wrap items-center gap-x-3">
          <State tone={a.tone}>{a.words}</State>
          <span>
            {a.host ? <>From <Go to={to.server(a.host)} className="underline underline-offset-4">{a.host}</Go></> : a.host === "" ? "From this Mac" : "Sent by the app itself"}, {formatBytes(a.app?.storedBytes ?? 0)} on disk
          </span>
        </span>
      }
    >
      {a.jobs.length === 0 && <Nothing title="It has no backup jobs">Say what to fetch from it, and when.</Nothing>}
      {a.jobs.map((j, i) => (
        <Job key={jobID(j)} j={j} now={w.now} first={i === 0} />
      ))}
      <ProposedLinks area="backups" />
    </Page>
  )
}

const took = (ms: number) => (ms < 90_000 ? `${Math.round(ms / 1000)} s` : span(ms))

// A job is its past, drawn: pick a moment on it and act on that one.
function Job({ j, now, first }: { j: BackupJob; now: number; first: boolean }) {
  const open = useOpen()
  const mobile = useIsMobile()
  const { list, loading, error } = useBackups(j)
  const [picked, setPicked] = React.useState<string>()
  const shown = list.filter((b) => !b.running).slice(0, mobile ? 30 : 60)
  const at = Math.max(0, shown.findIndex((b) => b.id === picked))
  const b = shown[at]
  const oldest = shown.at(-1)
  const value = (x: Backup) => x.stored ?? x.bytes
  const good = shown.filter((x) => x.tone === "ok")
  return (
    <Section
      title={j.job}
      action={
        <span className="flex flex-wrap items-center gap-2">
          <span className="text-sm text-muted-foreground">{j.schedule ? timingText(j.schedule) : "No schedule"}{j.next && `, next ${until(j.next, now)}`}</span>
          <Button variant="outline" onClick={() => open({ kind: "schedule", app: j.app, job: j.job, schedule: j.schedule, pushed: j.host === undefined })}>
            <CalendarClockIcon data-icon="inline-start" />
            {j.host === undefined ? "Late alert" : "Schedule"}
          </Button>
          {j.host !== undefined && !j.running && <RunButton app={j.app} job={j.job} variant="outline" />}
          {j.running && <State tone="ok">Backing up now, {formatBytes(j.running.bytes)} so far</State>}
        </span>
      }
    >
      {error ? (
        <Failed what={`the history of ${j.job}`} error={error} />
      ) : loading ? (
        <Waiting what={`the history of ${j.job}`} />
      ) : !b || !oldest ? (
        <p className="py-3 text-sm text-muted-foreground">No backup yet.</p>
      ) : (
        <div className="grid gap-x-10 gap-y-4 pt-4 lg:grid-cols-[minmax(0,1fr)_22rem]">
          <div className="min-w-0">
            <DayBars
              label={`Backups of ${jobID(j)}, oldest first`}
              picked={b.id}
              onPick={setPicked}
              bars={[...shown].reverse().map((x) => ({ id: x.id, tone: x.tone, value: value(x), title: `${clock(x.at, now)}: ${x.problem ?? `${formatBytes(value(x))}${x.stored === undefined ? "" : " new"}`}` }))}
            />
            <div className="flex justify-between pt-1.5 text-sm text-muted-foreground tabular-nums">
              <span>{dayName(oldest.at)}</span>
              <span className="hidden sm:inline">
                {j.host === undefined ? "Size of each backup" : "New data in each backup"}. {good.length} good, {shown.length - good.length} failed
              </span>
              <span>{dayName(shown[0].at)}</span>
            </div>
          </div>
          <div className="flex flex-col gap-3">
            <div className="flex items-center justify-between gap-2">
              <h3 className="font-semibold tabular-nums">{clock(b.at, now)}</h3>
              <span className="flex gap-1">
                <Button variant="ghost" size="icon" aria-label="The backup before" disabled={at >= shown.length - 1} onClick={() => setPicked(shown[at + 1].id)}>
                  <ChevronLeftIcon />
                </Button>
                <Button variant="ghost" size="icon" aria-label="The backup after" disabled={at === 0} onClick={() => setPicked(shown[at - 1].id)}>
                  <ChevronRightIcon />
                </Button>
              </span>
            </div>
            <div aria-live="polite" className="text-sm">
              <State tone={b.tone}>{b.problem ?? (b.tone === "idle" ? "Cancelled" : "Backed up")}</State>
              <p className="mt-1 break-words text-muted-foreground tabular-nums">
                {b.problem
                  ? b.error && `${sentence(b.error)}.`
                  : `${b.files.toLocaleString("en-US")} files, ${formatBytes(b.bytes)}${b.stored === undefined ? "" : `, ${formatBytes(b.stored)} of it new`}${b.tookMs ? `. Took ${took(b.tookMs)}` : ""}.`}
              </p>
            </div>
            {b.tag && b.tone === "ok" ? (
              <Button className="self-start" variant={first ? "default" : "outline"} onClick={() => open({ kind: "restore", snapshot: { app: j.app, job: j.job, tag: b.tag! }, committed: new Date(b.at).toISOString() })}>
                <RotateCcwIcon data-icon="inline-start" />
                Restore this one
              </Button>
            ) : (
              good[0] && (
                <Button className="self-start" variant="outline" onClick={() => setPicked(good[0].id)}>
                  Go to the last good one
                </Button>
              )
            )}
          </div>
        </div>
      )}
    </Section>
  )
}
