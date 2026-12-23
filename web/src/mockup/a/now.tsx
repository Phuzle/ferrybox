import { cn } from "cn"
import { PlusIcon } from "lucide-react"

import { Button } from "@/components/ui/button"
import { plural } from "@/lib/format"

import { NeedAction } from "../actions"
import { Ago, clock, Failed, Nothing, State, toneIcon, toneText, Waiting } from "../bits"
import { useOpen } from "../dialogs"
import { ProposedLinks } from "../proposed/links"
import { Go, to } from "../route"
import {
  backupJobs, byTone, hostTone, hostWords, jobID, list, needs, recent, servers, signIns, span, tunnelList, tunnelTarget, tunnelTone, tunnelWords, unread, upcoming, useWorld,
  type Moment, type Need, type World,
} from "../world"
import { aParts, laneCell, rowGrid } from "./parts"
import { Axis, BackupLane, Legend, RangePicker, ServerLane, SignInLane, TunnelLane, until, useRange } from "./timeline"

const { Page, Section } = aParts

export function Now() {
  const w = useWorld()
  const all = needs(w)
  const next = upcoming(w)
  const loading = w.hosts.loading || w.aws.loading || w.schedules.loading
  const failed = unread(w)
  const bare = !loading && !failed && servers(w).length === 0 && signIns(w).length === 0 && (w.apps.data?.tenants.length ?? 0) === 0
  if (bare) return <Start />
  return (
    <Page title={loading ? "Reading what is going on" : all.length ? `${plural(all.length, "thing needs", "things need")} you` : failed ? "ferrybox could not read everything" : "Nothing needs you"}>
      <div className="grid gap-x-10 gap-y-8 lg:grid-cols-[minmax(0,1fr)_22rem]">
        <div className="min-w-0">
          {failed && <Failed what={failed.what} error={failed.error} />}
          {loading && <Waiting rows={3} what="what needs you" />}
          {all.length > 0 && (
            <ul className="border-t-2 border-foreground">
              {all.map((n, i) => (
                <NeedRow key={n.id} need={n} now={w.now} first={i === 0} />
              ))}
            </ul>
          )}
          {!loading && !failed && all.length === 0 && <p className="max-w-[60ch] text-muted-foreground">Every server answers and every backup came in on time.</p>}
        </div>
        <section aria-labelledby="next" className="border-t-2 border-foreground">
          <h2 id="next" className="border-b border-border py-2.5 font-semibold">
            Next
          </h2>
          {loading ? <Waiting rows={3} what="what comes next" /> : next.length === 0 ? <p className="py-3 text-sm text-muted-foreground">{failed ? "Not known: part of it could not be read." : "Nothing is planned."}</p> : <ol>{next.slice(0, 5).map((m) => <NextRow key={m.id} m={m} now={w.now} />)}</ol>}
        </section>
      </div>
      <Timetable w={w} />
      <Recent w={w} />
      <ProposedLinks area="home" />
    </Page>
  )
}

function NeedRow({ need: n, now, first }: { need: Need; now: number; first: boolean }) {
  const Icon = toneIcon[n.tone]
  return (
    <li className={cn("flex flex-wrap items-center gap-x-4 gap-y-2 border-b border-border py-3", first && "py-4")}>
      <Icon className={cn("size-5 shrink-0 self-start", toneText[n.tone], first ? "mt-1" : "mt-0.5")} aria-label={n.tone === "bad" ? "Broken" : "Soon"} />
      <div className="min-w-0 flex-1 basis-56">
        <Go to={n.to} className={cn("font-semibold underline-offset-4 outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring", first && "text-xl tracking-[-0.01em]")}>
          {n.title}
        </Go>
        <p className="text-sm text-muted-foreground">
          {n.since && <span className="tabular-nums sm:hidden">For {span(now - n.since)}. </span>}
          {n.why}
          {n.also.length > 0 && <> {n.tone === "bad" ? "Waiting for it" : "Stops with it"}: {list(n.also)}.</>}
        </p>
      </div>
      {n.since && <span className="text-sm text-muted-foreground tabular-nums max-sm:hidden">for {span(now - n.since)}</span>}
      <span className="max-sm:w-full max-sm:pl-9">
        <NeedAction need={n} variant={first ? "default" : "outline"} />
      </span>
    </li>
  )
}

function NextRow({ m, now }: { m: Moment; now: number }) {
  return (
    <li className="grid grid-cols-[7.5rem_minmax(0,1fr)] gap-x-3 border-b border-border py-2 text-sm">
      <span className="font-medium tabular-nums">{clock(m.at, now)}</span>
      <Go to={m.to} className="truncate font-medium underline-offset-4 outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring">
        {m.what}
      </Go>
      <span className={cn("tabular-nums", m.tone === "warn" ? "text-warn-text" : "text-muted-foreground")}>{until(m.at, now)}</span>
      <span className="truncate text-muted-foreground">{m.detail}</span>
    </li>
  )
}

