// The parts of a forward's own page that a database's page (SSM tunnel)
// and a cluster's page (kubectl port-forwards) share: the page's sections
// and fields, a forward's actions, its state and last error, the
// needs-tool alert, its connection history and its live log (T-66).

import * as React from "react"
import {
  ArrowDownToLineIcon,
  CopyIcon,
  LogInIcon,
  PauseIcon,
  PowerIcon,
  PowerOffIcon,
  RefreshCwIcon,
  Trash2Icon,
  UserRoundCogIcon,
} from "lucide-react"

import { HealthDot } from "@/components/health-dot"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Separator } from "@/components/ui/separator"
import { Skeleton } from "@/components/ui/skeleton"
import { Spinner } from "@/components/ui/spinner"
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table"
import { copyText } from "@/lib/actions"
import type { HealthState } from "@/lib/api"
import {
  awsDB,
  awsDBKeys,
  forwardNoun,
  mergeLog,
  routeMissing,
  sessionPath,
  type Forward,
  type HistoryEntry,
  type HistoryEvent,
  type LogLine,
  type TunnelHistory,
  type TunnelLog,
} from "@/lib/aws-databases"
import { countdown, plural, sentence, timeAgo } from "@/lib/format"
import { queryCache } from "@/lib/query"
import { Link } from "@/lib/router"
import { useQuery } from "@/lib/use-query"
import {
  errorText,
  NeedsToolAlert,
  TunnelBadge,
  useTunnelControls,
} from "@/pages/aws-databases"

const capital = (s: string) => s[0].toUpperCase() + s.slice(1)

// ProfileLink is an AWS profile, linked to where its sign-in is shown.
export function ProfileLink({ profile }: { profile: string }) {
  return (
    <Link href={sessionPath(profile)} className="underline underline-offset-4">
      {profile}
    </Link>
  )
}

// TunnelActions switches the tunnel on or off, runs it as another profile
// (the Open tunnel dialog's picker), signs in, or removes it.
export function TunnelActions({
  f,
  onRunAs,
  onSignIn,
}: {
  f: Forward
  // Change profile (Pick a profile when its profile is gone).
  onRunAs?: () => void
  // Sign in, for a forward waiting on an AWS sign-in.
  onSignIn?: () => void
}) {
  const { busy, flip, askRemove, dialog } = useTunnelControls(f)
  const noun = forwardNoun(f)
  const kubectl = f.via === "kubectl"
  return (
    <div className="flex flex-wrap items-center gap-2">
      {f.state === "needs-aws-sign-in" && onSignIn && (
        <Button size="sm" variant="outline" onClick={onSignIn}>
          <LogInIcon data-icon="inline-start" />
          Sign in
        </Button>
      )}
      {f.profileMissing && (
        <span className="text-sm text-destructive">
          Needs a profile: {f.host} is gone from ~/.aws/config.
        </span>
      )}
      <Button
        size="sm"
        variant={f.enabled ? "outline" : "default"}
        disabled={busy || (f.profileMissing && !f.enabled)}
        onClick={() => flip(!f.enabled)}
      >
        {busy ? (
          <Spinner data-icon="inline-start" />
        ) : f.enabled ? (
          <PowerOffIcon data-icon="inline-start" />
        ) : (
          <PowerIcon data-icon="inline-start" />
        )}
        {f.enabled
          ? f.state === "not-allowed" || f.state === "needs-tool"
            ? "Switch off"
            : kubectl
              ? "Stop port-forward"
              : "Close tunnel"
          : kubectl
            ? "Start port-forward"
            : "Open tunnel"}
      </Button>
      {(f.state === "not-allowed" || f.state === "needs-tool") && (
        <Button
          size="sm"
          variant="outline"
          disabled={busy}
          onClick={() => flip(true)}
        >
          <RefreshCwIcon data-icon="inline-start" />
          Try again
        </Button>
      )}
      {onRunAs && (
        <Button size="sm" variant="outline" onClick={onRunAs}>
          <UserRoundCogIcon data-icon="inline-start" />
          {f.profileMissing ? "Pick a profile" : "Change profile"}
        </Button>
      )}
      <Button
        size="sm"
        variant="ghost"
        disabled={busy}
        onClick={askRemove}
        aria-label={`Remove the ${noun}`}
      >
        <Trash2Icon data-icon="inline-start" />
        Remove
      </Button>
      {dialog}
    </div>
  )
}

