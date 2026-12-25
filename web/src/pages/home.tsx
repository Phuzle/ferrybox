// The Overview: how everything is, and what needs you. The one page with
// panels and more than one graph (conventions 10 and 11). A figure, column or
// panel shows once it has something to say; until then the first steps and a
// tip have its place. It works without the history routes.

import * as React from "react"
import { ArchiveIcon, ArrowRightIcon, CloudIcon, CopyIcon, KeyRoundIcon, PlayIcon, PlugZapIcon, ServerIcon, type LucideIcon } from "lucide-react"

import { AWSSignInDialog } from "@/components/aws-sign-in"
import { GetStarted, useKeptSteps, useShowsSteps } from "@/components/get-started"
import { GoodToKnow, useTip } from "@/components/good-to-know"
import { Illustration } from "@/components/illustrations"
import { LineChart } from "@/components/line-chart"
import { Failed, PageHeader } from "@/components/page"
import { Segments } from "@/components/segments"
import { RunBars, Spark, Strip } from "@/components/small-charts"
import { Light, Pill, Why, healthLabel, healthTone, toneInk } from "@/components/state"
import { Button } from "@/components/ui/button"
import { Skeleton } from "@/components/ui/skeleton"
import { Spinner } from "@/components/ui/spinner"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { copyText, runAction } from "@/lib/actions"
import type { AWSStatus, HostsResponse } from "@/lib/api"
import { routeMissing, type Forward } from "@/lib/aws-databases"
import { plural, sentence, timeAgo } from "@/lib/format"
import { showSteps, stepsFrom } from "@/lib/get-started"
import { type HostsHistory, type Range, type Timeline, type TunnelsHistory, allAnswerTimes, answerParts, answerText, answerTick, answerTimes, gapWords, historyFailed, historyKeys, hostCells, median, percent, ranges, uptime, worstCells } from "@/lib/history"
import { address, hostsApi, hostsKeys, loginLabel } from "@/lib/hosts"
import { rotationKeys } from "@/lib/key-rotation"
import { keysKeys } from "@/lib/keys"
import type { KeyList, Prompt } from "@/lib/keys-api"
import { hostHref, hostsHref, linkPage, notificationPage } from "@/lib/links"
import type { Need } from "@/lib/needs"
import { notificationTitle } from "@/components/notification-bell"
import { needsSummary, stillReading, type NeedPart, unreadText } from "@/lib/needs"
import { useNotifications } from "@/lib/notifications"
import { answerMs, backupApps, backupJobs, byHealth, carries, hostCounts, noAnswerWords, runBars, shownHealth, tunnelCounts, visible, wellWords, type AppState, type JobState } from "@/lib/overview"
import { programLine } from "@/lib/program"
import { pullApi, runData, type PullApp, type Run, type Schedule } from "@/lib/pulls"
import { testKeys, type TestSchedules } from "@/lib/restore-tests"
import { Link, rowLink } from "@/lib/router"
import { appPath, appsPath, formatBytes, type SyncApps } from "@/lib/sync"
import type { Tone } from "@/lib/tone"
import type { Poll } from "@/lib/use-poll"
import { useQuery } from "@/lib/use-query"
import { useTakesDrafts } from "@/lib/use-takes-drafts"
import { cn } from "@/lib/utils"

type Parts = {
  hosts: Poll<HostsResponse>
  aws: Poll<AWSStatus>
  prompts: Poll<{ prompts: Prompt[] }>
  backups: Poll<SyncApps>
  schedules: Poll<{ schedules: Schedule[] }>
  pulls: Poll<{ apps: PullApp[] }>
  forwards: Poll<{ forwards: Forward[] }>
  needs: Need[]
  now: number
}

const allLink = "rounded text-xs font-medium text-primary underline-offset-4 outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring"
const nameLink = "font-medium underline-offset-4 outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring"

function Panel({ title, note, tools, className, children }: { title: string; note?: React.ReactNode; tools?: React.ReactNode; className?: string; children: React.ReactNode }) {
  return (
    <section aria-label={title} className={cn("panel flex min-w-0 flex-col rounded-xl border p-4", className)}>
      <div className="mb-3 flex min-h-7 items-center gap-2.5">
        <h2 className="section-title">{title}</h2>
        {note}
        {tools && <div className="ml-auto flex items-center gap-2">{tools}</div>}
      </div>
      {children}
    </section>
  )
}

