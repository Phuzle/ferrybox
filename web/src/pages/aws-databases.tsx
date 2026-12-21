import * as React from "react"
import {
  AlertTriangleIcon,
  CableIcon,
  CheckIcon,
  ChevronDownIcon,
  CopyIcon,
  DatabaseIcon,
  KeyRoundIcon,
  LinkIcon,
  LogInIcon,
  RefreshCwIcon,
  SearchIcon,
  ShieldXIcon,
  TerminalIcon,
  Trash2Icon,
  UserRoundCogIcon,
} from "lucide-react"
import { toast } from "sonner"

import { AWSSignInDialog } from "@/components/aws-sign-in"
import { HealthDot } from "@/components/health-dot"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import {
  Empty,
  EmptyContent,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "@/components/ui/empty"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectLabel,
  SelectSeparator,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { Skeleton } from "@/components/ui/skeleton"
import { Spinner } from "@/components/ui/spinner"
import { Switch } from "@/components/ui/switch"
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table"
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group"
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip"
import { copyText, runAction } from "@/lib/actions"
import {
  awsSignedOut,
  type AWSProfile,
  type AWSStatus,
  type HealthState,
} from "@/lib/api"
import {
  awsDB,
  awsDBKeys,
  databasePath,
  forwardNoun,
  readOnlyRole,
  rememberedTunnelProfile,
  rememberTunnelProfile,
  routeMissing,
  toolInstall,
  tunnelProfiles,
  type AWSDatabase,
  type AWSDatabases,
  type AWSInstance,
  type Forward,
  type ForwardState,
  type RemoveForwardConfirm,
} from "@/lib/aws-databases"
import { connectInfo, tokenCommand } from "@/lib/db-connect"
import { plural, sentence } from "@/lib/format"
import { queryCache } from "@/lib/query"
import { Link, rowLink, setSearchParams, useSearchParam } from "@/lib/router"
import { tunnelWatch } from "@/lib/tunnel-watch"
import { useQuery } from "@/lib/use-query"

export function errorText(e: unknown) {
  return sentence(e instanceof Error ? e.message : String(e))
}

// signedOutError: the AWS sign-in is gone (409 aws_signed_out).
const signedOutError = awsSignedOut

// The fbx commands that do what the dashboard cannot: a tunnel when the
// daemon would not open it (an error, or a daemon older than T-58 without
// the forwards routes on HTTP), and IAM tokens always (a token never goes
// to the browser).
export const cli = {
  tunnel: (
    profile: string,
    db: string,
    instance?: string,
    port?: number,
    runAs?: string
  ) =>
    [
      "fbx aws db tunnel",
      instance ? `-via ${instance}` : "",
      port ? `-port ${port}` : "",
      runAs && runAs !== profile ? `-aws-profile ${runAs}` : "",
      profile,
      db,
    ]
      .filter(Boolean)
      .join(" "),
  token: tokenCommand,
}

export function dbHealth(status: string): HealthState {
  switch (status) {
    case "available":
      return "up"
    case "stopped":
    case "stopping":
    case "failed":
    case "deleting":
    case "inaccessible-encryption-credentials":
    case "incompatible-network":
    case "incompatible-parameters":
    case "incompatible-restore":
    case "storage-full":
      return "down"
    default:
      return "slow"
  }
}

export const forwardLabel: Record<ForwardState, string> = {
  off: "Off",
  starting: "Starting",
  connected: "Connected",
  retrying: "Retrying",
  "port-in-use": "Port in use",
  "waiting-for-you": "Waiting for you",
  "needs-aws-sign-in": "Sign in to AWS",
  "not-allowed": "Not allowed by AWS",
  "needs-tool": "Plugin not installed",
  "not-running": "Daemon not running",
}

export const forwardHealth: Record<ForwardState, HealthState> = {
  off: "unknown",
  starting: "slow",
  connected: "up",
  retrying: "slow",
  "port-in-use": "down",
  "waiting-for-you": "slow",
  "needs-aws-sign-in": "down",
  "not-allowed": "down",
  "needs-tool": "down",
  "not-running": "unknown",
}

// forwardStateLabel is a forward's state in words: a kubectl
// port-forward's missing program is kubectl, not the plugin.
export function forwardStateLabel(f: Pick<Forward, "state" | "via" | "needsTool">): string {
  if (f.state === "needs-tool" && f.via === "kubectl")
    return `${f.needsTool || "kubectl"} not installed`
  return forwardLabel[f.state] ?? f.state
}

// TunnelBadge is a tunnel's state in plain sight (not in a tooltip).
export function TunnelBadge({ f }: { f: Forward }) {
  const health = forwardHealth[f.state] ?? "unknown"
  return (
    <Badge
      variant={health === "down" ? "destructive" : "outline"}
      className="gap-1.5"
    >
      <HealthDot state={health} />
      {forwardStateLabel(f)}
      {f.retries > 0 && (f.state === "retrying" || f.state === "port-in-use")
        ? ` (${f.retries})`
        : ""}
    </Badge>
  )
}

// tunnelReason is why a tunnel is not up, for a short visible line (the
// full text is on the database's page): its last error, or its warning.
// Nothing while it is connected or off.
export function tunnelReason(f: Forward): string | undefined {
  if (f.state === "connected" || f.state === "off" || !f.enabled)
    return undefined
  const tool = toolInstall(f)
  if (tool) return `${tool.tool} is not installed`
  if (f.lastError) return sentence(shortReason(f.lastError))
  if (f.state === "waiting-for-you")
    return "ssh asked a question: answer it with fbx prompts"
  return f.warning ? sentence(f.warning) : undefined
}

// shortReason keeps what says most in a short line: no "exit status N:",
// and aws's "An error occurred (X) when calling the Y operation:" as "X:".
export function shortReason(s: string) {
  return s
    .replace(/^(needs AWS sign-in: )?exit status \d+: /, "$1")
    .replace(
      /An error occurred \((\w+)\) when calling the \w+ operation: /,
      "$1: "
    )
}

// useTunnelToasts toasts how a tunnel the user just opened, switched on
// or moved to another profile turned out, once the forwards list says.
function useTunnelToasts(forwards?: Forward[]) {
  React.useEffect(() => {
    if (!forwards) return
    for (const t of tunnelWatch.settle(forwards)) {
      toast[t.kind](t.title, {
        id: `tunnel-${t.id}`,
        description: t.description,
      })
    }
  }, [forwards])
}

// expectTunnel asks for that toast (and the forwards list at once).
export function expectTunnel(f: Pick<Forward, "id" | "bindPort">) {
  tunnelWatch.expect(f.id, `localhost:${f.bindPort}`)
}

// tunnelFor is the saved SSM forward that reaches d: it may run as
// another profile than the one the databases are listed with. One run as
// profile comes first, then one that is on.
export function tunnelFor(
  forwards: Forward[] | undefined,
  profile: string,
  d: AWSDatabase
) {
  const all = (forwards ?? []).filter(
    (f) => f.via === "ssm" && f.targetHost === d.host && f.targetPort === d.port
  )
  return (
    all.find((f) => f.host === profile) ?? all.find((f) => f.enabled) ?? all[0]
  )
}

// tunnelByName is the tunnel kept for database id when AWS cannot list it
// (signed out, or gone): RDS endpoints start with the database's id
// ("orders-db.abc123…", "analytics.cluster-abc123…").
export function tunnelByName(
  forwards: Forward[] | undefined,
  profile: string,
  id: string
) {
  const all = (forwards ?? []).filter(
    (f) => f.via === "ssm" && !!f.targetHost?.startsWith(`${id}.`)
  )
  return (
    all.find((f) => f.host === profile) ?? all.find((f) => f.enabled) ?? all[0]
  )
}

// CopyButton copies with a toast (convention 8) and a tick.
export function CopyButton({
  text,
  label,
  what,
  icon,
}: {
  text: string
  label: string
  // what is copied, for the toast ("the endpoint")
  what: string
  // icon instead of the copy icon (until copied)
  icon?: React.ReactNode
}) {
  const [copied, setCopied] = React.useState(false)
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <Button
          variant="ghost"
          size="icon-xs"
          aria-label={label}
          onClick={async () => {
            const r = await copyText(text, what)
            if (!r.ok) return
            setCopied(true)
            window.setTimeout(() => setCopied(false), 1500)
          }}
        >
          {copied ? <CheckIcon /> : (icon ?? <CopyIcon />)}
        </Button>
      </TooltipTrigger>
      <TooltipContent>{label}</TooltipContent>
    </Tooltip>
  )
}

