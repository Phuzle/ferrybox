import * as React from "react"
import { ActivityIcon, ArchiveIcon, CableIcon, CircleAlertIcon, CloudIcon, GaugeIcon, HardDriveIcon, HouseIcon, KeyRoundIcon, ServerIcon, TimerIcon, type LucideIcon } from "lucide-react"
import { cn } from "cn"

import { timeAgo } from "@/lib/format"

import { NeedAction, SignInButton } from "../actions"
import { Failed } from "../bits"
import { Dial, LineChart, Split, Ticks } from "../charts"
import { useOpen } from "../dialogs"
import { answerText, answerTime, backupStats, DAY, fleet, pct, runStats, signed, signInLeft, signInStats, size, sizeText, storage, timesOf, tunnelStats } from "../metrics"
import { Go, to } from "../route"
import { activity } from "../views"
import { anyLoading, needs, servers, unread, useWorld, type Moment, type World } from "../world"
import { btn, Figure, Grid, Loading, mono, Panel, Pick, softTone, Tag } from "./parts"
import { ServerTable } from "./servers"
import { Frame } from "./shell"
import { Start } from "./start"

export function HomeScreen() {
  const w = useWorld()
  const lost = unread(w)
  const waiting = anyLoading(w.hosts, w.runs, w.signIns, w.history)
  const nothing = !lost && !waiting && servers(w).length === 0
  return (
    <Frame title="Home" icon={HouseIcon}>
      {waiting ? <Loading what="everything" /> : lost ? <div className="p-5"><Failed what={lost.what} error={lost.error} /></div> : nothing ? <Start /> : <Board w={w} />}
    </Frame>
  )
}

function Board({ w }: { w: World }) {
  return (
    <Grid rows={3}>
      <Figures w={w} />
      <AnswerDial w={w} />
      <Needs w={w} />
      <Storage w={w} />
      <SignIns w={w} />
      <Answers w={w} className="lg:col-span-12 xl:col-span-5" />
      <Panel title="Servers" icon={ServerIcon} className="pb-0 lg:col-span-12 xl:col-span-8">
        <ServerTable w={w} />
      </Panel>
      <Activity w={w} className="lg:col-span-12 xl:col-span-4" />
    </Grid>
  )
}

function Figures({ w }: { w: World }) {
  const f = fleet(w)
  const t = tunnelStats(w)
  const b = backupStats(w)
  const r = runStats(w, 7 * 24)
  const parts = [
    { name: "Good", value: r.good, color: "var(--chart-line)", text: "" },
    { name: "Failed", value: r.failed, color: "var(--bad)", text: r.failed ? "text-bad-text" : "text-muted-foreground" },
  ]
  return (
    <Panel className="lg:col-span-7 xl:col-span-5">
      <div className="grid grid-cols-3 gap-4">
        <Figure label="Uptime" value={pct(f.uptime)} sub={f.uptimeChange === undefined || Math.abs(f.uptimeChange) < 0.05 ? "7 days" : `${signed(f.uptimeChange, " pts")} today`} subTone={f.uptimeChange !== undefined && f.uptimeChange < -0.05 ? "bad" : (f.uptimeChange ?? 0) > 0.05 ? "ok" : undefined} />
        <Figure label="Tunnels" value={t.on ? `${t.open}/${t.on}` : "0"} sub={t.stuck ? `${t.stuck} stuck` : t.on ? "All open" : "None yet"} subTone={t.stuck ? "warn" : t.on ? "ok" : undefined} />
        <Figure label="Backups" value={b.on ? `${b.good}/${b.on}` : "0"} tone={b.failing ? "bad" : undefined} sub={b.failing || b.late ? [b.failing && `${b.failing} failing`, b.late && `${b.late} late`].filter(Boolean).join(", ") : b.on ? "All good" : "None yet"} subTone={b.failing ? "bad" : b.late ? "warn" : b.on ? "ok" : undefined} />
      </div>
      <div className="mt-auto pt-6">
        <div className="flex items-baseline justify-between text-[13px] font-medium">
          Backup runs
          <span className={cn(mono, "text-muted-foreground")}>7 days</span>
        </div>
        <Split className="mt-2.5" label={`${r.good} good, ${r.failed} failed`} parts={parts} />
        <div className="mt-2 flex flex-wrap gap-x-5 gap-y-1 text-[12px]">
          {parts.map((p) => (
            <span key={p.name} className={cn("inline-flex items-center gap-1.5", p.text)}>
              <span aria-hidden className="size-1.5 rounded-full" style={{ background: p.color }} />
              {p.name}
              <span className={mono}>{p.value}</span>
            </span>
          ))}
          <span className={cn(mono, "ml-auto text-muted-foreground")}>{pct(r.all ? (100 * r.good) / r.all : undefined)}</span>
        </div>
      </div>
    </Panel>
  )
}