function Stat({ label, href, value, unit, foot, chart }: { label: string; href: string; value: React.ReactNode; unit?: string; foot: React.ReactNode; chart?: React.ReactNode }) {
  return (
    <section aria-label={label} className="panel relative flex min-w-0 flex-col justify-between gap-2 overflow-hidden rounded-xl border p-4 transition-colors hover:border-input">
      <h2 className="section-title">
        <Link href={href} className="outline-none after:absolute after:inset-0 after:rounded-xl focus-visible:after:ring-2 focus-visible:after:ring-ring">
          {label}
        </Link>
      </h2>
      <div className="flex items-end justify-between gap-3">
        <div className="min-w-0">
          <div className="text-[1.625rem] leading-8 font-medium tracking-[-0.03em] whitespace-nowrap tabular-nums">
            {value}
            {unit && <span className="ml-1 text-[0.9375rem] tracking-normal text-muted-foreground">{unit}</span>}
          </div>
          <div className="mt-1 truncate text-xs text-muted-foreground">{foot}</div>
        </div>
        {chart && <div className="shrink-0 pb-1 max-sm:hidden">{chart}</div>}
      </div>
    </section>
  )
}
const Of = ({ n, all }: { n: number; all: number }) => (
  <>
    {n}
    <span className="text-muted-foreground">/{all}</span>
  </>
)

export function HomePage(p: Parts) {
  const [range, setRange] = React.useState<Range>("24h")
  const list = p.hosts.data ? visible(p.hosts.data) : []
  const counts = hostCounts(list)
  const checked = list.length - counts.unknown
  const said = needsSummary(p.needs, needParts(p))
  const keys = useQuery<KeyList>(keysKeys.list, { pollMs: 60_000 })
  const tests = useQuery<TestSchedules>(testKeys.schedules, { pollMs: 60_000 })
  const rotations = useQuery<{ rotations: unknown[] }>(rotationKeys.list)
  const drafts = useTakesDrafts()
  const past = useQuery<HostsHistory>(historyKeys.hosts(range), { pollMs: 5 * 60_000 })
  const { mode, seen } = useKeptSteps()
  // The steps wait until all they are read from has answered, so that none
  // of them changes its mind on screen.
  const asking = keys.loading || tests.loading || p.aws.loading || p.pulls.loading
  const reading = p.hosts.loading || p.backups.loading || p.forwards.loading || (asking && mode !== "hidden" && mode !== "done")
  const sources = {
    hosts: p.hosts.data && list,
    keys: keys.data,
    forwards: p.forwards.data?.forwards,
    apps: p.backups.data?.tenants,
    pulls: p.pulls.data?.apps,
    tests: tests.data,
    aws: p.aws.data?.profiles,
    drafts,
    rotations: rotations.data?.rotations?.length,
  }
  const steps = reading || asking ? [] : stepsFrom(sources, seen)
  const whole = !!p.hosts.data && !!keys.data && !!p.backups.data && (!!tests.data || routeMissing(tests.error))
  const starting = useShowsSteps(steps, whole)
  const tip = useTip(sources, p.now)
  // Nothing set up: no host, tunnel, app or AWS profile, and all of that read.
  const fresh = !!p.hosts.data && !!p.backups.data && !!p.forwards.data && !!p.aws.data && !list.length && !p.backups.data.tenants.length && !p.forwards.data.forwards.length && !p.aws.data.profiles.length && !p.needs.length
  const measured = !!past.data?.hosts.length
  return (
    <>
      <PageHeader
        title={fresh && !reading ? "Welcome to ferrybox" : "Overview"}
        summary={
          reading ? undefined : fresh ? (
            "Your SSH keys, hosts, tunnels and backups in one place, on your own computer."
          ) : (
            <>
              {p.hosts.data && list.length > 0 && (
                <>
                  <span className={counts.down || !checked ? undefined : toneInk.ok}>
                    {checked > 0 && (checked === 1 && !counts.unknown ? (counts.down ? "0 of 1 host up" : "1 host up") : `${counts.up + counts.slow} of ${checked} hosts up`)}
                    {checked > 0 && counts.unknown > 0 && ", "}
                    {(counts.unknown > 0 || !checked) && (checked ? `${counts.unknown} not checked` : `${plural(counts.unknown, "host")} not checked`)}
                  </span>
                  <span aria-hidden> · </span>
                </>
              )}
              <span className={toneInk[said.tone]}>{said.words}</span>
            </>
          )
        }
        actions={!reading && !fresh && measured && <Segments label="Time" value={range} options={ranges} onPick={setRange} />}
      />
      {reading ? (
        <ReadingBoard starting={!mode} />
      ) : (
        <>
          {/* What is broken comes before what is new. */}
          {starting && p.needs.length > 0 && <Needs {...p} />}
          {starting && <GetStarted steps={steps} />}
          {fresh ? (
            <>
              {!starting && <NothingYet />}
              {tip && <GoodToKnow {...tip} sources={sources} line />}
            </>
          ) : (
            <Board {...p} range={range} past={past} starting={starting} tip={(line) => tip && <GoodToKnow {...tip} sources={sources} line={line} className={line ? undefined : "flex-1"} />} />
          )}
        </>
      )}
    </>
  )
}