function Timetable({ w }: { w: World }) {
  const range = useRange(w.now)
  const jobs = backupJobs(w).sort(byTone)
  const tunnels = tunnelList(w).filter((f) => f.enabled)
  return (
    <section aria-labelledby="timetable" className="[--act:0px]">
      <div className="flex flex-wrap items-center justify-between gap-3 pb-2">
        <h2 id="timetable" className="text-lg font-semibold tracking-[-0.01em]">
          Timetable
        </h2>
        <RangePicker range={range} />
      </div>
      <Axis range={range} />
      <Lanes title="Servers" to={to.servers} loading={w.hosts.loading} error={w.hosts.error} none="No servers yet.">
        {servers(w).map((h) => (
          <LaneRow key={h.name} to={to.server(h.name)} name={h.name} lane={<ServerLane host={h} w={w} range={range} />} state={<State tone={hostTone(h)}>{hostWords(h, w)}</State>} />
        ))}
      </Lanes>
      <Lanes title="AWS sign-ins" to={to.aws} loading={w.signIns.loading} error={w.signIns.error} none="No AWS sign-ins.">
        {signIns(w).map((s) => (
          <LaneRow key={s.session.name} to={to.signIn(s.session.name)} name={s.session.name} lane={<SignInLane s={s} w={w} range={range} />} state={<State tone={s.tone}>{s.words}</State>} />
        ))}
      </Lanes>
      <Lanes title="Open tunnels" to={to.tunnels} loading={w.tunnels.loading} error={w.tunnels.error} none="No tunnel is open.">
        {tunnels.map((f) => (
          <LaneRow key={f.id} to={to.tunnels} name={`${f.bindPort} to ${tunnelTarget(f).name}`} lane={<TunnelLane f={f} w={w} range={range} />} state={<State tone={tunnelTone(f)}>{tunnelWords(f, w.now)}</State>} />
        ))}
      </Lanes>
      <Lanes title="Backups" to={to.backups} loading={w.schedules.loading} error={w.schedules.error} none="Nothing is backed up yet.">
        {jobs.map((j) => (
          <LaneRow key={jobID(j)} to={to.backup(j.app)} name={jobID(j)} lane={<BackupLane job={j} range={range} />} state={<State tone={j.tone}>{j.words}</State>} />
        ))}
      </Lanes>
      <Legend />
    </section>
  )
}

function Lanes({ title, to: path, loading, error, none, children }: { title: string; to: string; loading: boolean; error?: Error; none: string; children: React.ReactNode[] }) {
  return (
    <div>
      <h3 className="border-b border-border pt-4 pb-1 text-sm font-semibold">
        <Go to={path} className="underline-offset-4 outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring">
          {title}
        </Go>
      </h3>
      {children.length > 0 ? children : loading ? <Waiting rows={3} what={title} /> : <p className="py-2.5 text-sm text-muted-foreground">{error ? "Could not be read." : none}</p>}
    </div>
  )
}

function LaneRow({ to: path, name, lane, state }: { to: string; name: string; lane: React.ReactNode; state: React.ReactNode }) {
  return (
    <div className={cn(rowGrid, "min-h-9 border-b border-border hover:bg-card")}>
      <Go to={path} className="truncate pt-1.5 text-sm font-medium underline-offset-4 outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring md:pt-0">
        {name}
      </Go>
      <div className={cn(laneCell, "order-3 col-span-2 md:order-none md:col-span-1")}>{lane}</div>
      <div className="justify-self-end pt-1.5 md:justify-self-start md:pt-0">{state}</div>
      <span className="hidden md:block" />
    </div>
  )
}

// fold keeps one line for a job whose backups all went well: hourly ones
// would push everything else off the list.
function fold(all: Moment[]): (Moment & { times: number })[] {
  const out = new Map<string, Moment & { times: number }>()
  for (const m of all) {
    const key = m.kind === "backup" && m.tone === "ok" ? m.what : m.id
    const seen = out.get(key)
    if (seen) seen.times++
    else out.set(key, { ...m, times: 1 })
  }
  return [...out.values()]
}

function Recent({ w }: { w: World }) {
  const all = fold(recent(w))
  if (all.length === 0) return null
  return (
    <Section title="In the last 24 hours">
      <ol className="lg:columns-2 lg:gap-x-10">
        {all.slice(0, 16).map((m) => (
          <Happened key={m.id} m={m} now={w.now} times={m.times} />
        ))}
      </ol>
    </Section>
  )
}

export function Happened({ m, now, times = 1 }: { m: Moment; now: number; times?: number }) {
  const Icon = toneIcon[m.tone]
  return (
    <li className="flex break-inside-avoid items-baseline gap-3 border-b border-border py-2 text-sm">
      <span className="w-26 shrink-0 text-muted-foreground tabular-nums">{clock(m.at, now)}</span>
      <Icon className={cn("size-4 shrink-0 self-center", toneText[m.tone])} aria-hidden />
      <span className="min-w-0 flex-1">
        <Go to={m.to} className="font-medium underline-offset-4 outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring">
          {m.what}
        </Go>
        {(m.detail || times > 1) && <span className="text-muted-foreground"> {times > 1 ? `${times} times` : m.detail}</span>}
      </span>
      <span className="hidden shrink-0 text-muted-foreground sm:inline">
        <Ago at={m.at} now={now} />
      </span>
    </li>
  )
}

function Start() {
  const open = useOpen()
  return (
    <Page title="Start with a server" lead="ferrybox keeps watch over the machines you reach from this Mac. Everything it does shows up here on one line of time.">
      <Nothing
        title="Nothing to watch yet"
        action={
          <Button onClick={() => open({ kind: "server" })}>
            <PlusIcon data-icon="inline-start" />
            Add a server
          </Button>
        }
      >
        Add the first server you log in to with ssh. After that you can open tunnels through it and fetch its backups.
      </Nothing>
      <ProposedLinks area="home" />
    </Page>
  )
}
