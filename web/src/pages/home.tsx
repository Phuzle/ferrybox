import * as React from "react"
import {
  ArchiveIcon,
  BellIcon,
  ChevronRightIcon,
  CircleCheckIcon,
  CircleXIcon,
  CloudIcon,
  KeyRoundIcon,
  TerminalIcon,
  TriangleAlertIcon,
  type LucideIcon,
} from "lucide-react"

import { HealthDot, healthLabel } from "@/components/health-dot"
import { notificationTitle, severityIcon } from "@/components/notification-bell"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import {
  Card,
  CardAction,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card"
import {
  Item,
  ItemContent,
  ItemDescription,
  ItemActions,
  ItemGroup,
  ItemMedia,
  ItemSeparator,
  ItemTitle,
} from "@/components/ui/item"
import { Skeleton } from "@/components/ui/skeleton"
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table"
import {
  type AWSProfile,
  type AWSStatus,
  type HealthState,
  type HostStatus,
  type HostsResponse,
} from "@/lib/api"
import { contextShortName } from "@/lib/aws-clusters"
import type { Forward, ForwardState } from "@/lib/aws-databases"
import { countdown, greeting, plural, sentence, timeAgo } from "@/lib/format"
import { hiddenCount, hostsWithKeyPath, keysKeys } from "@/lib/keys"
import type { KeyList, Prompt } from "@/lib/keys-api"
import {
  hostHref,
  hostsHref,
  keyHref,
  notificationPage,
  profileHref,
  tunnelHref,
} from "@/lib/links"
import type { Need } from "@/lib/needs"
import { useNotifications } from "@/lib/notifications"
import { Link, rowLink } from "@/lib/router"
import { trouble, type Schedule } from "@/lib/pulls"
import { appCounts, appPath, appsPath, type SyncApp, type SyncApps } from "@/lib/sync"
import { type Poll } from "@/lib/use-poll"
import { useQuery } from "@/lib/use-query"
import { cn } from "@/lib/utils"

const order: Record<HealthState, number> = {
  down: 0,
  slow: 1,
  unknown: 2,
  up: 3,
}

function byHealth(a: HostStatus, b: HostStatus) {
  return (
    order[a.health.state] - order[b.health.state] ||
    a.name.localeCompare(b.name)
  )
}

// visible leaves out shadowed hosts: an earlier Host line with the same name
// wins in ssh, so they are never used (the Hosts screen hides them too).
export function visible(data: HostsResponse): HostStatus[] {
  return data.hosts.filter((h) => !h.shadowed)
}

function countStates(hosts: HostStatus[]) {
  const n: Record<HealthState, number> = { up: 0, slow: 0, down: 0, unknown: 0 }
  for (const h of hosts) n[h.health.state]++
  return n
}

function healthText(h: HostStatus) {
  const s = h.health
  if (s.via) return `through ${s.via}`
  if ((s.state === "up" || s.state === "slow") && s.latency_ms !== undefined)
    return `${healthLabel[s.state]} · ${s.latency_ms} ms`
  return healthLabel[s.state]
}

function address(h: HostStatus) {
  const host = h.hostname || h.name
  return `${h.user ? h.user + "@" : ""}${host}${h.port && h.port !== 22 ? ":" + h.port : ""}`
}

// TextLink is a link inside a card's text: a count or a name that opens
// the list or the object it names (convention 1).
function TextLink({ className, ...props }: React.ComponentProps<typeof Link>) {
  return (
    <Link
      className={cn("underline-offset-4 hover:underline", className)}
      {...props}
    />
  )
}

function AreaCard({
  icon: Icon,
  title,
  href,
  children,
}: {
  icon: LucideIcon
  title: string
  href: string
  children: React.ReactNode
}) {
  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <span className="flex size-8 items-center justify-center rounded-md bg-accent text-primary">
            <Icon className="size-4" />
          </span>
          {title}
        </CardTitle>
        <CardAction>
          <Button variant="ghost" size="icon" asChild>
            <Link href={href} aria-label={`Open ${title}`}>
              <ChevronRightIcon />
            </Link>
          </Button>
        </CardAction>
      </CardHeader>
      <CardContent className="flex flex-col gap-3">{children}</CardContent>
    </Card>
  )
}