// NothingYet is Home with nothing in it, after "Get started" was put away.
function NothingYet() {
  return (
    <section aria-label="Nothing here yet" className="panel flex flex-col items-center rounded-xl border px-4 py-12 text-center">
      <Illustration name="welcome" className="w-60" />
      <h2 className="mt-5 text-base font-medium tracking-tight">Nothing here yet</h2>
      <p className="mt-1 max-w-md text-muted-foreground">Add a host or set up a backup, and this page shows how they are.</p>
      <div className="mt-5 flex flex-wrap justify-center gap-2">
        <Button asChild>
          <Link href="/ssh/hosts?new=1">Add host</Link>
        </Button>
        <Button variant="outline" onClick={showSteps}>
          Show the first steps
        </Button>
      </div>
    </section>
  )
}

const columns: Record<number, string> = { 1: "", 2: "sm:grid-cols-2", 3: "sm:grid-cols-3", 4: "xl:grid-cols-4" }

function Board({ range, past, starting, tip, ...p }: Parts & { range: Range; past: Poll<HostsHistory>; starting: boolean; tip: (line: boolean) => React.ReactNode }) {
  const { now } = p
  const tunnelsPast = useQuery<TunnelsHistory>(historyKeys.tunnels(range), { pollMs: 5 * 60_000 })
  const runs = useQuery<{ runs: Run[] }>("/v1/sync/runs?limit=200", { pollMs: 60_000 })
  const latest = useLatest()
  const list = p.hosts.data ? visible(p.hosts.data).sort(byHealth) : []
  const apps = p.backups.data?.tenants ?? []
  const jobs = backupJobs(p.pulls.data?.apps ?? [], p.schedules.data?.schedules ?? [])
  const states = backupApps(apps, jobs)
  const watched = jobs.filter((j) => j.tone !== "idle")
  const failing = watched.filter((j) => j.tone === "bad").length
  const late = watched.filter((j) => j.tone === "warn").length
  const t = tunnelCounts(p.forwards.data?.forwards ?? [])
  // A host that was taken out keeps its history for a while: not counted here.
  const kept = p.hosts.data && past.data ? { ...past.data, hosts: past.data.hosts.filter((h) => list.some((x) => x.name === h.host)) } : past.data
  const up = uptime(kept)
  const answer = median(list.map((h) => answerMs(h.health) ?? null))
  const [ms, unit] = answerParts(answer)
  const times = allAnswerTimes(kept)
  const usual = median(times)
  const charted = times.filter((x) => x !== null).length > 1
  const words = ranges.find((r) => r.id === range)!.words
  const cells = worstCells((kept?.hosts ?? []).map(hostCells), 24)
  const open = (tunnelsPast.data?.buckets ?? []).map((b) => b.open)
  const lost = <span className={toneInk.bad}>Could not be read</span>
  const pastLost = historyFailed(past.error)

  // A figure without anything to count is left out, and one alone too: the
  // lists below say the same.
  const jobsRead = !!p.pulls.data && !!p.schedules.data
  const jobsLost = !jobsRead && !p.pulls.loading && !p.schedules.loading
  const figures = [
    up !== undefined && <Stat key="up" label="Uptime" href="/ssh/hosts" value={percent(up)} foot={pastLost ? lost : words} chart={<Strip className="h-9 w-24" now={now} label="Whether any host was down, over time" cells={cells} />} />,
    (!p.hosts.data || answer !== undefined || list.some((h) => h.health.state === "down")) && (
      <Stat
        key="answer"
        label="Answer time"
        href="/ssh/hosts"
        value={ms}
        unit={unit}
        foot={p.hosts.data ? (usual !== undefined ? `Usually ${answerText(usual)}` : answer === undefined ? noAnswerWords(list) : list.length > 1 ? "Middle of all hosts now" : "Now") : lost}
        chart={<Spark values={times} width={104} height={40} label="Answer time" />}
      />
    ),
    (!p.forwards.data || t.on > 0) && (
      <Stat
        key="tunnels"
        label="Tunnels open"
        href="/tunnels"
        value={p.forwards.data ? <Of n={t.open} all={t.on} /> : "-"}
        foot={!p.forwards.data ? lost : t.stuck ? <span className={toneInk.warn}>{t.stuck} stuck</span> : t.open === t.on ? "All open" : "Opening"}
        chart={<Spark values={open} width={104} height={40} label="Tunnels open" />}
      />
    ),
    (jobsLost || watched.length > 0) && (
      <Stat
        key="backups"
        label="Backups good"
        href={appsPath}
        value={jobsRead ? <Of n={watched.length - failing - late} all={watched.length} /> : "-"}
        foot={!jobsRead ? lost : failing || late ? <span className={failing ? toneInk.bad : toneInk.warn}>{[failing && `${failing} failing`, late && `${late} late`].filter(Boolean).join(", ")}</span> : "All good"}
        chart={!!runs.data?.runs.length && <RunBars n={16} now={now} label="The newest backups" bars={runBars(runs.data.runs, 16)} />}
      />
    ),
  ].filter(Boolean)

  // With few hosts their own trend says it all: the graph is for more.
  // Apps without any backup are what the first steps are about.
  const listed = states.length > 0 && states.length <= 3 && (!starting || apps.some((a) => a.lastBackup))
  const chart = ((charted && list.length > 3) || pastLost) && (
    <Panel key="chart" title="Answer time" note={usual !== undefined && <span className="text-xs text-muted-foreground tabular-nums">usually {answerText(usual)}</span>}>
      {pastLost ? (
        <Failed title="Could not read the history" error={past.error} onRetry={() => void past.refresh()} />
      ) : (
        <LineChart grid="rows" height={132} values={times} from={past.data ? Date.parse(past.data.from) : now - 86_400_000} to={past.data ? Date.parse(past.data.to) : now} format={answerText} tick={answerTick} gap={(at) => gapWords(kept?.hosts ?? [], at)} label="Answer time of all hosts" className="-ml-2 w-[calc(100%+0.5rem)]" />
      )}
    </Panel>
  )
  // The history is there but has no line yet: say when it comes.
  const soon = !charted && !!past.data && answer !== undefined
  const hosts = (!p.hosts.data || list.length > 0) && (
    <Panel
      key="hosts"
      title={list.length > 1 ? "Hosts by health" : "Hosts"}
      className={listed && tip(false) ? undefined : "flex-1"}
      tools={
        <Link href={hostsHref()} className={allLink}>
          {list.length > shownHosts ? `All ${list.length}` : "All"}
        </Link>
      }
    >
      {!p.hosts.data ? (
        <Failed title="Could not read the hosts" error={p.hosts.error ?? new Error("no answer")} />
      ) : (
        <HostRows list={list} past={past.data} forwards={p.forwards.data?.forwards ?? []} pulls={p.pulls.data?.apps ?? []} />
      )}
      {soon && <p className="mt-3 text-xs text-muted-foreground">ferrybox checks {list.length > 1 ? "them" : "it"} every 5 minutes. A graph of the answer times starts within the hour.</p>}
    </Panel>
  )
  const backups = listed && (
    <Panel
      key="backups"
      title="Backups"
      className="flex-1"
      tools={
        <Link href={appsPath} className={allLink}>
          All
        </Link>
      }
    >
      <AppRows states={states} runs={runs.data?.runs ?? []} now={now} />
    </Panel>
  )
  const left = [hosts, backups].filter(Boolean)
  // The tip is a card where there is a column with room for it, else a line.
  const sideways = left.length > 0 && (latest.rows.length > 0 || !!chart)
  const hint = sideways && (left.length > 1 || (list.length > 3 && (!chart || list.length <= 5))) && tip(false)
  const news = latest.rows.length > 0 && <Latest key="latest" rows={latest.rows} timeline={latest.timeline} now={now} fill={!hint} />
  const right = [chart, news].filter(Boolean)
  // Only the news on the right (tips are off): no column of it, but a pair,
  // and the backups below.
  const below = !hint && !chart && left.length > 1
  return (
    <>
      {p.hosts.error && p.hosts.data && <Failed title="Hosts are out of date" error={p.hosts.error} />}
      {figures.length > 1 && <div className={cn("grid gap-4", figures.length !== 3 && "grid-cols-2", columns[figures.length])}>{figures}</div>}
      {!(starting && (p.needs.length > 0 || !unsure(p))) && <Needs {...p} jobs={jobs} />}
      {sideways ? (
        <div className="grid gap-4 xl:grid-cols-[minmax(0,1.9fr)_minmax(0,1fr)]">
          <div className="flex min-w-0 flex-col gap-4">{below ? hosts : left}</div>
          <div className="flex min-w-0 flex-col gap-4">
            {right}
            {hint}
          </div>
        </div>
      ) : (
        <div className={cn("grid gap-4", left.length + right.length > 1 && "xl:grid-cols-2")}>{[...left, ...right].map((x, i) => <div key={i} className="flex min-w-0 flex-col">{x}</div>)}</div>
      )}
      {sideways && below && <div>{backups}</div>}
      {states.length > 3 && (
        <Panel
          title="Backups"
          tools={
            <Link href={appsPath} className={allLink}>
              {states.length > 4 ? `All ${states.length}` : "All"}
            </Link>
          }
        >
          <ul className="grid gap-3 sm:grid-cols-2 xl:grid-cols-4">
            {states.slice(0, 4).map((a) => {
              const bars = runBars((runs.data?.runs ?? []).filter((r) => r.tenant === a.app.name), 18)
              return (
                <li key={a.app.name} className="relative flex min-w-0 flex-col rounded-lg border bg-background/60 p-3 transition-colors hover:border-input">
                  <div className="flex items-center gap-2">
                    <Link href={appPath(a.app.name)} className="min-w-0 truncate font-medium outline-none after:absolute after:inset-0 after:rounded-lg focus-visible:after:ring-2 focus-visible:after:ring-ring">
                      {a.app.name}
                    </Link>
                    <Pill tone={a.tone} className="ml-auto shrink-0">{a.words}</Pill>
                  </div>
                  <div className="mt-3 flex items-end justify-between gap-2">
                    <span className="text-lg font-medium tracking-tight tabular-nums">{formatBytes(a.app.storedBytes)}</span>
                    {bars.length > 0 ? (
                      <RunBars n={18} now={now} bars={bars} label={`Backups of ${a.app.name}`} />
                    ) : (
                      <span className="text-xs text-muted-foreground">{a.app.lastBackup ? `last ${timeAgo(a.app.lastBackup, now)}` : ""}</span>
                    )}
                  </div>
                </li>
              )
            })}
          </ul>
        </Panel>
      )}
      {!hint && tip(true)}
    </>
  )
}

