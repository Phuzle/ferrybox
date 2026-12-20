import * as React from "react"
import { AlertTriangleIcon, ArrowLeftIcon, DatabaseIcon, RefreshCwIcon } from "lucide-react"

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
import { awsDBKeys, databasePath, databasesPath, type AWSDatabase, type Forward } from "@/lib/aws-databases"
import { sentence, timeAgo } from "@/lib/format"
import { queryCache } from "@/lib/query"
import { Link, useSearchParam } from "@/lib/router"
import {
  askAWSAgain,
  CopyButton,
  dbHealth,
  errorText,
  forwardHealth,
  forwardLabel,
  SignedOut,
  tunnelFor,
  useAWSDatabases,
} from "@/pages/aws-databases"

// AWSDatabasePage is one database's own page (/aws/databases/:id?profile=,
// convention 2): its fields as sections, its tunnel, links to its cluster
// or instances. Tunnel logs and connection history come next (T-66).
export function AWSDatabasePage({ id }: { id: string }) {
  const { status, forwards, profileName, profile, dbs } = useAWSDatabases()
  const kind = useSearchParam("kind")
  const [signIn, setSignIn] = React.useState<string>()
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
          {status.error ? errorText(status.error) : "Add one on the AWS Sessions page."}
        </AlertDescription>
      </Alert>
    )
  }
  if (!d) {
    if (profile?.needs_sign_in) {
      return (
        <>
          <SignedOut profile={profileName} session={profile.sso_session} onSignIn={setSignIn} />
          {signIn && (
            <AWSSignInDialog
              session={signIn}
              onClose={() => setSignIn(undefined)}
              onDone={() => {
                setSignIn(undefined)
                queryCache.invalidate([awsDBKeys.status, awsDBKeys.lists, awsDBKeys.forwards])
              }}
            />
          )}
        </>
      )
    }
    return (
      <Empty className="flex-1">
        <EmptyHeader>
          <EmptyMedia variant="icon">
            <DatabaseIcon />
          </EmptyMedia>
          <EmptyTitle>No database {id} in {profileName}</EmptyTitle>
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
    )
  }

  const forward = tunnelFor(forwards.data?.forwards, profileName, d)
  const members = d.kind === "cluster" ? all.filter((x) => x.cluster === d.id) : []
  const cluster = d.cluster ? all.find((x) => x.kind === "cluster" && x.id === d.cluster) : undefined
  const endpoint = d.host ? `${d.host}:${d.port}` : undefined

  return (
    <div className="flex max-w-4xl flex-col gap-8">
      <header className="flex flex-wrap items-start justify-between gap-4">
        <div className="flex min-w-0 flex-col gap-1">
          <div className="flex flex-wrap items-center gap-2">
            <h1 className="truncate text-3xl font-semibold tracking-tight">{d.id}</h1>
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
        <Button variant="outline" disabled={dbs.loading} onClick={() => askAWSAgain(profileName)}>
          {dbs.loading ? <Spinner data-icon="inline-start" /> : <RefreshCwIcon data-icon="inline-start" />}
          Ask AWS again
        </Button>
      </header>

      <Section title="Connection">
        <Field label="Endpoint">
          {endpoint ? (
            <span className="flex min-w-0 items-center gap-1">
              <span className="truncate font-mono text-xs">{endpoint}</span>
              <CopyButton text={endpoint} label="Copy the endpoint" what="the endpoint" />
            </span>
          ) : (
            <span className="text-muted-foreground">none yet (status {d.status})</span>
          )}
        </Field>
        {d.reader && (
          <Field label="Reader endpoint">
            <span className="flex min-w-0 items-center gap-1">
              <span className="truncate font-mono text-xs">{d.reader}</span>
              <CopyButton text={d.reader} label="Copy the reader endpoint" what="the reader endpoint" />
            </span>
          </Field>
        )}
        {d.db_name && <Field label="Database name">{d.db_name}</Field>}
        {d.master_user && <Field label="Master user">{d.master_user}</Field>}
        <Field label="Sign-in">
          {!d.iam_token
            ? `Password only: ${d.engine} has no IAM tokens`
            : d.iam_auth
              ? "IAM token (fbx aws db token) or password"
              : "Password: IAM database authentication is off"}
        </Field>
      </Section>

      <Section title="Tunnel">
        {forward ? (
          <TunnelFacts f={forward} listing={profileName} />
        ) : (
          <Field label="State">
            <span className="text-muted-foreground">
              No tunnel yet: open one from the{" "}
              <Link href={databasesPath(profileName)} className="underline underline-offset-4">
                Databases list
              </Link>
              .
            </span>
          </Field>
        )}
      </Section>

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
        <Field label="VPC">{d.vpc ?? <span className="text-muted-foreground">unknown</span>}</Field>
        <Field label="Public">{d.public ? "Yes: reachable without a tunnel too" : "No"}</Field>
        <Field label="AWS profile">
          <Link href={databasesPath(profileName)} className="underline underline-offset-4">
            {profileName}
          </Link>
          {profile?.role && <span className="text-muted-foreground"> · {profile.role}</span>}
          {profile?.account && <span className="text-muted-foreground"> · {profile.account}</span>}
        </Field>
      </Section>
    </div>
  )
}

function DBLink({ profile, d }: { profile: string; d: AWSDatabase }) {
  return (
    <Link href={databasePath(profile, d)} className="font-medium underline-offset-4 hover:underline">
      {d.id}
    </Link>
  )
}

// TunnelFacts shows the tunnel's state with its last error in plain sight
// (not only in a tooltip).
function TunnelFacts({ f, listing }: { f: Forward; listing: string }) {
  const local = `localhost:${f.bindPort}`
  return (
    <>
      <Field label="Local address">
        <span className="flex items-center gap-1">
          <span className="font-mono text-xs">{local}</span>
          <CopyButton text={local} label="Copy the local address" what="the local address" />
        </span>
      </Field>
      <Field label="State">
        <span className="flex items-center gap-2">
          <HealthDot state={forwardHealth[f.state] ?? "unknown"} />
          {forwardLabel[f.state] ?? f.state}
          {!f.enabled && f.state !== "off" ? " (switched off)" : ""}
          {f.since && <span className="text-muted-foreground">since {timeAgo(f.since)}</span>}
        </span>
      </Field>
      <Field label="Runs as">
        {f.host}
        {f.host !== listing && <span className="text-muted-foreground"> (not the listing profile)</span>}
      </Field>
      {f.instance && <Field label="Through">{f.instance}</Field>}
      {f.lastError && (
        <Field label="Last error">
          <span className="text-destructive">{sentence(f.lastError)}</span>
          {f.lastErrorAt && <span className="text-muted-foreground"> · {timeAgo(f.lastErrorAt)}</span>}
        </Field>
      )}
      {f.warning && <Field label="Warning">{sentence(f.warning)}</Field>}
    </>
  )
}

function Section({ title, children }: { title: string; children: React.ReactNode }) {
  return (
    <section className="flex flex-col gap-3">
      <h2 className="text-lg font-semibold tracking-tight">{title}</h2>
      <Separator />
      <dl className="grid grid-cols-1 gap-x-8 gap-y-3 text-sm sm:grid-cols-[10rem_minmax(0,1fr)]">{children}</dl>
    </section>
  )
}

function Field({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <>
      <dt className="text-muted-foreground">{label}</dt>
      <dd className="min-w-0">{children}</dd>
    </>
  )
}
