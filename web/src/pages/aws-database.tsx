import * as React from "react"
import {
  AlertTriangleIcon,
  ArrowDownToLineIcon,
  ArrowLeftIcon,
  CableIcon,
  CircleStopIcon,
  CopyIcon,
  DatabaseIcon,
  LogInIcon,
  PauseIcon,
  PowerIcon,
  PowerOffIcon,
  RefreshCwIcon,
  Trash2Icon,
  UserRoundCogIcon,
} from "lucide-react"

import { AWSSignInDialog } from "@/components/aws-sign-in"
import { HealthDot } from "@/components/health-dot"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import {
  Empty,
  EmptyContent,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "@/components/ui/empty"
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
  databasePath,
  databasesPath,
  logStoppedAt,
  mergeLog,
  routeMissing,
  sessionPath,
  tunnelPollMs,
  type AWSDatabase,
  type Forward,
  type HistoryEntry,
  type HistoryEvent,
  type LogLine,
  type TunnelHistory,
  type TunnelLog,
} from "@/lib/aws-databases"
import {
  connection,
  signIn as signInMethod,
  urlCommand,
} from "@/lib/db-connect"
import { countdown, plural, sentence, timeAgo } from "@/lib/format"
import { queryCache } from "@/lib/query"
import { Link, useSearchParam } from "@/lib/router"
import { useQuery } from "@/lib/use-query"
import {
  askAWSAgain,
  CopyButton,
  dbHealth,
  errorText,
  NeedsToolAlert,
  OpenTunnelDialog,
  SignedOut,
  tunnelByName,
  tunnelFor,
  TunnelBadge,
  TunnelProfileDialog,
  useAWSDatabases,
  useTunnelControls,
} from "@/pages/aws-databases"