// AppRows is a few apps as a list, beside the hosts; more of them are cards.
function AppRows({ states, runs, now }: { states: AppState[]; runs: Run[]; now: number }) {
  const bars = states.map((a) => runBars(runs.filter((r) => r.tenant === a.app.name), 18))
  const some = states.some((a) => a.app.lastBackup)
  return (
    <Table>
      <TableHeader>
        <TableRow>
          <TableHead>App</TableHead>
          {some && <TableHead className="text-right">Last</TableHead>}
          {some && <TableHead className="text-right max-sm:hidden">On disk</TableHead>}
          {bars.some((b) => b.length > 0) && <TableHead className="hidden text-right md:table-cell">Runs</TableHead>}
          <TableHead className="text-right">State</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {states.map((a, i) => (
          <TableRow key={a.app.name} {...rowLink(appPath(a.app.name))}>
            <TableCell>
              <Link href={appPath(a.app.name)} className={nameLink}>
                {a.app.name}
              </Link>
            </TableCell>
            {some && <TableCell className="text-right text-muted-foreground tabular-nums">{a.app.lastBackup ? timeAgo(a.app.lastBackup, now) : "-"}</TableCell>}
            {some && <TableCell className="text-right tabular-nums max-sm:hidden">{formatBytes(a.app.storedBytes)}</TableCell>}
            {bars.some((b) => b.length > 0) && <TableCell className="hidden text-right md:table-cell">{bars[i].length > 0 && <RunBars n={18} now={now} bars={bars[i]} label={`Backups of ${a.app.name}`} />}</TableCell>}
            <TableCell className="text-right">
              <Pill tone={a.tone}>{a.words}</Pill>
            </TableCell>
          </TableRow>
        ))}
      </TableBody>
    </Table>
  )
}