// NeedsToolAlert says that a tunnel cannot start because a program it
// needs (session-manager-plugin) is not installed: the command that
// installs it, to copy, and Try again (switching it on again makes the
// daemon look for the program again). Nothing in any other state.
export function NeedsToolAlert({
  f,
  busy,
  onRetry,
}: {
  f: Forward
  busy?: boolean
  onRetry: () => void
}) {
  const t = toolInstall(f)
  if (!t) return null
  return (
    <Alert variant="destructive">
      <AlertTriangleIcon />
      <AlertTitle>{t.tool} is not installed</AlertTitle>
      <AlertDescription>
        <p>
          {f.via === "kubectl"
            ? "Port-forwards run kubectl. ferrybox does not start this one or retry until it is there. Install it, then press Try again:"
            : "Tunnels through AWS Session Manager need it. ferrybox does not run aws or retry until it is there. Install it, then press Try again:"}
        </p>
        <div className="mt-1 flex items-center gap-1">
          <code className="rounded bg-muted px-1.5 py-0.5 font-mono text-xs text-foreground">
            {t.command}
          </code>
          <CopyButton
            text={t.command}
            label="Copy the install command"
            what="the install command"
          />
        </div>
        <Button
          size="sm"
          variant="outline"
          className="mt-2"
          disabled={busy}
          onClick={onRetry}
        >
          {busy ? (
            <Spinner data-icon="inline-start" />
          ) : (
            <RefreshCwIcon data-icon="inline-start" />
          )}
          Try again
        </Button>
      </AlertDescription>
    </Alert>
  )
}

function pickDefault(profiles: AWSProfile[]) {
  return (profiles.find((p) => p.default) ?? profiles[0])?.profile
}

export type Load = { data?: AWSDatabases; error?: unknown; loading: boolean }

// useAWSDatabases is what the Databases list and a database's page read
// from the query cache: the AWS profiles (shared with the shell), the
// profile in the address (?profile=, else the default), its databases
// and the saved forwards. Cached answers show at once; the daemon caches
// the list for a minute, so it is asked again at that pace.
export function useAWSDatabases() {
  const { status, forwards, profiles, profileName, profile } = useAWSProfile()
  const list = useQuery<AWSDatabases>(
    profileName ? awsDBKeys.list(profileName) : null,
    {
      pollMs: 60_000,
      fetcher: () => awsDB.list(profileName!),
      // Refresh asks AWS, not the daemon's one-minute cache.
      refresher: () => awsDB.list(profileName!, true),
    }
  )
  const dbs: Load = {
    data: list.data,
    error: list.error,
    loading: list.loading || list.fetching,
  }
  return { status, forwards, profiles, profileName, profile, dbs }
}

// useAWSProfile is the part of useAWSDatabases the Clusters screens share:
// the AWS profiles, the one in the address (?profile=, else the default),
// and the saved forwards, with the toasts of tunnels the user started.
export function useAWSProfile() {
  const status = useQuery<AWSStatus>(awsDBKeys.status, { pollMs: 15_000 })
  const forwards = useQuery<{ forwards: Forward[] }>(awsDBKeys.forwards, {
    pollMs: 5_000,
  })
  const profiles = React.useMemo(
    () => status.data?.profiles ?? [],
    [status.data]
  )
  const chosen = useSearchParam("profile")
  const profileName =
    chosen && profiles.some((p) => p.profile === chosen)
      ? chosen
      : pickDefault(profiles)
  const profile = profiles.find((p) => p.profile === profileName)
  useTunnelToasts(forwards.data?.forwards)
  return { status, forwards, profiles, profileName, profile }
}

// askAWSAgain refreshes a profile's list (skipping the daemon's cache) and
// the forwards, with a toast.
export function askAWSAgain(profile: string) {
  return runAction(
    () =>
      Promise.all([
        queryCache.refresh(awsDBKeys.list(profile)),
        queryCache.refresh(awsDBKeys.forwards),
      ]),
    {
      success: ([l]) => ({
        title: `Asked AWS about ${profile}`,
        description: plural((l as AWSDatabases).databases.length, "database"),
      }),
      error: `Could not list the databases of ${profile}`,
    }
  )
}