function AnswerDial({ w }: { w: World }) {
  const [name, setName] = React.useState("")
  const list = servers(w).filter((h) => h.health.latency_ms !== undefined)
  const f = fleet(w)
  const now = name ? list.find((h) => h.name === name)?.health.latency_ms : f.answer
  const day = timesOf(w, "day", name || undefined).filter((v): v is number => v !== null)
  const usual = day.length ? [...day].sort((a, b) => a - b)[Math.floor(day.length / 2)] : undefined
  const [value, unit] = answerTime(now)
  const change = now !== undefined && usual !== undefined ? now - usual : undefined
  const tone = now !== undefined && now >= 1000 ? "warn" : "ok"
  return (
    <Panel title="Answer time" icon={GaugeIcon} className="max-lg:order-1 lg:col-span-5 xl:col-span-3" tools={list.length > 1 && <Pick label="Server" value={name} onPick={setName} options={[{ id: "", name: "all" }, ...list.map((h) => ({ id: h.name, name: h.name }))]} />}>
      <Dial size={196} part={now === undefined ? 0 : Math.min(1, now / 100)} tone={tone} label={`Answers in ${answerText(now)}, on a scale to 100 ms`} className="mt-auto">
        <span className="font-mono text-[28px] leading-8 tracking-[-0.055em]">{value}{unit}</span>
        {change !== undefined && <span className={cn("text-[12px]", change > 5 ? "text-warn-text" : "text-muted-foreground")}>{Math.abs(change) < 1 ? "as usual" : `${signed(change, " ms")} vs usual`}</span>}
      </Dial>
    </Panel>
  )
}

const kindIcon: Record<string, LucideIcon> = { server: ServerIcon, aws: CloudIcon, backup: ArchiveIcon, key: KeyRoundIcon, tunnel: CableIcon }

function Needs({ w }: { w: World }) {
  const list = needs(w)
  return (
    <Panel title="Needs you" icon={CircleAlertIcon} className="lg:col-span-12 xl:col-span-4" tools={list.length > 0 && <Tag tone="bad">{list.length}</Tag>}>
      {list.length === 0 ? (
        <div className="grid flex-1 place-items-center py-6 text-[13px] text-muted-foreground">Nothing right now</div>
      ) : (
        <ul className="-my-1 flex flex-col">
          {list.slice(0, 4).map((n) => {
            const Icon = kindIcon[n.kind]
            return (
              <li key={n.id} className="relative flex items-center gap-2.5 border-b border-[var(--chart-grid)] py-[5px] last:border-0">
                <span className={cn("grid size-6.5 shrink-0 place-items-center rounded-[6px] border", softTone[n.tone])}><Icon className="size-3.5" aria-hidden /></span>
                <div className="min-w-0 flex-1 leading-[1.35]">
                  <Go to={n.to} className={cn(mono, "block truncate font-medium outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring")}>{n.name}</Go>
                  <div className="truncate text-[12px] text-muted-foreground">{n.line}</div>
                </div>
                <NeedAction need={n} variant="outline" size="xs" className={btn} />
              </li>
            )
          })}
        </ul>
      )}
    </Panel>
  )
}

function Storage({ w }: { w: World }) {
  const s = storage(w)
  const [value, unit] = size(s.total)
  const used = s.disk ? (s.disk - (s.free ?? 0)) / s.disk : 0
  const other = "color-mix(in oklab, var(--chart-line) 38%, var(--card))"
  const parts = [
    { name: "Backups", value: s.total, color: "var(--chart-line)" },
    ...(s.disk ? [{ name: "Other files", value: s.other ?? 0, color: other }, { name: "Free", value: s.free ?? 0, color: "var(--chart-rest)" }] : []),
  ]
  return (
    <Panel title="Storage" icon={HardDriveIcon} className="lg:col-span-7 xl:col-span-4" tools={<Go to={to.proposed("storage")} className="text-[12px] text-muted-foreground underline-offset-4 outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring">Forecast</Go>}>
      <div className="flex items-baseline gap-1.5 font-mono tracking-[-0.045em]">
        <span className="text-[29px] leading-9 tracking-[-0.055em]">{value}</span>
        <span className="text-[15px] tracking-normal text-muted-foreground">{unit}</span>
        {s.disk && <span className="text-[12px] tracking-[-0.02em] text-muted-foreground">/ {sizeText(s.disk)} disk</span>}
      </div>
      <Split className="mt-2.5" gap={0} label={parts.map((p) => `${p.name} ${sizeText(p.value)}`).join(", ")} parts={parts} />
      <div className="mt-1.5 flex justify-between text-[12px]">
        <span>{pct(100 * used, 0)} used</span>
        <span className={cn(used > 0.85 ? "text-warn-text" : "text-muted-foreground")}>{sizeText(s.free)} free</span>
      </div>
      <dl className="mt-3 flex flex-col gap-2 text-[12.5px]">
        {parts.map((p) => (
          <div key={p.name} className="flex items-center gap-2">
            <span aria-hidden className="size-1.5 rounded-full" style={{ background: p.color }} />
            <dt>{p.name}</dt>
            <dd className={cn(mono, "ml-auto")}>{sizeText(p.value)}</dd>
          </div>
        ))}
      </dl>
      {s.month !== undefined && (
        <div className="mt-auto flex justify-between border-t border-border pt-2.5 text-[12px] text-muted-foreground max-xl:mt-3">
          <span>Backups grow</span>
          <span className="text-foreground">{sizeText(s.month)} a month</span>
        </div>
      )}
    </Panel>
  )
}

