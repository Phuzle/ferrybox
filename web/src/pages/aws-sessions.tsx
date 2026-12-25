import * as React from "react"
import { DatabaseIcon, EllipsisIcon, KeyRoundIcon, RefreshCwIcon, StarIcon } from "lucide-react"

import { Countdown, ProfileState, profileTone, useNow } from "@/components/aws-bits"
import { KeysDialog } from "@/components/aws-keys-dialog"
import { CheckAgain } from "@/components/check-again"
import { EmptyPage, Learn, LearnMore } from "@/components/learn"
import { Failed, Nothing, PageHeader, Reading } from "@/components/page"
import { State, Why } from "@/components/state"
import { Button } from "@/components/ui/button"
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdown-menu"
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
import { api, type AWSProfile, type AWSStatus } from "@/lib/api"
import { databasesPath } from "@/lib/aws-databases"
import { awsApi, awsKeys, profilePath, ssoListPath, ssoPath, type AWSProfiles } from "@/lib/aws"
import { keysState } from "@/lib/aws-keys"
import { sentence, oldest } from "@/lib/format"
import { programLine } from "@/lib/program"
import { Link, navigate, rowLink, setSearchParams, useSearchParam } from "@/lib/router"
import { byTone } from "@/lib/tone"
import { undoIf } from "@/lib/undo"
import { useQuery } from "@/lib/use-query"

// setDefault makes profile the one new shells use ("" for none).
// before is the one until now: the toast's Undo puts it back.
export function setDefaultProfile(profile: string, before = "") {
  const undo =
    before === profile
      ? undefined
      : {
          undo: () =>
            void undoIf({
              unchanged: async () => ((await api.awsStatus()).settings.default_profile ?? "") === profile,
              undo: () => api.awsSetDefault(before),
              success: before ? `New shells use ${before} again` : "No default profile again",
              error: "The default profile was not put back",
              invalidate: awsKeys.all,
            }),
        }
  return runAction(() => api.awsSetDefault(profile), {
    success: {
      title: profile ? `New shells use ${profile}` : "No default profile",
      description: profile ? `Through eval "$(${programLine("aws env")})" in your shell profile.` : undefined,
      undo,
    },
    error: "Could not set the default profile",
    invalidate: awsKeys.all,
  })
}

// checkProfile asks aws about one profile again ("" is all of them).
export function checkProfile(profile: string) {
  return runAction(() => awsApi.refresh(profile), {
    success: profile ? `Checked ${profile}` : "Checked every profile",
    error: profile ? `Could not check ${profile}` : "Could not check the profiles",
    invalidate: awsKeys.all,
  })
}

// AWSSessionsPage lists the AWS profiles (/aws/sessions): what aws last
// answered for each, its SSO session and how long its sign-in and role
// session last. ?sso=<name> shows one SSO session's profiles (the SSO
// pages link here). A row opens the profile's own page. SSO sessions
// themselves are on their own page (/aws/sso).
export function AWSSessionsPage() {
  const status = useQuery<AWSStatus>(awsKeys.status, { pollMs: 15_000 })
  const config = useQuery<AWSProfiles>(awsKeys.profiles, { pollMs: 60_000 })
  const sso = useSearchParam("sso")
  const now = useNow()
  const [busy, setBusy] = React.useState<string | null>(null)
  const [moveKeys, setMoveKeys] = React.useState<string>()

  const warnMs = (status.data?.warn_minutes_effective ?? 15) * 60_000
  const all = status.data?.profiles ?? []
  const shown = (sso ? all.filter((p) => p.sso_session === sso) : [...all]).sort((a, b) => byTone(profileTone(a), profileTone(b)))

  const run = async (key: string, fn: () => Promise<unknown>) => {
    setBusy(key)
    await fn()
    setBusy(null)
  }

  return (
    <>
      <PageHeader
        title="Sessions"
        summary={<>The AWS profiles on this Mac, one for each account and role, and whether they work now. <LearnMore slug="aws/sign-in" what="AWS profiles" /></>}
        actions={
          <>
            {status.data?.settings.default_profile && (
              <Button variant="ghost" className="text-muted-foreground" disabled={busy !== null} onClick={() => run("default", () => setDefaultProfile("", status.data?.settings.default_profile))}>
                Clear default
              </Button>
            )}
            <CheckAgain
              at={oldest(shown.map((p) => p.checked_at))}
              busy={busy === "all"}
              disabled={busy !== null || shown.length === 0}
              onCheck={() =>
                run("all", async () => {
                  if (!sso) return checkProfile("")
                  return runAction(
                    async () => {
                      for (const p of shown) await awsApi.refresh(p.profile)
                    },
                    { success: `Checked the profiles of ${sso}`, error: `Could not check the profiles of ${sso}`, invalidate: awsKeys.all }
                  )
                })
              }
            />
          </>
        }
      />

      {sso && (
        <p className="-mt-4 text-muted-foreground">
          Of{" "}
          <Link href={ssoPath(sso)} className="text-foreground underline underline-offset-4">
            {sso}
          </Link>
          .{" "}
          <Button variant="link" className="h-auto p-0" onClick={() => setSearchParams({ sso: undefined })}>
            Show every profile
          </Button>
        </p>
      )}

      {status.error && (
        <Failed title="Could not read the AWS profiles" error={status.error} onRetry={() => void status.refresh()} />
      )}

      {!status.data ? (
        status.error ? null : <Reading what="the list" />
      ) : shown.length === 0 ? (
        sso ? (
          <Nothing>
            No profile uses this sign-in yet.{" "}
            <Link href={ssoPath(sso)} className="text-foreground underline underline-offset-4">
              Open {sso}
            </Link>
          </Nothing>
        ) : (
          <EmptyPage
            illustration="aws"
            title="No AWS profile yet"
            text="A profile is one account and one role, with a name that the aws command knows."
            steps={["Add a sign-in under SSO.", "Pick its accounts and roles. Each one becomes a profile.", "Use one in any terminal: aws s3 ls --profile and its name."]}
            action={
              <Button asChild>
                <Link href={ssoListPath}>Open SSO</Link>
              </Button>
            }
            guide="aws/sign-in"
          />
        )
      ) : (
        <ProfilesTable
          profiles={shown}
          config={config.data}
          onMoveKeys={setMoveKeys}
          now={now}
          warnMs={warnMs}
          busy={busy}
          onDefault={(p) => run("default:" + p, () => setDefaultProfile(p, status.data?.settings.default_profile))}
          onCheck={(p) => run("check:" + p, () => checkProfile(p))}
        />
      )}
      {!sso && <Learn page="sessions" count={shown.length} />}
      {moveKeys && <KeysDialog profile={moveKeys} action="move" onClose={() => setMoveKeys(undefined)} />}
    </>
  )
}

