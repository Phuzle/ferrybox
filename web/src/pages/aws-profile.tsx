import * as React from "react"
import { DatabaseIcon, KeyRoundIcon, LogInIcon, RefreshCwIcon, StarIcon, UndoIcon } from "lucide-react"

import { Countdown, ProfileState, SignInText, useNow } from "@/components/aws-bits"
import { KeysDialog } from "@/components/aws-keys-dialog"
import { AWSSignInDialog } from "@/components/aws-sign-in"
import { Details, Facts, Failed, Field, Nothing, PageHeader, Reading, Section } from "@/components/page"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import type { AWSStatus } from "@/lib/api"
import { databasesPath } from "@/lib/aws-databases"
import { awsKeys, ssoPath, type AWSProfiles } from "@/lib/aws"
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

  if (!p) {
    return (
      <>
        <PageHeader title={profile} />
        {status.data ? (
          <Nothing>~/.aws has no profile with this name</Nothing>
        ) : status.error ? (
          <Failed title="Could not read the AWS profiles" error={status.error} onRetry={() => void status.refresh()} />
        ) : (
          <Reading what="it" />
        )}
      </>
    )
  }

  const run = async (what: "check" | "default", fn: () => Promise<unknown>) => {
    setBusy(what)
    await fn()
    setBusy(null)
  }
  const region = conf?.region ?? conf?.settings?.find((s) => s.key === "region")?.value

  return (
    <>
      <PageHeader
        title={p.profile}
        summary={
          <span>
            <ProfileState p={p} />
            {p.default && <span className="ml-3">Default for new shells</span>}
          </span>
        }
        actions={
          <>
            {p.kind !== "other" && !p.default && (
              <Button variant="ghost" disabled={busy !== null} onClick={() => run("default", () => setDefaultProfile(p.profile))}>
                {busy === "default" ? <Spinner data-icon="inline-start" /> : <StarIcon data-icon="inline-start" />}
                Make default
              </Button>
            )}
            {p.kind !== "other" && (
              <Button variant="outline" disabled={busy !== null} onClick={() => run("check", () => checkProfile(p.profile))}>
                {busy === "check" ? <Spinner data-icon="inline-start" /> : <RefreshCwIcon data-icon="inline-start" />}
                Check now
              </Button>
            )}
            {p.needs_sign_in && p.sso_session ? (
              <Button onClick={() => setSignIn(p.sso_session)}>
                <LogInIcon data-icon="inline-start" />
                Sign in
              </Button>
            ) : (
              <Button asChild>
                <Link href={databasesPath(p.profile)}>
                  <DatabaseIcon data-icon="inline-start" />
                  Databases
                </Link>
              </Button>
            )}
          </>
        }
      />

      {p.error && !p.healthy && <Failed title={p.needs_sign_in ? "The sign-in has ended" : "The check failed"} error={new Error(p.error)} />}

      <Facts
        items={[
          ["Account", p.account ?? "Not known yet"],
          ["Role", p.role ?? "Not known yet"],
          ...(p.sso_session
            ? ([
                [
                  "Sign-in",
                  <span key="s" className="inline-flex gap-3">
                    <Link href={ssoPath(p.sso_session)} className="underline underline-offset-4">
                      {p.sso_session}
                    </Link>
                    {session && <SignInText session={session} now={now} warnMs={warnMs} />}
                  </span>,
                ],
              ] as [string, React.ReactNode][])
            : []),
          ["Checked", p.checked_at ? timeAgo(p.checked_at, now) : "Not yet"],
        ]}
      />

      {keysState(conf) && (
        <Section title="Keys">
        <Field label="Kept in">
          <span className="flex flex-wrap items-center gap-2">
              <span className={keysState(conf) === "plaintext" ? "text-warn-text" : undefined}>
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
        </Field>
        </Section>
      )}

      <Details>
        <Section title="Profile">
          <Field label="Kind">{p.kind}</Field>
          <Field label="Role session">{p.role_expires ? <Countdown iso={p.role_expires} now={now} warnMs={warnMs} /> : "None kept"}</Field>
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
      </Details>

      {keysDialog && <KeysDialog profile={p.profile} action={keysDialog} onClose={() => setKeysDialog(undefined)} />}
      {signIn && (
        <AWSSignInDialog session={signIn} onClose={() => setSignIn(undefined)} onDone={() => setSignIn(undefined)} />
      )}
    </>
  )
}
