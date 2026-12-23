import { cn } from "cn"
import { CalendarClockIcon, RotateCcwIcon } from "lucide-react"

import { Button } from "@/components/ui/button"
import { timeAgo } from "@/lib/format"

import { RunButton } from "../actions"
import { clock, Failed } from "../bits"
import { LineChart, PickBars, Ring, RunBars, Spark, Strip } from "../charts"
import { useOpen } from "../dialogs"
import { backupStats, DAY, jobBars, pct, perDay, runStats, size, sizeText, storage } from "../metrics"
import { Go, to, useGo } from "../route"
import { fromWord, inTime, scheduleWords, took, useBackupView, type BackupView } from "../views"
import { anyLoading, backupJobs, byTone, firstError, jobID, span, useWorld, type World } from "../world"
import { Start } from "./home"
import { btn, Light, Loading, Panel, Pill, Quiet, RowLink, Segments, Stat, Table, Td, toneInk, Tr } from "./parts"
import { Frame } from "./shell"

const main = "h-9 rounded-[10px] px-3 text-[13px]"
const second = cn(main, "border-border bg-card dark:border-border dark:bg-card")

export function BackupsScreen() {
  const w = useWorld()
  const go = useGo()
  const error = firstError(w.apps, w.pulls, w.runs)
  const waiting = anyLoading(w.apps, w.pulls, w.schedules, w.runs, w.history)
  const jobs = backupJobs(w).sort(byTone)
  const b = backupStats(w)
  const s = storage(w)
  const week = runStats(w, 7 * 24)
  const [value, unit] = size(s.total)
  const next = b.next?.next ? span(b.next.next - w.now).split(" ") : undefined
  return (
    <Frame title="Backups" line={!error && !waiting && b.on > 0 && <><span className="text-ok-text">{b.good} good</span>{b.failing > 0 && <> · <span className="text-bad-text">{b.failing} failing</span></>}{b.late > 0 && <> · <span className="text-warn-text">{b.late} late</span></>}</>} actions={<Button variant="outline" className={second} onClick={() => go(to.proposed("restore"))}><RotateCcwIcon data-icon="inline-start" />Restore</Button>}>
      {error ? <Failed what="backups" error={error} /> : waiting ? <Loading what="backups" /> : jobs.length === 0 ? <Start /> : (
        <>
          <div className="grid grid-cols-2 gap-4 xl:grid-cols-4">
            <Stat label="Good" value={<>{b.good}<span className="text-muted-foreground">/{b.on}</span></>} foot={b.failing ? <span className="text-bad-text">{b.failing} failing</span> : "All of them"} chart={<Strip className="h-9 w-20" gap={3} radius={9} label="Backups by state" cells={jobs.filter((j) => j.tone !== "idle").reverse().map((j, i) => ({ from: i, tone: j.tone, title: `${jobID(j)}: ${j.words}` }))} />} />
            <Stat label="Stored" value={value} unit={unit} foot={s.month === undefined ? "On this Mac" : `+${sizeText(s.month)} a month`} />
            <Stat label="Runs, 7 days" value={week.all} foot={week.failed ? <span className="text-bad-text">{week.failed} failed</span> : "None failed"} chart={<RunBars n={7} color="var(--ok)" label="Runs by day" bars={perDay((w.runs.data?.runs ?? []).map((r) => Date.parse(r.started)), w.now)} />} />
            <Stat label="Next" value={next?.[0] ?? "-"} unit={next?.slice(1).join(" ")} foot={b.next ? jobID(b.next) : "Nothing planned"} />
          </div>
          <div className="grid gap-4 xl:grid-cols-[minmax(0,1.9fr)_minmax(0,1fr)]">
            <Panel title="Storage" note={<span className="text-[12px] text-muted-foreground">30 days</span>}>
              <LineChart grid="rows" height={200} values={s.trend} from={w.now - 29 * DAY} to={w.now} format={sizeText} label="Size of all backups, 30 days" className="mt-auto" />
            </Panel>
            <ByApp w={w} />
          </div>
          <Panel title="All backups" className="pb-1.5">
            <Table head={[{ name: "Backup" }, { name: "From", className: "hidden md:table-cell" }, { name: "Size", className: "hidden sm:table-cell" }, { name: "Last good", className: "hidden sm:table-cell" }, { name: "Next", className: "hidden xl:table-cell" }, { name: "Runs", className: "hidden sm:table-cell" }, { name: "State" }, { name: "", className: "hidden lg:table-cell" }]}>
              {jobs.map((j) => {
                const last = j.runs.find((r) => r.state === "done")
                return (
                  <Tr key={jobID(j)}>
                    <Td><RowLink to={`${to.backup(j.app)}?job=${encodeURIComponent(j.job)}`} tone={j.tone}>{jobID(j)}</RowLink></Td>
                    <Td className="hidden text-muted-foreground md:table-cell">{fromWord(j)}</Td>
                    <Td className="hidden sm:table-cell">{last ? sizeText(last.bytes) : "-"}</Td>
                    <Td className={cn("hidden sm:table-cell", (j.tone === "bad" || j.tone === "warn") && toneInk[j.tone])}>{j.lastGood ? timeAgo(new Date(j.lastGood).toISOString(), w.now) : "-"}</Td>
                    <Td className="hidden text-muted-foreground xl:table-cell">{j.next ? inTime(j.next, w.now) : "-"}</Td>
                    <Td className="hidden sm:table-cell"><RunBars n={16} color="var(--ok)" bars={jobBars(j, 16)} label={`Runs of ${jobID(j)}`} /></Td>
                    <Td><Pill tone={j.tone}>{j.words}</Pill></Td>
                    <Td className="hidden lg:table-cell">{j.host !== undefined && j.tone !== "idle" && <RunButton app={j.app} job={j.job} label="Run" variant="outline" size="sm" className={cn(btn, "relative z-[1]")} disabled={!!j.running} />}</Td>
                  </Tr>
                )
              })}
            </Table>
          </Panel>
        </>
      )}
    </Frame>
  )
}