export function AWSDatabasesPage() {
  const { status, forwards, profiles, profileName, profile, dbs } =
    useAWSDatabases()

  const [signIn, setSignIn] = React.useState<string>()
  const [tunnel, setTunnel] = React.useState<AWSDatabase>()
  // runAs: change the profile an existing tunnel runs as (one AWS refused).
  const [runAs, setRunAs] = React.useState<{
    f: Forward
    db: AWSDatabase
  }>()
  const [cliHint, setCliHint] = React.useState<{
    title: string
    command: string
  }>()

  const forwardsMissing = routeMissing(forwards.error)
  const signedOut = !!profile?.needs_sign_in || signedOutError(dbs.error)

  const afterSignIn = () => {
    setSignIn(undefined)
    queryCache.invalidate([awsDBKeys.status, awsDBKeys.forwards])
    if (profileName)
      void queryCache.refresh(awsDBKeys.list(profileName)).catch(() => {})
  }

  // The browser never receives an IAM token: the CLI makes it and copies
  // it to the clipboard itself.
  const copyToken = (d: AWSDatabase) => {
    if (!profileName) return
    setCliHint({
      title: `IAM token for ${d.id}`,
      command: cli.token(profileName, d.id),
    })
  }

  if (status.loading) {
    return <Skeleton className="h-64 w-full" />
  }
  if (status.error && !status.data) {
    return (
      <Alert variant="destructive">
        <AlertTriangleIcon />
        <AlertTitle>Could not read the AWS profiles</AlertTitle>
        <AlertDescription>{errorText(status.error)}</AlertDescription>
      </Alert>
    )
  }
  if (profiles.length === 0 || !profileName) {
    return (
      <Empty className="flex-1">
        <EmptyHeader>
          <EmptyMedia variant="icon">
            <DatabaseIcon />
          </EmptyMedia>
          <EmptyTitle>No AWS profiles yet</EmptyTitle>
          <EmptyDescription>
            Add an SSO session and pick accounts and roles on the Sessions page;
            their databases show here.
          </EmptyDescription>
        </EmptyHeader>
        <EmptyContent>
          <Button variant="outline" asChild>
            <Link href="/aws/sessions">Open AWS Sessions</Link>
          </Button>
        </EmptyContent>
      </Empty>
    )
  }

  return (
    <div className="flex flex-col gap-6">
      <header className="flex flex-wrap items-end justify-between gap-4">
        <div className="flex flex-col gap-1">
          <h1 className="text-3xl font-semibold tracking-tight">Databases</h1>
          <p className="text-muted-foreground">
            RDS and Aurora databases, reached through an SSM tunnel; sign in
            with an IAM token, no password kept.
          </p>
        </div>
        <div className="flex items-center gap-2">
          <ProfilePicker
            profiles={profiles}
            value={profileName}
            // In the address, so a link (or Back) shows the same profile.
            onChange={(p) => setSearchParams({ profile: p })}
          />
          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                variant="outline"
                size="icon"
                aria-label="Ask AWS again"
                disabled={dbs.loading}
                onClick={() => askAWSAgain(profileName)}
              >
                {dbs.loading ? <Spinner /> : <RefreshCwIcon />}
              </Button>
            </TooltipTrigger>
            <TooltipContent>
              Ask AWS again (answers are kept for a minute)
            </TooltipContent>
          </Tooltip>
        </div>
      </header>

      {signedOut ? (
        <SignedOut
          profile={profileName}
          session={profile?.sso_session}
          // A 409 aws_signed_out only repeats the title; say other errors.
          detail={
            dbs.error && !signedOutError(dbs.error)
              ? errorText(dbs.error)
              : profile?.error && sentence(profile.error)
          }
          onSignIn={setSignIn}
        />
      ) : dbs.error && !dbs.data ? (
        <Alert variant="destructive">
          <AlertTriangleIcon />
          <AlertTitle>Could not list the databases of {profileName}</AlertTitle>
          <AlertDescription>{errorText(dbs.error)}</AlertDescription>
        </Alert>
      ) : (
        <>
          {forwardsMissing && (
            <Alert>
              <TerminalIcon />
              <AlertTitle>Tunnels are in the CLI on this daemon</AlertTitle>
              <AlertDescription>
                This daemon is older than the dashboard and does not offer its
                tunnel routes to it. Open tunnel shows the fbx command that does
                the same; update ferrybox to open tunnels here.
              </AlertDescription>
            </Alert>
          )}
          <DatabasesTable
            profile={profileName}
            load={dbs}
            forwards={forwards.data?.forwards}
            forwardsMissing={forwardsMissing}
            onTunnel={setTunnel}
            onRunAs={(f, db) => setRunAs({ f, db })}
            onCopyToken={copyToken}
            onSignIn={() =>
              profile?.sso_session && setSignIn(profile.sso_session)
            }
          />
        </>
      )}

      {signIn && (
        <AWSSignInDialog
          session={signIn}
          onClose={() => setSignIn(undefined)}
          onDone={afterSignIn}
        />
      )}
      {tunnel && (
        <OpenTunnelDialog
          profile={profileName}
          profiles={profiles}
          db={tunnel}
          taken={(forwards.data?.forwards ?? []).map((f) => f.bindPort)}
          onClose={() => setTunnel(undefined)}
          onOpened={() => setTunnel(undefined)}
        />
      )}
      {runAs && (
        <TunnelProfileDialog
          listing={profileName}
          profiles={profiles}
          db={runAs.db}
          f={runAs.f}
          onClose={() => setRunAs(undefined)}
          onDone={() => setRunAs(undefined)}
        />
      )}
      {cliHint && (
        <CLIHintDialog {...cliHint} onClose={() => setCliHint(undefined)} />
      )}
    </div>
  )
}

export function ProfilePicker({
  profiles,
  value,
  onChange,
}: {
  profiles: AWSProfile[]
  value: string
  onChange: (p: string) => void
}) {
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button variant="outline" className="max-w-64">
          <span className="truncate">{value}</span>
          <ChevronDownIcon data-icon="inline-end" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent
        align="end"
        className="max-h-80 w-auto max-w-80 min-w-(--radix-dropdown-menu-trigger-width) overflow-y-auto"
      >
        <DropdownMenuLabel>AWS profile</DropdownMenuLabel>
        <DropdownMenuSeparator />
        <DropdownMenuRadioGroup value={value} onValueChange={onChange}>
          {profiles.map((p) => (
            <DropdownMenuRadioItem key={p.profile} value={p.profile}>
              <HealthDot
                state={p.needs_sign_in ? "down" : p.healthy ? "up" : "unknown"}
              />
              <span className="truncate">{p.profile}</span>
              {p.default && (
                <span className="text-xs text-muted-foreground">default</span>
              )}
            </DropdownMenuRadioItem>
          ))}
        </DropdownMenuRadioGroup>
      </DropdownMenuContent>
    </DropdownMenu>
  )
}

export function SignedOut({
  profile,
  session,
  detail,
  what = "databases",
  onSignIn,
}: {
  profile: string
  session?: string
  detail?: string
  // what the profile lists ("databases", "clusters")
  what?: string
  onSignIn: (session: string) => void
}) {
  return (
    <Empty className="border">
      <EmptyHeader>
        <EmptyMedia variant="icon">
          <LogInIcon />
        </EmptyMedia>
        <EmptyTitle>The AWS sign-in for {profile} has ended</EmptyTitle>
        <EmptyDescription>
          {session
            ? `Sign in to ${session} again to list its ${what} and to start its ${what === "databases" ? "tunnels" : "port-forwards"}.`
            : "This profile is not an SSO profile: renew its credentials, then ask AWS again."}
          {detail && <span className="mt-1 block text-xs">{detail}</span>}
        </EmptyDescription>
      </EmptyHeader>
      {session && (
        <EmptyContent>
          <Button onClick={() => onSignIn(session)}>
            <LogInIcon data-icon="inline-start" />
            Sign in
          </Button>
        </EmptyContent>
      )}
    </Empty>
  )
}

