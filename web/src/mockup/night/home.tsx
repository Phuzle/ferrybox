import * as React from "react"
import { cn } from "cn"
import { ArchiveIcon, CableIcon, ServerIcon, TrendingDownIcon, TrendingUpIcon } from "lucide-react"

import { Button } from "@/components/ui/button"
import { timeAgo } from "@/lib/format"

import { NeedAction } from "../actions"
import { Failed } from "../bits"
import { LineChart, RunBars, Spark, Strip, toneLine } from "../charts"
import { useOpen } from "../dialogs"
import { answerText, answerTime, backupStats, DAY, fleet, hostFigures, jobBars, median, openTunnels, pct, signed, sizeText, timesOf, tunnelStats, worstCells } from "../metrics"
import { Go, to, useGo } from "../route"
import { activity, kindIcon, kindWord, serverView, stateWord } from "../views"
import { anyLoading, backupApps, byTone, hostTone, needs, servers, unread, useWorld, type Moment, type Tone, type World } from "../world"
import { btn, Light, linkBtn, Loading, Panel, Pill, Quiet, RowLink, Segments, Stat, Table, Td, toneInk, Tr } from "./parts"
import { Frame } from "./shell"

export type Long = "day" | "week"
export const longs: { id: Long; name: string }[] = [{ id: "day", name: "24h" }, { id: "week", name: "7d" }]
const lasts: Record<Long, number> = { day: DAY, week: 7 * DAY }

export function HomeScreen() {
  const w = useWorld()
  const [long, setLong] = React.useState<Long>("day")
  const lost = unread(w)
  const waiting = anyLoading(w.hosts, w.runs, w.signIns, w.history)
  const nothing = !lost && !waiting && servers(w).length === 0
  const f = fleet(w)
  const urgent = needs(w).filter((n) => n.tone === "bad").length
  const ready = !lost && !waiting && !nothing
  return (
    <Frame
      title="Overview"
      note={ready ? (long === "day" ? "Last 24 hours" : "Last 7 days") : undefined}
      line={ready && (
        <>
          <span className="text-ok-text">{f.up} of {f.all} up</span>
          {urgent > 0 && <><span aria-hidden> · </span><span className="text-bad-text">{urgent} urgent</span></>}
        </>
      )}
      actions={ready && <div className="max-sm:hidden"><Segments label="Time" value={long} options={longs} onPick={setLong} /></div>}
    >
      {waiting ? <Loading what="everything" /> : lost ? <Failed what={lost.what} error={lost.error} /> : nothing ? <Start /> : <Board w={w} long={long} />}
    </Frame>
  )
}

function Change({ value, unit, good, than }: { value: number; unit: string; good: "up" | "down"; than: string }) {
  if (Math.abs(value) < 0.05) return <>As usual</>
  const Icon = value > 0 ? TrendingUpIcon : TrendingDownIcon
  return (
    <span className="inline-flex items-center gap-1.5">
      <span className={cn("inline-flex items-center gap-1 font-medium", (value > 0) === (good === "up") ? "text-ok-text" : "text-bad-text")}><Icon className="size-3.5" aria-hidden />{signed(value, unit)}</span>
      {than}
    </span>
  )
}

function Board({ w, long }: { w: World; long: Long }) {
  const f = fleet(w)
  const t = tunnelStats(w)
  const b = backupStats(w)
  const times = timesOf(w, long)
  const usual = median(times)
  const [answer, unit] = answerTime(f.answer)
  const open = openTunnels(w)
  const runs = (w.runs.data?.runs ?? []).filter((r) => r.state !== "running").slice(0, 16).reverse()
  return (
    <>
      <div className="grid grid-cols-2 gap-4 xl:grid-cols-4">
        <Stat label="Uptime" value={pct(f.uptime)} foot={<Change value={f.uptimeChange ?? 0} unit=" pts" good="up" than="today" />} chart={<Strip className="h-9 w-24" gap={2} radius={9} now={w.now} label="Any server down, over time" cells={worstCells(w, w.now - lasts[long], 20)} />} />
        <Stat label="Answer time" value={answer} unit={unit} foot={<Change value={(f.answer ?? 0) - (usual ?? 0)} unit=" ms" good="down" than="vs usual" />} chart={<Spark values={times} width={104} height={40} points={36} label="Answer time" />} />
        <Stat label="Tunnels open" value={t.on ? <>{t.open}<span className="text-muted-foreground">/{t.on}</span></> : 0} foot={t.stuck ? <span className="text-warn-text">{t.stuck} stuck</span> : t.on ? "All open" : "None yet"} chart={t.all > 0 && <Spark values={open} width={104} height={40} points={97} label="Tunnels open, 24 hours" />} />
        <Stat label="Backups good" value={<>{b.good}<span className="text-muted-foreground">/{b.on}</span></>} foot={b.failing || b.late ? <span className="text-bad-text">{[b.failing && `${b.failing} failing`, b.late && `${b.late} late`].filter(Boolean).join(", ")}</span> : "All good"} chart={<RunBars n={16} color="var(--ok)" label="Newest runs" bars={runs.map((r) => ({ id: String(r.id), at: Date.parse(r.started), tone: r.state === "done" ? "ok" : "bad", value: Math.max(1, Math.log10(Math.max(1, r.stored)) - 4) }))} />} />
      </div>
      <Needs w={w} />
      <div className="grid gap-4 xl:grid-cols-[minmax(0,1.9fr)_minmax(0,1fr)]">
        <div className="flex min-w-0 flex-col gap-4">
        <Panel title="Servers by health" className="pb-1.5" tools={<Go to={to.servers} className="rounded text-[12.5px] font-medium text-primary outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring">All</Go>}><ServerRows w={w} long={long} /></Panel>
        <Apps w={w} />
        </div>
        <div className="flex min-w-0 flex-col gap-4">
          <AnswerPanel w={w} long={long} height={176} />
          <Feed w={w} most={6} className="flex-1" />
        </div>
      </div>
    </>
  )
}