// ---- what needs you

const icons: Record<Need["kind"], LucideIcon> = { host: ServerIcon, aws: CloudIcon, backup: ArchiveIcon, key: KeyRoundIcon }

// needParts is what the needs are read from, and how far that is.
const needParts = (p: Parts): NeedPart[] =>
  ([[p.hosts, "hosts"], [p.aws, "AWS sign-ins"], [p.prompts, "waiting password prompts"], [p.backups, "backups"], [p.schedules, "backup times"]] as [Poll<unknown>, string][]).map(([q, name]) => ({ name, read: q.data !== undefined, failed: !!q.error }))

// unsure: something the needs are read from is not read, so "nothing needs
// you" would say too much.
const unsure = (p: Parts) => stillReading(needParts(p)) || !!unreadText(needParts(p))

function Needs(p: Parts & { jobs?: JobState[] }) {
  const { needs } = p
  const [all, setAll] = React.useState(false)
  const [signIn, setSignIn] = React.useState<string>()
  const urgent = needs.filter((n) => n.level === "error").length
  const parts = needParts(p)
  const missing = unreadText(parts)
  if (!needs.length) return unsure(p) ? (
      <section aria-label="Needs you" className="panel flex items-center gap-3 rounded-xl border p-4">
        <Light tone="idle" />
        {missing || "Reading the rest"}
      </section>
    ) : <AllWell {...p} />
  const shown = all ? needs : needs.slice(0, 4)
  return (
    <Panel
      title="Needs you"
      note={urgent > 0 && <Pill tone="bad">{urgent} urgent</Pill>}
      tools={
        needs.length > 4 && (
          <button type="button" aria-expanded={all} onClick={() => setAll((v) => !v)} className={allLink}>
            {all ? "Show fewer" : `All ${needs.length}`}
          </button>
        )
      }
    >
      <ul className={cn("grid gap-3", shown.length > 1 && "sm:grid-cols-2", { 3: "xl:grid-cols-3", 4: "xl:grid-cols-4" }[Math.min(4, shown.length)])}>
        {shown.map((n) => {
          const Icon = icons[n.kind]
          const tone: Tone = n.level === "error" ? "bad" : "warn"
          return (
            <li key={n.key} title={`${n.title}. ${n.description}`} className="flex min-w-0 flex-col rounded-lg border bg-background/60 p-3 transition-colors hover:border-input">
              <div className={cn("flex items-center gap-2 text-xs font-medium", toneInk[tone])}>
                <Icon className="size-3.5" aria-hidden />
                {n.state}
              </div>
              {n.href ? (
                <Link href={n.href} className={cn(nameLink, "mt-2 truncate")}>
                  {n.name}
                </Link>
              ) : (
                <span className="mt-2 truncate font-medium">{n.name}</span>
              )}
              <div className="mt-0.5 mb-2 line-clamp-2 text-xs text-muted-foreground">{n.line}</div>
              <NeedAction need={n} onSignIn={setSignIn} />
            </li>
          )
        })}
      </ul>
      {missing && <p className="mt-3 text-xs text-muted-foreground">{missing}</p>}
      {signIn && <AWSSignInDialog session={signIn} onClose={() => setSignIn(undefined)} onDone={() => setSignIn(undefined)} />}
    </Panel>
  )
}

