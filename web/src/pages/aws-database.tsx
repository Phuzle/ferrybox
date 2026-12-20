import * as React from "react"
import {
  AlertTriangleIcon,
  ArrowLeftIcon,
  CableIcon,
  DatabaseIcon,
  LogInIcon,
  PowerIcon,
  PowerOffIcon,
  RefreshCwIcon,
  Trash2Icon,
  UserRoundCogIcon,
} from "lucide-react"

import { AWSSignInDialog } from "@/components/aws-sign-in"
import {
  Field,
  HistorySection,
  LogSection,
  nextTry,
  Section,
} from "@/components/forward-sections"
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
import { Skeleton } from "@/components/ui/skeleton"
import { Spinner } from "@/components/ui/spinner"
import {
  awsDBKeys,
  databasePath,
  databasesPath,
  sessionPath,
  type AWSDatabase,
  type Forward,
} from "@/lib/aws-databases"
import { sentence, timeAgo } from "@/lib/format"
import { queryCache } from "@/lib/query"
import { Link, useSearchParam } from "@/lib/router"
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
        <Field label="Sign-in">
          {!d.iam_token
            ? `Password only: ${d.engine} has no IAM tokens`
            : d.iam_auth
              ? "IAM token (fbx aws db token) or password"
              : "Password: IAM database authentication is off"}
        </Field>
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

// The history, log and section parts moved to components/forward-sections
// (T-80); kept importable from here too.
export { Field, HistorySection, LogSection, Section }
