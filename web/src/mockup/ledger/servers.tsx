import * as React from "react"
import { ArchiveIcon, CableIcon, CalendarDaysIcon, GaugeIcon, PlusIcon, ServerIcon, TerminalIcon } from "lucide-react"
import { cn } from "cn"

import { Button } from "@/components/ui/button"
import { timeAgo } from "@/lib/format"
import { timingText } from "@/lib/pulls"

import { CheckButton, CopyButton, TunnelSwitch } from "../actions"
import { clock, Failed } from "../bits"
import { Dial, Hours, RunBars, Spark, Strip, Ticks } from "../charts"
import { useOpen } from "../dialogs"
import { answerText, answerTime, cells, DAY, fleet, hostFigures, HOUR, jobBars, pct, signed, timesOf } from "../metrics"
import { Go, to } from "../route"
import { serverView } from "../views"
import { anyLoading, byTone, firstError, hostTone, jobID, servers, span, tunnelTone, tunnelWords, useWorld, type BackupJob, type World } from "../world"
import { Activity, AddServer, Answers } from "./home"
import { btn, Chip, Figure, Grid, Loading, mono, Panel, RowLink, Status, Table, Td, Tr } from "./parts"
import { Frame } from "./shell"

const word = { up: "Healthy", slow: "Slow", down: "Down", unknown: "Not checked" } as const

export function ServerTable({ w, full }: { w: World; full?: boolean }) {
  const list = servers(w).map((h) => ({ h, tone: hostTone(h) })).sort(byTone)
  return (
    <Table
      head={[
        { name: "Server" },
        ...(full ? [{ name: "Address", className: "hidden md:table-cell" }] : []),
        { name: "Group", className: "hidden sm:table-cell" },
        { name: "Answer" },
        { name: full ? "Uptime, 7 days" : "Uptime", className: "hidden sm:table-cell" },
        ...(full ? [{ name: "Tunnels", className: "hidden xl:table-cell" }, { name: "Backups", className: "hidden xl:table-cell" }] : []),
        { name: "24 hours", className: "hidden md:table-cell" },
        { name: "State" },
      ]}
    >
      {list.map(({ h, tone }) => {
        const v = serverView(w, h.name)
        const f = hostFigures(w, h.name)
        return (
          <Tr key={h.name}>
            <Td><RowLink to={to.server(h.name)} tone={tone}>{h.name}</RowLink></Td>
            {full && <Td className={cn(mono, "hidden text-muted-foreground md:table-cell")}>{h.user}@{h.hostname}</Td>}
            <Td className="hidden sm:table-cell">{h.group ? <Chip>{h.group}</Chip> : <span className="text-muted-foreground">-</span>}</Td>
            <Td className={cn(mono, tone === "warn" && "text-warn-text", tone === "bad" && "text-bad-text")}>{h.health.latency_ms === undefined ? "-" : answerText(h.health.latency_ms)}</Td>
            <Td className="hidden sm:table-cell">
              <span className="flex items-center gap-3">
                <span className={cn(mono, "w-12", f.uptime !== undefined && f.uptime < 99 && "text-warn-text")}>{pct(f.uptime)}</span>
                {full && <Strip className="h-4 w-40" gap={1.5} radius={1} now={w.now} label={`${h.name}, 7 days: ${pct(f.uptime)} up`} cells={cells(w.history.data?.hosts[h.name]?.spans, w.now - 7 * DAY, w.now, 42)} ok="bg-[var(--chart-line)]" />}
              </span>
            </Td>
            {full && <Td className={cn(mono, "hidden xl:table-cell")}>{v.tunnels.length || "-"}</Td>}
            {full && <Td className={cn(mono, "hidden xl:table-cell")}>{v.backups.length || "-"}</Td>}
            <Td className="hidden md:table-cell"><Spark smooth values={timesOf(w, "day", h.name)} tone={tone === "idle" ? "ok" : tone} label={`Answer time of ${h.name}, 24 hours`} /></Td>
            <Td><Status tone={tone}>{word[h.health.state]}</Status></Td>
          </Tr>
        )
      })}
    </Table>
  )
}

