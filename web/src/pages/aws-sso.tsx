import * as React from "react"
import {
  CircleXIcon,
  HistoryIcon,
  LogInIcon,
  LogOutIcon,
  PlusIcon,
  ShieldCheckIcon,
  Trash2Icon,
  UserPlusIcon,
} from "lucide-react"

import { ExpiryBanner, OwnerBadge, SignInText, useNow } from "@/components/aws-bits"
import { DeleteSSODialog } from "@/components/aws-config-history"
import { AWSSignInDialog, useFollowSignIns } from "@/components/aws-sign-in"
import { AddSessionDialog, PickRolesDialog, SignOutDialog } from "@/components/aws-sso-dialogs"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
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
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip"
import type { AWSSSOSession, AWSStatus } from "@/lib/api"
import { historyPath } from "@/lib/aws-history"
import { awsKeys, lastSignInError, profilesOf, profilesPath, signingIn, signInState, ssoPath } from "@/lib/aws"
import { plural, sentence } from "@/lib/format"
import { Link, rowLink } from "@/lib/router"
import { useQuery } from "@/lib/use-query"

export type SSOList = { sessions: AWSSSOSession[] }

// AWSSSOPage lists the SSO sessions (/aws/sso): each one's portal, region,
// sign-in and profiles, with sign in and out. A row opens the session's
// own page; its profiles count opens the Sessions list filtered to it.
export function AWSSSOPage() {
  const sso = useQuery<SSOList>(awsKeys.sso, { pollMs: 15_000 })
  const status = useQuery<AWSStatus>(awsKeys.status, { pollMs: 15_000 })
  const now = useNow()
  const [signIn, setSignIn] = React.useState<string>()
  const [signOut, setSignOut] = React.useState<string>()
  const [adding, setAdding] = React.useState(false)
  const [pickFor, setPickFor] = React.useState<string>()
  const [deleting, setDeleting] = React.useState<string>()

  const warnMs = (status.data?.warn_minutes_effective ?? 15) * 60_000
  const sessions = sso.data?.sessions ?? []
  const profiles = status.data?.profiles
  useFollowSignIns(sso.data?.sessions)

  return (
    <div className="flex flex-col gap-6">
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div>
          <h1 className="text-3xl font-semibold tracking-tight">SSO sessions</h1>
          <p className="text-muted-foreground">
            Your organizations' AWS access portals, their sign-ins and the profiles they serve. Tokens stay in the AWS
            CLI's cache.
          </p>
        </div>
        <div className="flex flex-wrap gap-2">
          <Button variant="outline" asChild>
            <Link href={historyPath}>
              <HistoryIcon data-icon="inline-start" />
              History
            </Link>
          </Button>
          <Button onClick={() => setAdding(true)}>
            <PlusIcon data-icon="inline-start" />
            Add SSO session
          </Button>
        </div>
      </div>

      {sso.error && (
        <Alert variant="destructive">
          <CircleXIcon />
          <AlertTitle>Could not read the SSO sessions</AlertTitle>
          <AlertDescription>{sentence(sso.error.message)}</AlertDescription>
        </Alert>
      )}

      <ExpiryBanner sessions={sessions} now={now} warnMs={warnMs} onSignIn={setSignIn} />

      {!sso.data ? (
        sso.error ? null : <Skeleton className="h-40" />
      ) : sessions.length === 0 ? (
        <Empty className="border border-dashed">
          <EmptyHeader>
            <EmptyMedia variant="icon">
              <ShieldCheckIcon />
            </EmptyMedia>
            <EmptyTitle>No SSO sessions yet</EmptyTitle>
            <EmptyDescription>
              Add your organization's AWS access portal; ferrybox signs you in and turns accounts and roles into
              profiles.
            </EmptyDescription>
          </EmptyHeader>
          <EmptyContent>
            <Button onClick={() => setAdding(true)}>
              <PlusIcon data-icon="inline-start" />
              Add SSO session
            </Button>
          </EmptyContent>
        </Empty>
      ) : (
        <div className="rounded-lg border">
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>Name</TableHead>
                <TableHead className="hidden xl:table-cell">Start URL</TableHead>
                <TableHead className="hidden md:table-cell">Region</TableHead>
                <TableHead>Sign-in</TableHead>
                <TableHead className="hidden sm:table-cell">Profiles</TableHead>
                <TableHead className="text-right">
                  <span className="sr-only">Actions</span>
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {sessions.map((s) => {
                const mine = profilesOf(profiles, s.name)
                const state = signInState(s, now, warnMs)
                const signedIn = state === "signed-in" || state === "expiring"
                return (
                  <TableRow key={s.name} {...rowLink(ssoPath(s.name))}>
                    <TableCell className="font-medium">
                      <span className="flex items-center gap-2">
                        <Link href={ssoPath(s.name)} className="hover:underline">
                          {s.name}
                        </Link>
                        <OwnerBadge owner={s.owner} />
                      </span>
                      <span className="block max-w-56 truncate text-xs font-normal text-muted-foreground xl:hidden">
                        {s.start_url}
                      </span>
                    </TableCell>
                    <TableCell className="hidden max-w-72 truncate xl:table-cell" title={s.start_url}>
                      {s.start_url}
                    </TableCell>
                    <TableCell className="hidden md:table-cell">{s.region}</TableCell>
                    <TableCell>
                      <SignInText session={s} now={now} warnMs={warnMs} />
                      {lastSignInError(s) && (
                        <span className="block max-w-56 truncate text-xs text-destructive" title={lastSignInError(s)}>
                          Last sign-in failed
                        </span>
                      )}
                    </TableCell>
                    <TableCell className="hidden sm:table-cell">
                      {profiles ? (
                        <Link href={profilesPath(s.name)} className="underline underline-offset-4">
                          {plural(mine.length, "profile")}
                        </Link>
                      ) : (
                        <span className="text-muted-foreground">-</span>
                      )}
                    </TableCell>
                    <TableCell>
                      <div className="flex justify-end gap-1">
                        {signedIn ? (
                          <Tooltip>
                            <TooltipTrigger asChild>
                              <Button
                                size="icon-sm"
                                variant="ghost"
                                onClick={() => setSignOut(s.name)}
                                aria-label={`Sign out of ${s.name}`}
                              >
                                <LogOutIcon />
                              </Button>
                            </TooltipTrigger>
                            <TooltipContent>Sign out</TooltipContent>
                          </Tooltip>
                        ) : null}
                        {signingIn(s) ? (
                          <Tooltip>
                            <TooltipTrigger asChild>
                              <Button size="sm" variant="outline" onClick={() => setSignIn(s.name)}>
                                <Spinner data-icon="inline-start" />
                                Signing in…
                              </Button>
                            </TooltipTrigger>
                            <TooltipContent>Show the sign-in (code, link, cancel)</TooltipContent>
                          </Tooltip>
                        ) : (
                          state !== "signed-in" && (
                            <Button size="sm" variant="outline" onClick={() => setSignIn(s.name)}>
                              <LogInIcon data-icon="inline-start" />
                              {state === "signed-out" ? "Sign in" : "Sign in again"}
                            </Button>
                          )
                        )}
                        <Tooltip>
                          <TooltipTrigger asChild>
                            <Button
                              size="icon-sm"
                              variant="ghost"
                              onClick={() => setPickFor(s.name)}
                              aria-label={`Add profiles from ${s.name}`}
                            >
                              <UserPlusIcon />
                            </Button>
                          </TooltipTrigger>
                          <TooltipContent>Add profiles (accounts and roles)</TooltipContent>
                        </Tooltip>
                        <Tooltip>
                          <TooltipTrigger asChild>
                            <Button
                              size="icon-sm"
                              variant="ghost"
                              className="text-destructive hover:bg-destructive/10 hover:text-destructive"
                              onClick={() => setDeleting(s.name)}
                              aria-label={`Delete ${s.name}`}
                            >
                              <Trash2Icon />
                            </Button>
                          </TooltipTrigger>
                          <TooltipContent>Delete the SSO session and its profiles</TooltipContent>
                        </Tooltip>
                      </div>
                    </TableCell>
                  </TableRow>
                )
              })}
            </TableBody>
          </Table>
        </div>
      )}

      {signIn && (
        <AWSSignInDialog session={signIn} onClose={() => setSignIn(undefined)} onDone={() => setSignIn(undefined)} />
      )}
      {signOut && (
        <SignOutDialog session={signOut} profiles={profilesOf(profiles, signOut)} onClose={() => setSignOut(undefined)} />
      )}
      {adding && <AddSessionDialog onClose={() => setAdding(false)} />}
      {deleting && <DeleteSSODialog session={deleting} onClose={() => setDeleting(undefined)} />}
      {pickFor && (
        <PickRolesDialog
          session={pickFor}
          onClose={() => setPickFor(undefined)}
          onSignIn={() => {
            setPickFor(undefined)
            setSignIn(pickFor)
          }}
        />
      )}
    </div>
  )
}
