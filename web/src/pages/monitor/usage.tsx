// The host page's Usage tab: is there room, what fills it, and what happened.

import * as React from "react"
import { ArrowRightIcon, ArrowUpCircleIcon, ChevronRightIcon, EllipsisIcon, PackageIcon, PanelBottomIcon, PlayIcon, PowerIcon, PowerOffIcon, RefreshCwIcon, SlidersHorizontalIcon } from "lucide-react"

import { useNow } from "@/components/aws-bits"
import { Band } from "@/components/band"
import { EmptyPage, Learn } from "@/components/learn"
import { Failed, Nothing, Reading, Section, ShowRest } from "@/components/page"
import { Command } from "@/components/pull-bits"
import { Segments } from "@/components/segments"
import { Light, State } from "@/components/state"
import { Button } from "@/components/ui/button"
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu"
import { Spinner } from "@/components/ui/spinner"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { errorMessage, runAction } from "@/lib/actions"
import { channelsPath, realChannels, rulesPath, alertsKeys, type Channel } from "@/lib/alerts"
import { ApiError, request, type HostStatus } from "@/lib/api"
import { routeMissing } from "@/lib/aws-databases"
import { clock } from "@/lib/chart"
import { cpuText, size } from "@/lib/docker"
import { cleanupPath, containerPath, overviewPath, type HistoryRange } from "@/lib/docker-api"
import { atPlace } from "@/lib/docker-place"
import { addFailure } from "@/lib/docker-places"
import { dayText, plural, fullStop, sentence, timeAgo } from "@/lib/format"
import { cannotRun, diskText, diskTitle, diskTone, fresh, momentsOf, monitorApi, monitorChanged, monitorKeys, othersText, share, timeOf, type MonitorCheck, type MonitorContainer, type MonitorEvent, type MonitorHost, type MonitorJob, type MonitorList, type Moment } from "@/lib/monitor"
import { Link, setSearchParams, useSearchParam } from "@/lib/router"
import { errorCode } from "@/lib/sync"
import { terminals } from "@/lib/terminals"
import { byTone } from "@/lib/tone"
import { visibleText } from "@/lib/untrusted"
import { usePlaces } from "@/lib/use-places"
import { useQuery } from "@/lib/use-query"
import { cn } from "@/lib/utils"
import { ranges, historyPoll } from "@/pages/docker/ranges"
import { Charts, OneContainer } from "@/pages/monitor/charts"
import { jobTitle, startJob, tellJob, useJob } from "@/pages/monitor/job"
import { Installed, ownText, SwitchOff, SwitchOn, Watching } from "@/pages/monitor/switch"

type Asking = "off" | "installed" | "job"

export function UsageTab({ h }: { h: HostStatus }) {
  const host = h.name
  const list = useQuery<MonitorList>(monitorKeys.list, { pollMs: 30_000 })
  const [asking, setAsking] = React.useState<Asking>()
  // The look that found that it can run there: the question comes next.
  const [check, setCheck] = React.useState<MonitorCheck>()
  const [seen, setSeen] = React.useState<string>()
  const close = () => {
    setAsking(undefined)
    setCheck(undefined)
  }
  const job = useJob(host, (j) => {
    close()
    tellJob(j, host)
  })
  const m = list.data?.hosts?.find((x) => x.host === host)
  if (!list.data)
    return routeMissing(list.error) ? (
      <Nothing>This ferrybox does not know monitoring yet. Update it, then the figures of {host} can show here.</Nothing>
    ) : list.error ? (
      <Failed title="Could not read what is monitored" error={list.error} onRetry={() => void list.refresh()} />
    ) : (
      <Reading what={`the figures of ${host}`} />
    )
  const open = asking || check
  const running = job?.state === "running"
  return (
    <>
      {!open && job && (running || (job.state === "failed" && job.id !== seen)) && (
        <Band
          role="status"
          tone={running ? "idle" : "bad"}
          title={jobTitle(job, host)}
          action={
            <>
              {!running && (
                <Button variant="ghost" onClick={() => setSeen(job.id)}>
                  Put away
                </Button>
              )}
              <Button variant="outline" onClick={() => setAsking("job")}>
                {running && <Spinner data-icon="inline-start" />}
                {job.prompt ? "Answer it" : "Show the steps"}
              </Button>
            </>
          }
        >
          {running ? (job.prompt ? "The server asks for your sudo password." : `${visibleText(job.steps?.find((s) => s.state === "running")?.text ?? "It begins")}.`) : fullStop(sentence(visibleText(job.error || "It ended without a reason.")))}
        </Band>
      )}
      {m && m.state !== "off" ? <Usage key={host} first={m} job={job} onAsk={setAsking} /> : <Off h={h} m={m} busy={running} onCan={setCheck} />}
      {asking === "job" && job && <Watching host={host} job={job} onClose={close} />}
      {asking === "off" && m && <SwitchOff m={m} job={job} onClose={close} />}
      {asking === "installed" && m && <Installed m={m} job={job} onClose={close} />}
      {check && <SwitchOn host={host} check={check} job={job} onClose={close} />}
    </>
  )
}