export function ServersScreen() {
  const w = useWorld()
  const open = useOpen()
  const list = servers(w)
  const f = fleet(w)
  const error = firstError(w.hosts)
  const last = list.flatMap((h) => (w.history.data?.hosts[h.name]?.spans ?? []).filter((s) => s.state === "down").map((s) => ({ name: h.name, at: Date.parse(s.from) }))).sort((a, b) => b.at - a.at)
  const outages = last.length
  const [answer, unit] = answerTime(f.answer)
  const measured = list.filter((h) => h.health.latency_ms !== undefined).sort((a, b) => b.health.latency_ms! - a.health.latency_ms!)
  const most = Math.max(200, ...measured.filter((h) => h.health.state !== "slow").map((h) => h.health.latency_ms!))
  return (
    <Frame title="Servers" icon={ServerIcon} actions={<AddServer />}>
      {error ? (
        <div className="p-5"><Failed what="servers" error={error} /></div>
      ) : anyLoading(w.hosts, w.history) ? (
        <Loading what="servers" />
      ) : list.length === 0 ? (
        <Blank text="No servers yet" label="Add server" run={() => open({ kind: "server" })} />
      ) : (
        <Grid rows={3}>
          <Panel className="lg:col-span-12">
            <div className="grid grid-cols-2 gap-x-4 gap-y-5 md:grid-cols-4">
              <Figure label="Up" value={`${f.up}/${f.all}`} sub={[f.down && `${f.down} down`, f.slow && `${f.slow} slow`, f.unknown && `${f.unknown} not checked`].filter(Boolean).join(", ") || "All of them"} subTone={f.down ? "bad" : f.slow ? "warn" : f.unknown ? undefined : "ok"} />
              <Figure label="Answer time" value={answer} unit={unit} sub="Median, now" />
              <Figure label="Uptime" value={pct(f.uptime)} sub={f.uptimeChange === undefined || Math.abs(f.uptimeChange) < 0.05 ? "7 days" : `${signed(f.uptimeChange, " pts")} today`} subTone={f.uptimeChange !== undefined && f.uptimeChange < -0.05 ? "bad" : undefined} />
              <Figure label="Outages" value={outages} sub={last[0] ? `Last: ${last[0].name}, ${timeAgo(new Date(last[0].at).toISOString(), w.now)}` : "None in 7 days"} />
            </div>
          </Panel>
          <Panel title="All servers" icon={ServerIcon} className="pb-0 lg:col-span-12"><ServerTable w={w} full /></Panel>
          <Answers w={w} className="lg:col-span-7 xl:col-span-5" height={200} />
          <Panel title="By answer time" icon={GaugeIcon} className="lg:col-span-5 xl:col-span-3">
            <ul className="flex flex-1 flex-col justify-between gap-3">
              {measured.slice(0, 5).map((h) => (
                <li key={h.name}>
                  <div className="mb-1.5 flex justify-between text-[12.5px]"><span className="font-medium">{h.name}</span><span className={cn(mono, h.health.state === "slow" && "text-warn-text")}>{answerText(h.health.latency_ms)}</span></div>
                  <Ticks part={h.health.latency_ms! / most} tone={hostTone(h)} />
                </li>
              ))}
            </ul>
          </Panel>
          <Activity w={w} title="Outages" hours={7 * 24} only={(m) => m.kind === "server"} most={4} className="lg:col-span-12 xl:col-span-4" />
        </Grid>
      )}
    </Frame>
  )
}

export function Blank({ text, label, run }: { text: string; label?: string; run?: () => void }) {
  return (
    <div className="grid flex-1 place-items-center py-24">
      <div className="flex flex-col items-center gap-3">
        <span aria-hidden className="mb-1 flex gap-[3px]">{Array.from({ length: 24 }, (_, i) => <span key={i} className="h-5 w-0.5 bg-[var(--chart-rest)]" />)}</span>
        <p className="text-[15px] font-medium">{text}</p>
        {label && <Button variant="outline" className={cn(btn, "h-8 px-3")} onClick={run}><PlusIcon data-icon="inline-start" />{label}</Button>}
      </div>
    </div>
  )
}