function Needs({ w }: { w: World }) {
  const list = needs(w)
  const urgent = list.filter((n) => n.tone === "bad").length
  if (!list.length)
    return (
      <Panel className="flex-row items-center gap-3 text-[13px]"><Light tone="ok" />Nothing needs you</Panel>
    )
  return (
    <Panel title="Needs you" note={urgent > 0 && <Pill tone="bad" dot={false}>{urgent} urgent</Pill>}>
      <ul className="grid gap-3 sm:grid-cols-2 xl:grid-cols-4">
        {list.slice(0, 4).map((n) => {
          const Icon = kindIcon[n.kind]
          return (
            <li key={n.id} className="flex min-w-0 flex-col rounded-[10px] border border-border bg-background/60 p-3 transition-colors hover:border-input">
              <div className="flex items-center gap-2">
                <span className={cn("grid size-5.5 place-items-center rounded-md text-white", n.tone === "bad" ? "bg-bad" : "bg-warn", "dark:text-black")}><Icon className="size-3.5" aria-hidden /></span>
                <Pill tone={n.tone} dot={false}>{n.state}</Pill>
              </div>
              <Go to={n.to} className="mt-2.5 truncate text-[13.5px] font-medium outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring">{n.name}</Go>
              <div className="mt-0.5 mb-2 truncate text-[12.5px] text-muted-foreground">{n.line}</div>
              <NeedAction need={n} variant="ghost" size="sm" className={cn(linkBtn, "mt-auto self-start")} />
            </li>
          )
        })}
      </ul>
    </Panel>
  )
}

function ServerRows({ w, long }: { w: World; long: Long }) {
  const list = servers(w).map((h) => ({ h, tone: hostTone(h) })).sort(byTone)
  return (
    <Table head={[{ name: "Server" }, { name: "Uptime" }, { name: "Answer" }, { name: "Usual", className: "hidden sm:table-cell" }, { name: "Carries", className: "hidden lg:table-cell" }, { name: "Trend", className: "hidden md:table-cell" }, { name: "State", className: "hidden sm:table-cell" }]}>
      {list.map(({ h, tone }) => {
        const f = hostFigures(w, h.name)
        const v = serverView(w, h.name)
        const n = v.tunnels.length + v.backups.length
        return (
          <Tr key={h.name}>
            <Td><RowLink to={to.server(h.name)} tone={tone}>{h.name}</RowLink></Td>
            <Td className={cn(f.uptime !== undefined && f.uptime < 99 && "text-bad-text")}>{pct(f.uptime)}</Td>
            <Td className={cn(tone === "warn" && toneInk.warn, tone === "bad" && toneInk.bad)}>{tone === "bad" ? "none" : answerText(h.health.latency_ms)}</Td>
            <Td className="hidden text-muted-foreground sm:table-cell">{answerText(f.usual)}</Td>
            <Td className="hidden text-muted-foreground lg:table-cell">{n || "-"}</Td>
            <Td className="hidden md:table-cell"><Spark values={timesOf(w, long, h.name)} tone={tone === "idle" ? "ok" : tone} width={92} height={24} points={36} label={`Answer time of ${h.name}`} /></Td>
            <Td className="hidden sm:table-cell"><Pill tone={tone}>{stateWord[h.health.state]}</Pill></Td>
          </Tr>
        )
      })}
    </Table>
  )
}

