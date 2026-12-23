import { ArchiveIcon, CalendarClockIcon, ChartColumnIcon, FileCheckIcon, HardDriveIcon, ListIcon, RotateCcwIcon } from "lucide-react"
import { cn } from "cn"

import { Button } from "@/components/ui/button"
import { timeAgo } from "@/lib/format"

import { RunButton } from "../actions"
import { clock, Failed } from "../bits"
import { LineChart, PickBars, Split, Ticks } from "../charts"
import { useOpen } from "../dialogs"
import { backupStats, DAY, pct, runStats, size, sizeText, storage } from "../metrics"
import { Go, to, useGo } from "../route"
import { useBackupView, type BackupView } from "../views"
import { anyLoading, backupJobs, byTone, firstError, jobID, span, useWorld, type World } from "../world"
import { btn, Chip, Dot, Figure, Grid, Loading, mono, Panel, RowLink, Status, Table, Td, Tr } from "./parts"
import { Blank, JobBars, scheduleWords } from "./servers"
import { Frame } from "./shell"

const inTime = (at: number, now: number) => (at - now < 60_000 ? "now" : `in ${span(at - now)}`)

export function BackupsScreen() {
  const w = useWorld()
  const go = useGo()
  const error = firstError(w.apps, w.pulls, w.runs)
  const jobs = backupJobs(w).sort(byTone)
  return (
    <Frame title="Backups" icon={ArchiveIcon} actions={<Button variant="outline" className="h-8 rounded-[6px] bg-card px-2.5 text-[12.5px] dark:bg-card" onClick={() => go(to.proposed("restore"))}><RotateCcwIcon data-icon="inline-start" />Restore</Button>}>
      {error ? (
        <div className="p-5"><Failed what="backups" error={error} /></div>
      ) : anyLoading(w.apps, w.pulls, w.schedules, w.runs, w.history) ? (
        <Loading what="backups" />
      ) : jobs.length === 0 ? (
        <Blank text="No backups yet" label="Set up a backup" run={() => go(to.proposed("set-up"))} />
      ) : (
        <Grid rows={2}>
          <Figures w={w} />
          <Growth w={w} />
          <Panel title="Every backup" icon={ListIcon} className="pb-0 lg:col-span-12 xl:col-span-9">
            <Table head={[{ name: "Backup" }, { name: "From", className: "hidden md:table-cell" }, { name: "Runs", className: "hidden sm:table-cell" }, { name: "Size", className: "hidden sm:table-cell" }, { name: "Last good" }, { name: "Next", className: "hidden md:table-cell" }, { name: "State" }, { name: "", className: "hidden lg:table-cell" }]}>
              {jobs.map((j) => {
                const last = j.runs.find((r) => r.state === "done")
                return (
                  <Tr key={jobID(j)}>
                    <Td><RowLink to={`${to.backup(j.app)}?job=${encodeURIComponent(j.job)}`} tone={j.tone}>{jobID(j)}</RowLink></Td>
                    <Td className="hidden md:table-cell"><Chip>{j.host === undefined ? "itself" : j.host || "this Mac"}</Chip></Td>
                    <Td className="hidden sm:table-cell"><JobBars j={j} /></Td>
                    <Td className={cn(mono, "hidden sm:table-cell")}>{last ? sizeText(last.bytes) : "-"}</Td>
                    <Td className={cn(mono, j.tone === "bad" && "text-bad-text", j.tone === "warn" && "text-warn-text")}>{j.lastGood ? timeAgo(new Date(j.lastGood).toISOString(), w.now) : "-"}</Td>
                    <Td className={cn(mono, "hidden text-muted-foreground md:table-cell")}>{j.next ? inTime(j.next, w.now) : "-"}</Td>
                    <Td><Status tone={j.tone}>{j.words}</Status></Td>
                    <Td className="hidden text-right lg:table-cell">{j.host !== undefined && j.tone !== "idle" && <RunButton app={j.app} job={j.job} label="Run" variant="outline" size="xs" className={cn(btn, "relative z-[1]")} disabled={!!j.running} />}</Td>
                  </Tr>
                )
              })}
            </Table>
          </Panel>
          <ByApp w={w} />
        </Grid>
      )}
    </Frame>
  )
}