// ---- not switched on

function Off({ h, m, busy, onCan }: { h: HostStatus; m?: MonitorHost; busy: boolean; onCan: (c: MonitorCheck) => void }) {
  const host = h.name
  const [looking, setLooking] = React.useState(false)
  const [found, setFound] = React.useState<{ check?: MonitorCheck; error?: unknown }>()
  const look = async () => {
    setLooking(true)
    try {
      const c = await request<MonitorCheck>("GET", monitorKeys.check(host))
      if (c.can) {
        setFound(undefined)
        onCan(c)
      } else setFound({ check: c })
    } catch (error) {
      setFound({ error })
    }
    setLooking(false)
  }
  if (found) return <CannotRun h={h} {...found} looking={looking} onLook={() => void look()} />
  // Not disabled as it looks: it has the focus, and gets it back later.
  const start = (
    <Button disabled={busy} aria-disabled={looking || undefined} className="aria-disabled:opacity-50" onClick={() => !looking && void look()}>
      {looking ? <Spinner data-icon="inline-start" /> : <PowerIcon data-icon="inline-start" />}
      {looking ? "Looking at the server" : "Switch on monitoring"}
    </Button>
  )
  if (m) return <Past m={m} start={start} />
  return (
    <EmptyPage
      illustration="hosts"
      title={`See what ${host} is doing`}
      text="CPU, memory, disk and network, now and up to a year back."
      steps={["ferrybox puts one small program there. It opens no port and has no rights.", "It measures on its own, so a closed laptop misses nothing.", "It tells your phone or Slack when the disk fills up or a container is ended, also while this computer sleeps."]}
      action={start}
      guide="ssh/monitoring"
    />
  )
}

// Past is a server that was monitored once: its history is still here.
function Past({ m, start }: { m: MonitorHost; start: React.ReactNode }) {
  const v = useUsage(m)
  const until = timeOf(m.off) ?? timeOf(m.heard)
  return (
    <>
      <Band tone="idle" role="status" title={`${m.host} is not monitored`} action={start}>
        What was measured{until !== undefined && ` until ${dayText(new Date(until).toISOString())}`} is still here.
      </Band>
      <div className="flex justify-end">
        <Ranges range={v.range} />
      </div>
      <Charts {...v.shared} old />
      <Happened v={v} />
    </>
  )
}

// The ways that ssh can fail are the same as for Docker on a server.
const sshCodes = ["ssh", "needs_password", "host_key"]

