import { cn } from "cn"
import { PlusIcon } from "lucide-react"

import { Button } from "@/components/ui/button"
import { timeAgo } from "@/lib/format"

import { CheckButton, CopyButton, TunnelSwitch } from "../actions"
import { clock, Failed } from "../bits"
import { Dial, Hours, RunBars, Spark } from "../charts"
import { useOpen } from "../dialogs"
import { answerText, answerTime, cells, DAY, hostFigures, HOUR, jobBars, pct, sizeText, timesOf } from "../metrics"
import { Go, to } from "../route"
import { activity, inTime, serverView, stateWord } from "../views"
import { anyLoading, byTone, firstError, hostTone, jobID, lastSpan, ms, servers, span, tunnelTarget, tunnelTone, tunnelWords, useWorld, type World } from "../world"
import { AnswerCell, Events, Start } from "./home"
import { btn, Cell, Cells, Facts, Figure, Figures, first, ListLoading, Loading, Quiet, RowLink, second, Table, TabPanel, Tabs, Tag, Td, Tr, useTab } from "./parts"
import { Group, Item, List, Open } from "./shell"

export function ServersScreen() {
  return <Servers />
}
export function ServerScreen({ name }: { name: string }) {
  return <Servers name={name} />
}

function Servers({ name }: { name?: string }) {
  const w = useWorld()
  const open = useOpen()
  const list = servers(w).map((h) => ({ h, tone: hostTone(h) })).sort(byTone)
  const error = firstError(w.hosts)
  const waiting = anyLoading(w.hosts, w.history)
  const shown = name ?? list[0]?.h.name
  if (error) return <Open title="Servers"><div className="p-5"><Failed what="servers" error={error} /></div></Open>
  if (!waiting && list.length === 0) return <Open title="Servers"><Start /></Open>
  const groups = [
    { title: "Trouble", items: list.filter((x) => x.tone === "bad" || x.tone === "warn") },
    { title: "Healthy", items: list.filter((x) => x.tone === "ok") },
    { title: "Not checked", items: list.filter((x) => x.tone === "idle") },
  ].filter((g) => g.items.length)
  return (
    <>
      <List title="Servers" count={waiting ? undefined : list.length} away={!!name} foot={<Button className={first} onClick={() => open({ kind: "server" })}><PlusIcon data-icon="inline-start" />Add server</Button>}>
        {waiting ? <ListLoading /> : groups.map((g) => (
          <Group key={g.title} title={g.title} count={g.items.length}>
            {g.items.map(({ h, tone }) => <Item key={h.name} to={to.server(h.name)} on={h.name === shown} tone={tone} name={h.name} line={h.hostname} chart={<Spark values={timesOf(w, "day", h.name)} width={42} height={20} points={24} fill={false} label={`${h.name}, 24 hours`} />} side={tone === "bad" ? "down" : tone === "idle" ? "-" : answerText(h.health.latency_ms)} />)}
          </Group>
        ))}
      </List>
      {waiting || !shown ? <Open title={name ?? "Servers"} away={!name} back={{ to: to.servers, label: "servers" }}><Loading what="servers" /></Open> : <Server key={shown} w={w} name={shown} away={!name} />}
    </>
  )
}

function Server({ w, name, away }: { w: World; name: string; away: boolean }) {
  const { host: h, tunnels, backups } = serverView(w, name)
  const events = activity(w, 7 * 24, 60).filter((m) => m.kind === "server" && m.to === to.server(name))
  const tabs = [
    { id: "overview", name: "Overview" },
    { id: "tunnels", name: "Tunnels", count: tunnels.length },
    { id: "backups", name: "Backups", count: backups.length, alert: backups.some((j) => j.tone === "bad") },
    { id: "changes", name: "Changes", count: events.length },
  ]
  const tab = useTab(tabs)
  const open = useOpen()
  const back = { to: to.servers, label: "servers" }
  if (!h) return <Open title={name} back={back}><Quiet>No server {name}</Quiet></Open>
  const tone = hostTone(h)
  const checked = ms(h.health.checked_at)
  const newTunnel = <Button variant="outline" className={btn} onClick={() => open({ kind: "tunnel", server: name })}><PlusIcon data-icon="inline-start" />Tunnel</Button>
  return (
    <Open
      title={name}
      state={<Tag tone={tone}>{stateWord[h.health.state]}</Tag>}
      line={checked && `Checked ${timeAgo(new Date(checked).toISOString(), w.now)}`}
      back={back}
      away={away}
      actions={
        <>
          <CopyButton text={`ssh ${name}`} label="the command" size="default" variant="outline" className={cn(second, "font-mono text-[12.5px] max-md:hidden")}>{`ssh ${name}`}</CopyButton>
          <CheckButton host={name} className={first} />
        </>
      }
      tabs={<Tabs tabs={tabs} value={tab} />}
    >
      <TabPanel id={tab}>
        {tab === "overview" ? <Overview w={w} name={name} /> : (
          <Cells>
            <Cell className="md:col-span-12" title={tabs.find((t) => t.id === tab)!.name} tools={tab === "tunnels" ? newTunnel : undefined}>
              {tab === "changes" ? <Events list={events} now={w.now} /> : tab === "tunnels" ? (
                tunnels.length === 0 ? <Quiet>None yet</Quiet> : (
                  <Table head={[{ name: "This Mac" }, { name: "Reaches" }, { name: "State" }]}>
                    {tunnels.map((t) => <Tr key={t.id}><Td><span className="flex items-center gap-3"><TunnelSwitch f={t} /><Go to={`${to.tunnels}?id=${t.id}`} className="font-medium outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring">:{t.bindPort}</Go></span></Td><Td>{tunnelTarget(t).name}:{t.targetPort}</Td><Td><Tag tone={tunnelTone(t)}>{tunnelWords(t, w.now)}</Tag></Td></Tr>)}
                  </Table>
                )
              ) : backups.length === 0 ? <Quiet>None yet</Quiet> : (
                <Table head={[{ name: "Backup" }, { name: "Size", className: "hidden sm:table-cell" }, { name: "Next", className: "hidden sm:table-cell" }, { name: "Runs", className: "hidden sm:table-cell" }, { name: "State" }]}>
                  {backups.map((j) => <Tr key={jobID(j)}><Td><RowLink to={`${to.backup(j.app)}?job=${encodeURIComponent(j.job)}`}>{jobID(j)}</RowLink></Td><Td className="hidden sm:table-cell">{sizeText(j.runs.find((r) => r.state === "done")?.bytes)}</Td><Td className="hidden text-muted-foreground sm:table-cell">{j.next ? inTime(j.next, w.now) : "-"}</Td><Td className="hidden sm:table-cell"><RunBars n={16} bars={jobBars(j, 16)} label={`Runs of ${jobID(j)}`} /></Td><Td><Tag tone={j.tone}>{j.words}</Tag></Td></Tr>)}
                </Table>
              )}
            </Cell>
          </Cells>
        )}
      </TabPanel>
    </Open>
  )
}

