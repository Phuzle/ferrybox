import * as React from "react"
import { AlertTriangleIcon, CableIcon, CheckIcon, ChevronDownIcon, CopyIcon, EllipsisIcon, KeyRoundIcon, LinkIcon, LogInIcon, RefreshCwIcon, SearchIcon, ShieldXIcon, TerminalIcon, Trash2Icon, UserRoundCogIcon } from "lucide-react"
import { toast } from "sonner"

import { AWSSignInDialog } from "@/components/aws-sign-in"
import { CheckAgain } from "@/components/check-again"
import { HealthDot } from "@/components/health-dot"
import { EmptyPage, Learn, LearnMore } from "@/components/learn"
import { Failed, Nothing, PageHeader, Reading } from "@/components/page"
import { State, Why, healthTone } from "@/components/state"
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
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuLabel, DropdownMenuRadioGroup, DropdownMenuRadioItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu"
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
import { connectInfo, tokenCommand, tokenWarning } from "@/lib/db-connect"
import { plural, sentence } from "@/lib/format"
import { tunnelTone } from "@/lib/overview"
import { programLine, shellLine } from "@/lib/program"
import { queryCache } from "@/lib/query"
import { Link, rowLink, setSearchParams, useSearchParam } from "@/lib/router"
import { byTone } from "@/lib/tone"
import { tunnelWatch } from "@/lib/tunnel-watch"
import { useQuery } from "@/lib/use-query"

export function errorText(e: unknown) {
  return sentence(e instanceof Error ? e.message : String(e))
}

// signedOutError: the AWS sign-in is gone (409 aws_signed_out).
const signedOutError = awsSignedOut

// The ferrybox commands that do what the dashboard cannot: a tunnel when the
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
    programLine(
      shellLine([
        "aws",
        "db",
        "tunnel",
        ...(instance ? ["-via", instance] : []),
        ...(port ? ["-port", String(port)] : []),
        ...(runAs && runAs !== profile ? ["-aws-profile", runAs] : []),
        profile,
        db,
      ])
    ),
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
  return <State tone={tunnelTone(f)}>{forwardStateLabel(f)}</State>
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
    return "ssh asked a question: answer it on Keys"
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
            ? "Tunnels to a cluster run kubectl. ferrybox does not start this one or retry until it is there. Install it, then press Try again:"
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