function CannotRun({ h, check, error, looking, onLook }: { h: HostStatus; check?: MonitorCheck; error?: unknown; looking: boolean; onLook: () => void }) {
  const code = check?.code ?? errorCode(error) ?? ""
  const again = (
    // The button that led here is gone, so the focus goes to this one.
    <Button variant="outline" autoFocus aria-disabled={looking || undefined} className="aria-disabled:opacity-50" onClick={() => !looking && onLook()}>
      {looking ? <Spinner data-icon="inline-start" /> : <RefreshCwIcon data-icon="inline-start" />}
      Look again
    </Button>
  )
  if (sshCodes.includes(code)) {
    const f = addFailure(error ?? new ApiError(502, check?.reason ?? "", { code }), h)
    return (
      <Band tone="bad" title={f.title} action={again}>
        <p>{f.text}</p>
        {f.said && <p className="mt-1">{visibleText(f.said)}</p>}
        {f.command && (
          <div className="mt-2 max-w-xl text-foreground">
            <Command text={f.command} />
          </div>
        )}
      </Band>
    )
  }
  if (error !== undefined && !cannotRun[code])
    return (
      <Band tone="bad" title={`Could not look at ${h.name}`} action={again}>
        {visibleText(errorMessage(error))}
      </Band>
    )
  return (
    <EmptyPage
      illustration="hosts"
      title={`Monitoring cannot run on ${h.name} yet`}
      text={[check?.reason && fullStop(sentence(visibleText(check.reason))), cannotRun[code]].filter(Boolean).join(" ")}
      steps={["What works here: ferrybox checks from this computer that the server answers, and how fast."]}
      action={again}
      guide="ssh/monitoring"
    />
  )
}

// ---- switched on

type UsageView = ReturnType<typeof useUsage>

const spans: Record<HistoryRange, number> = { "1h": 1 / 24, "24h": 1, "7d": 7, "30d": 30, "1y": 365 }

function useUsage(m: MonitorHost) {
  const tick = useNow()
  // The charts move on every 15 s, as the figures do.
  const now = Math.floor(tick / 15_000) * 15_000
  const asked = useSearchParam("range")
  // One that is off opens where there still is something.
  const off = m.state === "off" ? now - (timeOf(m.heard) ?? timeOf(m.off) ?? now) : 0
  const usual: HistoryRange = m.state === "starting" ? "1h" : off > 6 * 86_400_000 ? "30d" : off > 20 * 3_600_000 ? "7d" : "24h"
  const range = ranges.find((r) => r.id === asked)?.id ?? usual
  const [cursor, setCursor] = React.useState<number>()
  const events = useQuery<{ events: MonitorEvent[] | null }>(monitorKeys.events(m.host, range), { pollMs: historyPoll(range) })
  const moments = React.useMemo(() => momentsOf(events.data?.events, now), [events.data, now])
  const old = !fresh(m) && m.state !== "starting"
  return { m, tick, range, now, events, moments, setCursor, old, shared: { m, range, now, from: now - spans[range] * 86_400_000, moments, cursor, onCursor: setCursor, old } }
}

const Ranges = ({ range }: { range: HistoryRange }) => (
  <Segments label="How far back" value={range} options={ranges} onPick={(r) => setSearchParams({ range: r }, { replace: true })} />
)

function Usage({ first, job, onAsk }: { first: MonitorHost; job?: MonitorJob; onAsk: (what: Asking) => void }) {
  const q = useQuery<MonitorHost>(monitorKeys.watched(first.host), { pollMs: 15_000 })
  const m = q.data ?? first
  const v = useUsage(m)
  const name = useSearchParam("container")
  const containers = m.containers ?? []
  const picked = name ? (containers.find((c) => c.name === name) ?? { name }) : undefined
  const heard = timeOf(m.heard)
  const others = othersText(m.others, v.tick)
  return (
    <>
      <Trouble m={m} heard={heard} now={v.tick} busy={job?.state === "running"} onAsk={onAsk} />
      {m.state !== "starting" && (
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="text-muted-foreground">
            {v.old ? (
              <State tone={m.state === "stopped" ? "bad" : "warn"}>{heard === undefined ? "Not heard from yet" : `Last heard from ${timeAgo(m.heard!, v.tick)}`}</State>
            ) : (
              <span className="inline-flex items-center gap-2">
                <Light tone="ok" />
                <span>
                  <span className="text-foreground">Live</span>, every 15 s
                </span>
              </span>
            )}
          </div>
          <div className="flex items-center gap-1.5">
            <Ranges range={v.range} />
            <More m={m} onAsk={onAsk} />
          </div>
        </div>
      )}
      {!picked && <Looks m={m} />}
      {picked ? <OneContainer key={picked.name} c={picked} {...v.shared} /> : <Charts {...v.shared} />}
      {!picked && <Happened v={v} />}
      {containers.length > 0 && <Containers m={m} old={v.old} picked={picked?.name} />}
      {!picked && containers.length === 0 && m.state !== "starting" && <Learn page="usage" count={1} />}
      {!picked && others && <p className="text-xs text-pretty wrap-anywhere text-muted-foreground">{others}. Each has its own alert rules and channels.</p>}
    </>
  )
}

