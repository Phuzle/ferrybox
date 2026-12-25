// The Overview: how everything is, and what needs you. The one page with
// panels and more than one graph (conventions 10 and 11). It works without
// the history routes: what is not known yet says so.

import * as React from "react"
import { ArchiveIcon, ArrowRightIcon, CableIcon, CloudIcon, CopyIcon, KeyRoundIcon, PlayIcon, PlugZapIcon, ServerIcon, type LucideIcon } from "lucide-react"

import { AWSSignInDialog } from "@/components/aws-sign-in"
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
import type { Forward } from "@/lib/aws-databases"
import { newBackupPath } from "@/lib/drafts"
import { sentence, timeAgo } from "@/lib/format"
import { type HostsHistory, type Range, type Timeline, type TunnelsHistory, allAnswerTimes, answerParts, answerText, answerTick, answerTimes, gapWords, historyFailed, historyKeys, hostCells, median, percent, ranges, uptime, worstCells } from "@/lib/history"
import { hostsApi, hostsKeys, loginLabel } from "@/lib/hosts"
import type { Prompt } from "@/lib/keys-api"
import { hostHref, hostsHref, linkPage, notificationPage } from "@/lib/links"
import type { Need } from "@/lib/needs"
import { notificationTitle } from "@/components/notification-bell"
import { needsSummary, stillReading, type NeedPart, unreadText } from "@/lib/needs"
import { useNotifications } from "@/lib/notifications"
import { answerMs, backupApps, backupJobs, byHealth, carries, hostCounts, noAnswerWords, runBars, shownHealth, tunnelCounts, visible } from "@/lib/overview"
import { programLine } from "@/lib/program"
import { pullApi, runData, type PullApp, type Run, type Schedule } from "@/lib/pulls"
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
  const reading = p.hosts.loading || p.backups.loading || p.forwards.loading
  // Nothing set up: no host, tunnel, app or AWS profile, and all of that read.
  const fresh = !!p.hosts.data && !!p.backups.data && !!p.forwards.data && !!p.aws.data && !list.length && !p.backups.data.tenants.length && !p.forwards.data.forwards.length && !p.aws.data.profiles.length && !p.needs.length
  return (
    <>
      <PageHeader
        title="Overview"
        summary={
          !reading &&
          !fresh && (
            <>
              {p.hosts.data && (
                <>
                  <span className={counts.down || !checked ? undefined : toneInk.ok}>
                    {checked > 0 && `${counts.up + counts.slow} of ${checked} hosts up`}
                    {checked > 0 && counts.unknown > 0 && ", "}
                    {(counts.unknown > 0 || !checked) && `${counts.unknown} not checked`}
                  </span>
                  <span aria-hidden> · </span>
                </>
              )}
              <span className={toneInk[said.tone]}>{said.words}</span>
            </>
          )
        }
        actions={!reading && !fresh && <Segments label="Time" value={range} options={ranges} onPick={setRange} />}
      />
      {reading ? <ReadingBoard /> : fresh ? <Start /> : <Board {...p} range={range} />}
    </>
  )
}

