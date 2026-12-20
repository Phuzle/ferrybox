// The daemon routes behind the AWS Databases screen. Types mirror the Go
// structs: aws.Database, aws.Instance (T-42), sshm.ForwardStatus,
// sshm.AddForwardRequest and sshm.RemoveForwardConfirm (T-16, T-41, T-58).
// The forwards routes are on HTTP behind the session (T-58); the daemon
// takes only loopback forwards from the dashboard. There is no IAM token
// here: the browser never receives one; the screen shows
// `fbx aws db token` instead.

import { DatabaseIcon } from "lucide-react"

import {
  ApiError,
  confirmFirst,
  request,
  type AWSLogin,
  type AWSProfile,
  type Confirm,
} from "@/lib/api"
import { profilePath } from "@/lib/aws"
import { registerCommandProvider } from "@/lib/commands"
import { buildPath, withSearch } from "@/lib/paths"

export type AWSDatabase = {
  id: string
  kind: "instance" | "cluster"
  engine: string
  engine_version?: string
  status: string
  host?: string
  port?: number
  reader?: string
  db_name?: string
  master_user?: string
  iam_auth: boolean
  // The engine signs in with an IAM token: false for DocumentDB and
  // Neptune, which are listed (and tunnelled to) but get no token.
  iam_token: boolean
  public?: boolean
  vpc?: string
  cluster?: string
}

export type AWSDatabases = {
  profile: string
  region?: string
  databases: AWSDatabase[]
}

// An EC2 instance with an online SSM agent, to tunnel through.
export type AWSInstance = {
  id: string
  name?: string
  vpc?: string
  subnet?: string
  private_ip?: string
  platform?: string
  same_vpc?: boolean
}

export type AWSTunnels = {
  database: AWSDatabase
  // The region forwards to it must run in (from its endpoint).
  region?: string
  instances: AWSInstance[]
}

export type ForwardState =
  | "off"
  | "starting"
  | "connected"
  | "retrying"
  | "port-in-use"
  | "waiting-for-you"
  | "needs-aws-sign-in"
  // AWS refused the session (access denied): the profile's role lacks a
  // permission. Not retried until the profile changes or it is switched
  // on again; lastError says what is missing (sshm.NotAllowedError).
  | "not-allowed"
  // A program the tunnel needs is not installed (session-manager-plugin):
  // aws is not run and it is not retried until it is switched on again
  // (Try again), which looks for it again. needsTool and install say
  // which program and the command that installs it.
  | "needs-tool"
  | "not-running"

// The command that installs session-manager-plugin (a Homebrew cask), for
// a daemon that does not send Forward.install.
export const ssmPluginInstall = "brew install --cask session-manager-plugin"

// The command that installs kubectl, for a daemon that does not send it.
export const kubectlInstall = "brew install kubectl"

// toolInstall is what a needs-tool tunnel lacks and the command that
// installs it, else undefined.
export function toolInstall(
  f: Forward
): { tool: string; command: string } | undefined {
  if (f.state !== "needs-tool") return undefined
  const kubectl = f.via === "kubectl"
  return {
    tool: f.needsTool || (kubectl ? "kubectl" : "session-manager-plugin"),
    command: f.install || (kubectl ? kubectlInstall : ssmPluginInstall),
  }
}

// forwardNoun is what the dashboard calls a forward in its toasts and
// dialogs: a kubectl port-forward, or a tunnel (SSM, ssh).
export function forwardNoun(f: Pick<Forward, "via">): string {
  return f.via === "kubectl" ? "port-forward" : "tunnel"
}