function More({ m, onAsk }: { m: MonitorHost; onAsk: (what: Asking) => void }) {
  const since = timeOf(m.since)
  const own = ownText(m)
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button variant="ghost" size="icon" aria-label="More about monitoring">
          <EllipsisIcon />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="w-auto max-w-72 min-w-60">
        <DropdownMenuItem asChild>
          <Link href={rulesPath}>
            <SlidersHorizontalIcon />
            Alert rules
          </Link>
        </DropdownMenuItem>
        <DropdownMenuItem onSelect={() => onAsk("installed")}>
          <PackageIcon />
          What is installed
        </DropdownMenuItem>
        <DropdownMenuSeparator />
        <DropdownMenuItem variant="destructive" onSelect={() => onAsk("off")}>
          <PowerOffIcon />
          Switch off monitoring
        </DropdownMenuItem>
        <p className="px-2 py-1.5 text-xs text-muted-foreground">
          {[m.version && `Probe ${visibleText(m.version)}`, since && `on since ${dayText(m.since!)}`].filter(Boolean).join(", ")}.
          {own && (
            <>
              <br />
              It uses {own}.
            </>
          )}
        </p>
      </DropdownMenuContent>
    </DropdownMenu>
  )
}

const collect = (m: MonitorHost) =>
  runAction(
    async () => {
      const got = await monitorApi.collect(m.host)
      if (got && !fresh(got)) throw new Error(got.reason || "It does not answer")
      return got
    },
    { success: `${m.host} answers, and its figures are here`, error: `Still nothing from ${m.host}`, invalidate: monitorChanged }
  )

const TryNow = ({ m, main }: { m: MonitorHost; main?: boolean }) => {
  const [busy, setBusy] = React.useState(false)
  return (
    <Button
      variant={main ? "default" : "outline"}
      disabled={busy}
      onClick={() => {
        setBusy(true)
        void collect(m).then(() => setBusy(false))
      }}
    >
      {busy ? <Spinner data-icon="inline-start" /> : <RefreshCwIcon data-icon="inline-start" />}
      {busy ? "Trying" : "Try now"}
    </Button>
  )
}

// Install puts the program there again, newer or running, and your rules with
// it. Others may use the part for health checks, so it is never taken away.
function Install({ m, icon: Icon, label, off, onAsk }: { m: MonitorHost; icon: typeof PlayIcon; label: string; off: boolean; onAsk: (what: Asking) => void }) {
  const [busy, setBusy] = React.useState(false)
  const go = async () => {
    setBusy(true)
    const r = await runAction(() => monitorApi.on(m.host, m.health || undefined), { error: `Could not start that on ${m.host}`, invalidate: monitorChanged })
    setBusy(false)
    if (!r.ok) return
    startJob(m.host, r.value)
    onAsk("job")
  }
  return (
    <Button disabled={busy || off} onClick={() => void go()}>
      {busy ? <Spinner data-icon="inline-start" /> : <Icon data-icon="inline-start" />}
      {label}
    </Button>
  )
}