function Figures({ w }: { w: World }) {
  const b = backupStats(w)
  const s = storage(w)
  const week = runStats(w, 7 * 24)
  const month = runStats(w, 30 * 24)
  const [value, unit] = size(s.total)
  const days = Array.from({ length: 30 }, (_, i) => {
    const from = w.now - (30 - i) * DAY
    const runs = (w.runs.data?.runs ?? []).filter((r) => Date.parse(r.started) > from && Date.parse(r.started) <= from + DAY && r.state !== "running")
    return { from, bad: runs.filter((r) => r.state !== "done").length, good: runs.filter((r) => r.state === "done").length }
  })
  return (
    <Panel className="lg:col-span-7 xl:col-span-6">
      <div className="grid grid-cols-3 gap-4">
        <Figure label="Up to date" value={`${b.good}/${b.on}`} sub={[b.failing && `${b.failing} failing`, b.late && `${b.late} late`].filter(Boolean).join(", ") || "All good"} subTone={b.failing ? "bad" : b.late ? "warn" : "ok"} />
        <Figure label="Stored" value={value} unit={unit} sub={s.month === undefined ? "On this Mac" : `+${sizeText(s.month)} a month`} />
        <Figure label="Next run" value={b.next?.next ? span(b.next.next - w.now).split(" ")[0] : "-"} unit={b.next?.next ? span(b.next.next - w.now).split(" ").slice(1).join(" ") : ""} sub={b.next ? jobID(b.next) : "Nothing planned"} />
      </div>
      <div className="mt-auto pt-6">
        <div className="flex items-baseline justify-between text-[13px] font-medium">30 days<span className={cn(mono, "text-muted-foreground")}>{month.good} good, {month.failed} failed</span></div>
        <div role="img" aria-label={`30 days: ${month.good} runs good, ${month.failed} failed. This week ${week.failed} failed.`} className="mt-2.5 flex h-9 items-end gap-[3px]">
          {days.map((d) => (
            <span key={d.from} title={`${clock(d.from + DAY, w.now)}: ${d.good} good, ${d.bad} failed`} className="flex h-full flex-1 flex-col justify-end gap-px">
              {d.bad > 0 && <span className="w-full rounded-[1px] bg-bad" style={{ height: Math.min(18, 5 + d.bad * 3) }} />}
              <span className="w-full rounded-[1px]" style={{ height: d.good ? `${Math.min(70, 22 + d.good * 1.4)}%` : 2, background: d.good ? "var(--chart-line)" : "var(--chart-rest)" }} />
            </span>
          ))}
        </div>
      </div>
    </Panel>
  )
}

function Growth({ w }: { w: World }) {
  const s = storage(w)
  return (
    <Panel title="Storage" icon={ChartColumnIcon} className="lg:col-span-5 xl:col-span-6" tools={<span className={cn(mono, "text-muted-foreground")}>30d</span>}>
      <LineChart smooth height={176} values={s.trend} from={w.now - 29 * DAY} to={w.now} format={sizeText} label="Size of all backups, 30 days" className="mt-auto" />
    </Panel>
  )
}

function ByApp({ w }: { w: World }) {
  const s = storage(w)
  const biggest = s.apps[0]?.bytes ?? 1
  return (
    <Panel title="By app" icon={HardDriveIcon} className="lg:col-span-12 xl:col-span-3">
      <ul className="flex flex-col gap-3.5">
        {s.apps.map((a) => (
          <li key={a.name}>
            <div className="mb-1.5 flex justify-between text-[12.5px]"><Go to={to.backup(a.name)} className="font-medium outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring">{a.name}</Go><span className={mono}>{sizeText(a.bytes)}</span></div>
            <Ticks part={a.bytes / biggest} />
          </li>
        ))}
      </ul>
      {s.disk && (
        <div className="mt-auto pt-6">
          <Split gap={0} label="This Mac's disk" parts={[{ name: "Used", value: s.disk - (s.free ?? 0), color: "var(--chart-line)" }, { name: "Free", value: s.free ?? 0, color: "var(--chart-rest)" }]} />
          <div className="mt-1.5 flex justify-between text-[12px] text-muted-foreground"><span>Disk {pct((100 * (s.disk - (s.free ?? 0))) / s.disk, 0)}</span><span>{sizeText(s.free)} free</span></div>
        </div>
      )}
    </Panel>
  )
}