export type Forward = {
  id: number
  // The AWS profile, for an SSM forward; the kubeconfig context, for a
  // kubectl port-forward (via "kubectl").
  host: string
  kind: string
  bindAddr?: string
  bindPort: number
  targetHost?: string
  targetPort?: number
  via?: string
  instance?: string
  region?: string
  public?: boolean
  enabled: boolean
  created: string
  state: ForwardState
  since?: string
  retries: number
  lastError?: string
  lastErrorAt?: string
  nextTry?: string
  warning?: string
  // In "needs-tool": the program that is not installed, and the command
  // that installs it.
  needsTool?: string
  install?: string
  // profileMissing: an SSM tunnel whose AWS profile is gone from
  // ~/.aws/config (its SSO session was deleted). It cannot be switched on
  // until it is given another profile.
  profileMissing?: boolean
  // A kubectl port-forward (via "kubectl", T-54): the namespace (absent:
  // the context's default) and "svc/<name>" or "pod/<name>"; bindPort and
  // targetPort are LOCAL:REMOTE, there is no targetHost.
  namespace?: string
  resource?: string
  // The context's AWS profile and EKS cluster name, when its credentials
  // come from aws eks get-token (status only: links, sign-in).
  awsProfile?: string
  kubeCluster?: string
}

// The body of POST /v1/forwards/{id}/profile.
export type SetProfileRequest = { profile: string }

// A forward's log (sshm.LogLine, sshm.LogResponse, T-66): ferrybox's own
// lines and what ssh, aws and session-manager-plugin wrote, secrets
// hidden by the daemon. Oldest first; next is the id to ask after.
export type LogStream = "ferrybox" | "stdout" | "stderr"

export type LogLine = {
  id: number
  at: string
  stream: LogStream
  text: string
}

// enabled: whether the forward is switched on (daemons since T-78); the
// page goes by the forwards list.
export type TunnelLog = { lines: LogLine[]; next: number; enabled?: boolean }

// A forward's connection history (sshm.HistoryEntry), newest first.
export type HistoryEvent =
  | "starting"
  | "connected"
  | "failed"
  | "dropped"
  | "restarted"
  | "not-allowed"
  | "needs-tool"
  | "stopped"
  | "profile-changed"

export type HistoryEntry = {
  id: number
  at: string
  event: HistoryEvent
  localPort?: number
  profile?: string
  // durationMs: how long it had been connected (dropped, restarted, stopped).
  durationMs?: number
  reason?: string
  // count > 1: the same failure in a row, the latest at lastAt.
  count: number
  lastAt?: string
}

export type TunnelHistory = { entries: HistoryEntry[] }

// logKeep is how many lines the daemon keeps (sshm.LogKeep); the page
// keeps as many.
export const logKeep = 500

// mergeLog adds the lines after old (an answer to ?since=old.next) and
// keeps the newest keep.
export function mergeLog(old: TunnelLog | undefined, more: TunnelLog, keep = logKeep): TunnelLog {
  if (!old) return { lines: more.lines.slice(-keep), next: more.next }
  const seen = old.lines.length ? old.lines[old.lines.length - 1].id : 0
  const lines = [...old.lines, ...more.lines.filter((l) => l.id > seen)].slice(-keep)
  return { lines, next: Math.max(old.next, more.next) }
}

// livePollMs is how often a tunnel's log and history are asked for
// besides the daemon's change events: only while it is switched on. A
// switched-off tunnel's log stops (T-78): no poll, and nothing to show
// until it is on again.
export const livePollMs = 15_000
export const tunnelPollMs = (enabled: boolean) => (enabled ? livePollMs : undefined)

// logStoppedAt is when a switched-off tunnel's log stopped: its last log
// line, or its newest "stopped" history entry if that is later; nothing
// while it is on, or with no log.
export function logStoppedAt(
  enabled: boolean,
  lines: LogLine[],
  history?: HistoryEntry[]
): string | undefined {
  if (enabled || lines.length === 0) return undefined
  const last = lines[lines.length - 1].at
  const stopped = history?.find((e) => e.event === "stopped")?.at
  // An older stop (lines came after it) is not this one.
  return stopped && new Date(stopped).getTime() > new Date(last).getTime() ? stopped : last
}