function SSHCard({ hosts }: { hosts: Poll<HostsResponse> }) {
  if (!hosts.data) {
    return (
      <AreaCard icon={TerminalIcon} title="SSH" href="/ssh/hosts">
        {hosts.error ? (
          <p className="text-sm text-muted-foreground">{sentence(hosts.error.message)}</p>
        ) : (
          <>
            <Skeleton className="h-8 w-32" />
            <Skeleton className="h-4 w-48" />
          </>
        )}
      </AreaCard>
    )
  }
  const list = visible(hosts.data)
  const n = countStates(list)
  const lines = [...list]
    .sort(byHealth)
    .filter((h) => h.health.state !== "up")
    .slice(0, 3)
  return (
    <AreaCard icon={TerminalIcon} title="SSH" href="/ssh/hosts">
      <div>
        <TextLink href="/ssh/hosts" className="block text-2xl font-semibold tracking-tight">
          {list.length === 0
            ? "No hosts yet"
            : `${n.up + n.slow} of ${plural(list.length, "host")} up`}
        </TextLink>
        <p className="text-sm text-muted-foreground">
          {list.length === 0 ? (
            "Add one with ferrybox hosts add."
          ) : n.slow + n.down + n.unknown === 0 ? (
            "Every host answers."
          ) : (
            (
              [
                ["slow", n.slow, `${n.slow} slow`],
                ["down", n.down, `${n.down} down`],
                ["unknown", n.unknown, `${n.unknown} not checked`],
              ] as const
            )
              .filter(([, count]) => count > 0)
              .map(([state, , text], i) => (
                <React.Fragment key={state}>
                  {i > 0 && " · "}
                  <TextLink href={hostsHref(state)}>{text}</TextLink>
                </React.Fragment>
              ))
          )}
        </p>
      </div>
      {lines.length > 0 && (
        <ul className="flex flex-col gap-1.5 text-sm">
          {lines.map((h) => (
            <li key={h.name} className="flex items-center gap-2">
              <HealthDot state={h.health.state} />
              <TextLink href={hostHref(h.name)} className="truncate">
                {h.name}: {healthText(h).toLowerCase()}
              </TextLink>
            </li>
          ))}
        </ul>
      )}
    </AreaCard>
  )
}

function CardLoading<T>({ poll }: { poll: Poll<T> }) {
  return poll.error ? (
    <p className="text-sm text-muted-foreground">{sentence(poll.error.message)}</p>
  ) : (
    <>
      <Skeleton className="h-8 w-32" />
      <Skeleton className="h-4 w-48" />
    </>
  )
}

// KeysCard counts the keys the Keys list shows: hidden ones (T-67) only
// as a footnote.
function KeysCard({ keys }: { keys: Poll<KeyList> }) {
  if (!keys.data) {
    return (
      <AreaCard icon={KeyRoundIcon} title="Keys" href="/keys">
        <CardLoading poll={keys} />
      </AreaCard>
    )
  }
  const list = keys.data.keys.filter((k) => !k.hidden)
  const used = list.filter((k) => (k.hosts ?? []).length > 0).length
  // The keys on the most hosts, each a link to its page.
  const top = [...list]
    .sort((a, b) => (b.hosts ?? []).length - (a.hosts ?? []).length || a.name.localeCompare(b.name))
    .slice(0, 3)
  const found = (keys.data.ssh_dir ?? []).filter((f) => !f.imported && !f.hidden).length
  const hidden = hiddenCount(keys.data)
  return (
    <AreaCard icon={KeyRoundIcon} title="Keys" href="/keys">
      <div>
        <TextLink href="/keys" className="block text-2xl font-semibold tracking-tight">
          {list.length === 0 ? "No keys yet" : plural(list.length, "key")}
        </TextLink>
        <p className="text-sm text-muted-foreground">
          {list.length === 0
            ? "Make one with ferrybox keys new."
            : used === 0
              ? "None installed on a server yet."
              : `${used} installed on servers.`}
        </p>
      </div>
      {top.length > 0 && (
        <ul className="flex flex-col gap-1.5 text-sm">
          {top.map((k) => {
            const on = (k.hosts ?? []).length
            return (
              <li key={k.id} className="flex items-center gap-2">
                <KeyRoundIcon className="size-4 shrink-0 text-muted-foreground" />
                <TextLink href={keyHref(k.id)} className="truncate">
                  {k.name}
                </TextLink>
                <span className="ml-auto shrink-0 text-muted-foreground">
                  {on === 0 ? (
                    "not installed"
                  ) : (
                    <TextLink href={hostsWithKeyPath(k.id)}>{plural(on, "host")}</TextLink>
                  )}
                </span>
              </li>
            )
          })}
        </ul>
      )}
      {found > 0 && (
        <p className="text-sm text-muted-foreground">
          <TextLink href="/keys">
            {plural(found, "key")} in ~/.ssh {found === 1 ? "is" : "are"} not in
            ferrybox yet.
          </TextLink>
        </p>
      )}
      {hidden > 0 && (
        <p className="text-sm text-muted-foreground">{plural(hidden, "hidden key")} not counted.</p>
      )}
    </AreaCard>
  )
}