// Trouble is what keeps the figures from being the newest, and what to do.
function Trouble({ m, heard, now, busy, onAsk }: { m: MonitorHost; heard?: number; now: number; busy: boolean; onAsk: (what: Asking) => void }) {
  const channels = useQuery<{ channels: Channel[] | null }>(m.state === "starting" ? alertsKeys.channels : null)
  const at = heard === undefined ? "it was switched on" : clock(heard, now)
  const said = (...list: (string | undefined)[]) => list.filter(Boolean).map((x) => fullStop(sentence(visibleText(x!)))).join(" ")
  const why = said(m.reason, m.fix)
  switch (m.state) {
    case "starting": {
      const since = timeOf(m.since)
      const none = channels.data && !realChannels(channels.data.channels ?? []).length
      return (
        <Band
          role="status"
          tone="ok"
          title={`${m.host} is monitored`}
          action={
            <>
              {none && (
                <Button asChild variant="outline">
                  <Link href={channelsPath}>Choose where alerts go</Link>
                </Button>
              )}
              <More m={m} onAsk={onAsk} />
            </>
          }
        >
          {since !== undefined && now - since < 3_600_000 ? `On for ${plural(Math.max(1, Math.round((now - since) / 60_000)), "minute")}. ` : ""}The charts fill up as it measures.
        </Band>
      )
    }
    case "outdated":
      return (
        <Band tone="warn" title="The probe is older than ferrybox" action={<Install m={m} icon={ArrowUpCircleIcon} label="Update it" off={busy} onAsk={onAsk} />}>
          {m.version && m.latest ? `It has version ${visibleText(m.version)}, ferrybox brings ${m.latest}. ` : ""}
          {why || "It is too old to give its figures."} Updating takes a few seconds and loses nothing.
        </Band>
      )
    case "left":
      return (
        <Band tone="warn" title={m.code === "shared" ? "Your alert rules can be overwritten" : "The server does not take your alert rules"} action={<Install m={m} icon={SlidersHorizontalIcon} label="Make a place for them" off={busy} onAsk={onAsk} />}>
          {said(m.reason || "Somebody may have put the probe there anew")} {m.code !== "shared" && "The figures still come, but the server sends you no alerts. "}This takes a few seconds and changes nothing for others.
        </Band>
      )
    case "stopped":
      return (
        <Band tone="bad" title={m.code === "missing" ? "The probe is not on the server any more" : "The probe has stopped"} action={<Install m={m} icon={PlayIcon} label={m.code === "missing" ? "Put it there again" : "Start it again"} off={busy} onAsk={onAsk} />}>
          The server answers, but nobody has measured there since {at}, and it sends no alerts. {why}
        </Band>
      )
    case "password":
      return (
        <Band
          tone="warn"
          title="ferrybox waits for your key"
          action={
            <>
              <TryNow m={m} />
              <Button onClick={() => void terminals.openHere(m.host)}>
                <PanelBottomIcon data-icon="inline-start" />
                Log in here
              </Button>
            </>
          }
        >
          {why || `ssh to ${m.host} asks for a passphrase or a password, and nobody can type one in the background. Unlock the key for ssh-agent, then try again.`} The probe goes on measuring and sends its alerts. Nothing is lost for 7 days.
        </Band>
      )
    case "quiet":
      return (
        <Band tone="warn" title={`${m.host} has not answered since ${at}`} action={<TryNow m={m} main />}>
          {why && `${why} `}The figures below are from then. If the server runs, the probe goes on measuring: ferrybox collects the rest when it can reach it, up to 7 days back.
        </Band>
      )
    default:
      return m.outdated ? (
        <Band role="status" tone="idle" title="There is a newer probe" action={<Install m={m} icon={ArrowUpCircleIcon} label="Update it" off={busy} onAsk={onAsk} />}>
          {m.version && m.latest ? `It has version ${visibleText(m.version)}, ferrybox brings ${m.latest}. ` : ""}It works as it is. Updating takes a few seconds and loses nothing.
        </Band>
      ) : null
  }
}

// useDockerAt: ferrybox looks after the Docker there, so its pages can help.
function useDockerAt(host: string) {
  const { places } = usePlaces()
  return !!places?.some((p) => p.at === host)
}