// TunnelNeedsTool is the alert of a tunnel that cannot start because a
// program it needs (session-manager-plugin, kubectl) is not installed,
// with Try again.
export function TunnelNeedsTool({ f }: { f: Forward }) {
  const { busy, flip } = useTunnelControls(f)
  return <NeedsToolAlert f={f} busy={busy} onRetry={() => flip(true)} />
}

// TunnelFacts shows the tunnel's state with its last error in plain sight
// (not only in a tooltip); children are the facts of its kind between the
// two (who it runs as, what it goes through).
export function TunnelFacts({
  f,
  children,
}: {
  f: Forward
  children?: React.ReactNode
}) {
  return (
    <>
      <Field label="State">
        <span className="flex flex-wrap items-center gap-2">
          <TunnelBadge f={f} />
          {!f.enabled && f.state !== "off" ? "(switched off)" : ""}
          {f.since && (
            <span className="text-muted-foreground">
              since {timeAgo(f.since)}
            </span>
          )}
          {f.state === "retrying" && f.nextTry && (
            <span className="text-muted-foreground">{nextTry(f.nextTry)}</span>
          )}
        </span>
      </Field>
      {children}
      {f.lastError && f.state !== "needs-tool" && (
        // needs-tool: the alert below the section says it, with the command.
        <Field label={f.state === "connected" ? "Last error" : "Why"}>
          <span
            className={
              f.state === "connected"
                ? "text-muted-foreground"
                : "text-destructive"
            }
          >
            {sentence(f.lastError)}
          </span>
          {f.lastErrorAt && (
            <span className="text-muted-foreground">
              {" "}
              · {timeAgo(f.lastErrorAt)}
            </span>
          )}
        </Field>
      )}
      {f.warning && <Field label="Warning">{sentence(f.warning)}</Field>}
    </>
  )
}

export function Section({
  title,
  actions,
  plain,
  children,
}: {
  title: string
  actions?: React.ReactNode
  // plain: children as they are (a table, the log), not a definition list
  plain?: boolean
  children: React.ReactNode
}) {
  return (
    <section className="flex flex-col gap-3" aria-label={title}>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 className="text-lg font-semibold tracking-tight">{title}</h2>
        {actions}
      </div>
      <Separator />
      {plain ? (
        children
      ) : (
        <dl className="grid grid-cols-1 gap-x-8 gap-y-3 text-sm sm:grid-cols-[10rem_minmax(0,1fr)]">
          {children}
        </dl>
      )}
    </section>
  )
}

export function Field({
  label,
  children,
}: {
  label: string
  children: React.ReactNode
}) {
  return (
    <>
      <dt className="text-muted-foreground">{label}</dt>
      <dd className="min-w-0">{children}</dd>
    </>
  )
}

// ---- connection history and log (T-66)

const eventLabel: Record<HistoryEvent, string> = {
  starting: "Starting",
  connected: "Connected",
  failed: "Failed",
  dropped: "Dropped",
  restarted: "Restarted",
  "not-allowed": "Not allowed",
  "needs-tool": "Plugin not installed",
  stopped: "Stopped",
  "profile-changed": "Profile changed",
}

const eventHealth: Record<HistoryEvent, HealthState> = {
  starting: "slow",
  connected: "up",
  failed: "down",
  dropped: "down",
  restarted: "slow",
  "not-allowed": "down",
  "needs-tool": "down",
  stopped: "unknown",
  "profile-changed": "unknown",
}

// eventText is an event in words; a kubectl port-forward lacks kubectl,
// not the plugin.
function eventText(f: Forward, e: HistoryEvent) {
  if (e === "needs-tool" && f.via === "kubectl") return "kubectl not installed"
  return eventLabel[e] ?? e
}

// when is a log or history time: the time today, else the day and time.
function when(iso: string, seconds = false) {
  const d = new Date(iso)
  const today = new Date().toDateString() === d.toDateString()
  const time = d.toLocaleTimeString(undefined, {
    hour: "2-digit",
    minute: "2-digit",
    second: seconds ? "2-digit" : undefined,
  })
  return today
    ? time
    : `${d.toLocaleDateString(undefined, { month: "short", day: "numeric" })} ${time}`
}