// The answer to POST /v1/forwards.
export type AddForwardResponse = { forward: Forward; warning?: string }

// The 409 body of a first DELETE /v1/forwards/{id}.
export type RemoveForwardConfirm = Confirm & { forward: Forward }

// A sign-in's state (GET /v1/aws/sso/{name}/login); kept here too for
// the pages that import it from this file.
export type { AWSLogin }

function q(profile: string, refresh: boolean) {
  const p = new URLSearchParams({ profile })
  if (refresh) p.set("refresh", "1")
  return p.toString()
}

const enc = encodeURIComponent

// The query cache's keys for these routes (lib/query: a key is the API
// path a plain GET uses).
export const awsDBKeys = {
  status: "/v1/aws/status",
  // every profile's list, for invalidation and the command box
  lists: "/v1/aws/databases?",
  list: (profile: string) => `/v1/aws/databases?${q(profile, false)}`,
  forwards: "/v1/forwards",
  log: (id: number) => `/v1/forwards/${id}/log`,
  history: (id: number) => `/v1/forwards/${id}/history`,
}

export const awsDB = {
  // list without refresh GETs awsDBKeys.list(profile); with it, the daemon
  // asks AWS again instead of answering from its one-minute cache.
  list: (profile: string, refresh = false) =>
    request<AWSDatabases>("GET", refresh ? `/v1/aws/databases?${q(profile, true)}` : awsDBKeys.list(profile)),
  tunnels: (profile: string, id: string, refresh = false) =>
    request<AWSTunnels>(
      "GET",
      `/v1/aws/databases/${enc(id)}/tunnels?${q(profile, refresh)}`
    ),
  forwards: () => request<{ forwards: Forward[] }>("GET", "/v1/forwards"),
  openTunnel: (
    profile: string,
    instance: string,
    spec: string,
    region?: string
  ) =>
    request<AddForwardResponse>("POST", "/v1/forwards", {
      via: "ssm",
      host: profile,
      kind: "L",
      instance,
      spec,
      region: region || undefined,
    }),
  switchForward: (id: number, on: boolean) =>
    request<Forward>("POST", `/v1/forwards/${id}/${on ? "on" : "off"}`),
  // setForwardProfile runs an SSM forward as another AWS profile
  // (sshm.SetProfileRequest); it starts again if it is on.
  setForwardProfile: (id: number, profile: string) =>
    request<Forward>("POST", `/v1/forwards/${id}/profile`, {
      profile,
    } satisfies SetProfileRequest),
  // removeForward changes nothing: it answers with the token to confirm
  // (or, from an older daemon, has already removed it).
  removeForward: (id: number) =>
    confirmFirst<unknown>("DELETE", `/v1/forwards/${id}`) as Promise<
      { confirm: RemoveForwardConfirm } | { done: unknown }
    >,
  confirmRemoveForward: (id: number, token: string) =>
    request<unknown>("DELETE", `/v1/forwards/${id}?confirm=${enc(token)}`),
  // log is a forward's log: the newest lines, or with since those after
  // the line with that id.
  log: (id: number, since?: number) =>
    request<TunnelLog>("GET", since ? `${awsDBKeys.log(id)}?since=${since}` : awsDBKeys.log(id)),
  history: (id: number) => request<TunnelHistory>("GET", awsDBKeys.history(id)),
  login: (session: string) =>
    request<{ started: boolean }>("POST", `/v1/aws/sso/${enc(session)}/login`),
  loginState: (session: string) =>
    request<AWSLogin>("GET", `/v1/aws/sso/${enc(session)}/login`),
}

// routeMissing is true when the daemon has no such route on HTTP (it is
// socket-only, or older): Go's mux answers a plain "404 page not found" or
// 405, not one of our JSON errors.
export function routeMissing(e: unknown): boolean {
  return (
    e instanceof ApiError &&
    (e.status === 405 || (e.status === 404 && e.message.startsWith("404")))
  )
}