// Looks: what will be a problem, before it is one.
function Looks({ m }: { m: MonitorHost }) {
  const docker = useDockerAt(m.host)
  const rows = [
    ...(m.now?.disks ?? [])
      .map((d) => ({ d, tone: diskTone(d) }))
      .filter((x) => x.tone !== "ok")
      .map(({ d, tone }) => ({ key: `disk ${d.mount}`, tone, title: diskTitle(d), text: diskText(d), label: docker ? "See what can be freed" : "Open a terminal", href: docker ? atPlace(m.host, cleanupPath) : undefined })),
    ...(m.containers ?? [])
      .filter((c) => (c.kills ?? 0) > 0)
      .map((c) => ({
        key: `kill ${c.name}`,
        tone: "bad" as const,
        title: c.kills! > 1 ? `${visibleText(c.name)} is ended again and again` : `${visibleText(c.name)} was ended for lack of memory`,
        text: `${c.kills === 1 ? "Once" : `${c.kills} times`} in 24 h${c.limit ? ` at its limit of ${size(c.limit)}` : ""}.`,
        label: docker ? "Change its limit" : "See its memory",
        href: docker ? containerPath(c.name, m.host) : `?tab=usage&container=${encodeURIComponent(c.name)}`,
      })),
  ].sort((a, b) => byTone(a.tone, b.tone))
  if (!rows.length) return null
  return (
    <ul aria-label="Needs a look" className="flex flex-col border-t">
      {rows.map((r) => (
        <li key={r.key} className="flex flex-wrap items-center gap-x-4 gap-y-1 border-b py-2.5">
          <span className="min-w-0 flex-1 basis-60">
            <State tone={r.tone} className="font-medium whitespace-normal wrap-anywhere">
              {r.title}
            </State>
            <span className="mt-0.5 block pl-3.75 text-pretty text-muted-foreground">{r.text}</span>
          </span>
          {r.href ? (
            <Button asChild variant="ghost" size="sm" className="text-primary hover:text-primary max-sm:ml-1.5">
              <Link href={r.href.startsWith("?") ? `${window.location.pathname}${r.href}` : r.href}>
                {r.label}
                <ArrowRightIcon data-icon="inline-end" />
              </Link>
            </Button>
          ) : (
            <Button variant="ghost" size="sm" className="text-primary hover:text-primary max-sm:ml-1.5" onClick={() => void terminals.openHere(m.host)}>
              {r.label}
              <ArrowRightIcon data-icon="inline-end" />
            </Button>
          )}
        </li>
      ))}
    </ul>
  )
}

// ---- below the charts

const few = 8

function Happened({ v }: { v: UsageView }) {
  const [all, setAll] = React.useState(false)
  const { moments, now, m } = v
  const words = ranges.find((r) => r.id === v.range)!.words
  const shown = all || moments.length <= few + 2 ? moments : moments.slice(0, few)
  return (
    <Section title="What happened" note={words} plain>
      {!v.events.data && v.events.error ? (
        <Failed title="Could not read what happened" error={v.events.error} onRetry={() => void v.events.refresh()} />
      ) : moments.length === 0 ? (
        <p className="border-t pt-3 text-muted-foreground">{!v.events.data ? "Reading" : m.state === "starting" ? "Nothing yet. Restarts and ended programs show up here and in the charts." : "Nothing. No restart, and nothing was ended."}</p>
      ) : (
        <ul className="border-t">
          {shown.map((x) => (
            <li key={x.id} onPointerEnter={() => v.setCursor(x.at)} onPointerLeave={() => v.setCursor(undefined)} className="flex gap-3 border-b py-2.5 transition-colors hover:bg-secondary/40">
              <Light tone={x.tone} className="mt-1.75" />
              <span className="min-w-0 flex-1">
                <span className="font-medium wrap-anywhere">{x.title}</span>
                {x.text && <span className="block text-pretty text-muted-foreground">{x.text}</span>}
                <span className="block text-xs text-muted-foreground sm:hidden">{whenOf(x, now)}</span>
              </span>
              <span className="shrink-0 text-right text-muted-foreground tabular-nums max-sm:hidden">{whenOf(x, now)}</span>
            </li>
          ))}
        </ul>
      )}
      <ShowRest rest={moments.length - shown.length} what="" onShow={() => setAll(true)} />
    </Section>
  )
}

function whenOf(x: Moment, now: number) {
  if (x.span?.kind === "later") return `${sentence(clock(x.at, now))} to ${clock(x.span.to, now)}`
  return x.all.length > 1 ? `Last ${clock(x.at, now)}` : sentence(clock(x.at, now))
}

