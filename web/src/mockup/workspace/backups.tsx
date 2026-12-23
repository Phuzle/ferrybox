import { cn } from "cn"
import { CalendarClockIcon, RotateCcwIcon } from "lucide-react"

import { Button } from "@/components/ui/button"
import { timeAgo } from "@/lib/format"

import { RunButton } from "../actions"
import { clock, Failed } from "../bits"
import { LineChart, PickBars } from "../charts"
import { useOpen } from "../dialogs"
import { DAY, pct, size, sizeText, storage } from "../metrics"
import { to, useGo } from "../route"
import { fromWord, scheduleWords, took, useBackupView, type BackupView } from "../views"
import { anyLoading, backupApps, firstError, span, useWorld, type World } from "../world"
import { Start } from "./home"
import { Cell, Cells, Facts, Figure, Figures, first, ListLoading, Loading, Quiet, second, Segments, Table, TabPanel, Tabs, Tag, Td, Tr, useTab } from "./parts"
import { Group, Item, List, Open } from "./shell"

export function BackupsScreen() {
  return <Backups />
}
export function BackupScreen({ name }: { name: string }) {
  return <Backups name={name} />
}

function Backups({ name }: { name?: string }) {
  const w = useWorld()
  const go = useGo()
  const apps = backupApps(w)
  const error = firstError(w.apps, w.pulls, w.runs)
  const waiting = anyLoading(w.apps, w.pulls, w.schedules, w.runs, w.history)
  const shown = name ?? apps[0]?.name
  if (error) return <Open title="Backups"><div className="p-5"><Failed what="backups" error={error} /></div></Open>
  if (!waiting && apps.length === 0) return <Open title="Backups"><Start /></Open>
  const groups = [
    { title: "Trouble", items: apps.filter((a) => a.tone === "bad" || a.tone === "warn") },
    { title: "Up to date", items: apps.filter((a) => a.tone === "ok") },
    { title: "Off", items: apps.filter((a) => a.tone === "idle") },
  ].filter((g) => g.items.length)
  return (
    <>
      <List title="Backups" count={waiting ? undefined : apps.length} away={!!name} foot={<Button variant="outline" className={second} onClick={() => go(to.proposed("restore"))}><RotateCcwIcon data-icon="inline-start" />Restore</Button>}>
        {waiting ? <ListLoading /> : groups.map((g) => (
          <Group key={g.title} title={g.title} count={g.items.length}>
            {g.items.map((a) => <Item key={a.name} to={to.backup(a.name)} on={a.name === shown} tone={a.tone} name={a.name} line={a.jobs[0]?.lastGood ? timeAgo(new Date(a.jobs[0].lastGood).toISOString(), w.now) : "No backup yet"} side={sizeText(a.app?.storedBytes)} />)}
          </Group>
        ))}
      </List>
      {waiting || !shown ? <Open title={name ?? "Backups"} away={!name} back={{ to: to.backups, label: "backups" }}><Loading what="backups" /></Open> : <App key={shown} w={w} name={shown} away={!name} />}
    </>
  )
}

function App({ w, name, away }: { w: World; name: string; away: boolean }) {
  const open = useOpen()
  const v = useBackupView(w, name)
  const { app, job } = v
  const tabs = [{ id: "overview", name: "Overview" }, { id: "runs", name: "Runs", count: v.list.length }]
  const tab = useTab(tabs)
  const back = { to: to.backups, label: "backups" }
  if (v.error || !app || !job || v.loading)
    return <Open title={name} back={back} away={away}>{v.error ? <div className="p-5"><Failed what="this backup" error={v.error} /></div> : v.loading ? <Loading what={name} /> : <Quiet>{app ? "No backup in it yet" : `No app ${name}`}</Quiet>}</Open>
  const pushed = job.host === undefined
  return (
    <Open
      title={name}
      state={<Tag tone={job.tone}>{job.words}</Tag>}
      line={scheduleWords(job)}
      back={back}
      away={away}
      actions={
        <>
          <Button variant="outline" className={cn(second, "max-sm:hidden")} onClick={() => open({ kind: "schedule", app: name, job: job.job, schedule: job.schedule, pushed })}><CalendarClockIcon data-icon="inline-start" />Schedule</Button>
          {!pushed && <RunButton app={name} job={job.job} label="Run now" className={first} disabled={!!job.running} />}
        </>
      }
      tabs={<Tabs tabs={tabs} value={tab} />}
    >
      <TabPanel id={tab}>{tab === "runs" ? <Cells><Cell title="Runs" className="md:col-span-12" tools={<Jobs v={v} />}><Runs v={v} w={w} n={30} /></Cell></Cells> : <Overview w={w} v={v} />}</TabPanel>
    </Open>
  )
}

const Jobs = ({ v }: { v: BackupView }) => (v.app!.jobs.length > 1 ? <Segments label="Job" value={v.job!.job} options={v.app!.jobs.map((j) => ({ id: j.job, name: j.job }))} onPick={v.setJob} /> : null)