function Overview({ w, name }: { w: World; name: string }) {
  const { host, tunnels, backups } = serverView(w, name)
  const h = host!
  const tone = hostTone(h)
  const f = hostFigures(w, name)
  const spans = w.history.data?.hosts[name]?.spans
  const last = lastSpan(spans)
  const lasting = last ? w.now - Date.parse(last.from) : 0
  const whole = spans?.length === 1 && lasting > 6.9 * DAY
  const [time, ...rest] = span(lasting).split(" ")
  const [answer, unit] = answerTime(h.health.latency_ms)
  const start = new Date(w.now).setHours(0, 0, 0, 0) - 6 * DAY
  return (
    <Cells rows={3}>
      <Figures>
        <Figure label={tone === "bad" ? "Down for" : tone === "warn" ? "Slow for" : "Up for"} tone={tone} value={tone === "idle" ? "-" : whole ? "7+" : time} unit={tone === "idle" ? "" : whole ? "days" : rest.join(" ")} foot={tone === "bad" ? "No answer" : tone === "idle" ? "Not checked" : last && !whole ? `Since ${clock(Date.parse(last.from), w.now)}` : "No change"} />
        <Figure label="Uptime, 7 days" value={pct(f.uptime)} foot={f.outages ? `${span(f.down)} down` : "Never down"} />
        <Figure label="Usual answer" value={f.usual ?? "-"} unit={f.usual === undefined ? "" : "ms"} foot={f.fastest === undefined ? "Not measured" : `${f.fastest} ms to ${answerText(f.slowest)}`} />
        <Figure label="Outages, 7 days" value={f.outages} foot={f.last ? (f.last.to ? `Last ${timeAgo(f.last.from, w.now)}` : "One now") : "None"} />
      </Figures>
      <Cell title="Info" className="md:col-span-7 xl:col-span-5">
        <Facts items={[["Address", h.hostname], ["User", h.user], ["Port", h.port], ["Group", h.group || "None"], ["Through", h.proxy_jump ? <Go key="t" to={to.server(h.proxy_jump)} className="underline underline-offset-4 outline-none focus-visible:ring-2 focus-visible:ring-ring">{h.proxy_jump}</Go> : "Direct"], ["Carries", [tunnels.length && `${tunnels.length} tunnel${tunnels.length > 1 ? "s" : ""}`, backups.length && `${backups.length} backup${backups.length > 1 ? "s" : ""}`].filter(Boolean).join(", ") || "Nothing"]]} />
      </Cell>
      <Cell title="Answer now" className="md:col-span-5 xl:col-span-3">
        <Dial size={160} className="m-auto" part={(h.health.latency_ms ?? 0) / Math.max(100, 2 * (f.usual ?? 50))} tone={tone} label={`Answers in ${answerText(h.health.latency_ms)}`}>
          <span className={cn("text-[24px] leading-7 font-medium tracking-[-0.03em] tabular-nums", tone === "bad" && "text-bad-text")}>{tone === "bad" ? "none" : tone === "idle" ? "-" : `${answer} ${unit}`}</span>
          <span className="text-[12px] text-muted-foreground">{f.usual === undefined ? "" : `usually ${f.usual} ms`}</span>
        </Dial>
      </Cell>
      <Cell title="By hour" note="7 days" className="md:col-span-12 xl:col-span-4">
        <div className="my-auto"><Hours now={w.now} ok="bg-[color-mix(in_oklab,var(--chart-line)_38%,var(--card))]" label={`${name} by hour, 7 days`} cells={cells(spans, start, start + 7 * DAY, 168).map((c) => (c.from > w.now - HOUR / 2 ? { ...c, from: Math.max(c.from, w.now + 1), tone: "idle" } : c))} /></div>
      </Cell>
      <AnswerCell w={w} name={name} className="md:col-span-12" height={280} />
    </Cells>
  )
}
