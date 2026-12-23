import * as React from "react"
import { cn } from "cn"
import { PlusIcon, ServerIcon } from "lucide-react"

import { Button } from "@/components/ui/button"
import { timeAgo } from "@/lib/format"

import { CheckButton, CopyButton, TunnelSwitch } from "../actions"
import { Failed } from "../bits"
import { AnswerBars, Hours, RunBars, Spark, Strip } from "../charts"
import { useOpen } from "../dialogs"
import { answerText, answerTime, cells, DAY, fleet, hostFigures, HOUR, jobBars, pct, perDay, signed, timesOf, worstCells } from "../metrics"
import { Go, to } from "../route"
import { serverView, stateWord } from "../views"
import { anyLoading, byTone, firstError, hostTone, jobID, lastSpan, ms, servers, span, tunnelTone, tunnelWords, useWorld, type World } from "../world"
import { AnswerPanel, Feed, longs, Start, type Long } from "./home"
import { btn, Light, Loading, Panel, Pill, Quiet, RowLink, Segments, Stat, toneInk } from "./parts"
import { Frame } from "./shell"

const main = "h-9 rounded-[10px] px-3 text-[13px]"

export function ServersScreen() {
  const w = useWorld()
  const open = useOpen()
  const [long, setLong] = React.useState<Long>("day")
  const list = servers(w).map((h) => ({ h, tone: hostTone(h) })).sort(byTone)
  const f = fleet(w)
  const error = firstError(w.hosts)
  const waiting = anyLoading(w.hosts, w.history)
  const ready = !error && !waiting && list.length > 0
  const [answer, unit] = answerTime(f.answer)
  const outages = list.flatMap(({ h }) => (w.history.data?.hosts[h.name]?.spans ?? []).filter((s) => s.state === "down").map((s) => ({ name: h.name, at: Date.parse(s.from) }))).sort((a, b) => b.at - a.at)
  return (
    <Frame title="Servers" line={ready && <><span className="text-ok-text">{f.up} up</span>{f.down > 0 && <> · <span className="text-bad-text">{f.down} down</span></>}{f.slow > 0 && <> · <span className="text-warn-text">{f.slow} slow</span></>}</>} actions={<Button className={main} onClick={() => open({ kind: "server" })}><PlusIcon data-icon="inline-start" /><span>Add<span className="max-sm:hidden"> server</span></span></Button>}>
      {error ? <Failed what="servers" error={error} /> : waiting ? <Loading what="servers" /> : list.length === 0 ? <Start /> : (
        <>
          <div className="grid grid-cols-2 gap-4 xl:grid-cols-4">
            <Stat label="Up" value={<>{f.up}<span className="text-muted-foreground">/{f.all}</span></>} foot={f.down ? <span className="text-bad-text">{f.down} down</span> : "All that are checked"} chart={<Strip className="h-9 w-20" gap={3} radius={9} label="Servers by state" cells={[...list].reverse().map((x, i) => ({ from: i, tone: x.tone, title: `${x.h.name}: ${stateWord[x.h.health.state]}` }))} />} />
            <Stat label="Answer time" value={answer} unit={unit} foot="Median, now" chart={<Spark values={timesOf(w, "day")} width={104} height={40} points={36} label="Answer time, 24 hours" />} />
            <Stat label="Uptime" value={pct(f.uptime)} foot={f.uptimeChange !== undefined && f.uptimeChange < -0.05 ? <span className="text-bad-text">{signed(f.uptimeChange, " pts")} today</span> : "7 days"} chart={<Strip className="h-9 w-24" gap={2} radius={9} now={w.now} label="Any server down, 7 days" cells={worstCells(w, w.now - 7 * DAY, 21)} />} />
            <Stat label="Outages" value={outages.length} foot={outages[0] ? `${outages[0].name}, ${timeAgo(new Date(outages[0].at).toISOString(), w.now)}` : "None in 7 days"} chart={<RunBars n={7} color="var(--bad)" label="Outages by day" bars={perDay(outages.map((o) => o.at), w.now)} />} />
          </div>
          <ul className="grid gap-4 md:grid-cols-2 xl:grid-cols-3">
            {list.map(({ h, tone }) => <li key={h.name}><Card w={w} name={h.name} /><span className="sr-only">{tone}</span></li>)}
            <li className={["xl:col-span-3 md:col-span-2", "xl:col-span-2 md:col-span-1", "xl:col-span-1 md:col-span-2"][list.length % 3]}><AnswerPanel className="h-full" w={w} long={long} height={list.length % 3 ? 118 : 220} tools={<Segments label="Time" value={long} options={longs} onPick={setLong} />} /></li>
          </ul>
        </>
      )}
    </Frame>
  )
}