function ProfilesTable({
  profiles,
  config,
  onMoveKeys,
  now,
  warnMs,
  busy,
  onDefault,
  onCheck,
}: {
  profiles: AWSProfile[]
  config?: AWSProfiles
  onMoveKeys: (profile: string) => void
  now: number
  warnMs: number
  busy: string | null
  onDefault: (profile: string) => void
  onCheck: (profile: string) => void
}) {
  return (
    <Table aria-label="AWS profiles">
      <TableHeader>
        <TableRow>
          <TableHead>State</TableHead>
          <TableHead>Profile</TableHead>
          <TableHead className="hidden md:table-cell">Account</TableHead>
          <TableHead className="hidden lg:table-cell">Role</TableHead>
          <TableHead className="hidden xl:table-cell">Sign-in</TableHead>
          <TableHead className="hidden sm:table-cell">Left</TableHead>
          <TableHead className="w-0">
            <span className="sr-only">Actions</span>
          </TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {profiles.map((p) => {
          const conf = config?.profiles.find((c) => c.name === p.profile)
          const keys = keysState(conf)
          return (
            <TableRow key={p.profile} {...rowLink(profilePath(p.profile))}>
              <TableCell>
                <ProfileState p={p} />
              </TableCell>
              <TableCell>
                <Link href={profilePath(p.profile)} className="font-medium underline-offset-4 hover:underline">
                  {p.profile}
                </Link>
                {p.default && <span className="ml-2 text-xs text-muted-foreground">Default</span>}
                {keys === "plaintext" && (
                  <State tone="warn" className="ml-3 text-xs">
                    Keys not protected
                  </State>
                )}
                {!p.healthy && !p.needs_sign_in && <Why text={p.error && sentence(p.error)} />}
              </TableCell>
              <TableCell className="hidden tabular-nums md:table-cell">{p.account}</TableCell>
              <TableCell className="hidden text-muted-foreground lg:table-cell">{p.role}</TableCell>
              <TableCell className="hidden xl:table-cell">
                {p.sso_session && (
                  <Link href={ssoPath(p.sso_session)} className="text-muted-foreground underline-offset-4 hover:text-foreground hover:underline">
                    {p.sso_session}
                  </Link>
                )}
              </TableCell>
              <TableCell className="hidden sm:table-cell">{p.sign_in_expires && <Countdown iso={p.sign_in_expires} now={now} warnMs={warnMs} />}</TableCell>
              <TableCell className="py-1.5">
                <div className="flex justify-end">
                  <DropdownMenu>
                    <DropdownMenuTrigger asChild>
                      <Button variant="ghost" size="icon-sm" aria-label={`More for ${p.profile}`}>
                        {busy?.endsWith(`:${p.profile}`) ? <Spinner /> : <EllipsisIcon />}
                      </Button>
                    </DropdownMenuTrigger>
                    <DropdownMenuContent align="end" className="w-auto min-w-44">
                      <DropdownMenuItem onSelect={() => navigate(databasesPath(p.profile))}>
                        <DatabaseIcon />
                        Databases
                      </DropdownMenuItem>
                      {p.kind !== "other" && (
                        <DropdownMenuItem disabled={busy !== null} onSelect={() => onCheck(p.profile)}>
                          <RefreshCwIcon />
                          Check now
                        </DropdownMenuItem>
                      )}
                      {!p.default && p.kind !== "other" && (
                        <DropdownMenuItem disabled={busy !== null} onSelect={() => onDefault(p.profile)}>
                          <StarIcon />
                          Make default
                        </DropdownMenuItem>
                      )}
                      {keys === "plaintext" && (
                        <DropdownMenuItem onSelect={() => onMoveKeys(p.profile)}>
                          <KeyRoundIcon />
                          Move its keys to the Keychain
                        </DropdownMenuItem>
                      )}
                    </DropdownMenuContent>
                  </DropdownMenu>
                </div>
              </TableCell>
            </TableRow>
          )
        })}
      </TableBody>
    </Table>
  )
}