// at is when the answer came.
export type Load = { data?: AWSDatabases; error?: unknown; loading: boolean; at?: number }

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
      // Check again asks AWS, not the daemon's one-minute cache.
      refresher: () => awsDB.list(profileName!, true),
    }
  )
  const dbs: Load = {
    data: list.data,
    error: list.error,
    loading: list.loading || list.fetching,
    at: list.data && list.updatedAt,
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

  if (!profileName) {
    return (
      <>
        <PageHeader title="Databases" summary={about} />
        {status.error && !status.data ? (
          <Failed title="Could not read the AWS profiles" error={status.error} onRetry={() => void status.refresh()} />
        ) : status.loading ? (
          <Reading what="the databases" />
        ) : (
          <NoProfiles what="databases" />
        )}
      </>
    )
  }

  return (
    <>
      <PageHeader
        title="Databases"
        summary={about}
        actions={
          <>
            <ProfilePicker
              profiles={profiles}
              value={profileName}
              // In the address, so a link (or Back) shows the same profile.
              onChange={(p) => setSearchParams({ profile: p })}
            />
            <CheckAgain at={dbs.at} busy={dbs.loading} onCheck={() => void askAWSAgain(profileName)} />
          </>
        }
      />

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
        <Failed title={`Could not list the databases of ${profileName}`} error={dbs.error} onRetry={() => void askAWSAgain(profileName)} />
      ) : (
        <>
          {forwardsMissing && (
            <Alert>
              <TerminalIcon />
              <AlertTitle>Tunnels are in the CLI on this daemon</AlertTitle>
              <AlertDescription>
                This daemon is older than the dashboard and does not offer its
                tunnel routes to it. Open tunnel shows the command that does the
                same; update ferrybox to open tunnels here.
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
    </>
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
    <div role="alert" className="flex flex-wrap items-center gap-x-4 gap-y-2 border-l-3 border-warn bg-warn-soft px-4 py-3">
      <div className="min-w-0 flex-1 basis-64">
        <div className="font-medium">The AWS sign-in for {profile} has ended</div>
        <div className="wrap-anywhere text-muted-foreground">
          {session ? `Sign in to ${session} again to see its ${what} and open tunnels.` : "This profile has no SSO session: renew its credentials, then ask AWS again."}
          {detail && ` ${detail}`}
        </div>
      </div>
      {session && (
        <Button onClick={() => onSignIn(session)}>
          <LogInIcon data-icon="inline-start" />
          Sign in
        </Button>
      )}
    </div>
  )
}

// NoProfiles is what the Databases and Clusters pages say without one.
export function NoProfiles({ what }: { what: "databases" | "clusters" }) {
  return (
    <EmptyPage
      illustration={what}
      title={what === "databases" ? "Open a private AWS database from here" : "Reach a cluster from here"}
      steps={
        what === "databases"
          ? ["Sign in to AWS, and pick an account and role that can see the database.", "Open its tunnel. The database then answers on a port of this Mac.", "Copy its address into your client."]
          : ["Sign in to AWS, and pick an account and role that can see the cluster.", "Add it to the kubeconfig, so that kubectl knows it.", "Open a tunnel to one of its services."]
      }
      action={
        <Button asChild>
          <Link href="/aws/sso">Sign in to AWS</Link>
        </Button>
      }
      guide={what === "databases" ? "aws/databases" : "aws/clusters"}
    />
  )
}

const about = (
  <>
    The databases in AWS that a profile can see, and a tunnel to each. <LearnMore slug="aws/databases" what="AWS databases" />
  </>
)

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
      .sort((a, b) => byTone(healthTone[dbHealth(a.status)], healthTone[dbHealth(b.status)]) || a.id.localeCompare(b.id))
  }, [all, search, kind])

  if (!load.data) return <Reading what="the databases" />
  if (all.length === 0)
    return <EmptyPage illustration="databases" title={`${profile} sees no database`} text="AWS lists no RDS or Aurora database for this account, role and region. Pick another profile at the top, or ask AWS again if one was just made." guide="aws/databases" />
  return (
    <section className="flex flex-col gap-4" aria-label="Databases">
      {(all.length > 8 || !!search || kind !== "all") && (
        <div className="flex flex-wrap items-center gap-2">
          <div className="relative max-w-sm min-w-40 flex-1">
            <SearchIcon className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" />
            <Input className="pl-8" placeholder="Search" aria-label="Search databases" value={search} onChange={(e) => setSearch(e.target.value)} />
          </div>
          <ToggleGroup type="single" variant="outline" size="sm" value={kind} onValueChange={(v) => v && setKind(v as KindFilter)} aria-label="Which kind">
            <ToggleGroupItem value="all">All {all.length}</ToggleGroupItem>
            <ToggleGroupItem value="instance">Instances</ToggleGroupItem>
            <ToggleGroupItem value="cluster">Clusters</ToggleGroupItem>
          </ToggleGroup>
        </div>
      )}
      {shown.length === 0 ? (
        <Nothing>No database matches</Nothing>
      ) : (
        <Table aria-label="Databases">
          <TableHeader>
            <TableRow>
              <TableHead>State</TableHead>
              <TableHead>Name</TableHead>
              <TableHead className="hidden lg:table-cell">Engine</TableHead>
              <TableHead className="hidden sm:table-cell">Tunnel</TableHead>
              <TableHead className="w-0">
                <span className="sr-only">Tunnel and actions</span>
              </TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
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
      )}
      <Learn page="databases" count={all.length} />
    </section>
  )
}

type RowProps = {
  profile: string
  d: AWSDatabase
  forward?: Forward
  forwardsMissing: boolean
  onTunnel: () => void
  onRunAs: (f: Forward) => void
  onCopyToken: () => void
  onSignIn: () => void
}

export const statusWord = (status: string) => {
  const s = status.toLowerCase().replaceAll(/[-_]/g, " ")
  return s.charAt(0).toUpperCase() + s.slice(1)
}

// The whole row opens the database's page (convention 2); the name is a
// real link for the keyboard and middle-click.
function DatabaseRow({ profile, d, forward: f, forwardsMissing, onTunnel, onRunAs, onCopyToken, onSignIn }: RowProps) {
  const href = databasePath(profile, d)
  const reason = f && (f.profileMissing ? `Its profile ${f.host} is gone: pick another` : tunnelReason(f))
  return (
    <TableRow {...rowLink(href)}>
      <TableCell>
        <State tone={healthTone[dbHealth(d.status)]}>{statusWord(d.status)}</State>
      </TableCell>
      <TableCell className="whitespace-normal">
        <Link href={href} className="font-medium underline-offset-4 hover:underline">
          {d.id}
        </Link>
        {d.cluster ? <span className="ml-2 text-xs text-muted-foreground">in {d.cluster}</span> : d.kind === "cluster" && <span className="ml-2 text-xs text-muted-foreground">cluster</span>}
        {d.public && (
          <State tone="warn" className="ml-3 text-xs">
            Public
          </State>
        )}
        {f && <span className="block text-xs text-muted-foreground sm:hidden">localhost:{f.bindPort}</span>}
        <Why text={f ? (f.enabled && f.state !== "connected" ? reason : undefined) : d.host ? undefined : "AWS has not given it an address yet"} />
      </TableCell>
      <TableCell className="hidden text-muted-foreground lg:table-cell">{d.engine}</TableCell>
      <TableCell className="hidden sm:table-cell">
        {f && (
          <span className="flex flex-wrap items-center gap-x-3">
            localhost:{f.bindPort}
            {f.enabled && f.state !== "connected" && (
              <TunnelBadge f={f} />
            )}
          </span>
        )}
      </TableCell>
      <TableCell className="py-1.5">
        <div className="flex items-center justify-end gap-2">
          {f?.state === "needs-aws-sign-in" && (
            <Button size="sm" variant="outline" onClick={onSignIn}>
              Sign in
            </Button>
          )}
          {f ? (
            <RowTunnel d={d} f={f} onRunAs={() => onRunAs(f)} onCopyToken={onCopyToken} />
          ) : (
            <>
              <Button size="sm" variant="outline" disabled={!d.host} onClick={onTunnel}>
                {forwardsMissing ? "Show the command" : "Open tunnel"}
              </Button>
              <RowMenu d={d} onCopyToken={onCopyToken} />
            </>
          )}
        </div>
      </TableCell>
    </TableRow>
  )
}