/** Card is one server at a glance: its state, its answer, its last day as bars. */
function Card({ w, name }: { w: World; name: string }) {
  const { host: h, tunnels, backups } = serverView(w, name)
  if (!h) return null
  const tone = hostTone(h)
  const f = hostFigures(w, name)
  const [answer, unit] = answerTime(h.health.latency_ms)
  const spans = w.history.data?.hosts[name]?.spans
  const down = lastSpan(spans)
  const carries = [tunnels.length && `${tunnels.length} tunnel${tunnels.length > 1 ? "s" : ""}`, backups.length && `${backups.length} backup${backups.length > 1 ? "s" : ""}`].filter(Boolean).join(", ")
  return (
    <Panel className={cn("relative h-full gap-3 transition-colors hover:border-input", tone === "bad" && "border-bad/40")}>
      <div className="flex items-center gap-2.5">
        <span className="grid size-8 place-items-center rounded-lg border border-border bg-background"><ServerIcon className="size-4 text-muted-foreground" strokeWidth={1.6} aria-hidden /></span>
        <div className="min-w-0 leading-tight">
          <Go to={to.server(name)} className="block truncate text-[14px] font-medium outline-none after:absolute after:inset-0 after:rounded-xl focus-visible:after:ring-2 focus-visible:after:ring-ring">{name}</Go>
          <span className="block truncate text-[12px] text-muted-foreground">{h.hostname}</span>
        </div>
        <Pill tone={tone} className="ml-auto">{stateWord[h.health.state]}</Pill>
      </div>
      <div className="flex items-end justify-between">
        <span className={cn("text-[24px] leading-7 font-medium tracking-[-0.03em] tabular-nums", tone === "bad" && toneInk.bad, tone === "warn" && toneInk.warn)}>
          {tone === "bad" ? (down ? span(w.now - Date.parse(down.from)) : "Down") : answer}
          <span className="ml-1 text-[14px] tracking-normal text-muted-foreground">{tone === "bad" ? "down" : unit}</span>
        </span>
        <span className="text-right text-[12px] leading-tight text-muted-foreground">7 days<span className={cn("block text-[13px] font-medium text-foreground tabular-nums", f.uptime !== undefined && f.uptime < 99 && "text-warn-text")}>{pct(f.uptime)}</span></span>
      </div>
      <AnswerBars values={timesOf(w, "day", name)} cells={cells(spans, w.now - DAY, w.now, 40)} label={`${name}, 24 hours`} />
      <div className="flex justify-between text-[12px] text-muted-foreground"><span>{carries || "Carries nothing"}</span><span>24h</span></div>
    </Panel>
  )
}