// AllWell stands where "Needs you" would be: what works, and the harbour.
function AllWell(p: Parts & { jobs?: JobState[] }) {
  const said = wellWords({ hosts: p.hosts.data ? visible(p.hosts.data) : [], tunnels: tunnelCounts(p.forwards.data?.forwards ?? []), jobs: p.jobs ?? [], apps: p.backups.data?.tenants ?? [] }, (at) => timeAgo(at, p.now))
  return (
    <section aria-label="Needs you" className="panel flex min-h-24 items-center justify-between gap-4 rounded-xl border px-4 py-2 lg:pr-8">
      <div className="min-w-0">
        <h2 className="flex items-center gap-2.5 text-[0.9375rem] font-medium">
          <Light tone={said.well ? "ok" : "idle"} />
          {said.title}
        </h2>
        {said.text && <p className="mt-1 pl-4.25 text-muted-foreground">{said.text}</p>}
      </div>
      <Illustration name="welcome" className="w-28 max-sm:w-20" />
    </section>
  )
}

const plainButton = "mt-auto -ml-2 self-start text-primary hover:text-primary"

// NeedAction is the one button that deals with a need, or opens its page.
function NeedAction({ need, onSignIn }: { need: Need; onSignIn: (session: string) => void }) {
  const [busy, setBusy] = React.useState(false)
  const during = (f: () => Promise<unknown>) => {
    setBusy(true)
    void f().finally(() => setBusy(false))
  }
  const button = (Icon: LucideIcon, label: string, onClick: () => void) => (
    <Button variant="ghost" size="sm" className={plainButton} disabled={busy} onClick={onClick} aria-label={`${label}: ${need.name}`}>
      {busy ? <Spinner data-icon="inline-start" /> : <Icon data-icon="inline-start" />}
      {label}
    </Button>
  )
  const { act } = need
  if (act?.kind === "sign-in") return button(CloudIcon, need.level === "error" ? "Sign in" : "Renew", () => onSignIn(act.session))
  if (act?.kind === "check")
    return button(PlugZapIcon, "Check now", () =>
      during(() =>
        runAction(() => hostsApi.check(act.host), {
          success: (r) => (r.result === "ok" ? `${act.host} answers` : { title: `${act.host}: ${loginLabel[r.result].toLowerCase()}`, description: r.message }),
          error: `Could not check ${act.host}`,
          invalidate: hostsKeys.list,
        })
      )
    )
  if (act?.kind === "run")
    return button(PlayIcon, "Back up now", () =>
      during(() => runAction(() => pullApi.run(act.app, act.job), { success: `Backing up ${act.app}/${act.job}`, error: `${act.app}/${act.job} was not started`, invalidate: runData }))
    )
  if (need.command) return button(CopyIcon, "Copy command", () => void copyText(programLine(need.command!), "the command"))
  if (!need.href) return null
  return (
    <Button variant="ghost" size="sm" className={plainButton} asChild>
      <Link href={need.href} aria-label={`Open: ${need.name}`}>
        <ArrowRightIcon data-icon="inline-start" />
        Open
      </Link>
    </Button>
  )
}