// TunnelProfiles are the profiles a tunnel can run as, in the order the
// Open tunnel dialog shows them: the profile the databases are listed
// with (the default), the other SSO profiles in its account, then the
// rest (other SSO profiles first).
export type TunnelProfiles = {
  listing?: AWSProfile
  sameAccount: AWSProfile[]
  others: AWSProfile[]
}

export function tunnelProfiles(
  profiles: AWSProfile[],
  listing: string
): TunnelProfiles {
  const me = profiles.find((p) => p.profile === listing)
  const byName = (a: AWSProfile, b: AWSProfile) =>
    a.profile.localeCompare(b.profile)
  const rest = profiles.filter((p) => p.profile !== listing)
  const same = (p: AWSProfile) =>
    p.kind === "sso" && !!me?.account && p.account === me.account
  return {
    listing: me,
    sameAccount: rest.filter(same).sort(byName),
    others: rest
      .filter((p) => !same(p))
      .sort((a, b) =>
        a.kind === "sso" && b.kind !== "sso"
          ? -1
          : b.kind === "sso" && a.kind !== "sso"
            ? 1
            : byName(a, b)
      ),
  }
}

// readOnlyRole: a role named like a read-only one, which usually may not
// start Session Manager sessions.
export function readOnlyRole(role?: string) {
  return !!role && /read-?only|view-?only/i.test(role)
}

// The profile a database's tunnel last ran as, per listing profile and
// database: a name, never a secret, kept in this browser only.
const tunnelProfileKey = (listing: string, db: string) =>
  `ferrybox.tunnel-profile:${listing}/${db}`

export function rememberedTunnelProfile(listing: string, db: string) {
  try {
    return localStorage.getItem(tunnelProfileKey(listing, db)) ?? undefined
  } catch {
    return undefined
  }
}

export function rememberTunnelProfile(
  listing: string,
  db: string,
  profile: string
) {
  try {
    if (profile === listing)
      localStorage.removeItem(tunnelProfileKey(listing, db))
    else localStorage.setItem(tunnelProfileKey(listing, db), profile)
  } catch {
    // storage off (private mode): the dialog starts from the default
  }
}

// databasePath is a database's own page (convention 2). The profile it is
// listed with is in the query, as on the list (convention 1); kind only
// for a cluster, whose id may also name an instance.
export const databasePattern = "/aws/databases/:id"

export function databasePath(profile: string, d: Pick<AWSDatabase, "id" | "kind">) {
  return withSearch(buildPath(databasePattern, { id: d.id }), {
    profile,
    kind: d.kind === "cluster" ? "cluster" : undefined,
  })
}

export function databasesPath(profile?: string) {
  return withSearch("/aws/databases", { profile })
}

// sessionPath is an AWS profile's own page (its sign-in, identity and
// links), /aws/sessions/:profile.
export function sessionPath(profile: string) {
  return profilePath(profile)
}

// tunnelLocal is the address clients of a tunnel connect to.
export function tunnelLocal(f: Pick<Forward, "bindAddr" | "bindPort">) {
  const a = f.bindAddr && f.bindAddr !== "127.0.0.1" ? f.bindAddr : "localhost"
  return `${a.includes(":") ? `[${a}]` : a}:${f.bindPort}`
}

// The command box finds every database of every profile whose list the
// dashboard has loaded (profiles themselves: lib/aws.ts).
registerCommandProvider("aws-databases", (cache) =>
  cache.data<AWSDatabases>(awsDBKeys.lists).flatMap(({ data }) =>
    data.databases.map((d) => ({
      id: `aws-db:${data.profile}/${d.kind}/${d.id}`,
      group: "Databases",
      label: d.id,
      hint: `${d.engine} · ${data.profile}`,
      keywords: [d.host, d.db_name, d.cluster, d.kind].filter((x): x is string => !!x),
      icon: DatabaseIcon,
      href: databasePath(data.profile, d),
    }))
  )
)
