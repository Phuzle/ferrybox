// The AWS SSO sessions and profiles (internal/cloud/aws, T-38, T-39, T-51)
// as the dashboard reads them: the query cache's keys, the routes the
// pages call, their own pages' paths (convention 2), the filtered lists
// they link to (convention 1), and the command box's providers
// (convention 6). No React here, so bun test drives it.

import { CloudIcon, LogInIcon, ShieldCheckIcon } from "lucide-react"

import {
  request,
  type AWSLoginSummary,
  type AWSOwner,
  type AWSProfile,
  type AWSSSOSession,
  type AWSStatus,
} from "@/lib/api"
import { registerCommandProvider } from "@/lib/commands"
import { buildPath, withSearch } from "@/lib/paths"
import type { QueryCache } from "@/lib/query"

// A setting of a profile as ~/.aws/config has it (aws.Setting); secret
// values come as the daemon's placeholder, never the secret.
export type AWSSetting = { key: string; value: string; sub?: string[]; line: number }

// A profile's configuration (aws.ProfileJSON, GET /v1/aws/profiles): what
// the files say, where the status says what aws answered.
export type AWSProfileConfig = {
  name: string
  owner: AWSOwner
  kind: string
  region?: string
  sso_session?: string
  sso_start_url?: string
  account_id?: string
  role_name?: string
  role_arn?: string
  settings?: AWSSetting[]
  // "<file>:<line>" of its sections.
  files: string[]
  // Where its static keys are (T-44): "plaintext" in keys_file, or
  // "ferrybox" (the Keychain, read through its credential_process in
  // keys_file). Absent when it has none.
  keys?: "plaintext" | "ferrybox"
  keys_file?: string
}

export type AWSProfiles = { profiles: AWSProfileConfig[]; warnings: string[] }

export type AWSLogout = { signed_out: boolean; removed: number }

const enc = encodeURIComponent

// The query cache's keys: every one is under "/v1/aws", which mutations
// invalidate whole (a sign-in changes what every AWS route answers).
export const awsKeys = {
  all: "/v1/aws",
  status: "/v1/aws/status",
  sso: "/v1/aws/sso",
  profiles: "/v1/aws/profiles",
  accounts: (session: string) => `/v1/aws/sso/${enc(session)}/accounts`,
  logins: "/v1/aws/sso/logins",
}

export const awsApi = {
  // refresh asks aws again about one profile ("" is all of them).
  refresh: (profile = "") => request<AWSStatus>("POST", "/v1/aws/status/refresh", { profile }),
  // logout signs out of one SSO session on this machine: its cached
  // token and its profiles' cached role credentials go.
  logout: (session: string) => request<AWSLogout>("POST", `/v1/aws/sso/${enc(session)}/logout`),
  // logins lists the sign-ins the daemon runs or ran (the last of each
  // session), newest first.
  logins: () => request<{ logins: AWSLoginSummary[] }>("GET", awsKeys.logins),
  // cancelLogin stops a running sign-in (aws is killed); it then ends
  // with "sign-in cancelled". 409 when it had already ended.
  cancelLogin: (session: string) =>
    request<{ cancelled: boolean; login: AWSLoginSummary }>("POST", `/v1/aws/sso/${enc(session)}/login/cancel`),
}

// ---- paths

export const ssoListPath = "/aws/sso"
export const ssoPattern = "/aws/sso/:name"
export const profilePattern = "/aws/sessions/:profile"

// ssoPath is an SSO session's own page; signIn opens its sign-in at once
// (the command box's "Sign in to <session>").
export function ssoPath(name: string, opts: { signIn?: boolean } = {}) {
  return withSearch(buildPath(ssoPattern, { name }), { signin: opts.signIn ? "1" : undefined })
}

// profilePath is a profile's own page.
export function profilePath(profile: string) {
  return buildPath(profilePattern, { profile })
}