function ByApp({ w }: { w: World }) {
  const s = storage(w)
  const used = s.disk ? (s.disk - (s.free ?? 0)) / s.disk : 0
  const most = s.apps[0]?.bytes ?? 1
  return (
    <Panel title="By app">
      <div className="flex flex-1 items-center gap-5">
        <Ring part={used} size={118} width={9} tone={used > 0.85 ? "warn" : "ok"} label={`This Mac's disk is ${pct(100 * used, 0)} full`}>
          <span className="text-[20px] leading-6 font-medium tabular-nums">{pct(100 * used, 0)}</span>
          <span className="text-[12px] text-muted-foreground">of disk</span>
        </Ring>
        <ul className="flex min-w-0 flex-1 flex-col gap-2.5 text-[12.5px]">
          {s.apps.slice(0, 5).map((a) => (
            <li key={a.name}>
              <div className="flex justify-between gap-2"><Go to={to.backup(a.name)} className="truncate outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring">{a.name}</Go><span className="text-muted-foreground tabular-nums">{sizeText(a.bytes)}</span></div>
              <div className="mt-1 h-1 rounded-full bg-[var(--chart-rest)]"><div className="h-full rounded-full bg-ok" style={{ width: `max(3px, ${(100 * a.bytes) / most}%)` }} /></div>
            </li>
          ))}
        </ul>
      </div>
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
    return <Frame title={name} up={up}>{error ? <Failed what="this backup" error={error} /> : anyLoading(w.apps, w.pulls, w.runs) || v.loading ? <Loading what={name} /> : <Quiet>{app ? "No backup in it yet" : `No app ${name}`}</Quiet>}</Frame>
  const pushed = job.host === undefined
  const [sizeNow, sizeUnit] = size(v.lastGood?.bytes)
  const last = v.lastGood ? timeAgo(new Date(v.lastGood.at).toISOString(), w.now).split(" ") : undefined
  const next = job.next ? span(job.next - w.now).split(" ") : undefined
  return (
    <Frame
      title={<span className="inline-flex items-center gap-2.5"><Light tone={job.tone} />{name}</span>}
      up={up}
      line={<><span className={toneInk[job.tone]}>{job.words}</span> · {scheduleWords(job)}</>}
      actions={
        <>
          <Button variant="outline" className={cn(second, "max-sm:hidden")} onClick={() => open({ kind: "schedule", app: name, job: job.job, schedule: job.schedule, pushed })}><CalendarClockIcon data-icon="inline-start" />Schedule</Button>
          {!pushed && <RunButton app={name} job={job.job} label="Run now" className={main} disabled={!!job.running} />}
        </>
      }
    >
      <div className="grid grid-cols-2 gap-4 xl:grid-cols-4">
        <Stat label="Last good" value={last?.[0] ?? "None"} unit={last?.slice(1).join(" ")} tone={job.tone === "bad" || job.tone === "warn" ? job.tone : undefined} foot={v.lastGood ? clock(v.lastGood.at, w.now) : ""} />
        <Stat label="Size" value={sizeNow} unit={sizeUnit} foot={v.lastGood ? `${v.lastGood.files.toLocaleString("en-GB")} files` : ""} chart={<Spark values={[...v.shown].reverse().filter((x) => x.tone !== "bad").map((x) => x.bytes)} width={104} height={40} points={30} label="Size of each backup" />} />
        <Stat label="Good runs" value={pct(v.shown.length ? (100 * v.streak) / v.shown.length : undefined, 0)} foot={`Last ${v.shown.length}`} chart={<Strip className="h-9 w-24" gap={2} radius={9} label="Runs, oldest first" cells={[...v.shown].reverse().slice(-20).map((x) => ({ from: x.at, tone: x.tone, title: `${clock(x.at, w.now)}: ${x.tone === "bad" ? "failed" : "good"}` }))} />} />
        <Stat label="Next" value={next?.[0] ?? "-"} unit={next?.slice(1).join(" ")} foot={job.next ? clock(job.next, w.now) : scheduleWords(job)} />
      </div>
      <div className="grid gap-4 xl:grid-cols-[minmax(0,2.4fr)_minmax(0,1fr)]">
        <Panel title={pushed ? "Size of each backup" : "New data in each run"} tools={app.jobs.length > 1 && <Segments label="Job" value={job.job} options={app.jobs.map((j) => ({ id: j.job, name: j.job }))} onPick={v.setJob} />}>
          <PickBars bars={v.bars} picked={picked?.id} onPick={v.pick} now={w.now} format={sizeText} height={232} label="Backups, oldest first" radius={4} color="linear-gradient(180deg, var(--ok), color-mix(in oklab, var(--ok) 45%, var(--card)))" />
        </Panel>
        {picked && <Run v={v} name={name} job={job.job} now={w.now} />}
      </div>
      <Panel title="Runs" className="pb-1.5">
        <Table head={[{ name: "When" }, { name: "Files", className: "hidden sm:table-cell" }, { name: "Size" }, { name: "New", className: "hidden sm:table-cell" }, { name: "Took", className: "hidden sm:table-cell" }, { name: "Result" }]}>
          {v.shown.slice(0, 10).map((b) => (
            <Tr key={b.id} className={cn(b.id === picked?.id && "bg-secondary/50")}>
              <Td><button type="button" onClick={() => v.pick(b.id)} aria-pressed={b.id === picked?.id} className="font-medium outline-none after:absolute after:inset-0 focus-visible:after:rounded-lg focus-visible:after:ring-2 focus-visible:after:ring-ring focus-visible:after:ring-inset">{clock(b.at, w.now)}</button></Td>
              <Td className="hidden text-muted-foreground sm:table-cell">{b.tone === "bad" ? "-" : b.files.toLocaleString("en-GB")}</Td>
              <Td>{b.tone === "bad" ? "-" : sizeText(b.bytes)}</Td>
              <Td className="hidden sm:table-cell">{b.tone === "bad" || b.stored === undefined ? "-" : `+${sizeText(b.stored)}`}</Td>
              <Td className="hidden text-muted-foreground sm:table-cell">{b.tookMs ? took(b.tookMs) : "-"}</Td>
              <Td><Pill tone={b.tone}>{b.problem ? "Failed" : "Good"}</Pill></Td>
            </Tr>
          ))}
        </Table>
      </Panel>
    </Frame>
  )
}

function Run({ v, name, job, now }: { v: BackupView; name: string; job: string; now: number }) {
  const open = useOpen()
  const b = v.picked!
  return (
    <Panel title={clock(b.at, now)} tools={<Pill tone={b.tone}>{b.tone === "bad" ? "Failed" : "Good"}</Pill>}>
      {b.tone === "bad" ? (
        <div className="flex flex-1 flex-col gap-3 text-[13px]">
          <p className="font-medium">{b.problem}</p>
          {b.error && <pre className="rounded-lg border border-border bg-background p-3 font-mono text-[11.5px] leading-4.5 whitespace-pre-wrap text-muted-foreground">{b.error}</pre>}
          {v.lastGood && <Button variant="outline" className={cn(btn, "mt-auto h-9 w-full")} onClick={() => v.pick(v.lastGood!.id)}>Last good one</Button>}
        </div>
      ) : (
        <>
          <dl className="flex flex-col text-[13px]">
            {([["Files", b.files.toLocaleString("en-GB")], ["Size", sizeText(b.bytes)], ["New", b.stored === undefined ? "-" : sizeText(b.stored)], ["Took", b.tookMs ? took(b.tookMs) : "-"]] as const).map(([k, x]) => <div key={k} className="flex justify-between border-b border-dashed border-border py-2.25 last:border-0"><dt className="text-muted-foreground">{k}</dt><dd className="font-medium tabular-nums">{x}</dd></div>)}
          </dl>
          {b.tag && <Button variant="outline" className={cn(btn, "mt-auto h-9 w-full")} onClick={() => open({ kind: "restore", snapshot: { app: name, job, tag: b.tag! }, committed: new Date(b.at).toISOString() })}><RotateCcwIcon data-icon="inline-start" />Restore</Button>}
        </>
      )}
    </Panel>
  )
}
