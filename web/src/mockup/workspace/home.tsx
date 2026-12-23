import * as React from "react"
import { cn } from "cn"

import { Button } from "@/components/ui/button"
import { timeAgo } from "@/lib/format"

import { NeedAction } from "../actions"
import { Failed } from "../bits"
import { LineChart, Split, Strip, Ticks } from "../charts"
import { useOpen } from "../dialogs"
import { answerText, answerTime, backupStats, cells, DAY, fleet, hostFigures, median, pct, signed, signInLeft, sizeText, storage, timesOf, tunnelStats } from "../metrics"
import { Go, to, useGo } from "../route"
import { activity, inTime, kindIcon, kindWord } from "../views"
import { anyLoading, backupJobs, byTone, hostTone, jobID, needs, servers, signIns, unread, useWorld, type Moment, type World } from "../world"
import { btn, Cell, Cells, Figure, Figures, first, Loading, Mark, Quiet, second, Segments, TabPanel, Tabs, toneInk, useTab } from "./parts"
import { Group, Item, List, Open } from "./shell"

export type Long = "day" | "week"
const longs: { id: Long; name: string }[] = [{ id: "day", name: "24h" }, { id: "week", name: "7d" }]

export function HomeScreen() {
  const w = useWorld()
  const lost = unread(w)
  const waiting = anyLoading(w.hosts, w.runs, w.signIns, w.history)
  const nothing = !lost && !waiting && servers(w).length === 0
  const ready = !lost && !waiting && !nothing
  const f = fleet(w)
  const tabs = [{ id: "overview", name: "Overview" }, { id: "activity", name: "Activity", count: activity(w, 24, 60).length }]
  const tab = useTab(tabs)
  if (!ready)
    return <Open title="Home">{lost ? <div className="p-5"><Failed what={lost.what} error={lost.error} /></div> : waiting ? <Loading what="everything" /> : <Start />}</Open>
  return (
    <>
      <div className="contents max-lg:hidden"><Inbox w={w} /></div>
      <Open title="Home" line={`${f.up} of ${f.all} servers up`} tabs={<Tabs tabs={tabs} value={tab} />}>
        <TabPanel id={tab}>{tab === "activity" ? <Cells><Cell className="md:col-span-12"><Events list={activity(w, 24, 60)} now={w.now} /></Cell></Cells> : <Overview w={w} />}</TabPanel>
      </Open>
    </>
  )
}

function NeedRows({ w }: { w: World }) {
  return needs(w).map((n) => {
    const Icon = kindIcon[n.kind]
    return (
      <li key={n.id} className="border-t border-border px-5 py-3 first:border-t-0">
        <div className="flex items-center gap-2 text-[13.5px]">
          <Icon className={cn("size-4 shrink-0", toneInk[n.tone])} strokeWidth={1.75} aria-hidden />
          <Go to={n.to} data-item className="truncate rounded-[2px] font-medium outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring">{n.name}</Go>
          <span className={cn("ml-auto shrink-0 text-[12.5px] font-medium", toneInk[n.tone])}>{n.state}</span>
        </div>
        <div className="mt-1.5 flex items-center gap-2"><span className="min-w-0 flex-1 text-[12.5px] leading-snug text-muted-foreground">{n.line}</span><NeedAction need={n} variant="outline" size="sm" className={btn} /></div>
      </li>
    )
  })
}

function Inbox({ w }: { w: World }) {
  const list = needs(w)
  const next = backupJobs(w).filter((j) => j.next).sort((a, b) => a.next! - b.next!).slice(0, 5)
  return (
    <List title="Needs you" count={list.length || undefined}>
      {list.length ? <ul className="mb-6 border-y border-border bg-card"><NeedRows w={w} /></ul> : <p className="mb-6 px-5 text-[13px] text-muted-foreground">Nothing right now</p>}
      {next.length > 0 && <Group title="Next backups">{next.map((j) => <Item key={jobID(j)} to={`${to.backup(j.app)}?job=${encodeURIComponent(j.job)}`} tone={j.tone} name={jobID(j)} line={inTime(j.next!, w.now)} />)}</Group>}
    </List>
  )
}