export function AnswerPanel({ w, long, name, height = 200, tone = "ok", className, tools }: { tone?: Tone; w: World; long: Long; name?: string; height?: number; className?: string; tools?: React.ReactNode }) {
  const values = timesOf(w, long, name)
  const usual = name ? hostFigures(w, name).usual : median(values)
  const tint = tone === "warn" ? ({ "--chart-line": toneLine.warn, "--chart-fill": toneLine.warn } as React.CSSProperties) : undefined
  return (
    <Panel title="Answer time" className={className} note={<span className="text-[12px] text-muted-foreground tabular-nums">usually {answerText(usual)}</span>} tools={tools}>
      <div style={tint}>
      <LineChart grid="rows" height={height} points={long === "day" ? 144 : 168} values={values} from={w.now - lasts[long]} to={w.now} format={answerText} label={`Answer time of ${name ?? "all servers"}`} className="-ml-2 w-[calc(100%+0.5rem)]" />
      </div>
    </Panel>
  )
}

export function Feed({ w, title = "Activity", most = 5, hours = 24, only, className }: { w: World; title?: string; most?: number; hours?: number; only?: (m: Moment) => boolean; className?: string }) {
  const list = activity(w, hours, 60).filter(only ?? (() => true)).slice(0, most)
  return (
    <Panel title={title} className={className}>
      {list.length === 0 ? <Quiet>Quiet</Quiet> : (
        <ol className="flex flex-col gap-2">
          {list.map((m) => (
            <li key={m.id} className="rounded-[10px] border border-border bg-background/60 px-3 py-2">
              <div className="flex items-center gap-2 text-[13px]">
                <Light tone={m.tone} className="size-1.5" />
                <Go to={m.to} className="min-w-0 truncate font-medium outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring">{m.what}</Go>
                <span className="ml-auto shrink-0 text-[12px] text-muted-foreground tabular-nums">{timeAgo(new Date(m.at).toISOString(), w.now)}</span>
              </div>
              <div className="pl-3.5 text-[12px] text-muted-foreground">{kindWord[m.kind]}{m.detail && `, ${m.detail}`}{m.times > 1 && `, ${m.times} times`}</div>
            </li>
          ))}
        </ol>
      )}
    </Panel>
  )
}

export function Apps({ w }: { w: World }) {
  const apps = backupApps(w)
  if (!apps.length) return null
  return (
    <Panel title="Backups" className="flex-1" tools={<Go to={to.backups} className="rounded text-[12.5px] font-medium text-primary outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring">All</Go>}>
      <ul className="grid gap-3 sm:grid-cols-2">
        {apps.slice(0, 4).map((a) => (
          <li key={a.name} className="relative flex flex-col rounded-[10px] border border-border bg-background/60 p-3 transition-colors hover:border-input">
            <div className="flex items-center gap-2"><Go to={to.backup(a.name)} className="truncate text-[13.5px] font-medium outline-none after:absolute after:inset-0 after:rounded-[10px] focus-visible:after:ring-2 focus-visible:after:ring-ring">{a.name}</Go><Pill tone={a.tone} className="ml-auto">{a.words}</Pill></div>
            <div className="mt-3 flex items-end justify-between gap-2">
              <span className="text-[18px] font-medium tracking-[-0.02em] tabular-nums">{sizeText(a.app?.storedBytes)}</span>
              {a.jobs[0] && a.jobs[0].host !== undefined ? <RunBars n={18} color="var(--ok)" bars={jobBars(a.jobs[0], 18)} label={`Runs of ${a.name}`} /> : <span className="text-[12px] text-muted-foreground">sent by the app</span>}
            </div>
          </li>
        ))}
      </ul>
    </Panel>
  )
}

export function Start() {
  const open = useOpen()
  const go = useGo()
  const steps = [
    { title: "Add a server", text: "Its name and address.", icon: ServerIcon, label: "Add server", run: () => open({ kind: "server" }) },
    { title: "Open a tunnel", text: "A port there, on this Mac.", icon: CableIcon, label: "New tunnel", run: () => open({ kind: "tunnel" }) },
    { title: "Keep a backup", text: "On this Mac, every night.", icon: ArchiveIcon, label: "Set up", run: () => go(to.proposed("set-up")) },
  ]
  return (
    <div className="mx-auto grid w-full max-w-4xl gap-4 pt-[8vh] md:grid-cols-3">
      {steps.map((s, i) => (
        <Panel key={s.title} className="items-start gap-1 p-5">
          <span className="mb-3 grid size-10 place-items-center rounded-xl bg-ok-soft text-ok-text"><s.icon className="size-5" strokeWidth={1.6} aria-hidden /></span>
          <h2 className="text-[15px] font-medium">{s.title}</h2>
          <p className="text-[13px] text-muted-foreground">{s.text}</p>
          <Button variant={i ? "outline" : "default"} className={cn("mt-4", i > 0 && btn, "h-8 rounded-lg px-3 text-[12.5px]")} onClick={s.run}>{s.label}</Button>
        </Panel>
      ))}
    </div>
  )
}