// ---- hosts

// Trouble first, so with 40 hosts the ones left out are healthy; "All 40"
// opens the list.
const shownHosts = 7

function HostRows({ list, past, forwards, pulls }: { list: HostsResponse["hosts"]; past?: HostsHistory; forwards: Forward[]; pulls: PullApp[] }) {
  const trouble = list.filter((h) => ["down", "slow"].includes(shownHealth(h).state)).length
  const rows = list.slice(0, Math.max(shownHosts, Math.min(trouble, 12))).map((h) => {
    const was = past?.hosts.find((x) => x.host === h.name)
    return { h, was, times: answerTimes(was), carries: carries(h.name, forwards, pulls) }
  })
  // A column shows when some host has something in it; the address fills in
  // where most of them have nothing.
  const has = {
    uptime: rows.some((r) => typeof r.was?.upPercent === "number"),
    answer: rows.some((r) => answerMs(r.h.health) !== undefined),
    usual: rows.some((r) => typeof r.was?.latencyMs === "number"),
    carries: rows.some((r) => r.carries > 0),
    trend: rows.some((r) => r.times.filter((x) => x !== null).length > 1),
  }
  const addressed = !has.uptime && !has.usual
  return (
    <Table>
      <TableHeader>
        <TableRow>
          <TableHead>Host</TableHead>
          {addressed && <TableHead className="w-2/5 max-sm:hidden">Address</TableHead>}
          {has.uptime && <TableHead className="text-right max-sm:hidden">Uptime</TableHead>}
          {has.answer && <TableHead className="text-right">Answer</TableHead>}
          {has.usual && <TableHead className="hidden text-right sm:table-cell">Usual</TableHead>}
          {has.carries && <TableHead className="hidden text-right lg:table-cell" title="Tunnels and backups that go through it">Carries</TableHead>}
          {has.trend && <TableHead className="hidden text-right md:table-cell">Trend</TableHead>}
          <TableHead className="text-right">State</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {rows.map(({ h, was, times, carries }) => {
          const state = shownHealth(h).state
          const tone = healthTone[state]
          const low = was?.upPercent !== null && was?.upPercent !== undefined && was.upPercent < 99
          return (
            <TableRow key={h.name} {...rowLink(hostHref(h.name))}>
              <TableCell>
                <Link href={hostHref(h.name)} className={nameLink}>
                  {h.name}
                </Link>
                <Why text={h.health.error ? sentence(h.health.error) : h.health.via && `Through ${h.health.via}`} />
              </TableCell>
              {addressed && <TableCell className="max-w-0 truncate text-muted-foreground max-sm:hidden" title={address(h)}>{address(h)}</TableCell>}
              {has.uptime && <TableCell className={cn("text-right tabular-nums max-sm:hidden", low && toneInk.bad)}>{percent(was?.upPercent)}</TableCell>}
              {has.answer && <TableCell className={cn("text-right tabular-nums", state === "slow" && toneInk.warn)}>{answerText(answerMs(h.health))}</TableCell>}
              {has.usual && <TableCell className="hidden text-right text-muted-foreground tabular-nums sm:table-cell">{answerText(was?.latencyMs)}</TableCell>}
              {has.carries && <TableCell className="hidden text-right text-muted-foreground tabular-nums lg:table-cell">{carries || "-"}</TableCell>}
              {has.trend && (
                <TableCell className="hidden text-right md:table-cell">
                  <Spark values={times} tone={tone === "idle" ? "ok" : tone} width={92} height={24} label={`Answer time of ${h.name}`} />
                </TableCell>
              )}
              <TableCell className="text-right">
                <Pill tone={tone}>{healthLabel[state]}</Pill>
              </TableCell>
            </TableRow>
          )
        })}
      </TableBody>
    </Table>
  )
}