function Overview({ w }: { w: World }) {
  const f = fleet(w)
  const t = tunnelStats(w)
  const b = backupStats(w)
  const s = storage(w)
  const [answer, unit] = answerTime(f.answer)
  const usual = median(timesOf(w, "week"))
  const list = servers(w).map((h) => ({ h, tone: hostTone(h) })).sort(byTone)
  const signed_ = signIns(w)
  return (
    <Cells rows={3}>
      <Figures>
        <Figure label="Uptime, 7 days" value={pct(f.uptime)} foot={f.uptimeChange !== undefined && f.uptimeChange < -0.05 ? <span className="text-bad-text">{signed(f.uptimeChange, " pts")} today</span> : "As usual"} />
        <Figure label="Answer time" value={answer} unit={unit} foot={usual === undefined ? "" : `Usually ${answerText(usual)}`} />
        <Figure label="Tunnels open" value={t.on ? <>{t.open}<span className="text-muted-foreground">/{t.on}</span></> : 0} foot={t.stuck ? <span className="text-warn-text">{t.stuck} stuck</span> : t.on ? "All open" : "None yet"} />
        <Figure label="Backups good" value={<>{b.good}<span className="text-muted-foreground">/{b.on}</span></>} foot={b.failing || b.late ? <span className="text-bad-text">{[b.failing && `${b.failing} failing`, b.late && `${b.late} late`].filter(Boolean).join(", ")}</span> : "All good"} />
      </Figures>
      {needs(w).length > 0 && <section className="col-span-full lg:hidden"><h2 className="px-5 pt-5 pb-1 text-[14px] font-medium">Needs you</h2><ul><NeedRows w={w} /></ul></section>}
      <AnswerCell w={w} className="md:col-span-12" height={190} />
      <Cell title="Servers" note="7 days" className="md:col-span-12 xl:col-span-7">
        <ul className="flex flex-1 flex-col justify-between gap-1">
          {list.map(({ h, tone }) => (
            <li key={h.name} className="grid h-7.5 grid-cols-[7.5rem_minmax(0,1fr)_3.25rem_3.5rem] items-center gap-3 text-[13px]">
              <Go to={to.server(h.name)} className="flex items-center gap-2.5 rounded-[2px] font-medium outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring"><Mark tone={tone} /><span className="truncate">{h.name}</span></Go>
              <Strip className="h-4" gap={2} radius={1} now={w.now} ok="bg-[color-mix(in_oklab,var(--chart-line)_38%,var(--card))]" label={`${h.name}, 7 days`} cells={cells(w.history.data?.hosts[h.name]?.spans, w.now - 7 * DAY, w.now, 42)} />
              <span className="text-right tabular-nums">{pct(hostFigures(w, h.name).uptime)}</span>
              <span className={cn("text-right tabular-nums", tone === "ok" ? "text-muted-foreground" : toneInk[tone])}>{tone === "bad" ? "down" : answerText(h.health.latency_ms)}</span>
            </li>
          ))}
        </ul>
      </Cell>
      <div className="grid gap-px !bg-border max-xl:md:grid-cols-2 md:col-span-12 xl:col-span-5 [&>*]:bg-card">
        <Cell title="Storage" note={`${sizeText(s.total)} of backups`}>
          {s.disk && <Split label="This Mac's disk" className="h-3" parts={[{ name: "Backups", value: s.total, color: "var(--primary)" }, { name: "Other files", value: s.other ?? 0, color: "var(--idle)" }, { name: "Free", value: s.free ?? 0, color: "var(--chart-rest)" }]} />}
          <div className="mt-2.5 flex justify-between text-[12.5px] text-muted-foreground"><span>{sizeText(s.free)} free</span>{s.month !== undefined && <span>+{sizeText(s.month)} a month</span>}</div>
        </Cell>
        <Cell title="AWS sign-ins">
          {signed_.length === 0 ? <Quiet>None yet</Quiet> : (
            <ul className="flex flex-col gap-3">
              {signed_.map((x) => <li key={x.session.name}><div className="mb-1.5 flex justify-between text-[13px]"><Go to={to.signIn(x.session.name)} className="font-medium outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring">{x.session.name}</Go><span className={cn("tabular-nums", x.tone === "ok" ? "text-muted-foreground" : toneInk[x.tone])}>{x.words}</span></div><Ticks part={signInLeft(x.ends, w.now)} tone={x.tone} /></li>)}
            </ul>
          )}
        </Cell>
      </div>
    </Cells>
  )
}

