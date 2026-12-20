import * as React from "react"
import {
  ArrowLeftIcon,
  CircleXIcon,
  DatabaseIcon,
  LogInIcon,
  LogOutIcon,
  RefreshCwIcon,
  ShieldCheckIcon,
  Trash2Icon,
  UserPlusIcon,
} from "lucide-react"

import { Countdown, Field, OwnerBadge, ProfileState, Section, SignInText, useNow } from "@/components/aws-bits"
import { DeleteSSODialog } from "@/components/aws-config-history"
import { AWSSignInDialog, useFollowSignIns } from "@/components/aws-sign-in"
import { PickRolesDialog, SignOutDialog } from "@/components/aws-sso-dialogs"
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
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table"
import { runAction } from "@/lib/actions"
import type { AWSStatus } from "@/lib/api"
import { databasesPath } from "@/lib/aws-databases"
import {
  awsApi,
  awsKeys,
  lastSignInError,
  profilePath,
  profilesOf,
  profilesPath,
  signingIn,
  signInState,
  ssoListPath,
} from "@/lib/aws"
import { plural, sentence } from "@/lib/format"
import { Link, navigate, rowLink, setSearchParams, useSearchParam } from "@/lib/router"
import { useQuery } from "@/lib/use-query"
import type { SSOList } from "@/pages/aws-sso"