type KindFilter = "all" | "instance" | "cluster"

function DatabasesTable({
  profile,
  load,
  forwards,
  forwardsMissing,
  onTunnel,
  onRunAs,
  onCopyToken,
  onSignIn,
}: {
  profile: string
  load: Load
  forwards?: Forward[]
  forwardsMissing: boolean
  onTunnel: (d: AWSDatabase) => void
  onRunAs: (f: Forward, d: AWSDatabase) => void
  onCopyToken: (d: AWSDatabase) => void
  onSignIn: () => void
}) {
  const [search, setSearch] = React.useState("")
  const [kind, setKind] = React.useState<KindFilter>("all")
  const all = React.useMemo(() => load.data?.databases ?? [], [load.data])
  const shown = React.useMemo(() => {
    const s = search.trim().toLowerCase()
    return all
      .filter((d) => kind === "all" || d.kind === kind)
      .filter(
        (d) =>
          !s ||
          [d.id, d.engine, d.host, d.db_name, d.cluster].some((v) =>
            v?.toLowerCase().includes(s)
          )
      )
      .sort((a, b) => a.id.localeCompare(b.id))
  }, [all, search, kind])

  // A table, no card around it (convention 7).
  return (
    <section className="flex flex-col gap-4" aria-label="RDS databases">
      <div className="flex flex-wrap items-center gap-2">
        <div className="relative min-w-40 flex-1">
          <SearchIcon className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" />
          <Input
            className="pl-8"
            placeholder="Search"
            aria-label="Search databases"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
          />
        </div>
        <ToggleGroup
          type="single"
          variant="outline"
          size="sm"
          value={kind}
          onValueChange={(v) => v && setKind(v as KindFilter)}
        >
          <ToggleGroupItem value="all">All</ToggleGroupItem>
          <ToggleGroupItem value="instance">Instances</ToggleGroupItem>
          <ToggleGroupItem value="cluster">Clusters</ToggleGroupItem>
        </ToggleGroup>
        <p className="w-full text-sm text-muted-foreground sm:ml-auto sm:w-auto">
          {load.data
            ? `${plural(all.length, "database")} in ${profile}${load.data.region ? ` (${load.data.region})` : ""}`
            : `Asking AWS about ${profile}…`}
        </p>
      </div>
      {!load.data ? (
        <div className="flex flex-col gap-2">
          <Skeleton className="h-8 w-full" />
          <Skeleton className="h-8 w-full" />
          <Skeleton className="h-8 w-full" />
        </div>
      ) : all.length === 0 ? (
        <Empty>
          <EmptyHeader>
            <EmptyMedia variant="icon">
              <DatabaseIcon />
            </EmptyMedia>
            <EmptyTitle>No databases in {profile}</EmptyTitle>
            <EmptyDescription>
              AWS lists no RDS instances or clusters for this profile in its
              region.
            </EmptyDescription>
          </EmptyHeader>
        </Empty>
      ) : (
        <div className="rounded-lg border">
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>Database</TableHead>
                <TableHead className="hidden 2xl:table-cell">Engine</TableHead>
                <TableHead className="hidden 2xl:table-cell">
                  Endpoint
                </TableHead>
                <TableHead className="hidden 2xl:table-cell">Status</TableHead>
                <TableHead className="hidden lg:table-cell">Tunnel</TableHead>
                <TableHead className="hidden text-right lg:table-cell">
                  IAM token
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {shown.length === 0 && (
                <TableRow>
                  <TableCell
                    colSpan={6}
                    className="text-center text-muted-foreground"
                  >
                    Nothing matches.
                  </TableCell>
                </TableRow>
              )}
              {shown.map((d) => (
                <DatabaseRow
                  key={`${d.kind}/${d.id}`}
                  profile={profile}
                  d={d}
                  forward={tunnelFor(forwards, profile, d)}
                  forwardsMissing={forwardsMissing}
                  onTunnel={() => onTunnel(d)}
                  onRunAs={(f) => onRunAs(f, d)}
                  onCopyToken={() => onCopyToken(d)}
                  onSignIn={onSignIn}
                />
              ))}
            </TableBody>
          </Table>
        </div>
      )}
    </section>
  )
}