// ---- what happened

const eventTone: Record<string, Tone> = { ok: "ok", failed: "bad", info: "idle" }
const severityTone: Record<string, Tone> = { error: "bad", warning: "warn", success: "ok", info: "idle" }

// lower starts a text in lower case, unless its first word is a name ("AWS").
const lower = (s: string) => (/^[A-Z][a-z]/.test(s) ? s[0].toLowerCase() + s.slice(1) : s)

type News = { id: number; tone: Tone; what: string; at: string; href?: string }

// useLatest is the newest of the timeline; a daemon without one has the
// notifications.
function useLatest(): { rows: News[]; timeline: boolean } {
  const line = useQuery<Timeline>(historyKeys.timeline({ limit: 5 }), { pollMs: 60_000 })
  const { list: notes } = useNotifications()
  const timeline = !!line.data?.events.length
  const rows = line.data?.events.length
    ? line.data.events.map((e) => ({ id: e.id, tone: eventTone[e.result] ?? "idle", what: `${e.object}: ${lower(e.text)}${e.count > 1 ? `, ${e.count} times` : ""}`, at: e.at, href: linkPage(e.link) }))
    : (notes?.notifications ?? []).filter((n) => !n.dismissed).slice(0, 5).map((n) => ({ id: n.id, tone: severityTone[n.severity] ?? "idle", what: notificationTitle(n), at: n.updatedAt, href: notificationPage(n) }))
  return { rows, timeline }
}

function Latest({ rows, timeline, now, fill }: { rows: News[]; timeline: boolean; now: number; fill?: boolean }) {
  return (
    <Panel title="Latest" className={fill ? "flex-1" : undefined} tools={timeline && <Link href="/timeline" className={allLink}>Timeline</Link>}>
      <ol className="-my-1 flex flex-col">
        {rows.map((r) => (
          <li key={r.id} className="flex items-center gap-2.5 py-1.5">
            <Light tone={r.tone} className="size-1.5" />
            {r.href ? (
              <Link href={r.href} title={r.what} className={cn(nameLink, "min-w-0 truncate font-normal")}>
                {r.what}
              </Link>
            ) : (
              <span className="min-w-0 truncate" title={r.what}>{r.what}</span>
            )}
            <span className="ml-auto shrink-0 text-xs text-muted-foreground tabular-nums">{timeAgo(r.at, now)}</span>
          </li>
        ))}
      </ol>
    </Panel>
  )
}

// ---- while it is read

// ReadingBoard has the shape of what comes: the first steps, or the figures.
function ReadingBoard({ starting }: { starting: boolean }) {
  return (
    <div role="status" className="flex flex-col gap-4">
      <span className="sr-only">Reading everything</span>
      {starting ? (
        <div className="panel flex h-76 flex-col gap-3 rounded-xl border p-5">
          <Skeleton className="h-4 w-28" />
          <Skeleton className="h-3 w-56" />
        </div>
      ) : (
        <div className="grid grid-cols-2 gap-4 xl:grid-cols-4">
          {[0, 1, 2, 3].map((i) => (
            <div key={i} className="panel flex flex-col gap-3 rounded-xl border p-4">
              <Skeleton className="h-3 w-20" />
              <Skeleton className="h-7 w-24" />
              <Skeleton className="h-3 w-28" />
            </div>
          ))}
        </div>
      )}
      <div className="panel flex flex-col gap-5 rounded-xl border p-4">
        {[0, 1, 2, 3, 4].map((i) => (
          <Skeleton key={i} className="h-4 w-full" />
        ))}
      </div>
    </div>
  )
}
