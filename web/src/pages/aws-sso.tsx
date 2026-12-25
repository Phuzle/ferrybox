import * as React from "react"
import { EllipsisIcon, HistoryIcon, LogOutIcon, PlusIcon, Trash2Icon, UserPlusIcon } from "lucide-react"

import { SignInText, signInTone, useNow } from "@/components/aws-bits"
import { DeleteSSODialog } from "@/components/aws-config-history"
import { AWSSignInDialog, useFollowSignIns } from "@/components/aws-sign-in"
import { AddSessionDialog, PickRolesDialog, SignOutDialog } from "@/components/aws-sso-dialogs"
import { EmptyPage, Learn, LearnMore } from "@/components/learn"
import { Failed, PageHeader, Reading } from "@/components/page"
import { Why } from "@/components/state"
import { Button } from "@/components/ui/button"
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu"
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table"
import type { AWSSSOSession, AWSStatus } from "@/lib/api"
import { historyPath } from "@/lib/aws-history"
import { awsKeys, lastSignInError, profilesOf, signingIn, signInState, ssoPath } from "@/lib/aws"
import { countdown } from "@/lib/format"
import { Link, rowLink } from "@/lib/router"
import { byTone } from "@/lib/tone"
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
  // The sign-ins that ended or end soon come first.
  const sessions = [...(sso.data?.sessions ?? [])].sort((a, b) => byTone(signInTone[signInState(a, now, warnMs)], signInTone[signInState(b, now, warnMs)]))
  const profiles = status.data?.profiles
  useFollowSignIns(sso.data?.sessions)
  const add = (
    <Button onClick={() => setAdding(true)}>
      <PlusIcon data-icon="inline-start" />
      Add session
    </Button>
  )

  return (
    <>
      <PageHeader
        title="SSO"
        summary={<>Your sign-ins to AWS. One sign-in opens all the accounts and roles under it. <LearnMore slug="aws/sign-in" what="AWS sign-ins" /></>}
        actions={
          <>
            <Button variant="ghost" className="text-muted-foreground" asChild>
              <Link href={historyPath}>
                <HistoryIcon data-icon="inline-start" />
                Changes
              </Link>
            </Button>
            {!(sso.data && sessions.length === 0) && add}
          </>
        }
      />

      {sso.error && <Failed title="Could not read the sign-ins" error={sso.error} onRetry={() => void sso.refresh()} />}

      {!sso.data ? (
        sso.error ? null : <Reading what="the sign-ins" />
      ) : sessions.length === 0 ? (
        <EmptyPage
          illustration="aws"
          title="Sign in to AWS once, for every account"
          steps={["Add your organization's access portal: the address that ends in awsapps.com/start.", "Sign in there in your browser. ferrybox warns you before the sign-in ends.", "Pick accounts and roles. Each one becomes a profile for the aws command and your tools."]}
          action={add}
          guide="aws/sign-in"
        />
      ) : (
        <Table aria-label="Sign-ins">
          <TableHeader>
            <TableRow>
              <TableHead>State</TableHead>
              <TableHead>Name</TableHead>
              <TableHead className="hidden sm:table-cell">Left</TableHead>
              <TableHead className="hidden md:table-cell">Profiles</TableHead>
              <TableHead className="w-0">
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
                  <TableCell>
                    <SignInText session={s} now={now} warnMs={warnMs} />
                  </TableCell>
                  <TableCell>
                    <Link href={ssoPath(s.name)} className="font-medium underline-offset-4 hover:underline">
                      {s.name}
                    </Link>
                    <Why text={lastSignInError(s)} />
                  </TableCell>
                  <TableCell className="hidden tabular-nums sm:table-cell">{signedIn && s.token.expires_at && countdown((Date.parse(s.token.expires_at) - now) / 1000)}</TableCell>
                  <TableCell className="hidden text-muted-foreground md:table-cell">
                    <span className="block max-w-96 truncate">{mine.map((p) => p.profile).join(", ")}</span>
                  </TableCell>
                  <TableCell className="py-1.5">
                    <div className="flex items-center justify-end gap-2">
                      {signingIn(s) ? (
                        <Button size="sm" variant="outline" onClick={() => setSignIn(s.name)}>
                          Show the code
                        </Button>
                      ) : (
                        state !== "signed-in" && (
                          <Button size="sm" variant="outline" onClick={() => setSignIn(s.name)}>
                            {state === "expiring" ? "Renew" : "Sign in"}
                          </Button>
                        )
                      )}
                      <DropdownMenu>
                        <DropdownMenuTrigger asChild>
                          <Button variant="ghost" size="icon-sm" aria-label={`More for ${s.name}`}>
                            <EllipsisIcon />
                          </Button>
                        </DropdownMenuTrigger>
                        <DropdownMenuContent align="end" className="w-auto min-w-44">
                          <DropdownMenuItem onSelect={() => setPickFor(s.name)}>
                            <UserPlusIcon />
                            Add profiles
                          </DropdownMenuItem>
                          {signedIn && (
                            <DropdownMenuItem onSelect={() => setSignOut(s.name)}>
                              <LogOutIcon />
                              Sign out
                            </DropdownMenuItem>
                          )}
                          <DropdownMenuSeparator />
                          <DropdownMenuItem variant="destructive" onSelect={() => setDeleting(s.name)}>
                            <Trash2Icon />
                            Delete
                          </DropdownMenuItem>
                        </DropdownMenuContent>
                      </DropdownMenu>
                    </div>
                  </TableCell>
                </TableRow>
              )
            })}
          </TableBody>
        </Table>
      )}

      <Learn page="sso" count={sessions.length} />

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
    </>
  )
}