function DatabaseRow({
  profile,
  d,
  forward,
  forwardsMissing,
  onTunnel,
  onRunAs,
  onCopyToken,
  onSignIn,
}: {
  profile: string
  d: AWSDatabase
  forward?: Forward
  forwardsMissing: boolean
  onTunnel: () => void
  onRunAs: (f: Forward) => void
  onCopyToken: () => void
  onSignIn: () => void
}) {
  const href = databasePath(profile, d)
  const endpoint = d.host ? `${d.host}:${d.port}` : ""
  // The tunnel and token actions sit in their own columns, and below lg
  // (a phone, or a tablet with the sidebar open) under the database's name.
  const tunnel = (
    <>
      {forward ? (
        <TunnelCell
          f={forward}
          href={href}
          listing={profile}
          connectURL={connectInfo(d, forward.bindPort)?.url}
          onSignIn={onSignIn}
          onRunAs={() => onRunAs(forward)}
        />
      ) : (
        <Tooltip>
          <TooltipTrigger asChild>
            <span tabIndex={!d.host ? 0 : undefined}>
              <Button
                size="sm"
                variant="outline"
                disabled={!d.host}
                onClick={onTunnel}
              >
                {forwardsMissing ? (
                  <TerminalIcon data-icon="inline-start" />
                ) : (
                  <CableIcon data-icon="inline-start" />
                )}
                Open tunnel
              </Button>
            </span>
          </TooltipTrigger>
          <TooltipContent>
            {!d.host
              ? `No endpoint yet (status ${d.status})`
              : `Forward a local port to ${d.id} through an SSM-managed instance in ${profile}`}
          </TooltipContent>
        </Tooltip>
      )}
    </>
  )
  // DocumentDB and Neptune sign in with their password: no token button.
  const token = !d.iam_token ? (
    <Tooltip>
      <TooltipTrigger asChild>
        <span tabIndex={0} className="text-xs text-muted-foreground">
          Password only
        </span>
      </TooltipTrigger>
      <TooltipContent className="max-w-64">
        {`${d.engine} has no IAM tokens: sign in with the database's own password. The tunnel works as for any database.`}
      </TooltipContent>
    </Tooltip>
  ) : (
    <Tooltip>
      <TooltipTrigger asChild>
        <span tabIndex={!d.host ? 0 : undefined}>
          <Button
            size="sm"
            variant="ghost"
            disabled={!d.host}
            onClick={onCopyToken}
          >
            <KeyRoundIcon data-icon="inline-start" />
            IAM token
            {!d.iam_auth && <AlertTriangleIcon className="text-status-slow" />}
          </Button>
        </span>
      </TooltipTrigger>
      <TooltipContent className="max-w-64">
        {d.iam_auth
          ? `A 15-minute password for ${d.master_user ?? "the master user"}: fbx copies it to the clipboard and never keeps it`
          : `IAM database authentication is off for ${d.id}: the database will refuse the token until it is turned on`}
      </TooltipContent>
    </Tooltip>
  )
  // The whole row opens the database's page (convention 2); the name is
  // a real link for the keyboard and middle-click.
  return (
    <TableRow {...rowLink(href)}>
      <TableCell>
        <div className="flex items-center gap-2">
          <Link
            href={href}
            className="font-medium underline-offset-4 hover:underline"
          >
            {d.id}
          </Link>
          <Badge variant="outline">
            {d.kind === "cluster" ? "cluster" : "instance"}
          </Badge>
          {d.public && (
            <Tooltip>
              <TooltipTrigger asChild>
                <Badge variant="secondary">public</Badge>
              </TooltipTrigger>
              <TooltipContent>
                Publicly accessible: reachable without a tunnel too
              </TooltipContent>
            </Tooltip>
          )}
        </div>
        {(d.cluster || d.db_name) && (
          <div className="text-xs text-muted-foreground">
            {d.cluster ? `in cluster ${d.cluster}` : `database ${d.db_name}`}
          </div>
        )}
        {/* Below 2xl the engine, status and endpoint columns are hidden (the
            tunnel and token actions must fit): the same facts go here. */}
        <div className="flex items-center gap-1.5 text-xs text-muted-foreground 2xl:hidden">
          <HealthDot state={dbHealth(d.status)} />
          {d.status} · {d.engine}
        </div>
        {endpoint && (
          <div className="flex max-w-[70vw] items-center gap-1 sm:max-w-64 2xl:hidden">
            <span
              className="truncate font-mono text-xs text-muted-foreground"
              title={endpoint}
            >
              {endpoint}
            </span>
            <CopyButton
              text={endpoint}
              label="Copy the endpoint"
              what="the endpoint"
            />
          </div>
        )}
        <div className="mt-2 flex flex-wrap items-center justify-between gap-2 lg:hidden">
          {tunnel}
          {token}
        </div>
      </TableCell>
      <TableCell className="hidden 2xl:table-cell">
        {d.engine}
        {d.engine_version && (
          <span className="text-muted-foreground"> {d.engine_version}</span>
        )}
      </TableCell>
      <TableCell className="hidden max-w-80 2xl:table-cell">
        {endpoint ? (
          <div className="flex items-center gap-1">
            <span className="truncate font-mono text-xs" title={endpoint}>
              {endpoint}
            </span>
            <CopyButton
              text={endpoint}
              label="Copy the endpoint"
              what="the endpoint"
            />
          </div>
        ) : (
          <span className="text-muted-foreground">none yet</span>
        )}
        {d.reader && (
          <div
            className="truncate font-mono text-xs text-muted-foreground"
            title={d.reader}
          >
            reader {d.reader}
          </div>
        )}
      </TableCell>
      <TableCell className="hidden 2xl:table-cell">
        <div className="flex items-center gap-2">
          <HealthDot state={dbHealth(d.status)} />
          {d.status}
        </div>
      </TableCell>
      <TableCell className="hidden lg:table-cell">{tunnel}</TableCell>
      <TableCell className="hidden text-right lg:table-cell">{token}</TableCell>
    </TableRow>
  )
}

// useTunnelControls switches a tunnel on and off and removes it (with the
// daemon's confirm token), with toasts; dialog is the remove confirmation
// to render.
export function useTunnelControls(f: Forward, onRemoved?: () => void) {
  const [busy, setBusy] = React.useState(false)
  const [confirm, setConfirm] = React.useState<RemoveForwardConfirm>()
  const local = `localhost:${f.bindPort}`
  // "Tunnel on localhost:15432", "Port-forward on localhost:8080"
  const noun = forwardNoun(f)
  const Noun = noun[0].toUpperCase() + noun.slice(1)
  // askRemove gets the daemon's confirm token; the dialog sends it back.
  // (An older daemon removes it at once.)
  const askRemove = async () => {
    setBusy(true)
    const r = await runAction(() => awsDB.removeForward(f.id), {
      // Only an older daemon removes it at once; otherwise a confirm opens.
      success: (r) => ("done" in r ? `${Noun} on ${local} removed` : undefined),
      error: `Could not remove the ${noun}`,
      invalidate: awsDBKeys.forwards,
    })
    setBusy(false)
    if (r.ok && "confirm" in r.value) setConfirm(r.value.confirm)
    else if (r.ok) onRemoved?.()
  }
  const remove = async (token: string) => {
    const r = await runAction(() => awsDB.confirmRemoveForward(f.id, token), {
      success: `${Noun} on ${local} removed`,
      error: `Could not remove the ${noun}`,
      invalidate: awsDBKeys.forwards,
    })
    tunnelWatch.forget(f.id)
    if (r.ok) onRemoved?.()
  }
  const flip = async (on: boolean) => {
    setBusy(true)
    const r = await runAction(() => awsDB.switchForward(f.id, on), {
      success: on
        ? {
            title: `Switching the ${noun} on ${local} on`,
            description: "It says here when it is connected.",
          }
        : `${Noun} on ${local} switched off`,
      error: `Could not switch the ${noun} ${on ? "on" : "off"}`,
      invalidate: [awsDBKeys.forwards, awsDBKeys.history(f.id)],
    })
    if (r.ok && on) expectTunnel(f)
    if (!on) tunnelWatch.forget(f.id)
    setBusy(false)
  }
  const dialog = (
    <RemoveTunnelDialog
      confirm={confirm}
      local={local}
      onRemove={remove}
      onClose={() => setConfirm(undefined)}
    />
  )
  return { busy, local, flip, askRemove, dialog }
}