// AWSDatabasePage is one database's own page (/aws/databases/:id?profile=,
// convention 2): its fields as sections, its tunnel with its actions, the
// tunnel's connection history and log (T-66, live through the daemon's
// change events), links to its cluster or instances.
export function AWSDatabasePage({ id }: { id: string }) {
  const { status, forwards, profiles, profileName, profile, dbs } =
    useAWSDatabases()
  const kind = useSearchParam("kind")
  const [signIn, setSignIn] = React.useState<string>()
  const [opening, setOpening] = React.useState(false)
  const [runAs, setRunAs] = React.useState<Forward>()
  const all = dbs.data?.databases ?? []
  const d =
    all.find((x) => x.id === id && (!kind || x.kind === kind)) ??
    all.find((x) => x.id === id)

  if (status.loading || (!dbs.data && !dbs.error && profileName)) {
    return (
      <div className="flex flex-col gap-4">
        <Skeleton className="h-10 w-64" />
        <Skeleton className="h-48 w-full" />
      </div>
    )
  }
  if (!profileName) {
    return (
      <Alert variant="destructive">
        <AlertTriangleIcon />
        <AlertTitle>No AWS profile to list databases with</AlertTitle>
        <AlertDescription>
          {status.error
            ? errorText(status.error)
            : "Add one on the AWS Sessions page."}
        </AlertDescription>
      </Alert>
    )
  }
  if (!d) {
    // AWS cannot list it now (signed out, or gone): its tunnel, if one is
    // kept, still has its state, history and log to show.
    const kept = tunnelByName(forwards.data?.forwards, profileName, id)
    const tunnel = kept && (
      <div className="flex max-w-4xl flex-col gap-8">
        <Section
          title="Tunnel"
          actions={
            <TunnelActions
              key={kept.id}
              f={kept}
              onRunAs={() => setRunAs(kept)}
              onSignIn={() =>
                profile?.sso_session && setSignIn(profile.sso_session)
              }
            />
          }
        >
          <Field label="Endpoint">
            <span className="font-mono text-sm">
              {kept.targetHost}:{kept.targetPort}
            </span>
          </Field>
          <TunnelFacts f={kept} listing={profileName} />
        </Section>
        <HistorySection key={`h${kept.id}`} f={kept} />
        <LogSection key={`l${kept.id}`} f={kept} />
        {runAs && (
          <TunnelProfileDialog
            listing={profileName}
            profiles={profiles}
            db={{ id }}
            f={runAs}
            onClose={() => setRunAs(undefined)}
            onDone={() => setRunAs(undefined)}
          />
        )}
      </div>
    )
    if (profile?.needs_sign_in) {
      return (
        <div className="flex flex-col gap-8">
          <SignedOut
            profile={profileName}
            session={profile.sso_session}
            onSignIn={setSignIn}
          />
          {signIn && (
            <AWSSignInDialog
              session={signIn}
              onClose={() => setSignIn(undefined)}
              onDone={() => {
                setSignIn(undefined)
                queryCache.invalidate([
                  awsDBKeys.status,
                  awsDBKeys.lists,
                  awsDBKeys.forwards,
                ])
              }}
            />
          )}
          {tunnel}
        </div>
      )
    }
    return (
      <div className="flex flex-col gap-8">
        <Empty className={tunnel ? undefined : "flex-1"}>
          <EmptyHeader>
            <EmptyMedia variant="icon">
              <DatabaseIcon />
            </EmptyMedia>
            <EmptyTitle>
              No database {id} in {profileName}
            </EmptyTitle>
            <EmptyDescription>
              {dbs.error
                ? errorText(dbs.error)
                : "AWS does not list it for this profile: it may be in another account or region, or gone."}
            </EmptyDescription>
          </EmptyHeader>
          <EmptyContent>
            <Button variant="outline" asChild>
              <Link href={databasesPath(profileName)}>
                <ArrowLeftIcon data-icon="inline-start" />
                Databases of {profileName}
              </Link>
            </Button>
          </EmptyContent>
        </Empty>
        {tunnel}
      </div>
    )
  }

  const forward = tunnelFor(forwards.data?.forwards, profileName, d)
  const members =
    d.kind === "cluster" ? all.filter((x) => x.cluster === d.id) : []
  const cluster = d.cluster
    ? all.find((x) => x.kind === "cluster" && x.id === d.cluster)
    : undefined
  const endpoint = d.host ? `${d.host}:${d.port}` : undefined
  const local = forward ? `localhost:${forward.bindPort}` : undefined
  const afterSignIn = () => {
    setSignIn(undefined)
    queryCache.invalidate([
      awsDBKeys.status,
      awsDBKeys.lists,
      awsDBKeys.forwards,
    ])
  }

  return (
    <div className="flex max-w-4xl flex-col gap-8">
      <header className="flex flex-wrap items-start justify-between gap-4">
        <div className="flex min-w-0 flex-col gap-1">
          <div className="flex flex-wrap items-center gap-2">
            <h1 className="truncate text-3xl font-semibold tracking-tight">
              {d.id}
            </h1>
            <Badge variant="outline">{d.kind}</Badge>
            {d.public && <Badge variant="secondary">public</Badge>}
          </div>
          <p className="flex items-center gap-2 text-muted-foreground">
            <HealthDot state={dbHealth(d.status)} />
            {d.status} · {d.engine}
            {d.engine_version ? ` ${d.engine_version}` : ""} · {profileName}
            {dbs.data?.region ? ` (${dbs.data.region})` : ""}
          </p>
        </div>
        <Button
          variant="outline"
          disabled={dbs.loading}
          onClick={() => askAWSAgain(profileName)}
        >
          {dbs.loading ? (
            <Spinner data-icon="inline-start" />
          ) : (
            <RefreshCwIcon data-icon="inline-start" />
          )}
          Ask AWS again
        </Button>
      </header>

      <Section title="Connection">
        <Field label="Endpoint">
          {endpoint ? (
            <span className="flex min-w-0 items-center gap-1">
              <span className="truncate font-mono text-xs">{endpoint}</span>
              <CopyButton
                text={endpoint}
                label="Copy the endpoint"
                what="the endpoint"
              />
            </span>
          ) : (
            <span className="text-muted-foreground">
              none yet (status {d.status})
            </span>
          )}
        </Field>
        {d.reader && (
          <Field label="Reader endpoint">
            <span className="flex min-w-0 items-center gap-1">
              <span className="truncate font-mono text-xs">{d.reader}</span>
              <CopyButton
                text={d.reader}
                label="Copy the reader endpoint"
                what="the reader endpoint"
              />
            </span>
          </Field>
        )}
        <Field label="Local address">
          {local ? (
            <span className="flex items-center gap-1">
              <span className="font-mono text-xs">{local}</span>
              <CopyButton
                text={local}
                label="Copy the local address"
                what="the local address"
              />
            </span>
          ) : (
            <span className="text-muted-foreground">none: no tunnel yet</span>
          )}
        </Field>
        {d.db_name && <Field label="Database name">{d.db_name}</Field>}
        {d.master_user && <Field label="Master user">{d.master_user}</Field>}
        <Field label="AWS profile">
          <ProfileLink profile={profileName} />
          {profile?.sso_session && (
            <span className="text-muted-foreground">
              {" "}
              · SSO {profile.sso_session}
            </span>
          )}
          {profile?.role && (
            <span className="text-muted-foreground"> · {profile.role}</span>
          )}
        </Field>
      </Section>

      <Section
        title="Tunnel"
        actions={
          forward ? (
            <TunnelActions
              key={forward.id}
              f={forward}
              onRunAs={() => setRunAs(forward)}
              onSignIn={() =>
                profile?.sso_session && setSignIn(profile.sso_session)
              }
            />
          ) : (
            <Button
              size="sm"
              disabled={!d.host}
              onClick={() => setOpening(true)}
            >
              <CableIcon data-icon="inline-start" />
              Open tunnel
            </Button>
          )
        }
      >
        {forward ? (
          <TunnelFacts f={forward} listing={profileName} />
        ) : (
          <Field label="State">
            <span className="text-muted-foreground">
              {d.host
                ? "No tunnel yet. Open one to reach the database from this Mac through an SSM-managed instance."
                : `No endpoint yet (status ${d.status}): a tunnel can be opened once AWS gives the database one.`}
            </span>
          </Field>
        )}
      </Section>

      {forward?.state === "needs-tool" && (
        <TunnelNeedsTool key={`t${forward.id}`} f={forward} />
      )}
      <ConnectSection d={d} forward={forward} profile={profileName} />
      {forward && <HistorySection key={`h${forward.id}`} f={forward} />}
      {forward && <LogSection key={`l${forward.id}`} f={forward} />}

      <Section title="Placement">
        {cluster || d.cluster ? (
          <Field label="Cluster">
            {cluster ? <DBLink profile={profileName} d={cluster} /> : d.cluster}
          </Field>
        ) : null}
        {members.length > 0 && (
          <Field label="Instances">
            <span className="flex flex-wrap gap-x-3 gap-y-1">
              {members.map((m) => (
                <DBLink key={m.id} profile={profileName} d={m} />
              ))}
            </span>
          </Field>
        )}
        <Field label="VPC">
          {d.vpc ?? <span className="text-muted-foreground">unknown</span>}
        </Field>
        <Field label="Public">
          {d.public ? "Yes: reachable without a tunnel too" : "No"}
        </Field>
        <Field label="Listed with">
          <Link
            href={databasesPath(profileName)}
            className="underline underline-offset-4"
          >
            Databases of {profileName}
          </Link>
          {profile?.account && (
            <span className="text-muted-foreground">
              {" "}
              · account {profile.account}
            </span>
          )}
        </Field>
      </Section>

      {opening && (
        <OpenTunnelDialog
          profile={profileName}
          profiles={profiles}
          db={d}
          taken={(forwards.data?.forwards ?? []).map((f) => f.bindPort)}
          onClose={() => setOpening(false)}
          onOpened={() => setOpening(false)}
        />
      )}
      {runAs && (
        <TunnelProfileDialog
          listing={profileName}
          profiles={profiles}
          db={d}
          f={runAs}
          onClose={() => setRunAs(undefined)}
          onDone={() => setRunAs(undefined)}
        />
      )}
      {signIn && (
        <AWSSignInDialog
          session={signIn}
          onClose={() => setSignIn(undefined)}
          onDone={afterSignIn}
        />
      )}
    </div>
  )
}

