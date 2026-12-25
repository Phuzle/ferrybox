import * as React from "react"
import { EllipsisIcon, LogInIcon, LogOutIcon, Trash2Icon, UserPlusIcon } from "lucide-react"

import { ProfileState, SignInText, useNow } from "@/components/aws-bits"
import { DeleteSSODialog } from "@/components/aws-config-history"
import { AWSSignInDialog, useFollowSignIns } from "@/components/aws-sign-in"
import { PickRolesDialog, SignOutDialog } from "@/components/aws-sso-dialogs"
import { CheckAgain } from "@/components/check-again"
import { Learn } from "@/components/learn"
import { Details, Facts, Failed, Field, Nothing, PageHeader, Reading, Section } from "@/components/page"
import { Why } from "@/components/state"
import { Button } from "@/components/ui/button"
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu"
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
import { awsApi, awsKeys, lastSignInError, profilePath, profilesOf, signingIn, signInState, ssoListPath } from "@/lib/aws"
import { countdown, dateTime, plural, sentence, timeAgo, oldest } from "@/lib/format"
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

  if (!s) {
    return (
      <>
        <PageHeader title={name} />
        {sso.data ? (
          <Nothing>~/.aws/config has no SSO session with this name. It may have been deleted.</Nothing>
        ) : sso.error ? (
          <Failed title="Could not read the sign-ins" error={sso.error} onRetry={() => void sso.refresh()} />
        ) : (
          <Reading what="it" />
        )}
      </>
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
    <>
      <PageHeader
        title={s.name}
        summary={<SignInText session={s} now={now} warnMs={warnMs} />}
        actions={
          <>
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button variant="ghost" size="icon" aria-label="More">
                  <EllipsisIcon />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end" className="w-auto min-w-44">
                <DropdownMenuItem onSelect={() => setPicking(true)}>
                  <UserPlusIcon />
                  Add profiles
                </DropdownMenuItem>
                {signedIn && (
                  <DropdownMenuItem onSelect={() => setSignOut(true)}>
                    <LogOutIcon />
                    Sign out
                  </DropdownMenuItem>
                )}
                <DropdownMenuSeparator />
                <DropdownMenuItem variant="destructive" onSelect={() => setDeleting(true)}>
                  <Trash2Icon />
                  Delete
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
            {signingIn(s) ? (
              <Button onClick={() => setSignIn(true)}>
                <Spinner data-icon="inline-start" />
                Show the code
              </Button>
            ) : (
              <Button variant={state === "signed-in" ? "outline" : "default"} onClick={() => setSignIn(true)}>
                <LogInIcon data-icon="inline-start" />
                {signedIn ? "Renew" : "Sign in"}
              </Button>
            )}
          </>
        }
      />

      {lastSignInError(s) && (
        <Failed title="The last sign-in did not finish" error={new Error(lastSignInError(s))} onRetry={() => setSignIn(true)} />
      )}

      <Facts
        items={[
          [
            signedIn ? "Ends" : "Ended",
            s.token.expires_at ? (
              <span key="e" title={dateTime(s.token.expires_at)}>
                {signedIn ? `in ${countdown((Date.parse(s.token.expires_at) - now) / 1000)}` : timeAgo(s.token.expires_at, now)}
              </span>
            ) : (
              "No sign-in yet"
            ),
          ],
          ["Region", s.region],
        ]}
      />

      <Section
        title="Profiles"
        plain
        actions={
          <CheckAgain size="sm" at={oldest(profiles.map((p) => p.checked_at))} busy={checking} disabled={profiles.length === 0} onCheck={() => void checkProfiles()} />
        }
      >
        {!status.data ? (
          status.error ? (
            <Failed title="Could not read the profiles" error={status.error} />
          ) : (
            <Reading what="the list" />
          )
        ) : profiles.length === 0 ? (
          <Nothing>No profile uses this sign-in yet. Add profiles to pick its accounts and roles.</Nothing>
        ) : (
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>State</TableHead>
                <TableHead>Profile</TableHead>
                <TableHead className="hidden md:table-cell">Account</TableHead>
                <TableHead className="hidden md:table-cell">Role</TableHead>
                
              </TableRow>
            </TableHeader>
            <TableBody>
              {profiles.map((p) => (
                <TableRow key={p.profile} {...rowLink(profilePath(p.profile))}>
                  <TableCell>
                    <ProfileState p={p} />
                  </TableCell>
                  <TableCell className="font-medium">
                    <span className="flex items-center gap-2">
                      <Link href={profilePath(p.profile)} className="hover:underline">
                        {p.profile}
                      </Link>
                      {p.default && <span className="text-xs font-normal text-muted-foreground">Default</span>}
                    </span>
                    {!p.healthy && !p.needs_sign_in && <Why text={p.error && sentence(p.error)} />}
                    <span className="block text-xs text-muted-foreground md:hidden">
                      {[p.account, p.role].filter(Boolean).join(" · ")}
                    </span>
                  </TableCell>
                  <TableCell className="hidden tabular-nums md:table-cell">{p.account ?? ""}</TableCell>
                  <TableCell className="hidden md:table-cell">{p.role ?? ""}</TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </Section>

      <Details>
        <Section title="Session">
          <Field label="Start URL">
            <a className="break-all underline underline-offset-4" href={s.start_url} target="_blank" rel="noreferrer noopener">
              {s.start_url}
            </a>
          </Field>
          <Field label="SSO region">{s.region}</Field>
          <Field label="Scopes">
            {s.scopes?.length ? s.scopes.join(", ") : <span className="text-muted-foreground">default</span>}
          </Field>
          <Field label="Token">In the AWS CLI&apos;s own cache. ferrybox reads only when it ends.</Field>
          <Field label="Defined in">
            <span className="font-mono text-xs">~/.aws/config{s.line ? `:${s.line}` : ""}</span>
          </Field>
          <Field label="Owner">
            {s.owner === "ferrybox" ? "Added by ferrybox" : "Yours: ferrybox does not change it"}
          </Field>
        </Section>
      </Details>

      <Learn page="sso" count={Math.max(1, profiles.length)} />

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
    </>
  )
}