export function TunnelCell({
  f,
  href,
  listing,
  connectURL,
  onSignIn,
  onRunAs,
}: {
  f: Forward
  // href is the database's page, where the full reason and the log are.
  href: string
  listing: string
  // connectURL is the database's connection URL through this tunnel
  // (T-79), copied from here; the page has the rest (Docker, commands).
  connectURL?: string
  onSignIn: () => void
  onRunAs: () => void
}) {
  const { busy, local, flip, askRemove, dialog } = useTunnelControls(f)
  const reason = tunnelReason(f)
  const tool = toolInstall(f)
  return (
    <div className="flex flex-wrap items-start gap-x-3 gap-y-2">
      <Tooltip>
        <TooltipTrigger asChild>
          <span className="pt-0.5">
            <Switch
              checked={f.enabled}
              disabled={busy || (f.profileMissing && !f.enabled)}
              onCheckedChange={flip}
              aria-label={`Tunnel to ${local} ${f.enabled ? "on" : "off"}`}
            />
          </span>
        </TooltipTrigger>
        <TooltipContent>
          {f.enabled ? "Switch the tunnel off" : "Switch the tunnel on"}
        </TooltipContent>
      </Tooltip>
      <div className="flex min-w-0 flex-col gap-1">
        <div className="flex items-center gap-1">
          <span className="font-mono text-xs">{local}</span>
          <CopyButton
            text={local}
            label="Copy the local address"
            what="the local address"
          />
          {connectURL && (
            <CopyButton
              text={connectURL}
              label="Copy the connection URL"
              what="the connection URL"
              icon={<LinkIcon />}
            />
          )}
        </div>
        <div className="flex flex-wrap items-center gap-1.5 text-xs text-muted-foreground">
          <TunnelBadge f={f} />
          {f.profileMissing ? (
            <span className="text-destructive">needs a profile ({f.host} is gone)</span>
          ) : (
            f.host !== listing && <span>as {f.host}</span>
          )}
        </div>
        {reason && (
          // The reason in plain sight, cut to one line; the database's
          // page has all of it, with the tunnel's log.
          <Link
            href={href}
            className={`block max-w-56 truncate text-xs underline-offset-4 hover:underline sm:max-w-44 2xl:max-w-72 ${f.lastError ? "text-destructive" : "text-muted-foreground"}`}
          >
            {reason}
          </Link>
        )}
        {tool && (
          // The command to copy, in plain sight.
          <div className="flex items-center gap-1">
            <code className="block max-w-56 truncate font-mono text-xs sm:max-w-44 2xl:max-w-72">
              {tool.command}
            </code>
            <CopyButton
              text={tool.command}
              label="Copy the install command"
              what="the install command"
            />
          </div>
        )}
      </div>
      {f.state === "needs-aws-sign-in" && (
        <Button size="xs" variant="outline" onClick={onSignIn}>
          <LogInIcon data-icon="inline-start" />
          Sign in
        </Button>
      )}
      {tool && (
        <Tooltip>
          <TooltipTrigger asChild>
            <Button
              size="xs"
              variant="outline"
              disabled={busy}
              onClick={() => flip(true)}
            >
              <RefreshCwIcon data-icon="inline-start" />
              Try again
            </Button>
          </TooltipTrigger>
          <TooltipContent className="max-w-72">
            Once {tool.tool} is installed: ferrybox looks for it again
          </TooltipContent>
        </Tooltip>
      )}
      {f.profileMissing && (
        <Tooltip>
          <TooltipTrigger asChild>
            <Button size="xs" variant="outline" onClick={onRunAs}>
              <UserRoundCogIcon data-icon="inline-start" />
              Pick a profile
            </Button>
          </TooltipTrigger>
          <TooltipContent className="max-w-72">
            Profile {f.host} is gone from ~/.aws/config: pick another for the tunnel to run as
          </TooltipContent>
        </Tooltip>
      )}
      {f.state === "not-allowed" && !f.profileMissing && (
        <Tooltip>
          <TooltipTrigger asChild>
            <Button size="xs" variant="outline" onClick={onRunAs}>
              <UserRoundCogIcon data-icon="inline-start" />
              Change profile
            </Button>
          </TooltipTrigger>
          <TooltipContent className="max-w-72">
            AWS refused {f.host}: run the tunnel as a profile whose role may
            start Session Manager sessions
          </TooltipContent>
        </Tooltip>
      )}
      <Tooltip>
        <TooltipTrigger asChild>
          <Button
            size="icon-xs"
            variant="ghost"
            aria-label={`Remove the tunnel on ${local}`}
            disabled={busy}
            onClick={askRemove}
          >
            <Trash2Icon />
          </Button>
        </TooltipTrigger>
        <TooltipContent>Remove the tunnel</TooltipContent>
      </Tooltip>
      {dialog}
    </div>
  )
}