// useNow ticks every second, for countdowns.
function useNow() {
  const [now, setNow] = React.useState(() => Date.now())
  React.useEffect(() => {
    const id = window.setInterval(() => setNow(Date.now()), 1000)
    return () => window.clearInterval(id)
  }, [])
  return now
}

function expiresAt(p: AWSProfile): number | undefined {
  const at = p.sign_in_expires ?? p.role_expires
  return at ? new Date(at).getTime() : undefined
}

// tunnelHealth is a tunnel's state as a dot: up, on its way, or not.
function tunnelHealth(state: ForwardState): HealthState {
  if (state === "connected") return "up"
  if (state === "starting" || state === "retrying") return "slow"
  return "down"
}

function AWSCard({ aws }: { aws: Poll<AWSStatus> }) {
  const now = useNow()
  // A daemon without the forwards route on HTTP answers an error: the
  // card then just has no tunnels.
  const forwards = useQuery<{ forwards: Forward[] }>("/v1/forwards", { pollMs: 30_000 })
  // SSM tunnels and kubectl port-forwards (plain ssh forwards are a host's).
  const tunnels = (forwards.data?.forwards ?? []).filter((f) => (f.via === "ssm" || f.via === "kubectl") && f.enabled)
  if (!aws.data) {
    return (
      <AreaCard icon={CloudIcon} title="AWS" href="/aws/sessions">
        <CardLoading poll={aws} />
      </AreaCard>
    )
  }
  const list = aws.data.profiles
  const warn = aws.data.warn_minutes_effective * 60_000
  const signedIn = list.filter((p) => p.healthy && !p.needs_sign_in).length
  const timed = list
    .map((p) => ({ p, at: expiresAt(p) }))
    .filter((x): x is { p: AWSProfile; at: number } => x.at !== undefined)
    .sort((a, b) => a.at - b.at)
    .slice(0, 3)
  return (
    <AreaCard icon={CloudIcon} title="AWS" href="/aws/sessions">
      <div>
        <TextLink href="/aws/sessions" className="block text-2xl font-semibold tracking-tight">
          {list.length === 0
            ? "No profiles yet"
            : `${signedIn} of ${plural(list.length, "profile")} signed in`}
        </TextLink>
        <p className="text-sm text-muted-foreground">
          {list.length === 0
            ? "Add one with ferrybox aws profiles add."
            : "Sign-ins and when they run out."}
        </p>
      </div>
      {timed.length > 0 && (
        <ul className="flex flex-col gap-1.5 text-sm">
          {timed.map(({ p, at }) => {
            const left = (at - now) / 1000
            const state: HealthState =
              left <= 0 || p.needs_sign_in
                ? "down"
                : at - now < warn
                  ? "slow"
                  : "up"
            return (
              <li key={p.profile} className="flex items-center gap-2">
                <HealthDot state={state} />
                <TextLink href={profileHref(p.profile)} className="truncate">
                  {p.profile}
                </TextLink>
                <span className="ml-auto text-muted-foreground tabular-nums">
                  {left <= 0 ? "expired" : countdown(left)}
                </span>
              </li>
            )
          })}
        </ul>
      )}
      {tunnels.length > 0 && (
        <div className="flex flex-col gap-1.5 text-sm">
          <TextLink href="/aws/databases" className="text-muted-foreground">
            {plural(tunnels.length, "tunnel")} on
          </TextLink>
          <ul className="flex flex-col gap-1.5">
            {tunnels.slice(0, 3).map((f) => (
              <li key={f.id} className="flex items-center gap-2">
                <HealthDot state={tunnelHealth(f.state)} />
                <TextLink href={tunnelHref(f)} className="truncate">
                  {f.via === "kubectl" ? (f.resource ?? `port-forward ${f.id}`) : (f.targetHost?.split(".")[0] ?? `tunnel ${f.id}`)}
                </TextLink>
                <span className="ml-auto shrink-0 text-muted-foreground">
                  {f.via === "kubectl" ? (f.kubeCluster ?? contextShortName(f.host)) : f.host}
                </span>
              </li>
            ))}
          </ul>
        </div>
      )}
    </AreaCard>
  )
}