export function BackupScreen({ name }: { name: string }) {
  const w = useWorld()
  const open = useOpen()
  const v = useBackupView(w, name)
  const { app, job, picked } = v
  const error = firstError(w.apps, w.pulls, w.runs) ?? v.error
  const up = { to: to.backups, label: "Backups" }
  if (error || !app || !job || v.loading)
    return (
      <Frame title={name} up={up} icon={ArchiveIcon}>
        {error ? <div className="p-5"><Failed what="this backup" error={error} /></div> : anyLoading(w.apps, w.pulls, w.runs) || v.loading ? <Loading what={name} /> : <Blank text={app ? "No backup in it yet" : `No app ${name}`} />}
      </Frame>
    )
  const [stored, unit] = size(app.app?.storedBytes)
  const [last, lastUnit] = size(v.lastGood?.bytes)
  const pushed = job.host === undefined
  const most = Math.max(1, ...v.shown.map((b) => b.stored ?? 0))
  return (
    <Frame
      title={name}
      icon={ArchiveIcon}
      up={up}
      state={<Status tone={job.tone} className="ml-1 max-sm:hidden">{job.words}</Status>}
      actions={
        <>
          <Button variant="outline" className="h-8 rounded-[6px] bg-card px-2.5 text-[12.5px] max-sm:hidden dark:bg-card" onClick={() => open({ kind: "schedule", app: name, job: job.job, schedule: job.schedule, pushed })}><CalendarClockIcon data-icon="inline-start" />Schedule</Button>
          {!pushed && <RunButton app={name} job={job.job} label="Run now" className="h-8 rounded-[6px] px-2.5 text-[12.5px]" disabled={!!job.running} />}
        </>
      }
    >
      <Grid rows={3}>
        <Panel className="lg:col-span-12">
          <div className="grid grid-cols-2 gap-x-4 gap-y-5 md:grid-cols-5">
            <Figure label="Last good" value={v.lastGood ? timeAgo(new Date(v.lastGood.at).toISOString(), w.now).split(" ")[0] : "-"} unit={v.lastGood ? timeAgo(new Date(v.lastGood.at).toISOString(), w.now).split(" ").slice(1).join(" ") : ""} tone={job.tone === "bad" || job.tone === "warn" ? job.tone : undefined} sub={v.lastGood ? clock(v.lastGood.at, w.now) : "None"} />
            <Figure label="Size" value={last} unit={lastUnit} sub={v.lastGood ? `${v.lastGood.files.toLocaleString("en-GB")} files` : "-"} />
            <Figure label="Good runs" value={pct(v.shown.length ? (100 * v.streak) / v.shown.length : undefined, 0)} sub={`Last ${v.shown.length}`} />
            <Figure label="Next" value={job.next ? span(job.next - w.now).split(" ")[0] : "-"} unit={job.next ? span(job.next - w.now).split(" ").slice(1).join(" ") : ""} sub={scheduleWords(job)} />
            <Figure label="On disk" value={stored} unit={unit} sub="All jobs" className="max-md:hidden" />
          </div>
        </Panel>
        <Panel title={pushed ? "Size of each backup" : "New data in each run"} icon={ChartColumnIcon} className="lg:col-span-8 xl:col-span-9" tools={app.jobs.length > 1 && <Jobs v={v} />}>
          <PickBars bars={v.bars} picked={picked?.id} onPick={v.pick} now={w.now} format={sizeText} height={210} label="Backups, oldest first" radius={1} />
        </Panel>
        <Panel title={picked ? clock(picked.at, w.now) : "Backup"} icon={FileCheckIcon} className="lg:col-span-4 xl:col-span-3" tools={picked && <Status tone={picked.tone}>{picked.tone === "bad" ? "Failed" : "Good"}</Status>}>
          {picked && <RunDetail v={v} app={name} job={job.job} />}
        </Panel>
        <Panel title="Runs" icon={ListIcon} className="pb-0 lg:col-span-12">
          <Table head={[{ name: "When" }, { name: "Files", className: "hidden sm:table-cell" }, { name: "Size" }, { name: "New", className: "hidden sm:table-cell" }, { name: "Took", className: "hidden sm:table-cell" }, { name: "Result" }]}>
            {v.shown.slice(0, 12).map((b) => (
              <Tr key={b.id} className={cn(b.id === picked?.id && "bg-muted")}>
                <Td>
                  <button type="button" onClick={() => v.pick(b.id)} aria-pressed={b.id === picked?.id} className={cn(mono, "flex items-center gap-2.5 font-medium outline-none after:absolute after:inset-0 focus-visible:after:ring-2 focus-visible:after:ring-ring focus-visible:after:ring-inset")}><Dot tone={b.tone} />{clock(b.at, w.now)}</button>
                </Td>
                <Td className={cn(mono, "hidden sm:table-cell")}>{b.tone === "bad" ? "-" : b.files.toLocaleString("en-GB")}</Td>
                <Td className={mono}>{b.tone === "bad" ? "-" : sizeText(b.bytes)}</Td>
                <Td className="hidden sm:table-cell">
                  <span className="flex items-center gap-3">
                    <span className={cn(mono, "w-16")}>{b.tone === "bad" || b.stored === undefined ? "-" : sizeText(b.stored)}</span>
                    {b.tone !== "bad" && b.stored !== undefined && <span className="hidden w-32 lg:block"><Ticks part={b.stored / most} className="h-1.5" /></span>}
                  </span>
                </Td>
                <Td className={cn(mono, "hidden text-muted-foreground sm:table-cell")}>{b.tookMs ? took(b.tookMs) : "-"}</Td>
                <Td><Status tone={b.tone}>{b.problem ?? "Good"}</Status></Td>
              </Tr>
            ))}
          </Table>
        </Panel>
      </Grid>
    </Frame>
  )
}