function RowTunnel({ d, f, onRunAs, onCopyToken }: { d: AWSDatabase; f: Forward; onRunAs: () => void; onCopyToken: () => void }) {
  const { busy, local, flip, askRemove, dialog } = useTunnelControls(f)
  const url = connectInfo(d, f.bindPort)?.url
  return (
    <>
      <Switch checked={f.enabled} disabled={busy || (f.profileMissing && !f.enabled)} onCheckedChange={flip} aria-label={`Tunnel to ${d.id} on ${local}`} />
      <RowMenu d={d} onCopyToken={onCopyToken}>
        <DropdownMenuItem onSelect={() => void copyText(local, "the local address")}>
          <CopyIcon />
          Copy {local}
        </DropdownMenuItem>
        {url && (
          <DropdownMenuItem onSelect={() => void copyText(url, "the connection URL")}>
            <LinkIcon />
            Copy the connection URL
          </DropdownMenuItem>
        )}
        {(f.profileMissing || f.state === "not-allowed") && (
          <DropdownMenuItem onSelect={onRunAs}>
            <UserRoundCogIcon />
            {f.profileMissing ? "Pick a profile" : "Change profile"}
          </DropdownMenuItem>
        )}
        {(f.state === "needs-tool" || f.state === "not-allowed") && !f.profileMissing && (
          <DropdownMenuItem disabled={busy} onSelect={() => void flip(true)}>
            <RefreshCwIcon />
            Try again
          </DropdownMenuItem>
        )}
        <DropdownMenuItem variant="destructive" disabled={busy} onSelect={() => void askRemove()}>
          <Trash2Icon />
          Remove the tunnel
        </DropdownMenuItem>
      </RowMenu>
      {dialog}
    </>
  )
}

function RowMenu({ d, onCopyToken, children }: { d: AWSDatabase; onCopyToken: () => void; children?: React.ReactNode }) {
  const off = tokenWarning(d)
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button variant="ghost" size="icon-sm" aria-label={`More for ${d.id}`}>
          <EllipsisIcon />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="w-auto min-w-48">
        <DropdownMenuItem disabled={!d.host} onSelect={() => void copyText(`${d.host}:${d.port}`, "the endpoint")}>
          <CopyIcon />
          Copy the AWS address
        </DropdownMenuItem>
        {/* DocumentDB and Neptune sign in with their password only. */}
        {d.iam_token && (
          <DropdownMenuItem disabled={!d.host} onSelect={onCopyToken}>
            {off ? <AlertTriangleIcon className="text-status-slow" /> : <KeyRoundIcon />}
            <span>
              Get a sign-in token
              {off && <span className="block max-w-56 text-xs text-muted-foreground">{off}</span>}
            </span>
          </DropdownMenuItem>
        )}
        {children && <DropdownMenuSeparator />}
        {children}
      </DropdownMenuContent>
    </DropdownMenu>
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
  // askRemove gets the daemon's confirm token; the dialog sends it back.
  // (An older daemon removes it at once.)
  const askRemove = async () => {
    setBusy(true)
    const r = await runAction(() => awsDB.removeForward(f.id), {
      // Only an older daemon removes it at once; otherwise a confirm opens.
      success: (r) => ("done" in r ? `Tunnel on ${local} removed` : undefined),
      error: `Could not remove the tunnel`,
      invalidate: awsDBKeys.forwards,
    })
    setBusy(false)
    if (r.ok && "confirm" in r.value) setConfirm(r.value.confirm)
    else if (r.ok) onRemoved?.()
  }
  const remove = async (token: string) => {
    const r = await runAction(() => awsDB.confirmRemoveForward(f.id, token), {
      success: `Tunnel on ${local} removed`,
      error: `Could not remove the tunnel`,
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
            title: `Switching the tunnel on ${local} on`,
            description: "It says here when it is connected.",
          }
        : `Tunnel on ${local} switched off`,
      error: `Could not switch the tunnel ${on ? "on" : "off"}`,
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
            Remove the tunnel on {local}?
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