export function ServerScreen({ name }: { name: string }) {
  const w = useWorld()
  const open = useOpen()
  const { host: h, tunnels, backups } = serverView(w, name)
  const error = firstError(w.hosts)
  const up = { to: to.servers, label: "Servers" }
  if (!h || w.history.loading)
    return (
      <Frame title={name} up={up} icon={ServerIcon}>
        {error ? <div className="p-5"><Failed what="servers" error={error} /></div> : h || w.hosts.loading ? <Loading what={name} /> : <Blank text={`No server ${name}`} />}
      </Frame>
    )
  const f = hostFigures(w, name)
  const tone = hostTone(h)
  const [answer, unit] = answerTime(h.health.latency_ms)
  const spans = w.history.data?.hosts[name]?.spans
  // Whole hours, from midnight six days ago to the end of today.
  const start = new Date(w.now).setHours(0, 0, 0, 0) - 6 * DAY
  const ssh = `ssh ${name}`
  const facts: [string, React.ReactNode][] = [
    ["Address", h.hostname],
    ["User", h.user],
    ["Port", h.port],
    ["Through", h.proxy_jump ? <Go key="t" to={to.server(h.proxy_jump)} className="underline underline-offset-4 outline-none focus-visible:ring-2 focus-visible:ring-ring">{h.proxy_jump}</Go> : "direct"],
  ]
  return (
    <Frame title={name} icon={ServerIcon} up={up} state={<Status tone={tone} className="ml-1 max-sm:hidden">{word[h.health.state]}</Status>} actions={<CheckButton host={name} variant="outline" className="h-8 rounded-[6px] bg-card px-2.5 text-[12.5px] dark:bg-card" />}>
      <Grid rows={3}>
        <Panel className="lg:col-span-7 xl:col-span-6">
          <div className="grid grid-cols-3 gap-4">
            <Figure label="Uptime" value={pct(f.uptime)} sub="7 days" />
            <Figure label="Usual answer" value={f.usual ?? "-"} unit={f.usual === undefined ? "" : "ms"} sub={f.fastest === undefined ? "Not measured" : `${f.fastest} to ${answerText(f.slowest)}`} />
            <Figure label="Outages" value={f.outages} tone={tone === "bad" ? "bad" : undefined} sub={f.last ? (f.last.to ? `Last ${timeAgo(f.last.from, w.now)}` : `Down ${span(w.now - Date.parse(f.last.from))}`) : "None in 7 days"} subTone={f.last && !f.last.to ? "bad" : undefined} />
          </div>
          <div className="mt-auto pt-6">
            <div className="flex items-baseline justify-between text-[13px] font-medium">Last 24 hours<span className={cn(mono, "text-muted-foreground")}>{pct(f.uptime === undefined ? undefined : cellsUp(cells(spans, w.now - DAY, w.now, 72)))}</span></div>
            <Strip className="mt-2.5 h-7" gap={2} radius={1} now={w.now} ok="bg-[var(--chart-line)]" label={`${name} in the last 24 hours`} cells={cells(spans, w.now - DAY, w.now, 72)} />
            <div className={cn(mono, "mt-1.5 flex justify-between text-[11px] text-muted-foreground")}><span>{clock(w.now - DAY, w.now)}</span><span>now</span></div>
          </div>
        </Panel>
        <Panel title="Answer now" icon={GaugeIcon} className="lg:col-span-5 xl:col-span-3">
          <Dial size={196} className="mt-auto" part={(h.health.latency_ms ?? 0) / 100} tone={tone} label={`Answers in ${answerText(h.health.latency_ms)}`}>
            <span className={cn("font-mono text-[28px] leading-8 tracking-[-0.055em]", tone === "bad" && "text-bad-text")}>{tone === "bad" ? "none" : `${answer}${unit}`}</span>
            <span className="text-[12px] text-muted-foreground">{h.health.latency_ms !== undefined && f.usual !== undefined ? (Math.abs(h.health.latency_ms - f.usual) < 3 ? "as usual" : `${signed(h.health.latency_ms - f.usual, " ms")} vs usual`) : "no answer"}</span>
          </Dial>
        </Panel>
        <Panel title="Connect" icon={TerminalIcon} className="lg:col-span-12 xl:col-span-3">
          <div className="flex h-9 items-center gap-1 rounded-[6px] border border-input bg-background pr-1 pl-3">
            <code className={cn(mono, "min-w-0 flex-1 truncate")}>{ssh}</code>
            <CopyButton text={ssh} label="the command" />
          </div>
          <dl className="mt-3 flex flex-1 flex-col justify-between gap-2 text-[12.5px]">
            {facts.map(([k, v]) => <div key={k} className="flex justify-between gap-4"><dt className="text-muted-foreground">{k}</dt><dd className={cn(mono, "truncate")}>{v}</dd></div>)}
          </dl>
        </Panel>
        <Answers w={w} name={name} className="lg:col-span-12 xl:col-span-8" height={210} />
        <Panel title="By hour" icon={CalendarDaysIcon} className="lg:col-span-12 xl:col-span-4">
          <div className="my-auto"><Hours now={w.now} ok="bg-[color-mix(in_oklab,var(--chart-line)_82%,var(--card))]" label={`${name} by hour, 7 days`} cells={cells(spans, start, start + 7 * DAY, 168).map((c) => (c.from > w.now - HOUR / 2 ? { ...c, from: Math.max(c.from, w.now + 1), tone: "idle" } : c))} /></div>
          <div className="mt-3 flex justify-between pl-10 font-mono text-[11px] text-muted-foreground"><span>00</span><span>06</span><span>12</span><span>18</span><span>24</span></div>
        </Panel>
        <Panel title="Tunnels" icon={CableIcon} className={cn("lg:col-span-6 xl:col-span-4", tunnels.length > 0 && "pb-0")} tools={<Button variant="outline" size="xs" className={btn} onClick={() => open({ kind: "tunnel", server: name })}><PlusIcon data-icon="inline-start" />New</Button>}>
          {tunnels.length === 0 ? <Quiet>None</Quiet> : (
            <Table head={[{ name: "Port" }, { name: "Reaches" }, { name: "State" }]}>
              {tunnels.map((t) => (
                <Tr key={t.id}>
                  <Td><span className="flex items-center gap-3"><TunnelSwitch f={t} /><span className={cn(mono, "font-medium")}>{t.bindPort}</span></span></Td>
                  <Td className={mono}>:{t.targetPort}</Td>
                  <Td><Status tone={tunnelTone(t)}>{tunnelWords(t, w.now)}</Status></Td>
                </Tr>
              ))}
            </Table>
          )}
        </Panel>
        <Panel title="Backups" icon={ArchiveIcon} className={cn("lg:col-span-6 xl:col-span-4", backups.length > 0 && "pb-0")}>
          {backups.length === 0 ? <Quiet>None</Quiet> : (
            <Table head={[{ name: "Backup" }, { name: "Runs" }, { name: "State" }]}>
              {backups.map((j) => (
                <Tr key={jobID(j)}>
                  <Td><RowLink to={to.backup(j.app)}>{jobID(j)}</RowLink></Td>
                  <Td><JobBars j={j} n={10} /></Td>
                  <Td><Status tone={j.tone}>{j.words}</Status></Td>
                </Tr>
              ))}
            </Table>
          )}
        </Panel>
        <Activity w={w} title="Changes" hours={7 * 24} only={(m) => m.kind === "server" && m.to === to.server(name)} most={3} className="lg:col-span-12 xl:col-span-4" />
      </Grid>
    </Frame>
  )
}

const cellsUp = (c: { tone: string }[]) => {
  const known = c.filter((x) => x.tone !== "idle")
  return known.length ? (100 * known.filter((x) => x.tone !== "bad").length) / known.length : undefined
}
export const Quiet = ({ children }: { children: React.ReactNode }) => <div className="grid flex-1 place-items-center py-6 text-[13px] text-muted-foreground">{children}</div>

export function JobBars({ j, n = 14 }: { j: BackupJob; n?: number }) {
  const bars = jobBars(j, n)
  const failed = bars.filter((b) => b.tone === "bad").length
  return <RunBars n={n} bars={bars} label={`${jobID(j)}: ${bars.length} runs, ${failed} failed`} />
}

export const scheduleWords = (j: BackupJob) => (j.schedule && j.schedule.kind !== "none" ? timingText(j.schedule) : j.host === undefined ? "sent by the app" : "by hand")