export const took = (ms: number) => (ms < 90_000 ? `${Math.round(ms / 1000)} s` : span(ms))

function Jobs({ v }: { v: BackupView }) {
  return (
    <div role="group" aria-label="Job" className="flex rounded-[5px] border border-input p-px">
      {v.app!.jobs.map((j) => (
        <button key={j.job} type="button" aria-pressed={j === v.job} onClick={() => v.setJob(j.job)} className={cn("h-5.5 rounded-[4px] px-2 text-[12px] font-medium outline-none focus-visible:ring-2 focus-visible:ring-ring", j === v.job ? "bg-primary text-primary-foreground" : "hover:bg-muted")}>{j.job}</button>
      ))}
    </div>
  )
}

function RunDetail({ v, app, job }: { v: BackupView; app: string; job: string }) {
  const open = useOpen()
  const b = v.picked!
  if (b.tone === "bad")
    return (
      <div className="flex flex-1 flex-col gap-3 text-[12.5px]">
        <p className="font-medium text-bad-text">{b.problem}</p>
        {b.error && <pre className="rounded-[6px] border border-border bg-background p-2.5 font-mono text-[11px] leading-4 whitespace-pre-wrap">{b.error}</pre>}
        {v.lastGood && <Button variant="outline" className={cn(btn, "mt-auto h-8 self-start px-3")} onClick={() => v.pick(v.lastGood!.id)}>Go to the last good one</Button>}
      </div>
    )
  const rows: [string, string][] = [["Files", b.files.toLocaleString("en-GB")], ["Size", sizeText(b.bytes)], ["New", b.stored === undefined ? "-" : sizeText(b.stored)], ["Took", b.tookMs ? took(b.tookMs) : "-"]]
  return (
    <div className="flex flex-1 flex-col">
      <dl className="flex flex-col text-[12.5px]">
        {rows.map(([k, x]) => <div key={k} className="flex justify-between border-b border-[var(--chart-grid)] py-1.75 last:border-0"><dt className="text-muted-foreground">{k}</dt><dd className={mono}>{x}</dd></div>)}
      </dl>
      {b.tag && <Button variant="outline" className={cn(btn, "mt-auto h-8 w-full")} onClick={() => open({ kind: "restore", snapshot: { app, job, tag: b.tag! }, committed: new Date(b.at).toISOString() })}><RotateCcwIcon data-icon="inline-start" />Restore</Button>}
    </div>
  )
}
