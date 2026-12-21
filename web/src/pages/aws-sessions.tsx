import * as React from "react"
import { CircleXIcon, CloudIcon, DatabaseIcon, KeyRoundIcon, RefreshCwIcon, StarIcon, XIcon } from "lucide-react"

import { Countdown, ProfileState, useNow } from "@/components/aws-bits"
import { KeysDialog } from "@/components/aws-keys-dialog"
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
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip"
import { runAction } from "@/lib/actions"
import { api, type AWSProfile, type AWSStatus } from "@/lib/api"
import { databasesPath } from "@/lib/aws-databases"
import { awsApi, awsKeys, profilePath, ssoListPath, ssoPath, type AWSProfiles } from "@/lib/aws"
import { keysLabel, keysShort, keysState } from "@/lib/aws-keys"
import { plural, sentence } from "@/lib/format"
import { Link, rowLink, setSearchParams, useSearchParam } from "@/lib/router"
import { useQuery } from "@/lib/use-query"

// setDefault makes profile the one new shells use ("" for none).
export function setDefaultProfile(profile: string) {
  return runAction(() => api.awsSetDefault(profile), {
    success: profile
      ? { title: `New shells use ${profile}`, description: 'Through eval "$(ferrybox aws env)" in your shell profile.' }
      : "No default profile",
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
  const config = useQuery<AWSProfiles>(awsKeys.profiles)
  const sso = useSearchParam("sso")
  const now = useNow()
  const [busy, setBusy] = React.useState<string | null>(null)
  const [moveKeys, setMoveKeys] = React.useState<string>()

  const warnMs = (status.data?.warn_minutes_effective ?? 15) * 60_000
  const all = status.data?.profiles ?? []
  const shown = sso ? all.filter((p) => p.sso_session === sso) : all

  const run = async (key: string, fn: () => Promise<unknown>) => {
    setBusy(key)
    await fn()
    setBusy(null)
  }

  return (
    <div className="flex flex-col gap-6">
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div>
          <h1 className="text-3xl font-semibold tracking-tight">AWS sessions</h1>
          <p className="text-muted-foreground">
            Your AWS profiles, who aws says you are with each, and when their sign-ins run out. Sign in and out on{" "}
            <Link href={ssoListPath} className="underline underline-offset-4">
              SSO sessions
            </Link>
            .
          </p>
        </div>
        <div className="flex gap-2">
          {status.data?.settings.default_profile && (
            <Button variant="ghost" disabled={busy !== null} onClick={() => run("default", () => setDefaultProfile(""))}>
              Clear default
            </Button>
          )}
          <Button
            variant="outline"
            disabled={busy !== null || shown.length === 0}
            onClick={() =>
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
          >
            {busy === "all" ? <Spinner data-icon="inline-start" /> : <RefreshCwIcon data-icon="inline-start" />}
            Check {sso ? "these" : "all"}
          </Button>
        </div>
      </div>

      {sso && (
        <div className="flex flex-wrap items-center gap-2 text-sm">
          <span className="text-muted-foreground">SSO session</span>
          <Badge variant="secondary" className="gap-1">
            <Link href={ssoPath(sso)} className="hover:underline">
              {sso}
            </Link>
            <button
              type="button"
              className="rounded-sm opacity-70 hover:opacity-100"
              aria-label="Show every profile"
              onClick={() => setSearchParams({ sso: undefined })}
            >
              <XIcon className="size-3" />
            </button>
          </Badge>
          {status.data && (
            <span className="text-muted-foreground">
              {plural(shown.length, "profile")} of {all.length}
            </span>
          )}
        </div>
      )}

      {status.error && (
        <Alert variant="destructive">
          <CircleXIcon />
          <AlertTitle>Could not read the AWS profiles</AlertTitle>
          <AlertDescription>{sentence(status.error.message)}</AlertDescription>
        </Alert>
      )}

      {!status.data ? (
        status.error ? null : <Skeleton className="h-40" />
      ) : shown.length === 0 ? (
        <Empty className="border border-dashed">
          <EmptyHeader>
            <EmptyMedia variant="icon">
              <CloudIcon />
            </EmptyMedia>
            <EmptyTitle>{sso ? `No profiles use ${sso}` : "No AWS profiles yet"}</EmptyTitle>
            <EmptyDescription>
              {sso
                ? "Add profiles from the SSO session's page: pick its accounts and roles."
                : "~/.aws/config has no profiles. Add an SSO session, then pick its accounts and roles."}
            </EmptyDescription>
          </EmptyHeader>
          <EmptyContent>
            <Button variant="outline" asChild>
              <Link href={sso ? ssoPath(sso) : ssoListPath}>{sso ? `Open ${sso}` : "SSO sessions"}</Link>
            </Button>
          </EmptyContent>
        </Empty>
      ) : (
        <ProfilesTable
          profiles={shown}
          config={config.data}
          onMoveKeys={setMoveKeys}
          now={now}
          warnMs={warnMs}
          busy={busy}
          onDefault={(p) => run("default:" + p, () => setDefaultProfile(p))}
          onCheck={(p) => run("check:" + p, () => checkProfile(p))}
        />
      )}
      {moveKeys && <KeysDialog profile={moveKeys} action="move" onClose={() => setMoveKeys(undefined)} />}
    </div>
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
    <div className="rounded-lg border">
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead>Profile</TableHead>
            <TableHead className="hidden lg:table-cell">Status</TableHead>
            <TableHead className="hidden md:table-cell">SSO session</TableHead>
            <TableHead className="hidden xl:table-cell">Account</TableHead>
            <TableHead className="hidden xl:table-cell">Role</TableHead>
            <TableHead className="hidden lg:table-cell">Sign-in</TableHead>
            <TableHead className="hidden lg:table-cell">Role session</TableHead>
            <TableHead className="text-right">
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
                <TableCell className="font-medium">
                  <span className="flex items-center gap-2">
                    <Link href={profilePath(p.profile)} className="hover:underline">
                      {p.profile}
                    </Link>
                    {p.default && <Badge>default</Badge>}
                  </span>
                  <span className="text-xs text-muted-foreground">{p.kind}</span>
                  {keys && (
                    <span
                      title={keysLabel(conf)}
                      className={
                        "text-xs " + (keys === "plaintext" ? "text-amber-600 dark:text-amber-500" : "text-muted-foreground")
                      }
                    >
                      {" · "}
                      {keysShort(conf)}
                    </span>
                  )}
                  {(p.account || p.role) && (
                    <span className="block text-xs text-muted-foreground xl:hidden">
                      {[p.account, p.role].filter(Boolean).join(" · ")}
                    </span>
                  )}
                  <span className="block text-xs lg:hidden">
                    <ProfileState p={p} />
                  </span>
                </TableCell>
                <TableCell className="hidden lg:table-cell">
                  <ProfileState p={p} />
                </TableCell>
                <TableCell className="hidden md:table-cell">
                  {p.sso_session ? (
                    <Link href={ssoPath(p.sso_session)} className="underline underline-offset-4">
                      {p.sso_session}
                    </Link>
                  ) : (
                    <span className="text-muted-foreground">-</span>
                  )}
                </TableCell>
                <TableCell className="hidden tabular-nums xl:table-cell">{p.account ?? "-"}</TableCell>
                <TableCell className="hidden xl:table-cell">{p.role ?? "-"}</TableCell>
                <TableCell className="hidden lg:table-cell">
                  <Countdown iso={p.sign_in_expires} now={now} warnMs={warnMs} />
                </TableCell>
                <TableCell className="hidden lg:table-cell">
                  <Countdown iso={p.role_expires} now={now} warnMs={warnMs} />
                </TableCell>
                <TableCell>
                  <div className="flex justify-end gap-1">
                    <Tooltip>
                      <TooltipTrigger asChild>
                        <Button size="icon-sm" variant="ghost" asChild>
                          <Link href={databasesPath(p.profile)} aria-label={`Databases of ${p.profile}`}>
                            <DatabaseIcon />
                          </Link>
                        </Button>
                      </TooltipTrigger>
                      <TooltipContent>Databases</TooltipContent>
                    </Tooltip>
                    {!p.default && p.kind !== "other" && (
                      <Tooltip>
                        <TooltipTrigger asChild>
                          <Button
                            size="icon-sm"
                            variant="ghost"
                            disabled={busy !== null}
                            onClick={() => onDefault(p.profile)}
                            aria-label={`Make ${p.profile} the default`}
                          >
                            {busy === "default:" + p.profile ? <Spinner /> : <StarIcon />}
                          </Button>
                        </TooltipTrigger>
                        <TooltipContent>Default for new shells</TooltipContent>
                      </Tooltip>
                    )}
                    {keys === "plaintext" && (
                      <Tooltip>
                        <TooltipTrigger asChild>
                          <Button
                            size="icon-sm"
                            variant="ghost"
                            onClick={() => onMoveKeys(p.profile)}
                            aria-label={`Move the keys of ${p.profile} to the Keychain`}
                          >
                            <KeyRoundIcon />
                          </Button>
                        </TooltipTrigger>
                        <TooltipContent>Move to Keychain</TooltipContent>
                      </Tooltip>
                    )}
                    {p.kind !== "other" && (
                      <Tooltip>
                        <TooltipTrigger asChild>
                          <Button
                            size="icon-sm"
                            variant="ghost"
                            disabled={busy !== null}
                            onClick={() => onCheck(p.profile)}
                            aria-label={`Check ${p.profile} now`}
                          >
                            {busy === "check:" + p.profile ? <Spinner /> : <RefreshCwIcon />}
                          </Button>
                        </TooltipTrigger>
                        <TooltipContent>Check now (aws sts get-caller-identity)</TooltipContent>
                      </Tooltip>
                    )}
                  </div>
                </TableCell>
              </TableRow>
            )
          })}
        </TableBody>
      </Table>
    </div>
  )
}