// BackupsCard is Sync's line: how many apps' backups are healthy, damaged,
// failing, late or not there yet, and the ones to look at.
function BackupsCard({ backups, schedules }: { backups: Poll<SyncApps>; schedules?: Schedule[] }) {
  if (!backups.data) {
    return (
      <AreaCard icon={ArchiveIcon} title="Backups" href={appsPath}>
        <CardLoading poll={backups} />
      </AreaCard>
    )
  }
  const apps = backups.data.tenants
  const failing = new Set(schedules?.filter((s) => trouble(s).failing).map((s) => s.tenant))
  const n = appCounts(apps, failing)
  // What is wrong with an app, worst first; "" when nothing is.
  const wrong = (a: SyncApp) => (a.health === "damaged" ? "damaged" : a.disabled ? "" : failing.has(a.name) ? "failing" : a.health === "late" ? "late" : "")
  const rank = (a: SyncApp) => ["damaged", "failing", "late", ""].indexOf(wrong(a))
  const rest = [
    n.damaged && `${n.damaged} damaged`,
    n.failing && `${n.failing} failing`,
    n.late && `${n.late} late`,
    n.empty && `${n.empty} with no backup yet`,
    n.disabled && `${n.disabled} disabled`,
    n.other && `${n.other} to look at`,
  ].filter(Boolean)
  // What is wrong first, then the newest backups.
  const top = [...apps]
    .sort((a, b) => rank(a) - rank(b) || (b.lastBackup ?? "").localeCompare(a.lastBackup ?? ""))
    .slice(0, 3)
  return (
    <AreaCard icon={ArchiveIcon} title="Backups" href={appsPath}>
      <div>
        <TextLink href={appsPath} className="block text-2xl font-semibold tracking-tight">
          {apps.length === 0 ? "No apps yet" : `${n.healthy} of ${plural(apps.length, "app")} healthy`}
        </TextLink>
        <p className="text-sm text-muted-foreground">
          {apps.length === 0 ? "Add one to back it up to this Mac." : rest.length === 0 ? "Every app has a good backup." : `${rest.join(" · ")}.`}
        </p>
      </div>
      {top.length > 0 && (
        <ul className="flex flex-col gap-1.5 text-sm">
          {top.map((a) => (
            <li key={a.name} className="flex items-center gap-2">
              <HealthDot state={wrong(a) === "late" ? "slow" : wrong(a) ? "down" : a.health === "ok" && !a.disabled ? "up" : "unknown"} />
              <TextLink href={appPath(a.name)} className="truncate">
                {a.name}
              </TextLink>
              <span className="ml-auto shrink-0 text-muted-foreground">
                {wrong(a) ? wrong(a) : a.disabled ? "disabled" : a.lastBackup ? timeAgo(a.lastBackup) : "no backup yet"}
              </span>
            </li>
          ))}
        </ul>
      )}
    </AreaCard>
  )
}