export function ServerScreen({ name }: { name: string }) {
  const w = useWorld()
  const open = useOpen()
  const [long, setLong] = React.useState<Long>("day")
  const { host: h, tunnels, backups } = serverView(w, name)
  const error = firstError(w.hosts)
  const up = { to: to.servers, label: "Servers" }
  if (!h || w.history.loading)
    return <Frame title={name} up={up}>{error ? <Failed what="servers" error={error} /> : h || w.hosts.loading ? <Loading what={name} /> : <Quiet>No server {name}</Quiet>}</Frame>
  const tone = hostTone(h)
  const f = hostFigures(w, name)
  const spans = w.history.data?.hosts[name]?.spans
  const last = lastSpan(spans)
  const lasting = last ? w.now - Date.parse(last.from) : 0
  const whole = spans?.length === 1 && lasting > 6.9 * DAY
  const [time, ...rest] = span(lasting).split(" ")
  const [answer, unit] = answerTime(h.health.latency_ms)
  const start = new Date(w.now).setHours(0, 0, 0, 0) - 6 * DAY
  const checked = ms(h.health.checked_at)
  const ssh = `ssh ${name}`
  return (
    <Frame
      title={<span className="inline-flex items-center gap-2.5"><Light tone={tone} className={cn(tone === "ok" && "ring-3 ring-ok-soft")} />{name}</span>}
      up={up}
      line={<><span className={toneInk[tone]}>{stateWord[h.health.state]}</span>{checked && <> · checked {timeAgo(new Date(checked).toISOString(), w.now)}</>}</>}
      actions={
        <>
          <CopyButton text={ssh} label="the command" size="default" variant="outline" className={cn(main, "border-border bg-card font-mono text-[12.5px] max-md:hidden dark:border-border dark:bg-card")}>{ssh}</CopyButton>
          <CheckButton host={name} className={main} />
        </>
      }
    >
      <div className="grid grid-cols-2 gap-4 xl:grid-cols-4">
        <Stat label={tone === "bad" ? "Down for" : tone === "warn" ? "Slow for" : "Up for"} tone={tone} value={tone === "idle" ? "-" : whole ? "7+" : time} unit={tone === "idle" ? "" : whole ? "days" : rest.join(" ")} foot={h.group ? `In ${h.group}` : "No group"} />
        <Stat label="Answer time" tone={tone} value={tone === "bad" ? "none" : answer} unit={tone === "bad" ? "" : unit} foot={f.usual === undefined ? "Not measured" : `Usually ${answerText(f.usual)}`} chart={f.usual !== undefined && <Spark values={timesOf(w, "week", name)} tone={tone === "idle" ? "ok" : tone} width={104} height={40} points={42} label="Answer time, 7 days" />} />
        <Stat label="Uptime" value={pct(f.uptime)} foot="7 days" chart={<Strip className="h-9 w-24" gap={2} radius={9} now={w.now} label="Uptime, 7 days" cells={cells(spans, w.now - 7 * DAY, w.now, 21)} />} />
        <Stat label="Outages" value={f.outages} foot={f.outages ? `${span(f.down)} in all` : "None in 7 days"} chart={<RunBars n={7} color="var(--bad)" label="Outages by day" bars={perDay((spans ?? []).filter((s) => s.state === "down").map((s) => Date.parse(s.from)), w.now)} />} />
      </div>
      <AnswerPanel w={w} long={long} name={name} height={250} tone={tone} tools={<Segments label="Time" value={long} options={longs} onPick={setLong} />} />
      <div className="grid gap-4 xl:grid-cols-3">
        <Panel title="By hour" note={<span className="text-[12px] text-muted-foreground">7 days</span>}>
          <div className="my-auto"><Hours ok="bg-ok/45" now={w.now} label={`${name} by hour, 7 days`} cells={cells(spans, start, start + 7 * DAY, 168).map((c) => (c.from > w.now - HOUR / 2 ? { ...c, from: Math.max(c.from, w.now + 1), tone: "idle" } : c))} /></div>
        </Panel>
        <Panel title="Carries" tools={<Button variant="outline" size="sm" className={btn} onClick={() => open({ kind: "tunnel", server: name })}><PlusIcon data-icon="inline-start" />Tunnel</Button>}>
          {tunnels.length + backups.length === 0 ? <Quiet>Nothing yet</Quiet> : (
            <ul className="flex flex-col text-[13px]">
              {tunnels.map((t) => <li key={t.id} className="flex h-11 items-center gap-3 border-b border-dashed border-border last:border-0"><TunnelSwitch f={t} /><span className="font-medium tabular-nums">localhost:{t.bindPort}</span><Pill tone={tunnelTone(t)} className="ml-auto">{tunnelWords(t, w.now)}</Pill></li>)}
              {backups.map((j) => <li key={jobID(j)} className="relative flex h-11 items-center gap-3 border-b border-dashed border-border last:border-0"><RowLink to={to.backup(j.app)}>{jobID(j)}</RowLink><RunBars n={8} color="var(--ok)" bars={jobBars(j, 8)} label={`Runs of ${jobID(j)}`} className="ml-auto" /><Pill tone={j.tone}>{j.words}</Pill></li>)}
            </ul>
          )}
        </Panel>
        <Feed w={w} title="Changes" hours={7 * 24} most={3} only={(m) => m.kind === "server" && m.to === to.server(name)} />
      </div>
    </Frame>
  )
}