// AWSSSOSessionPage is one SSO session's own page (/aws/sso/:name,
// convention 2): its sign-in, its settings in ~/.aws/config, and the
// profiles that use it, each linking to its page and its databases.
// ?signin=1 (the command box's "Sign in to <session>") opens the sign-in.
export function AWSSSOSessionPage({ name }: { name: string }) {
  const sso = useQuery<SSOList>(awsKeys.sso, { pollMs: 15_000 })
  const status = useQuery<AWSStatus>(awsKeys.status, { pollMs: 15_000 })
  const now = useNow()
  const [signIn, setSignIn] = React.useState(false)
  const [signOut, setSignOut] = React.useState(false)
  const [picking, setPicking] = React.useState(false)
  const [checking, setChecking] = React.useState(false)
  const [deleting, setDeleting] = React.useState(false)

  // ?signin=1 opens the sign-in too; closing it takes it out of the
  // address.
  const askSignIn = useSearchParam("signin") === "1"
  const showSignIn = signIn || askSignIn
  const closeSignIn = () => {
    setSignIn(false)
    if (askSignIn) setSearchParams({ signin: undefined }, { replace: true })
  }

  const s = sso.data?.sessions.find((x) => x.name === name)
  useFollowSignIns(s ? [s] : undefined)
  const warnMs = (status.data?.warn_minutes_effective ?? 15) * 60_000
  const profiles = profilesOf(status.data?.profiles, name)

  if (!sso.data) {
    return sso.error ? (
      <Alert variant="destructive">
        <CircleXIcon />
        <AlertTitle>Could not read the SSO sessions</AlertTitle>
        <AlertDescription>{sentence(sso.error.message)}</AlertDescription>
      </Alert>
    ) : (
      <div className="flex max-w-4xl flex-col gap-4">
        <Skeleton className="h-10 w-64" />
        <Skeleton className="h-40" />
      </div>
    )
  }
  if (!s) {
    return (
      <Empty className="flex-1">
        <EmptyHeader>
          <EmptyMedia variant="icon">
            <ShieldCheckIcon />
          </EmptyMedia>
          <EmptyTitle>No SSO session {name}</EmptyTitle>
          <EmptyDescription>~/.aws/config has no [sso-session {name}] block.</EmptyDescription>
        </EmptyHeader>
        <EmptyContent>
          <Button variant="outline" asChild>
            <Link href={ssoListPath}>
              <ArrowLeftIcon data-icon="inline-start" />
              SSO sessions
            </Link>
          </Button>
        </EmptyContent>
      </Empty>
    )
  }

  const state = signInState(s, now, warnMs)
  const signedIn = state === "signed-in" || state === "expiring"
  const checkProfiles = async () => {
    setChecking(true)
    await runAction(
      async () => {
        for (const p of profiles) await awsApi.refresh(p.profile)
      },
      {
        success: `Checked ${plural(profiles.length, "profile")} of ${name}`,
        error: `Could not check the profiles of ${name}`,
        invalidate: awsKeys.all,
      }
    )
    setChecking(false)
  }

  return (
    <div className="flex max-w-4xl flex-col gap-8">
      <header className="flex flex-wrap items-start justify-between gap-4">
        <div className="flex min-w-0 flex-col gap-1">
          <div className="flex flex-wrap items-center gap-2">
            <h1 className="truncate text-3xl font-semibold tracking-tight">{s.name}</h1>
            <Badge variant="outline">SSO session</Badge>
            <OwnerBadge owner={s.owner} />
          </div>
          <div className="text-muted-foreground">
            <SignInText session={s} now={now} warnMs={warnMs} />
          </div>
        </div>
        <div className="flex flex-wrap gap-2">
          {signingIn(s) ? (
            <Button onClick={() => setSignIn(true)}>
              <Spinner data-icon="inline-start" />
              Signing in…
            </Button>
          ) : (
            state !== "signed-in" && (
              <Button onClick={() => setSignIn(true)}>
                <LogInIcon data-icon="inline-start" />
                {state === "signed-out" ? "Sign in" : "Sign in again"}
              </Button>
            )
          )}
          {signedIn && (
            <Button variant="outline" onClick={() => setSignOut(true)}>
              <LogOutIcon data-icon="inline-start" />
              Sign out
            </Button>
          )}
          <Button variant="outline" onClick={() => setPicking(true)}>
            <UserPlusIcon data-icon="inline-start" />
            Add profiles
          </Button>
          <Button variant="destructive" onClick={() => setDeleting(true)}>
            <Trash2Icon data-icon="inline-start" />
            Delete
          </Button>
        </div>
      </header>

      {lastSignInError(s) && (
        <Alert variant="destructive">
          <CircleXIcon />
          <AlertTitle>The last sign-in did not finish</AlertTitle>
          <AlertDescription>
            {sentence(lastSignInError(s)!)}
            <Button size="sm" variant="outline" className="mt-2" onClick={() => setSignIn(true)}>
              <LogInIcon data-icon="inline-start" />
              Try again
            </Button>
          </AlertDescription>
        </Alert>
      )}

      <Section title="Sign-in">
        <Field label="State">
          <SignInText session={s} now={now} warnMs={warnMs} />
        </Field>
        <Field label="Expires">
          {s.token.expires_at ? (
            <span>
              {new Date(s.token.expires_at).toLocaleString()} (
              <Countdown iso={s.token.expires_at} now={now} warnMs={warnMs} />)
            </span>
          ) : (
            <span className="text-muted-foreground">no token cached</span>
          )}
        </Field>
        <Field label="Token">
          <span className="text-muted-foreground">
            In the AWS CLI's cache (~/.aws/sso/cache); ferrybox reads only its expiry.
          </span>
        </Field>
      </Section>

      <Section title="Settings">
        <Field label="Start URL">
          <a className="break-all underline underline-offset-4" href={s.start_url} target="_blank" rel="noreferrer noopener">
            {s.start_url}
          </a>
        </Field>
        <Field label="SSO region">{s.region}</Field>
        <Field label="Scopes">
          {s.scopes?.length ? s.scopes.join(", ") : <span className="text-muted-foreground">default</span>}
        </Field>
        <Field label="Defined in">
          <span className="font-mono text-xs">~/.aws/config{s.line ? `:${s.line}` : ""}</span>
        </Field>
        <Field label="Owner">
          {s.owner === "ferrybox" ? "ferrybox added it (# managed by ferrybox)" : "Yours: ferrybox does not change it"}
        </Field>
      </Section>

      <Section
        title={`Profiles${status.data ? ` (${profiles.length})` : ""}`}
        plain
        actions={
          <div className="flex gap-2">
            <Button size="sm" variant="outline" disabled={checking || profiles.length === 0} onClick={checkProfiles}>
              {checking ? <Spinner data-icon="inline-start" /> : <RefreshCwIcon data-icon="inline-start" />}
              Check now
            </Button>
            <Button size="sm" variant="ghost" asChild>
              <Link href={profilesPath(s.name)}>Open in Sessions</Link>
            </Button>
          </div>
        }
      >
        {!status.data ? (
          status.error ? (
            <p className="text-sm text-muted-foreground">{sentence(status.error.message)}</p>
          ) : (
            <Skeleton className="h-24" />
          )
        ) : profiles.length === 0 ? (
          <p className="text-sm text-muted-foreground">
            No profile uses this session yet. Add profiles to pick its accounts and roles.
          </p>
        ) : (
          <div className="rounded-lg border">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>Profile</TableHead>
                  <TableHead className="hidden md:table-cell">Account</TableHead>
                  <TableHead className="hidden md:table-cell">Role</TableHead>
                  <TableHead>Status</TableHead>
                  <TableHead className="text-right">
                    <span className="sr-only">Databases</span>
                  </TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {profiles.map((p) => (
                  <TableRow key={p.profile} {...rowLink(profilePath(p.profile))}>
                    <TableCell className="font-medium">
                      <span className="flex items-center gap-2">
                        <Link href={profilePath(p.profile)} className="hover:underline">
                          {p.profile}
                        </Link>
                        {p.default && <Badge>default</Badge>}
                      </span>
                      <span className="block text-xs text-muted-foreground md:hidden">
                        {[p.account, p.role].filter(Boolean).join(" · ")}
                      </span>
                    </TableCell>
                    <TableCell className="hidden tabular-nums md:table-cell">{p.account ?? "-"}</TableCell>
                    <TableCell className="hidden md:table-cell">{p.role ?? "-"}</TableCell>
                    <TableCell>
                      <ProfileState p={p} />
                    </TableCell>
                    <TableCell className="text-right">
                      <Button size="sm" variant="ghost" asChild>
                        <Link href={databasesPath(p.profile)}>
                          <DatabaseIcon data-icon="inline-start" />
                          Databases
                        </Link>
                      </Button>
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </div>
        )}
      </Section>

      {showSignIn && <AWSSignInDialog session={s.name} onClose={closeSignIn} onDone={closeSignIn} />}
      {signOut && <SignOutDialog session={s.name} profiles={profiles} onClose={() => setSignOut(false)} />}
      {picking && (
        <PickRolesDialog
          session={s.name}
          onClose={() => setPicking(false)}
          onSignIn={() => {
            setPicking(false)
            setSignIn(true)
          }}
        />
      )}
      {deleting && (
        <DeleteSSODialog
          session={s.name}
          onClose={() => setDeleting(false)}
          onDeleted={() => navigate(ssoListPath)}
        />
      )}
    </div>
  )
}