function Board({ range, ...p }: Parts & { range: Range }) {
  const { now } = p
  const past = useQuery<HostsHistory>(historyKeys.hosts(range), { pollMs: 5 * 60_000 })
  const tunnelsPast = useQuery<TunnelsHistory>(historyKeys.tunnels(range), { pollMs: 5 * 60_000 })
  const runs = useQuery<{ runs: Run[] }>("/v1/sync/runs?limit=200", { pollMs: 60_000 })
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
  const latency = median(list.map((h) => answerMs(h.health) ?? null))
  const [answer, unit] = answerParts(latency)
  const times = allAnswerTimes(kept)
  const usual = median(times)
  const words = ranges.find((r) => r.id === range)!.words
  const cells = worstCells((kept?.hosts ?? []).map(hostCells), 24)
  const open = (tunnelsPast.data?.buckets ?? []).map((b) => b.open)
  const lost = <span className={toneInk.bad}>Could not be read</span>
  const pastNote = past.loading ? "Reading" : historyFailed(past.error) ? lost : undefined
  return (
    <>
      {p.hosts.error && p.hosts.data && <Failed title="Hosts are out of date" error={p.hosts.error} />}
      <div className="grid grid-cols-2 gap-4 xl:grid-cols-4">
        <Stat label="Uptime" href="/ssh/hosts" value={percent(up)} foot={pastNote ?? (up === undefined ? "Not enough data yet" : words)} chart={up !== undefined && <Strip className="h-9 w-24" now={now} label="Whether any host was down, over time" cells={cells} />} />
        <Stat
          label="Answer time"
          href="/ssh/hosts"
          value={answer}
          unit={unit}
          foot={p.hosts.data ? (usual !== undefined ? `Usually ${answerText(usual)}` : latency === undefined ? noAnswerWords(list) : "Middle of all hosts now") : lost}
          chart={<Spark values={times} width={104} height={40} label="Answer time" />}
        />
        <Stat
          label="Tunnels open"
          href="/tunnels"
          value={p.forwards.data ? t.on ? <Of n={t.open} all={t.on} /> : 0 : "-"}
          foot={!p.forwards.data ? lost : t.stuck ? <span className={toneInk.warn}>{t.stuck} stuck</span> : t.on ? "All open" : "None on"}
          chart={<Spark values={open} width={104} height={40} label="Tunnels open" />}
        />
        <Stat
          label="Backups good"
          href={appsPath}
          value={p.pulls.data && p.schedules.data ? watched.length ? <Of n={watched.length - failing - late} all={watched.length} /> : 0 : "-"}
          foot={p.pulls.loading || p.schedules.loading ? "Reading" : !p.pulls.data || !p.schedules.data ? lost : failing || late ? <span className={failing ? toneInk.bad : toneInk.warn}>{[failing && `${failing} failing`, late && `${late} late`].filter(Boolean).join(", ")}</span> : watched.length ? "All good" : "None yet"}
          chart={!!runs.data?.runs.length && <RunBars n={16} now={now} label="The newest backups" bars={runBars(runs.data.runs, 16)} />}
        />
      </div>
      <Needs {...p} />
      <div className="grid gap-4 xl:grid-cols-[minmax(0,1.9fr)_minmax(0,1fr)]">
        <Panel
          title="Hosts by health"
          tools={
            <Link href={hostsHref()} className={allLink}>
              {list.length > shownHosts ? `All ${list.length}` : "All"}
            </Link>
          }
        >
          {!p.hosts.data ? (
            <Failed title="Could not read the hosts" error={p.hosts.error ?? new Error("no answer")} />
          ) : list.length === 0 ? (
            <Quiet>No hosts yet</Quiet>
          ) : (
            <HostRows list={list} past={past.data} forwards={p.forwards.data?.forwards ?? []} pulls={p.pulls.data?.apps ?? []} />
          )}
        </Panel>
        <div className="flex min-w-0 flex-col gap-4">
          <Panel title="Answer time" note={usual !== undefined && <span className="text-xs text-muted-foreground tabular-nums">usually {answerText(usual)}</span>}>
            {past.loading ? (
              <Skeleton className="h-33 w-full" />
            ) : historyFailed(past.error) ? (
              <Failed title="Could not read the history" error={past.error} onRetry={() => void past.refresh()} />
            ) : (
              <LineChart grid="rows" height={132} values={times} from={past.data ? Date.parse(past.data.from) : now - 86_400_000} to={past.data ? Date.parse(past.data.to) : now} format={answerText} tick={answerTick} gap={(at) => gapWords(kept?.hosts ?? [], at)} label="Answer time of all hosts" className="-ml-2 w-[calc(100%+0.5rem)]" />
            )}
          </Panel>
          <Latest now={now} />
        </div>
      </div>
      {states.length > 0 && (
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
    </>
  )
}

const Quiet = ({ children }: { children: React.ReactNode }) => <p className="py-4 text-muted-foreground">{children}</p>

// ---- what needs you

const icons: Record<Need["kind"], LucideIcon> = { host: ServerIcon, aws: CloudIcon, backup: ArchiveIcon, key: KeyRoundIcon }

// needParts is what the needs are read from, and how far that is.
const needParts = (p: Parts): NeedPart[] =>
  ([[p.hosts, "hosts"], [p.aws, "AWS sign-ins"], [p.prompts, "waiting password prompts"], [p.backups, "backups"], [p.schedules, "backup times"]] as [Poll<unknown>, string][]).map(([q, name]) => ({ name, read: q.data !== undefined, failed: !!q.error }))

function Needs(p: Parts) {
  const { needs } = p
  const [all, setAll] = React.useState(false)
  const [signIn, setSignIn] = React.useState<string>()
  const urgent = needs.filter((n) => n.level === "error").length
  const parts = needParts(p)
  const missing = unreadText(parts)
  if (!needs.length)
    return (
      <section aria-label="Needs you" className="panel flex items-center gap-3 rounded-xl border p-4">
        <Light tone={missing || stillReading(parts) ? "idle" : "ok"} />
        {missing || (stillReading(parts) ? "Reading the rest" : "Nothing needs you")}
      </section>
    )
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
      <ul className="grid gap-3 sm:grid-cols-2 xl:grid-cols-4">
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
  const shown = list.slice(0, Math.max(shownHosts, Math.min(trouble, 12)))
  return (
    <Table>
      <TableHeader>
        <TableRow>
          <TableHead>Host</TableHead>
          <TableHead className="text-right max-sm:hidden">Uptime</TableHead>
          <TableHead className="text-right">Answer</TableHead>
          <TableHead className="hidden text-right sm:table-cell">Usual</TableHead>
          <TableHead className="hidden text-right lg:table-cell" title="Tunnels and backups that go through it">Carries</TableHead>
          <TableHead className="hidden text-right md:table-cell">Trend</TableHead>
          <TableHead className="text-right">State</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {shown.map((h) => {
          const was = past?.hosts.find((x) => x.host === h.name)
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
              <TableCell className={cn("text-right tabular-nums max-sm:hidden", low && toneInk.bad)}>{percent(was?.upPercent)}</TableCell>
              <TableCell className={cn("text-right tabular-nums", state === "slow" && toneInk.warn)}>{answerText(answerMs(h.health))}</TableCell>
              <TableCell className="hidden text-right text-muted-foreground tabular-nums sm:table-cell">{answerText(was?.latencyMs)}</TableCell>
              <TableCell className="hidden text-right text-muted-foreground tabular-nums lg:table-cell">{carries(h.name, forwards, pulls) || "-"}</TableCell>
              <TableCell className="hidden text-right md:table-cell">
                <Spark values={answerTimes(was)} tone={tone === "idle" ? "ok" : tone} width={92} height={24} label={`Answer time of ${h.name}`} />
              </TableCell>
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

// Latest is the newest of the timeline; a daemon without one has the
// notifications.
function Latest({ now }: { now: number }) {
  const line = useQuery<Timeline>(historyKeys.timeline({ limit: 5 }), { pollMs: 60_000 })
  const { list: notes } = useNotifications()
  const rows = line.data?.events.length
    ? line.data.events.map((e) => ({ id: e.id, tone: eventTone[e.result] ?? "idle", what: `${e.object}: ${lower(e.text)}${e.count > 1 ? `, ${e.count} times` : ""}`, at: e.at, href: linkPage(e.link) }))
    : (notes?.notifications ?? []).filter((n) => !n.dismissed).slice(0, 5).map((n) => ({ id: n.id, tone: severityTone[n.severity] ?? "idle", what: notificationTitle(n), at: n.updatedAt, href: notificationPage(n) }))
  return (
    <Panel title="Latest" className="flex-1" tools={!!line.data?.events.length && <Link href="/timeline" className="text-xs text-muted-foreground underline-offset-4 hover:text-foreground hover:underline">Timeline</Link>}>
      {!rows.length ? (
        <Quiet>{line.loading ? "Reading" : "Nothing yet"}</Quiet>
      ) : (
        <ol className="-my-1 flex flex-1 flex-col justify-between">
          {rows.map((r) => (
            <li key={r.id} className="flex items-center gap-2.5 py-1">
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
      )}
    </Panel>
  )
}

// ---- before there is anything

const steps: { title: string; text: string; kind?: "backup"; icon: LucideIcon; label: string; href: string }[] = [
  { title: "Add a host", text: "Its name and address.", icon: ServerIcon, label: "Add host", href: "/ssh/hosts?new=1" },
  { title: "Open a tunnel", text: "A port there, on this Mac.", icon: CableIcon, label: "New tunnel", href: "/tunnels?new=1" },
  { title: "Keep a backup", text: "Of an app, on this Mac.", kind: "backup", icon: ArchiveIcon, label: "Add app", href: `${appsPath}?new=1` },
]

function Start() {
  const drafts = useTakesDrafts()
  return (
    <div className="mx-auto grid w-full max-w-4xl gap-4 pt-[8vh] md:grid-cols-3">
      {steps.map((s, i) => {
        const [label, href] = s.kind === "backup" && drafts ? ["New backup", newBackupPath] : [s.label, s.href]
        return (
        <section key={s.title} className="panel flex flex-col items-start gap-1 rounded-xl border p-5">
          <span className="mb-3 grid size-10 place-items-center rounded-xl bg-ok-soft text-ok-text">
            <s.icon className="size-5" strokeWidth={1.6} aria-hidden />
          </span>
          <h2 className="text-[0.9375rem] font-medium">{s.title}</h2>
          <p className="text-muted-foreground">{s.text}</p>
          <Button variant={i ? "outline" : "default"} className="mt-4" asChild>
            <Link href={href}>{label}</Link>
          </Button>
        </section>
        )
      })}
    </div>
  )
}

function ReadingBoard() {
  return (
    <div role="status" className="flex flex-col gap-4">
      <span className="sr-only">Reading everything</span>
      <div className="grid grid-cols-2 gap-4 xl:grid-cols-4">
        {[0, 1, 2, 3].map((i) => (
          <div key={i} className="panel flex flex-col gap-3 rounded-xl border p-4">
            <Skeleton className="h-3 w-20" />
            <Skeleton className="h-7 w-24" />
            <Skeleton className="h-3 w-28" />
          </div>
        ))}
      </div>
      <div className="panel flex flex-col gap-5 rounded-xl border p-4">
        {[0, 1, 2, 3, 4].map((i) => (
          <Skeleton key={i} className="h-4 w-full" />
        ))}
      </div>
    </div>
  )
}