// profilesPath is the Sessions list, filtered to one SSO session's
// profiles when sso is given.
export function profilesPath(sso?: string) {
  return withSearch("/aws/sessions", { sso })
}

// ---- state

// A sign-in's state, from its token and the clock.
export type SignInState = "signed-in" | "expiring" | "expired" | "signed-out"

export function signInState(s: Pick<AWSSSOSession, "token">, now: number, warnMs: number): SignInState {
  const at = s.token.expires_at ? new Date(s.token.expires_at).getTime() : 0
  if (!at) return "signed-out"
  if (at <= now) return "expired"
  if (!s.token.signed_in) return "signed-out"
  if (at - now < warnMs) return "expiring"
  return "signed-in"
}

// signingIn: the daemon is running a sign-in for s (also after a reload,
// or once its dialog was hidden).
export function signingIn(s: Pick<AWSSSOSession, "login_running" | "login">): boolean {
  return s.login?.running ?? s.login_running
}

// lastSignInError is how s's last sign-in failed, when it did and no
// token came since (a cancel is not a failure).
export function lastSignInError(s: Pick<AWSSSOSession, "login" | "token">): string | undefined {
  const l = s.login
  if (!l || l.running || !l.error || l.cancelled || s.token.signed_in) return undefined
  return l.error
}

export const signInWords: Record<SignInState, string> = {
  "signed-in": "Signed in",
  expiring: "Ends soon",
  expired: "Ended",
  "signed-out": "Signed out",
}

// profilesOf are the profiles that use SSO session name.
export function profilesOf(profiles: AWSProfile[] | undefined, name: string): AWSProfile[] {
  return (profiles ?? []).filter((p) => p.sso_session === name)
}

// ---- command box

// ssoCommands: each SSO session the cache knows, and an action to sign in
// to it. The key is matched exactly: a session's accounts are cached under
// it too (/v1/aws/sso/<name>/accounts), and have no sessions.
export function ssoCommands(cache: QueryCache) {
  return cache.data<{ sessions: AWSSSOSession[] }>((k) => k === awsKeys.sso).flatMap(({ data }) =>
    data.sessions.flatMap((s) => [
      {
        id: `aws-sso:${s.name}`,
        group: "SSO sessions",
        label: s.name,
        hint: s.region,
        keywords: [s.start_url, "sso", "aws"],
        icon: ShieldCheckIcon,
        href: ssoPath(s.name),
      },
      {
        id: `act:aws-sso-sign-in:${s.name}`,
        group: "Actions",
        label: `Sign in to ${s.name}`,
        keywords: ["aws", "sso", "login", "sign in"],
        icon: LogInIcon,
        href: ssoPath(s.name, { signIn: true }),
      },
    ])
  )
}

// profileCommands: each AWS profile the cache knows, to its own page.
export function profileCommands(cache: QueryCache) {
  return cache.data<AWSStatus>((k) => k === awsKeys.status).flatMap(({ data }) =>
    data.profiles.map((p) => ({
      id: `aws-profile:${p.profile}`,
      group: "AWS profiles",
      label: p.profile,
      hint: [p.account, p.sso_session].filter(Boolean).join(" · ") || p.kind,
      keywords: [p.role, p.sso_session, p.account, "profile", "session"].filter((x): x is string => !!x),
      icon: CloudIcon,
      href: profilePath(p.profile),
    }))
  )
}

registerCommandProvider("aws-sso", ssoCommands)
registerCommandProvider("aws-profiles", profileCommands)

// profileWords is what aws last answered for a profile. A check that failed
// is not always a refusal: aws may not have been reached.
export function profileWords(p: Pick<AWSProfile, "healthy" | "needs_sign_in" | "checked_at" | "error" | "kind">): string {
  if (p.healthy) return "Signed in"
  if (p.needs_sign_in) return "Sign in"
  if (!p.checked_at && !p.error) return "Not checked"
  return p.kind === "other" ? "No credentials" : "Check failed"
}