export function AnswerCell({ w, name, className, height = 210 }: { w: World; name?: string; className?: string; height?: number }) {
  const [long, setLong] = React.useState<Long>("day")
  const values = timesOf(w, long, name)
  const usual = name ? hostFigures(w, name).usual : median(timesOf(w, "week"))
  return (
    <Cell title="Answer time" note={`usually ${answerText(usual)}`} className={className} tools={<Segments label="Time" value={long} options={longs} onPick={setLong} />}>
      <LineChart grid="rows" height={height} points={long === "day" ? 144 : 168} values={values} from={w.now - (long === "day" ? DAY : 7 * DAY)} to={w.now} format={answerText} label={`Answer time of ${name ?? "all servers"}`} className="-ml-2 w-[calc(100%+0.5rem)]" />
    </Cell>
  )
}

export function Events({ list, now, bare }: { list: (Moment & { times: number })[]; now: number; bare?: boolean }) {
  if (!list.length) return <Quiet>Quiet</Quiet>
  return (
    <ul className="flex flex-col text-[13px]">
      {list.map((m) => (
        <li key={m.id} className="flex min-h-9 items-center gap-3 border-b border-border py-1.5 last:border-0">
          <Mark tone={m.tone} />
          <Go to={m.to} className="min-w-0 truncate font-medium outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring">{m.what}</Go>
          {!bare && <span className="truncate text-muted-foreground max-sm:hidden">{kindWord[m.kind]}{m.detail && `, ${m.detail}`}{m.times > 1 && `, ${m.times} times`}</span>}
          <span className="ml-auto shrink-0 text-[12.5px] text-muted-foreground tabular-nums">{timeAgo(new Date(m.at).toISOString(), now)}</span>
        </li>
      ))}
    </ul>
  )
}

export function Start() {
  const open = useOpen()
  const go = useGo()
  const steps = [
    { title: "Add a server", text: "Its name and address.", label: "Add server", run: () => open({ kind: "server" }) },
    { title: "Open a tunnel", text: "A port there, on this Mac.", label: "New tunnel", run: () => open({ kind: "tunnel" }) },
    { title: "Keep a backup", text: "On this Mac, every night.", label: "Set up", run: () => go(to.proposed("set-up")) },
  ]
  return (
    <ol className="mx-auto w-full max-w-xl px-5 pt-[10vh]">
      {steps.map((s, i) => (
        <li key={s.title} className="flex items-center gap-5 border-b border-border py-5 last:border-0">
          <span className={cn("grid size-9 shrink-0 place-items-center rounded-[4px] text-[14px] font-medium", i ? "bg-secondary text-muted-foreground" : "bg-primary text-primary-foreground")}>{i + 1}</span>
          <div className="flex-1"><h2 className="text-[15px] font-medium">{s.title}</h2><p className="text-[13px] text-muted-foreground">{s.text}</p></div>
          <Button variant={i ? "outline" : "default"} className={i ? second : first} onClick={s.run}>{s.label}</Button>
        </li>
      ))}
    </ol>
  )
}