// ProfileLink is an AWS profile, linked to where its sign-in is shown.
function ProfileLink({ profile }: { profile: string }) {
  return (
    <Link href={sessionPath(profile)} className="underline underline-offset-4">
      {profile}
    </Link>
  )
}

// TunnelActions switches the tunnel on or off, runs it as another profile
// (the Open tunnel dialog's picker), signs in, or removes it.
function TunnelActions({
  f,
  onRunAs,
  onSignIn,
}: {
  f: Forward
  // Change profile (Pick a profile when its profile is gone).
  onRunAs?: () => void
  onSignIn: () => void
}) {
  const { busy, flip, askRemove, dialog } = useTunnelControls(f)
  return (
    <div className="flex flex-wrap items-center gap-2">
      {f.state === "needs-aws-sign-in" && (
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
            : "Close tunnel"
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
        aria-label="Remove the tunnel"
      >
        <Trash2Icon data-icon="inline-start" />
        Remove
      </Button>
      {dialog}
    </div>
  )
}

// TunnelNeedsTool is the alert of a tunnel that cannot start because
// session-manager-plugin is not installed, with Try again.
function TunnelNeedsTool({ f }: { f: Forward }) {
  const { busy, flip } = useTunnelControls(f)
  return <NeedsToolAlert f={f} busy={busy} onRetry={() => flip(true)} />
}

function DBLink({ profile, d }: { profile: string; d: AWSDatabase }) {
  return (
    <Link
      href={databasePath(profile, d)}
      className="font-medium underline-offset-4 hover:underline"
    >
      {d.id}
    </Link>
  )
}

// TunnelFacts shows the tunnel's state with its last error in plain sight
// (not only in a tooltip).
function TunnelFacts({ f, listing }: { f: Forward; listing: string }) {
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
      <Field label="Runs as">
        <ProfileLink profile={f.host} />
        {f.host !== listing && (
          <span className="text-muted-foreground">
            {" "}
            (not the listing profile)
          </span>
        )}
      </Field>
      {f.instance && (
        <Field label="Through">
          <span className="font-mono text-xs">{f.instance}</span>
          {f.region && (
            <span className="text-muted-foreground"> · {f.region}</span>
          )}
        </Field>
      )}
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

// ConnectSection says how to connect a client to the database through its
// tunnel (T-79): how it signs in (from iam_auth), and URLs and a command
// line built from the tunnel's local port, from this Mac and from a Docker
// container. The password is a placeholder: ferrybox never keeps or asks
// for it, and never fetches an IAM token over HTTP (the token route is
// socket-only), so the page gives the fbx command that copies one.
function ConnectSection({
  d,
  forward,
  profile,
}: {
  d: AWSDatabase
  forward?: Forward
  profile: string
}) {
  const how = signInMethod(d, profile)
  const c = connection(d, forward)
  const mysql = c.state === "ready" && c.local.family === "mysql"
  return (
    <Section title="Connect">
      <Field label="Sign-in">
        <span className="flex flex-col gap-1">
          <span>{how.text}</span>
          {how.kind === "iam" ? (
            <>
              <CommandLine text={how.command} what="the token command" />
              <span className="text-xs text-muted-foreground">
                The command copies a 15-minute token for{" "}
                {d.master_user ?? "the master user"}; ferrybox never keeps
                it. Give it as the password.
              </span>
            </>
          ) : (
            how.why === "iam-off" && (
              <span className="text-xs text-muted-foreground">
                Sign in with the database&apos;s own password.
              </span>
            )
          )}
        </span>
      </Field>
      {c.state === "no-tunnel" ? (
        <Field label="URL">
          <span className="text-muted-foreground">
            {d.host
              ? "Open a tunnel first: the URL names its local port."
              : "None yet: a tunnel can be opened once AWS gives the database an endpoint."}
          </span>
        </Field>
      ) : c.state === "unsupported" ? (
        <Field label="URL">
          <span className="text-muted-foreground">
            No URL form for {d.engine} here: point its client at{" "}
            <code className="font-mono text-xs">localhost:{c.port}</code>.
          </span>
        </Field>
      ) : (
        <>
          {c.off && (
            <Field label="Tunnel">
              <span className="text-status-slow">
                Off: these work once it is switched on again.
              </span>
            </Field>
          )}
          <Field label="URL">
            <CommandLine text={c.local.url} what="the connection URL" />
          </Field>
          <Field label="From Docker">
            <span className="flex flex-col gap-1">
              <CommandLine
                text={c.docker.url}
                what="the connection URL for Docker"
              />
              <span className="text-xs text-muted-foreground">
                For a client in a container on this Mac (a Drizzle Gateway,
                say): {c.docker.host} is this Mac as Docker Desktop, Colima
                and OrbStack containers see it. On Linux, run the container
                with --add-host=host.docker.internal:host-gateway.
              </span>
            </span>
          </Field>
          <Field label="Command line">
            <CommandLine text={c.local.command} what="the command" />
          </Field>
          <Field label="Notes">
            <ul className="flex list-disc flex-col gap-1 pl-4 text-xs text-muted-foreground">
              <li>
                Replace{" "}
                <code className="font-mono">&lt;password&gt;</code> with{" "}
                {how.kind === "iam"
                  ? "the database password or an IAM token. A token has characters a URL must encode: put it in the client's password field (or PGPASSWORD, MYSQL_PWD) rather than in the URL."
                  : "the database password."}
              </li>
              <li>
                {c.local.family === "postgres"
                  ? "sslmode=require"
                  : c.local.family === "mysql"
                    ? "ssl-mode=REQUIRED"
                    : "tlsAllowInvalidCertificates=true"}{" "}
                keeps TLS on without checking the certificate: it names the
                AWS endpoint, not localhost, so a full check would fail. The
                tunnel itself is encrypted too.
              </li>
              {mysql && (
                <li>
                  127.0.0.1, not localhost: mysql takes localhost for its
                  local socket. Some clients spell the TLS option their own
                  way (mysql2 and Drizzle: ssl={'{"rejectUnauthorized":false}'};
                  Go: tls=skip-verify; MariaDB&apos;s client: --ssl).
                </li>
              )}
              <li>
                In a terminal:{" "}
                <code className="font-mono">
                  {urlCommand(profile, d.id)}
                </code>{" "}
                prints the URL (-docker for a container).
              </li>
            </ul>
          </Field>
        </>
      )}
    </Section>
  )
}

// CommandLine is a URL or command in monospace, wrapping, with a copy
// button.
function CommandLine({ text, what }: { text: string; what: string }) {
  return (
    <span className="flex min-w-0 items-start gap-1">
      <code className="min-w-0 rounded bg-muted px-1.5 py-0.5 font-mono text-xs break-all">
        {text}
      </code>
      <CopyButton text={text} label={`Copy ${what}`} what={what} />
    </span>
  )
}

function Section({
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
function HistorySection({ f }: { f: Forward }) {
  // Polled only while the tunnel is on; change events refresh it anyway.
  const q = useQuery<TunnelHistory>(awsDBKeys.history(f.id), {
    pollMs: tunnelPollMs(f.enabled),
  })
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
          Nothing yet: entries come as the tunnel starts, connects or drops.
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
                      {eventLabel[e.event] ?? e.event}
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
// change event (or the slow poll, only while the tunnel is on) says there
// are more. Leaving the page stops both: nothing observes the key then.
function useTunnelLog(id: number, enabled: boolean) {
  const key = awsDBKeys.log(id)
  return useQuery<TunnelLog>(key, {
    fetcher: async () => {
      const old = queryCache.state<TunnelLog>(key).data
      if (!old || old.next === 0) return awsDB.log(id)
      return mergeLog(old, await awsDB.log(id, old.next))
    },
    refresher: () => awsDB.log(id),
    pollMs: tunnelPollMs(enabled),
  })
}

// LogSection is the tunnel's log, newest at the bottom. While the tunnel
// is on it follows new lines until the reader scrolls up (or pauses), and
// again once they scroll back to the bottom. Switched off, the log stops
// (T-78): no poll, the last lines stay with an end marker, no Pause or
// Follow; switched on again, it follows again by itself.
function LogSection({ f }: { f: Forward }) {
  const q = useTunnelLog(f.id, f.enabled)
  // The history's newest stop says when it closed (cached: the history
  // section reads the same key).
  const history = useQuery<TunnelHistory>(
    f.enabled ? null : awsDBKeys.history(f.id)
  )
  const lines = React.useMemo(() => q.data?.lines ?? [], [q.data])
  const [follow, setFollow] = React.useState(true)
  const [pausedAt, setPausedAt] = React.useState(0)
  const box = React.useRef<HTMLDivElement>(null)
  const last = lines.length ? lines[lines.length - 1].id : 0
  const closed = !f.enabled
  const stoppedAt = logStoppedAt(f.enabled, lines, history.data?.entries)

  // On again: follow again.
  const [wasOn, setWasOn] = React.useState(f.enabled)
  if (wasOn !== f.enabled) {
    setWasOn(f.enabled)
    if (f.enabled) setFollow(true)
  }

  React.useLayoutEffect(() => {
    const el = box.current
    if ((follow || closed) && el) el.scrollTop = el.scrollHeight
  }, [last, follow, closed])

  const pause = () => {
    setFollow(false)
    setPausedAt(last)
  }
  const resume = () => setFollow(true)
  const onScroll = () => {
    const el = box.current
    if (!el || closed) return
    const atBottom = el.scrollHeight - el.scrollTop - el.clientHeight < 24
    if (atBottom && !follow) resume()
    else if (!atBottom && follow) pause()
  }
  const unseen =
    follow || closed ? 0 : lines.filter((l) => l.id > pausedAt).length
  const copy = () =>
    copyText(
      lines.map((l) => `${l.at} ${l.stream.padEnd(8)} ${l.text}`).join("\n"),
      "the log"
    )

  return (
    <Section
      title="Tunnel log"
      plain
      actions={
        lines.length > 0 && (
          <div className="flex items-center gap-2">
            <Badge variant="outline" className="gap-1.5">
              <HealthDot state={!closed && follow ? "up" : "unknown"} />
              {closed ? "Stopped" : follow ? "Live" : "Paused"}
            </Badge>
            {closed ? null : follow ? (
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
        <DaemonTooOld what="tunnel log" />
      ) : q.error && !q.data ? (
        <p className="text-sm text-destructive">{errorText(q.error)}</p>
      ) : q.loading ? (
        <Skeleton className="h-48 w-full" />
      ) : lines.length === 0 ? (
        <p className="text-sm text-muted-foreground">
          Nothing in the log yet: ferrybox writes here when the tunnel starts,
          with what aws and the Session Manager plugin say.
        </p>
      ) : (
        <>
          <div
            ref={box}
            onScroll={onScroll}
            role="log"
            aria-label={`Log of the tunnel on localhost:${f.bindPort}`}
            tabIndex={0}
            className="max-h-[28rem] min-h-32 overflow-y-auto rounded-lg border bg-muted/40 p-3 font-mono text-xs leading-relaxed"
          >
            {lines.map((l) => (
              <LogRow key={l.id} l={l} />
            ))}
            {closed && (
              <div
                role="status"
                className="mt-2 flex items-center gap-2 border-t pt-2 font-sans text-muted-foreground"
              >
                <CircleStopIcon className="size-3.5 shrink-0" />
                <span>
                  Tunnel closed
                  {stoppedAt && (
                    <>
                      {" "}
                      at <span title={stoppedAt}>{when(stoppedAt)}</span>
                    </>
                  )}{" "}
                  — log stopped. It follows again when the tunnel is
                  switched on.
                </span>
              </div>
            )}
          </div>
          <p className="text-xs text-muted-foreground">
            {plural(lines.length, "line")}, secrets hidden. ferrybox keeps the
            newest 500 of the last 30 days;{" "}
            <code className="font-mono">fbx forwards log {f.id} -f</code>{" "}
            follows it in a terminal
            {closed ? " once the tunnel is on" : " until it is switched off"}.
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

function Field({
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