const most = 12

function Containers({ m, old, picked }: { m: MonitorHost; old: boolean; picked?: string }) {
  const [by, setBy] = React.useState<"memory" | "cpu">("memory")
  const [all, setAll] = React.useState(false)
  const docker = useDockerAt(m.host)
  const value = (c: MonitorContainer) => c[by] ?? 0
  const list = [...(m.containers ?? [])].sort((a, b) => value(b) - value(a) || a.name.localeCompare(b.name))
  const shown = all || list.length <= most + 3 ? list : list.slice(0, most)
  const highest = Math.max(1e-9, ...list.map(value))
  const quiet = old ? "text-muted-foreground" : undefined
  const running = list.filter((c) => c.running !== false).length
  return (
    <Section title="Containers" note={`${running} running`} plain actions={<Segments label="Order by" value={by} options={[{ id: "memory", name: "Memory" }, { id: "cpu", name: "CPU" }]} onPick={setBy} />}>
      <Table aria-label={`Containers on ${m.host}`}>
        <TableHeader>
          <TableRow>
            <TableHead>Name</TableHead>
            <TableHead className="hidden w-1/3 md:table-cell">
              <span className="sr-only">Compared</span>
            </TableHead>
            <TableHead className="text-right">CPU</TableHead>
            <TableHead className="text-right">Memory</TableHead>
            <TableHead className="hidden text-right sm:table-cell">Limit</TableHead>
            <TableHead className="w-0">
              <span className="sr-only">Open</span>
            </TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {shown.map((c) => {
            const part = share(c.memory, c.limit || undefined)
            return (
              <TableRow key={c.name} className={cn("cursor-pointer", c.name === picked && "bg-secondary/60")} onClick={() => pick(c.name)}>
                <TableCell className="whitespace-normal">
                  <button type="button" className="text-left font-medium wrap-anywhere underline-offset-4 outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring" aria-label={`Charts of ${c.name}`} aria-pressed={c.name === picked} data-picked={c.name === picked}>
                    {visibleText(c.name)}
                  </button>
                  {c.running === false ? <span className="block text-xs text-muted-foreground">Not running</span> : !!c.kills && <span className="block text-xs text-bad-text">Ended {c.kills === 1 ? "once" : `${c.kills} times`} for lack of memory</span>}
                </TableCell>
                <TableCell className="hidden md:table-cell">
                  {c.running !== false && <span className="block h-1 rounded-full bg-[var(--chart-line)] opacity-60" style={{ width: `${Math.max(1, (value(c) / highest) * 100)}%` }} />}
                </TableCell>
                <TableCell className={cn("text-right tabular-nums", quiet)}>{c.cpu === undefined || c.running === false ? "-" : cpuText(c.cpu)}</TableCell>
                <TableCell className={cn("text-right tabular-nums", quiet)}>
                  {c.memory === undefined || c.running === false ? "-" : size(c.memory)}
                  {part !== undefined && c.running !== false && <span className="block text-xs text-muted-foreground sm:hidden">of {size(c.limit!)}</span>}
                </TableCell>
                <TableCell className="hidden text-right text-muted-foreground tabular-nums sm:table-cell">{c.limit ? size(c.limit) : "No limit"}</TableCell>
                <TableCell>
                  <ChevronRightIcon className="size-4 text-muted-foreground" aria-hidden />
                </TableCell>
              </TableRow>
            )
          })}
        </TableBody>
      </Table>
      <ShowRest rest={list.length - shown.length} what="" onShow={() => setAll(true)} />
      {docker && (
        <Button asChild variant="ghost" className="self-start text-muted-foreground">
          <Link href={atPlace(m.host, overviewPath)}>
            Open Docker on {m.host}
            <ArrowRightIcon data-icon="inline-end" />
          </Link>
        </Button>
      )}
    </Section>
  )
}

function pick(name: string) {
  setSearchParams({ container: name })
  document.querySelector("[data-usage-top]")?.scrollIntoView({ block: "start", behavior: "smooth" })
}