function Overview({ w, v }: { w: World; v: BackupView }) {
  const job = v.job!
  const name = v.app!.name
  const [n, unit] = size(v.lastGood?.bytes)
  const last = v.lastGood ? timeAgo(new Date(v.lastGood.at).toISOString(), w.now).split(" ") : undefined
  const next = job.next ? span(job.next - w.now).split(" ") : undefined
  const s = storage(w)
  const trend = w.history.data?.storage?.apps[name] ?? []
  const stored = v.app!.app?.storedBytes
  return (
    <Cells rows={3}>
      <Figures>
        <Figure label="Last good" value={last?.[0] ?? "None"} unit={last?.slice(1).join(" ")} tone={job.tone === "bad" || job.tone === "warn" ? job.tone : undefined} foot={v.lastGood ? clock(v.lastGood.at, w.now) : ""} />
        <Figure label="Size" value={n} unit={unit} foot={v.lastGood ? `${v.lastGood.files.toLocaleString("en-GB")} files` : ""} />
        <Figure label="Good runs" value={pct(v.shown.length ? (100 * v.streak) / v.shown.length : undefined, 0)} foot={`Last ${v.shown.length}`} />
        <Figure label="Next" value={next?.[0] ?? "-"} unit={next?.slice(1).join(" ")} foot={job.next ? clock(job.next, w.now) : "Not planned here"} />
      </Figures>
      <Cell title={job.host === undefined ? "Size of each backup" : "New data in each run"} className="md:col-span-12 xl:col-span-8" tools={<Jobs v={v} />}>
        <PickBars bars={v.bars} picked={v.picked?.id} onPick={v.pick} now={w.now} format={sizeText} height={220} label="Backups, oldest first" radius={1} color="var(--chart-line)" />
      </Cell>
      {v.picked && <Run v={v} now={w.now} className="md:col-span-12 xl:col-span-4" />}
      <Cell title="Stored" note={`${sizeText(stored)}, ${pct(stored && s.total ? (100 * stored) / s.total : undefined, 0).replace(/^0%/, "under 1%")} of all`} className="md:col-span-7 xl:col-span-8">
        <LineChart grid="rows" height={190} values={trend} from={w.now - Math.max(1, trend.length - 1) * DAY} to={w.now} format={sizeText} label={`Size of ${name}, 30 days`} />
      </Cell>
      <Cell title="Info" className="md:col-span-5 xl:col-span-4">
        <Facts items={[["From", fromWord(job)], ["When", scheduleWords(job)], ["Jobs", v.app!.jobs.map((j) => j.job).join(", ")], ["Disk", s.disk ? `${sizeText(s.free)} free` : "-"]]} />
      </Cell>
    </Cells>
  )
}

function Run({ v, now, className }: { v: BackupView; now: number; className: string }) {
  const open = useOpen()
  const b = v.picked!
  const bad = b.tone === "bad"
  return (
    <Cell title={clock(b.at, now)} className={className} tools={<Tag tone={b.tone}>{bad ? "Failed" : "Good"}</Tag>}>
      {bad ? (
        <>
          <p className="text-[13px] font-medium">{b.problem}</p>
          {b.error && <pre className="mt-3 rounded-[4px] bg-muted p-3 font-mono text-[11.5px] leading-4.5 whitespace-pre-wrap text-muted-foreground">{b.error}</pre>}
          {v.lastGood && <Button variant="outline" className={cn(second, "mt-auto w-full")} onClick={() => v.pick(v.lastGood!.id)}>Last good one</Button>}
        </>
      ) : (
        <>
          <Facts items={[["Files", b.files.toLocaleString("en-GB")], ["Size", sizeText(b.bytes)], ["New", b.stored === undefined ? "-" : sizeText(b.stored)], ["Took", b.tookMs ? took(b.tookMs) : "-"]]} />
          {b.tag && <Button variant="outline" className={cn(second, "mt-auto w-full max-xl:mt-4")} onClick={() => open({ kind: "restore", snapshot: { app: v.app!.name, job: v.job!.job, tag: b.tag! }, committed: new Date(b.at).toISOString() })}><RotateCcwIcon data-icon="inline-start" />Restore</Button>}
        </>
      )}
    </Cell>
  )
}

function Runs({ v, w, n }: { v: BackupView; w: World; n: number }) {
  return (
    <Table head={[{ name: "When" }, { name: "Files", className: "hidden sm:table-cell" }, { name: "Size" }, { name: "New", className: "hidden sm:table-cell" }, { name: "Took", className: "hidden sm:table-cell" }, { name: "Result" }]}>
      {v.shown.slice(0, n).map((b) => (
        <Tr key={b.id}>
          <Td className="font-medium">{clock(b.at, w.now)}</Td>
          <Td className="hidden sm:table-cell">{b.tone === "bad" ? "-" : b.files.toLocaleString("en-GB")}</Td>
          <Td>{b.tone === "bad" ? "-" : sizeText(b.bytes)}</Td>
          <Td className="hidden sm:table-cell">{b.tone === "bad" || b.stored === undefined ? "-" : `+${sizeText(b.stored)}`}</Td>
          <Td className="hidden text-muted-foreground sm:table-cell">{b.tookMs ? took(b.tookMs) : "-"}</Td>
          <Td><Tag tone={b.tone}>{b.problem ? "Failed" : "Good"}</Tag></Td>
        </Tr>
      ))}
    </Table>
  )
}
