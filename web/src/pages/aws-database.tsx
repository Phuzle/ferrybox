import * as React from "react"
import { CableIcon, RefreshCwIcon } from "lucide-react"

import { AWSSignInDialog } from "@/components/aws-sign-in"
import { HistorySection, LogSection } from "@/components/forward-sections"
import { Details, Facts, Failed, Field, Nothing, PageHeader, Reading, Section } from "@/components/page"
import { State, healthTone } from "@/components/state"
import { ProfileLink, TunnelActions, TunnelFacts, TunnelNeedsTool } from "@/components/tunnel-panels"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { awsDBKeys, databasePath, type AWSDatabase, type Forward } from "@/lib/aws-databases"
import {
  connection,
  signIn as signInMethod,
  urlCommand,
} from "@/lib/db-connect"
import { timeAgo } from "@/lib/format"
import { queryCache } from "@/lib/query"
import { Link, useSearchParam } from "@/lib/router"
import { CopyButton, NoProfiles, OpenTunnelDialog, SignedOut, TunnelBadge, TunnelProfileDialog, askAWSAgain, dbHealth, statusWord, tunnelByName, tunnelFor, useAWSDatabases } from "@/pages/aws-databases"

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

  if (!profileName || (!dbs.data && !dbs.error)) {
    return (
      <>
        <PageHeader title={id} />
        {status.error && !status.data ? (
          <Failed title="Could not read the AWS profiles" error={status.error} onRetry={() => void status.refresh()} />
        ) : status.loading || profileName ? (
          <Reading what="the database" />
        ) : (
          <NoProfiles />
        )}
      </>
    )
  }
  if (!d) {
    // AWS cannot list it now (signed out, or gone): its tunnel, if one is
    // kept, still has its state, history and log to show.
    const kept = tunnelByName(forwards.data?.forwards, profileName, id)
    const tunnel = kept && (
      <>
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
          <TunnelFacts f={kept} />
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
      </>
    )
    if (profile?.needs_sign_in) {
      return (
        <>
          <PageHeader title={id} />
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
        </>
      )
    }
    return (
      <>
        <PageHeader title={id} />
        {dbs.error ? (
          <Failed title={`Could not list the databases of ${profileName}`} error={dbs.error} onRetry={() => void askAWSAgain(profileName)} />
        ) : (
          <Nothing>AWS lists no such database for {profileName}. It may be in another account or region, or gone.</Nothing>
        )}
        {tunnel}
      </>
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
    <>
      <PageHeader
        title={d.id}
        summary={
          <span>
            <State tone={healthTone[dbHealth(d.status)]}>{statusWord(d.status)}</State>
            {d.public && (
              <State tone="warn" className="ml-3">
                Open to the internet
              </State>
            )}
          </span>
        }
        actions={
          <>
            <Button variant="ghost" size="icon" aria-label="Ask AWS again" title="Ask AWS again" disabled={dbs.loading} onClick={() => askAWSAgain(profileName)}>
              {dbs.loading ? <Spinner /> : <RefreshCwIcon />}
            </Button>
            {forward ? (
              <TunnelActions key={forward.id} f={forward} onRunAs={() => setRunAs(forward)} onSignIn={() => profile?.sso_session && setSignIn(profile.sso_session)} />
            ) : (
              <Button disabled={!d.host} onClick={() => setOpening(true)}>
                <CableIcon data-icon="inline-start" />
                Open tunnel
              </Button>
            )}
          </>
        }
      />

      {forward?.profileMissing && <Failed title="The tunnel needs a profile" error={new Error(`${forward.host} is gone from ~/.aws/config. Pick another in the menu above.`)} />}
      {forward?.enabled && forward.lastError && forward.state !== "connected" && forward.state !== "needs-tool" && (
        <Failed title={forward.lastErrorAt ? `The tunnel failed ${timeAgo(forward.lastErrorAt)}` : "The tunnel failed"} error={new Error(forward.lastError)} />
      )}

      <Facts
        items={[
          ["Tunnel", forward ? <TunnelBadge key="t" f={forward} /> : d.host ? "None yet" : "AWS has not given it an address yet"],
          ...(local
            ? ([
                [
                  "On this Mac",
                  <span key="l" className="inline-flex items-center gap-1">
                    {local}
                    <CopyButton text={local} label="Copy the local address" what="the local address" />
                  </span>,
                ],
              ] as [string, React.ReactNode][])
            : []),
          ["Engine", `${d.engine}${d.engine_version ? ` ${d.engine_version}` : ""}`],
          ["AWS profile", <ProfileLink key="p" profile={profileName} />],
        ]}
      />

      {forward?.state === "needs-tool" && (
        <TunnelNeedsTool key={`t${forward.id}`} f={forward} />
      )}
      <ConnectSection d={d} forward={forward} profile={profileName} />
      {forward && <HistorySection key={`h${forward.id}`} f={forward} />}
      {forward && <LogSection key={`l${forward.id}`} f={forward} />}

      <Details>
        <Section title="Database">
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
        </Section>
        {forward && (
          <Section title="Tunnel">
            <TunnelFacts f={forward}>
              <Field label="Runs as">
                <ProfileLink profile={forward.host} />
              </Field>
              {forward.instance && (
                <Field label="Through">
                  <span className="font-mono text-xs">{forward.instance}</span>
                  {forward.region && <span className="text-muted-foreground"> in {forward.region}</span>}
                </Field>
              )}
            </TunnelFacts>
          </Section>
        )}
      </Details>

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
    </>
  )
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

// ConnectSection says how to connect a client to the database through its
// tunnel (T-79): how it signs in (from iam_auth), and URLs and a command
// line built from the tunnel's local port, from this Mac and from a Docker
// container. The password is a placeholder: ferrybox never keeps or asks
// for it, and never fetches an IAM token over HTTP (the token route is
// socket-only), so the page gives the ferrybox command that copies one.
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
    <>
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
        </>
      )}
    </Section>
    {c.state === "ready" && (
      <Details title="Docker, command line and notes">
        <Section title="Other ways to connect">
          <Field label="Command line">
            <CommandLine text={c.local.command} what="the command" />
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
                <code className="font-mono wrap-anywhere">
                  {urlCommand(profile, d.id)}
                </code>{" "}
                prints the URL (-docker for a container).
              </li>
            </ul>
          </Field>
        </Section>
      </Details>
    )}
    </>
  )
}

// CommandLine is a URL or command in monospace, wrapping, with a copy
// button.
function CommandLine({ text, what }: { text: string; what: string }) {
  return (
    <span className="flex min-w-0 items-start gap-1">
      <code className="min-w-0 font-mono text-xs break-all">
        {text}
      </code>
      <CopyButton text={text} label={`Copy ${what}`} what={what} />
    </span>
  )
}