// RemoveTunnelDialog asks before a tunnel goes; yes sends the daemon's
// one-use token back (it is good for 2 minutes and for this tunnel only).
function RemoveTunnelDialog({
  confirm,
  local,
  onRemove,
  onClose,
}: {
  confirm?: RemoveForwardConfirm
  local: string
  onRemove: (token: string) => Promise<void>
  onClose: () => void
}) {
  const [busy, setBusy] = React.useState(false)
  const f = confirm?.forward
  const kubectl = f?.via === "kubectl"
  return (
    <AlertDialog
      open={!!confirm}
      onOpenChange={(o) => !o && !busy && onClose()}
    >
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>
            Remove the {kubectl ? "port-forward" : "tunnel"} on {local}?
          </AlertDialogTitle>
          <AlertDialogDescription>
            {kubectl ? (
              <>
                ferrybox stops it and forgets it: clients of {local} lose their
                connection to {f.resource ?? "the cluster"}
                {f.targetPort ? `:${f.targetPort}` : ""}
                {f.namespace ? ` in ${f.namespace}` : ""}. You can open a new
                one from the cluster's page.
              </>
            ) : (
              <>
                ferrybox stops it and forgets it: clients of {local} lose their
                connection to {f?.targetHost ?? "the database"}
                {f?.targetPort ? `:${f.targetPort}` : ""}
                {f?.instance ? ` through ${f.instance}` : ""}. You can open a new
                one from this row.
              </>
            )}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel disabled={busy}>Cancel</AlertDialogCancel>
          <AlertDialogAction
            variant="destructive"
            disabled={busy}
            onClick={(e) => {
              e.preventDefault()
              if (!confirm) return
              setBusy(true)
              onRemove(confirm.confirm).finally(() => {
                setBusy(false)
                onClose()
              })
            }}
          >
            {busy && <Spinner data-icon="inline-start" />}
            Remove
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}

// freePort suggests a local port: the database's own, unless a saved
// forward uses it.
function freePort(port: number, taken: number[]) {
  let p = port
  while (taken.includes(p) && p < 65535) p = p < 10000 ? p + 10000 : p + 1
  return p
}

export function OpenTunnelDialog({
  profile,
  profiles,
  db,
  taken,
  onClose,
  onOpened,
}: {
  profile: string
  profiles: AWSProfile[]
  db: AWSDatabase
  taken: number[]
  onClose: () => void
  onOpened: () => void
}) {
  // The profile the tunnel runs as: the listing profile unless another
  // was used for this database before.
  const [runAs, setRunAs] = React.useState(() => {
    const last = rememberedTunnelProfile(profile, db.id)
    return last && profiles.some((p) => p.profile === last) ? last : profile
  })
  const [instances, setInstances] = React.useState<AWSInstance[]>()
  const [region, setRegion] = React.useState<string>()
  const [loadError, setLoadError] = React.useState<unknown>()
  const [picked, setPicked] = React.useState<string>()
  const [port, setPort] = React.useState(() =>
    String(freePort(db.port ?? 0, taken))
  )
  const [saving, setSaving] = React.useState(false)
  const [error, setError] = React.useState<string>()
  // command replaces the form when the daemon has no forwards routes on
  // HTTP; fallback is offered under an error.
  const [command, setCommand] = React.useState<string>()
  const [fallback, setFallback] = React.useState<string>()

  React.useEffect(() => {
    let stop = false
    awsDB.tunnels(profile, db.id).then(
      (r) => {
        if (stop) return
        setInstances(r.instances)
        setRegion(r.region)
        setPicked((p) => p ?? r.instances[0]?.id)
      },
      (e: unknown) => !stop && setLoadError(e)
    )
    return () => {
      stop = true
    }
  }, [profile, db.id])

  const portNum = Number(port)
  const portOK = Number.isInteger(portNum) && portNum >= 1 && portNum <= 65535
  const portTaken = portOK && taken.includes(portNum)

  const open = async () => {
    if (!picked || !portOK || !db.host || !db.port) return
    setSaving(true)
    setError(undefined)
    setFallback(undefined)
    const r = await runAction(
      () =>
        awsDB.openTunnel(
          runAs,
          picked,
          `${portNum}:${db.host}:${db.port}`,
          region
        ),
      {
        success: {
          title: `Tunnel to ${db.id} saved: starting`,
          description: `localhost:${portNum} through ${picked}, as ${runAs}. It says here when it is connected.`,
        },
        error: `Could not open the tunnel to ${db.id}`,
        invalidate: awsDBKeys.forwards,
      }
    )
    setSaving(false)
    if (r.ok) {
      rememberTunnelProfile(profile, db.id, runAs)
      if (r.value.forward.enabled) expectTunnel(r.value.forward)
      if (r.value.warning) toast.warning(sentence(r.value.warning))
      onOpened()
      return
    }
    const command = cli.tunnel(profile, db.id, picked, portNum, runAs)
    if (routeMissing(r.error)) setCommand(command)
    else {
      setError(errorText(r.error))
      setFallback(command)
    }
  }

  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>Open a tunnel to {db.id}</DialogTitle>
          <DialogDescription>
            AWS Session Manager forwards a port on this Mac to {db.host}:
            {db.port} through an instance with the SSM agent: no bastion, no
            open port. ferrybox keeps it running and reconnects it.
          </DialogDescription>
        </DialogHeader>

        {command ? (
          <CLIHint command={command} />
        ) : (
          <div className="flex flex-col gap-4">
            <div className="flex flex-col gap-2">
              <Label>Instance to go through</Label>
              {loadError ? (
                <Alert variant="destructive">
                  <AlertTriangleIcon />
                  <AlertTitle>Could not list the instances</AlertTitle>
                  <AlertDescription>{errorText(loadError)}</AlertDescription>
                </Alert>
              ) : !instances ? (
                <div className="flex items-center gap-2 text-sm text-muted-foreground">
                  <Spinner /> Asking AWS for instances with an online SSM agent…
                </div>
              ) : instances.length === 0 ? (
                <Alert>
                  <AlertTriangleIcon />
                  <AlertTitle>No SSM-managed instance in {profile}</AlertTitle>
                  <AlertDescription>
                    Start an EC2 instance with the SSM agent and an instance
                    profile allowing Session Manager, in the database's VPC
                    {db.vpc ? ` (${db.vpc})` : ""}.
                  </AlertDescription>
                </Alert>
              ) : (
                <div
                  role="radiogroup"
                  className="flex max-h-56 flex-col gap-1 overflow-y-auto rounded-md border p-1"
                >
                  {instances.map((i) => (
                    <button
                      key={i.id}
                      type="button"
                      role="radio"
                      aria-checked={picked === i.id}
                      onClick={() => setPicked(i.id)}
                      className="flex items-center gap-3 rounded-sm px-2 py-1.5 text-left text-sm hover:bg-muted aria-checked:bg-muted"
                    >
                      <span
                        aria-hidden="true"
                        className="flex size-4 shrink-0 items-center justify-center rounded-full border"
                      >
                        {picked === i.id && (
                          <span className="size-2 rounded-full bg-primary" />
                        )}
                      </span>
                      <span className="flex min-w-0 flex-1 flex-col">
                        <span className="truncate font-medium">
                          {i.name || i.id}
                        </span>
                        <span className="truncate text-xs text-muted-foreground">
                          {[i.name ? i.id : "", i.private_ip, i.platform]
                            .filter(Boolean)
                            .join(" · ")}
                        </span>
                      </span>
                      {i.same_vpc ? (
                        <Badge variant="secondary">same VPC</Badge>
                      ) : (
                        <Tooltip>
                          <TooltipTrigger asChild>
                            <Badge variant="outline">other VPC</Badge>
                          </TooltipTrigger>
                          <TooltipContent>
                            It reaches the database only if the VPCs are peered
                            and the security groups allow it
                          </TooltipContent>
                        </Tooltip>
                      )}
                    </button>
                  ))}
                </div>
              )}
            </div>
            <TunnelProfileField
              id="tunnel-profile"
              listing={profile}
              profiles={profiles}
              value={runAs}
              onChange={setRunAs}
            />
            <div className="flex flex-col gap-2">
              <Label htmlFor="tunnel-port">Local port</Label>
              <Input
                id="tunnel-port"
                inputMode="numeric"
                className="w-32"
                value={port}
                aria-invalid={!portOK || portTaken}
                onChange={(e) => setPort(e.target.value.replace(/\D/g, ""))}
              />
              <p className="text-xs text-muted-foreground">
                {!portOK
                  ? "A port from 1 to 65535."
                  : portTaken
                    ? `Another saved forward uses ${portNum}.`
                    : `Clients connect to localhost:${portNum}.`}
              </p>
            </div>
            {error && (
              <Alert variant="destructive">
                <AlertTriangleIcon />
                <AlertTitle>Could not save the tunnel</AlertTitle>
                <AlertDescription>{error}</AlertDescription>
              </Alert>
            )}
            {fallback && (
              <CLIHint command={fallback} note="Or open it from a terminal:" />
            )}
          </div>
        )}

        <DialogFooter>
          <Button variant="outline" onClick={onClose}>
            {command ? "Close" : "Cancel"}
          </Button>
          {!command && (
            <Button
              disabled={!picked || !portOK || portTaken || saving}
              onClick={open}
            >
              {saving ? (
                <Spinner data-icon="inline-start" />
              ) : (
                <CableIcon data-icon="inline-start" />
              )}
              Open tunnel
            </Button>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

// profileDetail is a profile's role and account, as the picker shows them.
function profileDetail(p: AWSProfile) {
  return [p.role, p.account].filter(Boolean).join(" · ")
}

function ProfileOption({ p, note }: { p: AWSProfile; note?: string }) {
  return (
    <SelectItem value={p.profile}>
      <HealthDot
        state={p.needs_sign_in ? "down" : p.healthy ? "up" : "unknown"}
      />
      <span className="truncate">{p.profile}</span>
      {(note || profileDetail(p)) && (
        <span className="truncate text-xs text-muted-foreground">
          {note ?? profileDetail(p)}
        </span>
      )}
    </SelectItem>
  )
}

// TunnelProfileField picks the profile a tunnel runs as: the listing
// profile, the other SSO profiles in its account, then the rest.
function TunnelProfileField({
  id,
  listing,
  profiles,
  value,
  onChange,
  refused,
}: {
  id: string
  listing: string
  profiles: AWSProfile[]
  value: string
  onChange: (p: string) => void
  // refused: the profile AWS refused for this tunnel, marked as such.
  refused?: string
}) {
  const groups = React.useMemo(
    () => tunnelProfiles(profiles, listing),
    [profiles, listing]
  )
  const chosen = profiles.find((p) => p.profile === value)
  const note = (p: AWSProfile) =>
    p.profile === refused
      ? "refused by AWS"
      : p.profile === listing
        ? `listing profile${p.role ? ` · ${p.role}` : ""}`
        : undefined
  return (
    <div className="flex flex-col gap-2">
      <Label htmlFor={id}>Run the tunnel as</Label>
      <Select value={value} onValueChange={onChange}>
        <SelectTrigger id={id} className="w-full max-w-sm">
          <SelectValue />
        </SelectTrigger>
        <SelectContent position="popper" className="max-h-72">
          {groups.listing && (
            <SelectGroup>
              <ProfileOption p={groups.listing} note={note(groups.listing)} />
            </SelectGroup>
          )}
          {groups.sameAccount.length > 0 && (
            <>
              <SelectSeparator />
              <SelectGroup>
                <SelectLabel>
                  Same account
                  {groups.listing?.account
                    ? ` (${groups.listing.account})`
                    : ""}
                </SelectLabel>
                {groups.sameAccount.map((p) => (
                  <ProfileOption key={p.profile} p={p} note={note(p)} />
                ))}
              </SelectGroup>
            </>
          )}
          {groups.others.length > 0 && (
            <>
              <SelectSeparator />
              <SelectGroup>
                <SelectLabel>Other profiles</SelectLabel>
                {groups.others.map((p) => (
                  <ProfileOption key={p.profile} p={p} note={note(p)} />
                ))}
              </SelectGroup>
            </>
          )}
        </SelectContent>
      </Select>
      <p className="text-xs text-muted-foreground">
        {value === refused
          ? `AWS refused ${value} for this tunnel: pick another profile, or try again once its role allows it.`
          : readOnlyRole(chosen?.role)
            ? `${chosen?.role} looks read-only: AWS usually refuses Session Manager to such roles.`
            : "Its role needs ssm:StartSession on the instance and on the AWS-StartPortForwardingSessionToRemoteHost document."}
      </p>
    </div>
  )
}

// TunnelProfileDialog runs an existing tunnel as another profile, e.g.
// after AWS refused the one it had; the same profile means try again.
export function TunnelProfileDialog({
  listing,
  profiles,
  db,
  f,
  onClose,
  onDone,
}: {
  listing: string
  profiles: AWSProfile[]
  // Only its id is used: a database AWS no longer lists still has one.
  db: Pick<AWSDatabase, "id">
  f: Forward
  onClose: () => void
  onDone: () => void
}) {
  const refused = f.state === "not-allowed" ? f.host : undefined
  const [value, setValue] = React.useState(() => {
    const last = rememberedTunnelProfile(listing, db.id)
    if (last && last !== f.host && profiles.some((p) => p.profile === last))
      return last
    const g = tunnelProfiles(profiles, listing)
    const next = [g.listing, ...g.sameAccount, ...g.others].find(
      (p) => p && p.profile !== f.host && !readOnlyRole(p.role)
    )
    return next?.profile ?? f.host
  })
  const [busy, setBusy] = React.useState(false)
  const [error, setError] = React.useState<string>()
  const local = `localhost:${f.bindPort}`
  const same = value === f.host
  const save = async () => {
    setBusy(true)
    setError(undefined)
    const r = await runAction(
      () =>
        same
          ? awsDB.switchForward(f.id, true)
          : awsDB.setForwardProfile(f.id, value),
      {
        success: same
          ? `Trying the tunnel on ${local} again`
          : `Tunnel on ${local} now runs as ${value}`,
        error: "Could not change the tunnel",
        invalidate: [awsDBKeys.forwards, awsDBKeys.history(f.id)],
      }
    )
    setBusy(false)
    if (r.ok && r.value.enabled) expectTunnel(r.value)
    if (r.ok) {
      rememberTunnelProfile(listing, db.id, value)
      onDone()
    } else setError(errorText(r.error))
  }
  return (
    <Dialog open onOpenChange={(o) => !o && !busy && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>
            Run the tunnel to {db.id} as another profile
          </DialogTitle>
          <DialogDescription>
            The tunnel on {local} goes through {f.instance}. It runs as {f.host}{" "}
            now.
          </DialogDescription>
        </DialogHeader>
        <div className="flex flex-col gap-4">
          {refused && f.lastError && (
            <Alert variant="destructive">
              <ShieldXIcon />
              <AlertTitle>Not allowed by AWS</AlertTitle>
              <AlertDescription>{sentence(f.lastError)}</AlertDescription>
            </Alert>
          )}
          <TunnelProfileField
            id="run-as-profile"
            listing={listing}
            profiles={profiles}
            value={value}
            onChange={setValue}
            refused={refused}
          />
          {error && (
            <Alert variant="destructive">
              <AlertTriangleIcon />
              <AlertTitle>Could not change the tunnel</AlertTitle>
              <AlertDescription>{error}</AlertDescription>
            </Alert>
          )}
        </div>
        <DialogFooter>
          <Button variant="outline" disabled={busy} onClick={onClose}>
            Cancel
          </Button>
          <Button disabled={busy} onClick={save}>
            {busy ? (
              <Spinner data-icon="inline-start" />
            ) : (
              <UserRoundCogIcon data-icon="inline-start" />
            )}
            {same ? "Try again" : `Run as ${value}`}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

function CLIHint({
  command,
  note = "This daemon does not let the dashboard do this yet. Run it in a terminal instead:",
}: {
  command: string
  note?: string
}) {
  return (
    <div className="flex flex-col gap-2">
      {note && <p className="text-sm text-muted-foreground">{note}</p>}
      <div className="flex items-center gap-2 rounded-md border bg-muted/50 p-2">
        <code className="flex-1 font-mono text-xs break-all">{command}</code>
        <CopyButton
          text={command}
          label="Copy the command"
          what="the command"
        />
      </div>
    </div>
  )
}

function CLIHintDialog({
  title,
  command,
  onClose,
}: {
  title: string
  command: string
  onClose: () => void
}) {
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{title}</DialogTitle>
          <DialogDescription>
            The dashboard never receives IAM tokens. Run this in a terminal: it
            copies a 15-minute token to the clipboard, and ferrybox does not
            keep it.
          </DialogDescription>
        </DialogHeader>
        <CLIHint command={command} note="" />
        <DialogFooter>
          <Button variant="outline" onClick={onClose}>
            Close
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