function SignIns({ w }: { w: World }) {
  const { all } = signInStats(w)
  return (
    <Panel title="AWS sign-ins" icon={CloudIcon} className="lg:col-span-5 xl:col-span-3">
      {all.length === 0 ? (
        <div className="grid flex-1 place-items-center py-6 text-[13px] text-muted-foreground">None yet</div>
      ) : (
        <div className="flex flex-1 flex-col justify-between gap-3">
          {[...all].reverse().map((s) => {
            const left = signInLeft(s.ends, w.now)
            return (
              <div key={s.session.name}>
                <div className="mb-1.5 flex h-6.5 items-center justify-between gap-2 text-[12.5px]">
                  <span className="font-medium">{s.session.name}</span>
                  {s.tone === "bad" || s.tone === "idle" ? <SignInButton session={s.session.name} variant="outline" size="xs" className={btn} /> : <span className={cn(mono, s.tone === "warn" && "text-warn-text")}>{s.words.replace(" left", "")}</span>}
                </div>
                <Ticks part={left} tone={s.tone} label={`${s.session.name}: ${s.words}`} />
              </div>
            )
          })}
        </div>
      )}
    </Panel>
  )
}

export function Answers({ w, name: fixed, className, height = 188 }: { w: World; name?: string; className?: string; height?: number }) {
  const [name, setName] = React.useState("")
  const [long, setLong] = React.useState<"day" | "week">("day")
  const show = fixed ?? name
  const list = Object.entries(w.history.data?.hosts ?? {}).filter(([, h]) => h.week.some((v) => v !== null)).map(([n]) => n)
  return (
    <Panel
      title={fixed ? "Answer time" : "All servers"}
      icon={ActivityIcon}
      className={className}
      tools={
        <>
          {!fixed && list.length > 1 && <Pick label="Server" value={name} onPick={setName} options={[{ id: "", name: "median" }, ...list.map((n) => ({ id: n, name: n }))]} />}
          <Pick label="Time" value={long} onPick={(v) => setLong(v as "day" | "week")} options={[{ id: "day", name: "24h" }, { id: "week", name: "7d" }]} />
        </>
      }
    >
      <LineChart smooth values={timesOf(w, long, show || undefined)} from={w.now - (long === "day" ? DAY : 7 * DAY)} to={w.now} format={answerText} height={height} points={72} label={`Answer time of ${show || "all servers"}`} className="mt-auto -ml-2 w-[calc(100%+0.5rem)]" />
    </Panel>
  )
}

const when = (at: number, now: number) => timeAgo(new Date(at).toISOString(), now)
const verb: Record<string, string> = { server: "Server", tunnel: "Tunnel", aws: "AWS", backup: "Backup", key: "Key" }

export function Activity({ w, className, only, hours = 24, most = 6, title = "Activity" }: { w: World; className?: string; only?: (m: Moment) => boolean; hours?: number; most?: number; title?: string }) {
  const list = activity(w, hours, 60).filter(only ?? (() => true)).slice(0, most)
  return (
    <Panel title={title} icon={TimerIcon} className={className} tools={<span className={cn(mono, "text-muted-foreground")}>{hours === 24 ? "24h" : `${hours / 24}d`}</span>}>
      {list.length === 0 ? (
        <div className="grid flex-1 place-items-center py-6 text-[13px] text-muted-foreground">Quiet</div>
      ) : (
        <ol className="flex flex-col">
          {list.map((m, i) => {
            const Icon = kindIcon[m.kind]
            return (
              <li key={m.id} className="relative flex gap-3 pb-3 last:pb-0">
                {i < list.length - 1 && <span aria-hidden className="absolute top-7 bottom-0 left-3 border-l border-dashed border-input" />}
                <span className={cn("z-[1] grid size-6.5 shrink-0 place-items-center rounded-full border", softTone[m.tone])}><Icon className="size-3.5" aria-hidden /></span>
                <div className="min-w-0 leading-tight">
                  <Go to={m.to} className="block truncate text-[12.5px] font-medium outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring">{m.what}</Go>
                  <div className="mt-1 flex items-center gap-2 text-[11px] text-muted-foreground">
                    <Tag tone={m.tone}>{verb[m.kind]}</Tag>
                    <span className="truncate font-mono">{when(m.at, w.now)}{m.detail && ` [${m.detail}]`}{m.times > 1 && ` ×${m.times}`}</span>
                  </div>
                </div>
              </li>
            )
          })}
        </ol>
      )}
    </Panel>
  )
}

export function AddServer() {
  const open = useOpen()
  return <button type="button" onClick={() => open({ kind: "server" })} className="h-8 rounded-[6px] bg-primary px-3 text-[12.5px] font-medium text-primary-foreground outline-none hover:opacity-90 focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background">Add server</button>
}
