import * as React from "react"
import {
  ArrowLeftIcon,
  CircleXIcon,
  CloudIcon,
  DatabaseIcon,
  KeyRoundIcon,
  LogInIcon,
  RefreshCwIcon,
  StarIcon,
  UndoIcon,
} from "lucide-react"

import { Countdown, Field, OwnerBadge, ProfileState, Section, SignInText, useNow } from "@/components/aws-bits"
import { KeysDialog } from "@/components/aws-keys-dialog"
import { AWSSignInDialog } from "@/components/aws-sign-in"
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
import type { AWSStatus } from "@/lib/api"
import { databasesPath } from "@/lib/aws-databases"
import { awsKeys, profilesPath, ssoPath, type AWSProfiles } from "@/lib/aws"
import { keysLabel, keysState, type KeysAction } from "@/lib/aws-keys"
import { sentence, timeAgo } from "@/lib/format"
import { Link } from "@/lib/router"
import { useQuery } from "@/lib/use-query"
import { checkProfile, setDefaultProfile } from "@/pages/aws-sessions"
import type { SSOList } from "@/pages/aws-sso"

// AWSProfilePage is one AWS profile's own page (/aws/sessions/:profile,
// convention 2): who aws says you are with it, its credentials, what
// ~/.aws/config says, and links to its SSO session and its databases.
export function AWSProfilePage({ profile }: { profile: string }) {
  const status = useQuery<AWSStatus>(awsKeys.status, { pollMs: 15_000 })
  const config = useQuery<AWSProfiles>(awsKeys.profiles)
  const sso = useQuery<SSOList>(awsKeys.sso, { pollMs: 15_000 })
  const now = useNow()
  const [busy, setBusy] = React.useState<"check" | "default" | null>(null)
  const [signIn, setSignIn] = React.useState<string>()
  const [keysDialog, setKeysDialog] = React.useState<KeysAction>()

  const p = status.data?.profiles.find((x) => x.profile === profile)
  const conf = config.data?.profiles.find((x) => x.name === profile)
  const session = p?.sso_session ? sso.data?.sessions.find((s) => s.name === p.sso_session) : undefined
  const warnMs = (status.data?.warn_minutes_effective ?? 15) * 60_000

  if (!status.data) {
    return status.error ? (
      <Alert variant="destructive">
        <CircleXIcon />
        <AlertTitle>Could not read the AWS profiles</AlertTitle>
        <AlertDescription>{sentence(status.error.message)}</AlertDescription>
      </Alert>
    ) : (
      <div className="flex max-w-4xl flex-col gap-4">
        <Skeleton className="h-10 w-64" />
        <Skeleton className="h-40" />
      </div>
    )
  }
  if (!p) {
    return (
      <Empty className="flex-1">
        <EmptyHeader>
          <EmptyMedia variant="icon">
            <CloudIcon />
          </EmptyMedia>
          <EmptyTitle>No AWS profile {profile}</EmptyTitle>
          <EmptyDescription>~/.aws/config and ~/.aws/credentials have no profile by that name.</EmptyDescription>
        </EmptyHeader>
        <EmptyContent>
          <Button variant="outline" asChild>
            <Link href={profilesPath()}>
              <ArrowLeftIcon data-icon="inline-start" />
              AWS sessions
            </Link>
          </Button>
        </EmptyContent>
      </Empty>
    )
  }

  const run = async (what: "check" | "default", fn: () => Promise<unknown>) => {
    setBusy(what)
    await fn()
    setBusy(null)
  }
  const region = conf?.region ?? conf?.settings?.find((s) => s.key === "region")?.value

  return (
    <div className="flex max-w-4xl flex-col gap-8">
      <header className="flex flex-wrap items-start justify-between gap-4">
        <div className="flex min-w-0 flex-col gap-1">
          <div className="flex flex-wrap items-center gap-2">
            <h1 className="truncate text-3xl font-semibold tracking-tight">{p.profile}</h1>
            <Badge variant="outline">{p.kind}</Badge>
            {p.default && <Badge>default</Badge>}
            <OwnerBadge owner={conf?.owner} />
          </div>
          <div className="text-muted-foreground">
            <ProfileState p={p} />
          </div>
        </div>
        <div className="flex flex-wrap gap-2">
          {p.needs_sign_in && p.sso_session && (
            <Button onClick={() => setSignIn(p.sso_session)}>
              <LogInIcon data-icon="inline-start" />
              Sign in to {p.sso_session}
            </Button>
          )}
          {p.kind !== "other" && (
            <Button variant="outline" disabled={busy !== null} onClick={() => run("check", () => checkProfile(p.profile))}>
              {busy === "check" ? <Spinner data-icon="inline-start" /> : <RefreshCwIcon data-icon="inline-start" />}
              Check now
            </Button>
          )}
          {!p.default && p.kind !== "other" && (
            <Button
              variant="outline"
              disabled={busy !== null}
              onClick={() => run("default", () => setDefaultProfile(p.profile))}
            >
              {busy === "default" ? <Spinner data-icon="inline-start" /> : <StarIcon data-icon="inline-start" />}
              Make default
            </Button>
          )}
          <Button variant="outline" asChild>
            <Link href={databasesPath(p.profile)}>
              <DatabaseIcon data-icon="inline-start" />
              Databases
            </Link>
          </Button>
        </div>
      </header>

      <Section title="Identity">
        <Field label="Account">
          {p.account ? <span className="tabular-nums">{p.account}</span> : <span className="text-muted-foreground">not known yet</span>}
        </Field>
        <Field label="Role">{p.role ?? <span className="text-muted-foreground">not known yet</span>}</Field>
        <Field label="Checked">
          {p.checked_at ? (
            <span title={new Date(p.checked_at).toLocaleString()}>
              {timeAgo(p.checked_at, now)} (aws sts get-caller-identity)
            </span>
          ) : (
            <span className="text-muted-foreground">not checked yet</span>
          )}
        </Field>
        {p.error && (
          <Field label="Last error">
            <span className="text-destructive">{sentence(p.error)}</span>
          </Field>
        )}
      </Section>

      <Section title="Credentials">
        <Field label="State">
          <ProfileState p={p} />
        </Field>
        {p.sso_session && (
          <Field label="SSO sign-in">
            {session ? (
              <SignInText session={session} now={now} warnMs={warnMs} />
            ) : (
              <Countdown iso={p.sign_in_expires} now={now} warnMs={warnMs} />
            )}
          </Field>
        )}
        <Field label="Role session">
          {p.role_expires ? (
            <Countdown iso={p.role_expires} now={now} warnMs={warnMs} />
          ) : (
            <span className="text-muted-foreground">none cached</span>
          )}
        </Field>
        <Field label="Keys">
          {keysState(conf) ? (
            <span className="flex flex-wrap items-center gap-2">
              <span className={keysState(conf) === "plaintext" ? "text-amber-600 dark:text-amber-500" : undefined}>
                {keysLabel(conf)}
              </span>
              {keysState(conf) === "plaintext" ? (
                <Button size="sm" variant="outline" onClick={() => setKeysDialog("move")}>
                  <KeyRoundIcon data-icon="inline-start" />
                  Move to Keychain
                </Button>
              ) : (
                <Button size="sm" variant="ghost" onClick={() => setKeysDialog("restore")}>
                  <UndoIcon data-icon="inline-start" />
                  Put back in the file
                </Button>
              )}
            </span>
          ) : (
            <span className="text-muted-foreground">Stay with the AWS CLI; ferrybox shows only their state.</span>
          )}
        </Field>
      </Section>

      <Section title="Configuration">
        <Field label="Kind">{p.kind}</Field>
        <Field label="SSO session">
          {p.sso_session ? (
            <Link href={ssoPath(p.sso_session)} className="underline underline-offset-4">
              {p.sso_session}
            </Link>
          ) : (
            <span className="text-muted-foreground">none</span>
          )}
        </Field>
        <Field label="Region">{region ?? <span className="text-muted-foreground">not set</span>}</Field>
        {conf?.role_arn && (
          <Field label="Role ARN">
            <span className="break-all font-mono text-xs">{conf.role_arn}</span>
          </Field>
        )}
        <Field label="Defined in">
          {conf?.files.length ? (
            <span className="flex flex-col font-mono text-xs">
              {conf.files.map((f) => (
                <span key={f}>{f}</span>
              ))}
            </span>
          ) : (
            <span className="text-muted-foreground">{config.error ? sentence(config.error.message) : "…"}</span>
          )}
        </Field>
        {conf?.settings && conf.settings.length > 0 && (
          <Field label="Settings">
            <span className="flex flex-col gap-0.5 font-mono text-xs">
              {conf.settings.map((s) => (
                <span key={`${s.line}:${s.key}`} className="break-all">
                  {s.key} = {s.value}
                </span>
              ))}
            </span>
          </Field>
        )}
      </Section>

      <Section title="Links">
        <Field label="Databases">
          <Link href={databasesPath(p.profile)} className="underline underline-offset-4">
            Databases of {p.profile}
          </Link>
        </Field>
        {p.sso_session && (
          <Field label="Same sign-in">
            <Link href={profilesPath(p.sso_session)} className="underline underline-offset-4">
              Every profile of {p.sso_session}
            </Link>
          </Field>
        )}
      </Section>

      {keysDialog && <KeysDialog profile={p.profile} action={keysDialog} onClose={() => setKeysDialog(undefined)} />}
      {signIn && (
        <AWSSignInDialog session={signIn} onClose={() => setSignIn(undefined)} onDone={() => setSignIn(undefined)} />
      )}
    </div>
  )
}