function AlertsCard({ onOpen }: { onOpen: () => void }) {
  const { list, error } = useNotifications()
  const latest = (list?.notifications ?? []).filter((n) => !n.read).slice(0, 3)
  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <span className="flex size-8 items-center justify-center rounded-md bg-accent text-primary">
            <BellIcon className="size-4" />
          </span>
          Alerts
        </CardTitle>
        <CardAction>
          <Button
            variant="ghost"
            size="icon"
            aria-label="Open notifications"
            onClick={onOpen}
          >
            <ChevronRightIcon />
          </Button>
        </CardAction>
      </CardHeader>
      <CardContent className="flex flex-col gap-3">
        {!list ? (
          error ? (
            <p className="text-sm text-muted-foreground">{sentence(error.message)}</p>
          ) : (
            <Skeleton className="h-8 w-32" />
          )
        ) : (
          <>
            <div>
              <button
                type="button"
                onClick={onOpen}
                className="block text-left text-2xl font-semibold tracking-tight underline-offset-4 hover:underline"
              >
                {list.unread === 0 ? "All read" : `${list.unread} unread`}
              </button>
              <p className="text-sm text-muted-foreground">
                {list.notifications.length === 0
                  ? "Nothing has happened yet."
                  : plural(list.notifications.length, "open notification")}
              </p>
            </div>
            {latest.length > 0 && (
              <ul className="flex flex-col gap-1.5 text-sm">
                {latest.map((n) => {
                  const { icon: Icon, className } =
                    severityIcon[n.severity] ?? severityIcon.info
                  return (
                    <li key={n.id} className="flex items-center gap-2">
                      <Icon className={cn("size-4 shrink-0", className)} />
                      <TextLink href={notificationPage(n)} className="truncate">
                        {notificationTitle(n)}
                      </TextLink>
                      <span className="ml-auto shrink-0 text-muted-foreground">
                        {timeAgo(n.updatedAt)}
                      </span>
                    </li>
                  )
                })}
              </ul>
            )}
          </>
        )}
      </CardContent>
    </Card>
  )
}

// unreadParts names what Home could not read, so "nothing needs you" does
// not claim more than it checked.
function unreadParts(...parts: [Poll<unknown>, string][]): string[] {
  return parts.filter(([p]) => p.error && !p.data).map(([, name]) => name)
}

function NeedsCard({
  needs,
  loading,
  unread,
}: {
  needs: Need[]
  loading: boolean
  unread: string[]
}) {
  const missing =
    unread.length > 0 &&
    `${sentence(
      unread.length === 1
        ? unread[0]
        : `${unread.slice(0, -1).join(", ")} and ${unread[unread.length - 1]}`
    )} could not be read, so ${unread.length === 1 ? "it is" : "they are"} not checked here.`
  return (
    <Card>
      <CardHeader>
        <CardTitle>Needs you</CardTitle>
      </CardHeader>
      <CardContent className="flex flex-col gap-3">
        {loading ? (
          <Skeleton className="h-12 w-full" />
        ) : needs.length === 0 ? (
          <Item variant="muted">
            <ItemMedia variant="icon">
              <CircleCheckIcon className="text-status-up" />
            </ItemMedia>
            <ItemContent>
              <ItemTitle>Nothing needs you</ItemTitle>
              <ItemDescription>
                {missing ||
                  "No host is down, the SSH config reads cleanly, no AWS sign-in runs out soon, no ssh waits for a password and no backup is damaged."}
              </ItemDescription>
            </ItemContent>
          </Item>
        ) : (
          <>
            <ItemGroup>
              {needs.map((need, i) => (
                <div key={need.key} className="contents">
                  {i > 0 && <ItemSeparator />}
                  <Item>
                    <ItemMedia variant="icon">
                      {need.level === "error" ? (
                        <CircleXIcon className="text-destructive" />
                      ) : (
                        <TriangleAlertIcon className="text-status-slow" />
                      )}
                    </ItemMedia>
                    <ItemContent className="min-w-48">
                      <ItemTitle>{need.title}</ItemTitle>
                      <ItemDescription>{need.description}</ItemDescription>
                    </ItemContent>
                    {(need.command || need.href) && (
                      <ItemActions className="ml-auto">
                        {need.command && (
                          <code className="rounded-md bg-muted px-2 py-1 font-mono text-xs">
                            {need.command}
                          </code>
                        )}
                        {need.href && (
                          <Button variant="outline" size="sm" asChild>
                            <Link
                              href={need.href}
                              aria-label={`Open: ${need.title}`}
                            >
                              Open
                              <ChevronRightIcon data-icon="inline-end" />
                            </Link>
                          </Button>
                        )}
                      </ItemActions>
                    )}
                  </Item>
                </div>
              ))}
            </ItemGroup>
            {missing && (
              <p className="text-sm text-muted-foreground">{missing}</p>
            )}
          </>
        )}
      </CardContent>
    </Card>
  )
}