// nextTry is when a retrying tunnel starts again: "next try in 40 s".
function nextTry(iso: string) {
  const s = (new Date(iso).getTime() - Date.now()) / 1000
  return s > 1 ? `next try in ${countdown(s)}` : "trying again now"
}

function duration(ms?: number) {
  if (!ms) return undefined
  return ms < 1000 ? "under 1 s" : countdown(ms / 1000)
}

// detail is what an entry says beside its event: where, as whom, how often.
function detail(e: HistoryEntry) {
  const parts: string[] = []
  if (e.localPort && (e.event === "connected" || e.event === "starting"))
    parts.push(`localhost:${e.localPort}`)
  if (e.profile && e.event === "starting") parts.push(`as ${e.profile}`)
  if (e.count > 1)
    parts.push(
      `${e.count} times${e.lastAt ? `, last ${timeAgo(e.lastAt)}` : ""}`
    )
  return parts.join(" · ")
}

function DaemonTooOld({ what }: { what: string }) {
  return (
    <p className="text-sm text-muted-foreground">
      This daemon keeps no {what} yet: update ferrybox to see it here (fbx
      forwards ls shows the last error).
    </p>
  )
}

// HistorySection is the tunnel's connection history, newest first.
export function HistorySection({ f }: { f: Forward }) {
  const q = useQuery<TunnelHistory>(awsDBKeys.history(f.id), { pollMs: 15_000 })
  const entries = q.data?.entries ?? []
  return (
    <Section title="Connection history" plain>
      {routeMissing(q.error) ? (
        <DaemonTooOld what="connection history" />
      ) : q.error && !q.data ? (
        <p className="text-sm text-destructive">{errorText(q.error)}</p>
      ) : q.loading ? (
        <Skeleton className="h-32 w-full" />
      ) : entries.length === 0 ? (
        <p className="text-sm text-muted-foreground">
          Nothing yet: entries come as the {forwardNoun(f)} starts, connects or
          drops.
        </p>
      ) : (
        <div className="max-h-96 overflow-y-auto rounded-lg border">
          <Table>
            <TableHeader className="sticky top-0 bg-background">
              <TableRow>
                <TableHead className="w-28">Time</TableHead>
                <TableHead>Event</TableHead>
                <TableHead className="hidden sm:table-cell">Duration</TableHead>
                <TableHead>Reason</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {entries.map((e) => (
                <TableRow key={e.id}>
                  <TableCell
                    className="align-top text-xs whitespace-nowrap text-muted-foreground"
                    title={e.at}
                  >
                    {when(e.at)}
                  </TableCell>
                  <TableCell className="align-top">
                    <span className="flex items-center gap-1.5 whitespace-nowrap">
                      <HealthDot state={eventHealth[e.event] ?? "unknown"} />
                      {eventText(f, e.event)}
                    </span>
                    {detail(e) && (
                      <span className="block text-xs text-muted-foreground">
                        {detail(e)}
                      </span>
                    )}
                    {duration(e.durationMs) && (
                      <span className="block text-xs text-muted-foreground sm:hidden">
                        up {duration(e.durationMs)}
                      </span>
                    )}
                  </TableCell>
                  <TableCell className="hidden align-top text-xs whitespace-nowrap sm:table-cell">
                    {duration(e.durationMs) ?? (
                      <span className="text-muted-foreground">-</span>
                    )}
                  </TableCell>
                  <TableCell className="min-w-48 align-top text-xs break-words whitespace-normal">
                    {e.reason ? (
                      sentence(e.reason)
                    ) : (
                      <span className="text-muted-foreground">-</span>
                    )}
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </div>
      )}
    </Section>
  )
}

const streamClass: Record<string, string> = {
  ferrybox: "text-primary",
  stderr: "text-status-slow",
  stdout: "text-muted-foreground",
}

// useTunnelLog reads a tunnel's log from the query cache: the newest
// lines first, then only the lines after the last one it has, each time a
// change event (or the slow poll) says there are more.
function useTunnelLog(id: number) {
  const key = awsDBKeys.log(id)
  return useQuery<TunnelLog>(key, {
    fetcher: async () => {
      const old = queryCache.state<TunnelLog>(key).data
      if (!old || old.next === 0) return awsDB.log(id)
      return mergeLog(old, await awsDB.log(id, old.next))
    },
    refresher: () => awsDB.log(id),
    pollMs: 15_000,
  })
}

// LogSection is the tunnel's log, newest at the bottom. It follows new
// lines until the reader scrolls up (or pauses), and again once they
// scroll back to the bottom.
export function LogSection({ f }: { f: Forward }) {
  const q = useTunnelLog(f.id)
  const lines = React.useMemo(() => q.data?.lines ?? [], [q.data])
  const [follow, setFollow] = React.useState(true)
  const [pausedAt, setPausedAt] = React.useState(0)
  const box = React.useRef<HTMLDivElement>(null)
  const last = lines.length ? lines[lines.length - 1].id : 0
  const noun = forwardNoun(f)
  const kubectl = f.via === "kubectl"

  React.useLayoutEffect(() => {
    const el = box.current
    if (follow && el) el.scrollTop = el.scrollHeight
  }, [last, follow])

  const pause = () => {
    setFollow(false)
    setPausedAt(last)
  }
  const resume = () => setFollow(true)
  const onScroll = () => {
    const el = box.current
    if (!el) return
    const atBottom = el.scrollHeight - el.scrollTop - el.clientHeight < 24
    if (atBottom && !follow) resume()
    else if (!atBottom && follow) pause()
  }
  const unseen = follow ? 0 : lines.filter((l) => l.id > pausedAt).length
  const copy = () =>
    copyText(
      lines.map((l) => `${l.at} ${l.stream.padEnd(8)} ${l.text}`).join("\n"),
      "the log"
    )

  return (
    <Section
      title={`${capital(noun)} log`}
      plain
      actions={
        lines.length > 0 && (
          <div className="flex items-center gap-2">
            <Badge variant="outline" className="gap-1.5">
              <HealthDot state={follow ? "up" : "unknown"} />
              {follow ? "Live" : "Paused"}
            </Badge>
            {follow ? (
              <Button size="sm" variant="outline" onClick={pause}>
                <PauseIcon data-icon="inline-start" />
                Pause
              </Button>
            ) : (
              <Button size="sm" variant="outline" onClick={resume}>
                <ArrowDownToLineIcon data-icon="inline-start" />
                {unseen > 0 ? `${plural(unseen, "new line")}` : "Follow"}
              </Button>
            )}
            <Button size="sm" variant="outline" onClick={copy}>
              <CopyIcon data-icon="inline-start" />
              Copy log
            </Button>
          </div>
        )
      }
    >
      {routeMissing(q.error) ? (
        <DaemonTooOld what={`${noun} log`} />
      ) : q.error && !q.data ? (
        <p className="text-sm text-destructive">{errorText(q.error)}</p>
      ) : q.loading ? (
        <Skeleton className="h-48 w-full" />
      ) : lines.length === 0 ? (
        <p className="text-sm text-muted-foreground">
          {kubectl
            ? "Nothing in the log yet: ferrybox writes here when the port-forward starts, with what kubectl says."
            : "Nothing in the log yet: ferrybox writes here when the tunnel starts, with what aws and the Session Manager plugin say."}
        </p>
      ) : (
        <>
          <div
            ref={box}
            onScroll={onScroll}
            role="log"
            aria-label={`Log of the ${noun} on localhost:${f.bindPort}`}
            tabIndex={0}
            className="max-h-[28rem] min-h-32 overflow-y-auto rounded-lg border bg-muted/40 p-3 font-mono text-xs leading-relaxed"
          >
            {lines.map((l) => (
              <LogRow key={l.id} l={l} />
            ))}
          </div>
          <p className="text-xs text-muted-foreground">
            {plural(lines.length, "line")}, secrets hidden. ferrybox keeps the
            newest 500 of the last 30 days;{" "}
            <code className="font-mono">fbx forwards log {f.id} -f</code>{" "}
            follows it in a terminal.
          </p>
        </>
      )}
    </Section>
  )
}

function LogRow({ l }: { l: LogLine }) {
  return (
    <div className="flex gap-2">
      <span className="shrink-0 text-muted-foreground" title={l.at}>
        {when(l.at, true)}
      </span>
      <span
        className={`hidden w-16 shrink-0 sm:inline ${streamClass[l.stream] ?? ""}`}
      >
        {l.stream}
      </span>
      <span
        className={`min-w-0 break-words whitespace-pre-wrap ${l.stream === "ferrybox" ? "font-medium" : ""}`}
      >
        {l.text}
      </span>
    </div>
  )
}