function HostsCard({ hosts }: { hosts: Poll<HostsResponse> }) {
  const list = hosts.data ? visible(hosts.data).sort(byHealth) : []
  return (
    <Card>
      <CardHeader>
        <CardTitle>Hosts</CardTitle>
        <CardDescription>
          Checked every 5 minutes. A host behind a jump host shows the jump
          host.
        </CardDescription>
      </CardHeader>
      <CardContent>
        {!hosts.data ? (
          <div className="flex flex-col gap-2">
            <Skeleton className="h-8 w-full" />
            <Skeleton className="h-8 w-full" />
          </div>
        ) : list.length === 0 ? (
          <p className="text-sm text-muted-foreground">
            No hosts in your SSH config yet.
          </p>
        ) : (
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>Host</TableHead>
                <TableHead className="hidden lg:table-cell">Address</TableHead>
                <TableHead className="hidden xl:table-cell">Group</TableHead>
                <TableHead>Status</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {list.map((h) => (
                <TableRow key={h.name} {...rowLink(hostHref(h.name))}>
                  <TableCell className="font-medium">
                    <span className="flex items-center gap-2">
                      <Link href={hostHref(h.name)} className="hover:underline">
                        {h.name}
                      </Link>
                      {h.source === "ferrybox" && (
                        <Badge variant="secondary">ferrybox</Badge>
                      )}
                    </span>
                  </TableCell>
                  <TableCell className="hidden font-mono text-xs text-muted-foreground lg:table-cell">
                    {address(h)}
                  </TableCell>
                  <TableCell className="hidden text-muted-foreground xl:table-cell">
                    {h.group ?? ""}
                  </TableCell>
                  <TableCell>
                    <span
                      className="flex items-center gap-2"
                      title={h.health.error}
                    >
                      <HealthDot state={h.health.state} />
                      {healthText(h)}
                    </span>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </CardContent>
    </Card>
  )
}

export function HomePage({
  hosts,
  aws,
  prompts,
  backups,
  schedules,
  needs,
  onOpenNotifications,
}: {
  hosts: Poll<HostsResponse>
  aws: Poll<AWSStatus>
  prompts: Poll<{ prompts: Prompt[] }>
  backups: Poll<SyncApps>
  schedules: Poll<{ schedules: Schedule[] }>
  needs: Need[]
  onOpenNotifications: () => void
}) {
  const keys = useQuery<KeyList>(keysKeys.list, { pollMs: 60_000 })
  const headline = hosts.loading
    ? `${greeting()}.`
    : needs.length === 0
      ? `${greeting()}. Nothing needs you.`
      : `${greeting()}. ${plural(needs.length, "thing needs", "things need")} you.`
  return (
    <div className="flex flex-col gap-6">
      <header className="flex flex-col gap-1">
        <h1 className="text-3xl font-semibold tracking-tight">{headline}</h1>
        <p className="text-muted-foreground">
          Keys, hosts, AWS sessions and backups on this machine.
        </p>
      </header>
      {hosts.error && hosts.data && (
        <Alert variant="destructive">
          <CircleXIcon />
          <AlertTitle>Hosts are out of date</AlertTitle>
          <AlertDescription>{sentence(hosts.error.message)}</AlertDescription>
        </Alert>
      )}
      <section className="grid gap-4 md:grid-cols-2 xl:grid-cols-3 2xl:grid-cols-5">
        <KeysCard keys={keys} />
        <SSHCard hosts={hosts} />
        <AWSCard aws={aws} />
        <BackupsCard backups={backups} schedules={schedules.data?.schedules} />
        <AlertsCard onOpen={onOpenNotifications} />
      </section>
      <NeedsCard
        needs={needs}
        loading={hosts.loading}
        unread={unreadParts(
          [hosts, "hosts"],
          [aws, "AWS sign-ins"],
          [prompts, "waiting password prompts"],
          [backups, "backups"],
          [schedules, "backup schedules"]
        )}
      />
      <HostsCard hosts={hosts} />
    </div>
  )
}
