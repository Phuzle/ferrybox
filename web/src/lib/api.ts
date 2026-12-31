// The daemon's HTTP API, as the dashboard uses it. Types mirror the Go
// structs: api.Status, sshm.HostsResponse, web.SessionInfo.

export type Status = {
  version: string
  commit: string
  /** "ferrybox" for the installed ferrybox, "ferrybox-dev" for a development build (lib/namespace). */
  namespace: string
  /** The namespace's folder in ~/.ssh ("~/.ssh/ferrybox-dev"); absent from older daemons (lib/namespace sshFolder). */
  ssh_dir?: string
  /** The start of a command that reaches this daemon, quoted for a shell; absent from older daemons (lib/program). */
  program?: string
  pid: number
  started_at: string
  uptime_seconds: number
  workspace: string
  socket: string
  http_addr: string
  schema: Record<string, number>
  terminal: string
  hold_for: string
  /** The update check; absent on development builds and older daemons. */
  update?: UpdateInfo
}

// UpdateInfo is what the daemon knows about a newer ferrybox (GET
// /v1/status update, POST /v1/update/check).
export type UpdateInfo = {
  current: string
  latest?: string
  available: boolean
  /** "brew": installed with Homebrew; the upgrade runs brew upgrade. */
  install_method: "brew" | "other"
  notes_url?: string
  checked_at?: string
  /** The last check failed. */
  error?: string
  /** Upgraded; the running daemon is still the old version until it restarts. */
  pending_restart?: boolean
  /** What stops an upgrade now (background work that would be cut off). */
  blocked_by?: string[]
  /** A newer version installed on disk that the daemon does not run yet. */
  available_version?: string
  /** The daemon runs as its service and restarts itself into a new version. */
  auto_restart?: boolean
  /** The installed new version does not start. */
  restart_error?: string
  /** An upgrade job runs (GET /v1/update has its log). */
  upgrading?: boolean
  progress?: UpdateProgress
}

/** How far a running upgrade is. The sizes are missing while they are not known. */
export type UpdateProgress = {
  step: "formula" | "download" | "install"
  since: string
  done_bytes?: number
  total_bytes?: number
  bytes_per_second?: number
  /** How long the download has brought nothing. */
  idle_seconds?: number
  cancellable?: boolean
  /** The download has asked GitHub and no byte has come yet. */
  connecting?: boolean
  /** How it is downloaded when not the usual way ("Homebrew downloads it: …"). */
  note?: string
}

// UpdateJob is an upgrade started from the dashboard (GET /v1/update).
export type UpdateJob = {
  running: boolean
  log: string
  error?: string
  started: string
  ended?: string
  cancelled?: boolean
  /** The version brew installed, when it changed. */
  installed?: string
}

export type UpdateState = { update?: UpdateInfo; job?: UpdateJob }

export type HealthState = "up" | "slow" | "down" | "unknown"

export type Health = {
  state: HealthState
  latency_ms?: number
  checked_at?: string
  error?: string
  via?: string
  jump?: Health
}

export type HostStatus = {
  name: string
  source: "config" | "ferrybox"
  file: string
  line: number
  shadowed?: boolean
  hostname: string
  user: string
  port: number
  identity_files?: string[]
  proxy_jump?: string
  proxy_command?: string
  uncertain?: string[]
  group?: string
  container?: string
  health: Health
  // The last login check (POST /v1/hosts/{name}/check) since the daemon
  // started.
  login_check?: LoginCheck
}

// A login check (sshm.LoginCheck): a real ssh login in BatchMode, so it
// never asks anything.
export type LoginResult = "ok" | "auth_failed" | "host_key" | "unreachable" | "error"

export type LoginCheck = {
  result: LoginResult
  message?: string
  duration_ms: number
  checked_at: string
}

export type LinkState = {
  linked: boolean
  file?: string
  line?: number
  at_top: boolean
  problem?: string
}

export type HostsResponse = {
  hosts: HostStatus[]
  link: LinkState
  warnings?: string[]
  config_error?: string
}

// Notifications (internal/notify).
export type NotificationKind =
  | "prompt.waiting"
  | "host.down"
  | "host.up"
  | "forward.dropped"
  | "forward.back"
  | "aws.session.expiring"
  | "aws.session.expired"
  | "key.installed"
  | "key.install_failed"
  | "sync.backup.failed"
  | "sync.backup.late"
  | "sync.backup.recovered"
  | "sync.test.failed"
  | "setup.failed"
  | "setup.done"
  | "docker.alert"
  | "docker.recovered"
  | "docker.rule"
  | "server.alert"
  | "server.recovered"
  | "ferrybox.update"
  | "apps.deploy.live"
  | "apps.deploy.went_back"
  | "apps.deploy.stopped"
  | "apps.deploy.broken"
  | "apps.deploy.unknown"
  | "apps.version.new"
  | "apps.cert.renew_failed"
  | "apps.cert.expiring"
  | "apps.login.expiring"

export type Severity = "info" | "success" | "warning" | "error"

export type Notification = {
  id: number
  kind: NotificationKind
  severity: Severity
  title: string
  body?: string
  link?: string
  key?: string
  count: number
  createdAt: string
  updatedAt: string
  read: boolean
  dismissed: boolean
  alerted?: boolean
}

export type NotificationList = { notifications: Notification[]; unread: number }

export type NotifyMode = "off" | "in-app" | "alert"

export type NotifyPref = {
  kind: NotificationKind
  mode: NotifyMode
  default: NotifyMode
}

// Keys (internal/keys): only the fields the dashboard uses so far.
export type Key = {
  id: string
  name: string
  type: string
  fingerprint: string
  location: string
  // path: a file key's private key file; a security key's handle file.
  path?: string
  hosts: string[]
}

export type KeysResponse = { keys: Key[]; ssh_dir: unknown[] }

// AWS profiles and sign-ins (internal/cloud/aws).
export type AWSProfile = {
  profile: string
  kind: string
  sso_session?: string
  default?: boolean
  healthy: boolean
  needs_sign_in?: boolean
  error?: string
  account?: string
  role?: string
  checked_at?: string
  sign_in_expires?: string
  sign_in_expires_in?: number
  role_expires?: string
  role_expires_in?: number
}

export type AWSSettings = {
  default_profile?: string
  warn_minutes?: number
}

export type AWSStatus = {
  profiles: AWSProfile[]
  settings: AWSSettings
  warn_minutes_effective: number
}

export type AWSOwner = "yours" | "ferrybox"

// An [sso-session] block with its sign-in state (no token, ever).
export type AWSSSOSession = {
  name: string
  start_url: string
  region: string
  scopes?: string[]
  owner: AWSOwner
  line?: number
  token: { session: string; signed_in: boolean; expires_at?: string }
  login_running: boolean
  // The last sign-in the daemon ran for it: running, or how it ended
  // (aws.LoginJSON). Absent when none ran since the daemon started.
  login?: AWSLoginSummary
}

// A sign-in without its output (aws.LoginJSON): GET /v1/aws/sso/logins
// lists them; each SSO session carries its own.
export type AWSLoginSummary = {
  session: string
  running: boolean
  error?: string
  started: string
  ended?: string
  // cancelled: stopped from the dashboard (POST …/login/cancel).
  cancelled?: boolean
  token: { session: string; signed_in: boolean; expires_at?: string }
}

// A sign-in with aws's output (GET /v1/aws/sso/{name}/login).
export type AWSLogin = AWSLoginSummary & { output: string }

export type AWSAccount = {
  id: string
  name: string
  email?: string
  roles: string[]
  error?: string
}

export type AWSAccounts = {
  accounts: AWSAccount[]
  profiles: Record<string, string> // "<account>/<role>" -> profile
  stale: string[]
}

export type AWSRoleProfile = {
  name: string
  session: string
  account_id: string
  role_name: string
  region?: string
}

// The answer to an edit of ~/.aws/config: the diff, and once applied,
// the backup.
export type AWSEdit = {
  file: string
  diff: string
  applied: boolean
  backup?: string
  // The change's history entry, once applied (GET /v1/aws/config/history).
  history?: string
}

export type SessionInfo = {
  authenticated: boolean
  password_set: boolean
  /** "ferrybox", or a development build's namespace ("ferrybox-dev"); absent from older daemons. */
  program?: string
}

export class ApiError extends Error {
  status: number
  // body is the JSON error body, when there was one.
  body?: unknown
  // retryAfter is the Retry-After header, in seconds.
  retryAfter?: number
  constructor(status: number, message: string, body?: unknown, retryAfter?: number) {
    super(message)
    this.status = status
    this.body = body
    this.retryAfter = retryAfter
  }
}

// awsSignedOut: the daemon answered 409 {code: "aws_signed_out"}: the AWS
// sign-in is gone (never a 401, which is the dashboard session).
export function awsSignedOut(e: unknown): boolean {
  return (
    e instanceof ApiError &&
    e.status === 409 &&
    (e.body as { code?: string } | undefined)?.code === "aws_signed_out"
  )
}

// Called when the daemon answers 401: the session ended.
let onSignedOut: () => void = () => {}
export function setSignedOutHandler(f: () => void) {
  onSignedOut = f
}

// changePassword changes the dashboard password. The daemon ends every session
// and gives this browser a new one with the answer. Whatever asked in between
// got a 401 for the old one: that is looked at after the answer.
let changing: Promise<unknown> = Promise.resolve()
export function changePassword(current: string, next: string): Promise<{ signed_out: number }> {
  const answer = request<{ signed_out: number }>("POST", "/v1/auth/password", { current, new: next })
  changing = answer.catch(() => {})
  return answer
}

// Several calls refused at once are said once.
let telling: Promise<void> | undefined
const signedOut = (path: string) => {
  // These say themselves whether the browser is signed in.
  if (["/v1/auth/session", "/v1/auth/login", "/v1/auth/logout"].includes(path)) return
  telling ??= changing.then(() => {
    telling = undefined
    onSignedOut()
  })
}

type SendOptions = { headers?: Record<string, string>; signal?: AbortSignal }

// send asks the daemon and answers what came, its body unread. It rejects
// with an ApiError when the daemon refused.
export async function send(
  method: string,
  path: string,
  body?: unknown,
  { headers, signal }: SendOptions = {}
): Promise<Response> {
  let res: Response
  // A form (files) and a blob (bytes) set their own Content-Type.
  const asIs =
    body === undefined || body instanceof FormData || body instanceof Blob
  try {
    res = await fetch(path, {
      method,
      credentials: "same-origin",
      headers: asIs ? headers : { "Content-Type": "application/json", ...headers },
      body: asIs ? body : JSON.stringify(body),
      signal,
    })
  } catch {
    throw new ApiError(0, "The ferrybox daemon is not answering.")
  }
  if (res.status === 401) signedOut(path)
  if (!res.ok) {
    let message = `${res.status} ${res.statusText}`
    let data: { error?: string } | undefined
    try {
      data = (await res.json()) as { error?: string }
      if (data.error) message = data.error
    } catch {
      // not JSON
    }
    throw new ApiError(res.status, message, data, Number(res.headers.get("Retry-After")) || undefined)
  }
  return res
}

export async function request<T>(
  method: string,
  path: string,
  body?: unknown,
  options?: SendOptions
): Promise<T> {
  const res = await send(method, path, body, options)
  if (res.status === 204) return undefined as T
  return (await res.json()) as T
}

// head asks for path's headers only: it resolves when the daemon would
// answer path, and rejects with an ApiError (its status; a HEAD has no
// message) when not.
export async function head(path: string): Promise<void> {
  let res: Response
  try {
    res = await fetch(path, { method: "HEAD", credentials: "same-origin" })
  } catch {
    throw new ApiError(0, "The ferrybox daemon is not answering.")
  }
  if (res.status === 401) signedOut(path)
  if (!res.ok) throw new ApiError(res.status, `${res.status} ${res.statusText}`)
}

// Confirm is the 409 body of a route that changes nothing until it is sent
// again with ?confirm=<token> (T-47: host removal, the Include line; T-58:
// forward removal).
export type Confirm = { error: string; confirm: string; expires: string; line?: string; file?: string }

export type HostRequest = { name?: string; address: string; user?: string; port?: number; key?: string }

export type HostResponse = { host: HostStatus; link: LinkState }

export type IncludeResponse = { link: LinkState; line: string; file: string; backup?: string; changed: boolean }

// confirmFirst sends a request that answers 409 with a Confirm (or, when
// there is nothing to confirm, a normal answer).
export async function confirmFirst<T>(method: string, path: string, body?: unknown): Promise<{ confirm: Confirm } | { done: T }> {
  try {
    return { done: await request<T>(method, path, body) }
  } catch (e) {
    if (e instanceof ApiError && e.status === 409 && e.body && typeof e.body === "object" && "confirm" in e.body) {
      return { confirm: e.body as Confirm }
    }
    throw e
  }
}

export const api = {
  session: () => request<SessionInfo>("GET", "/v1/auth/session"),
  login: (password: string) =>
    request<void>("POST", "/v1/auth/login", { password }),
  logout: () => request<void>("POST", "/v1/auth/logout"),
  status: () => request<Status>("GET", "/v1/status"),
  hosts: () => request<HostsResponse>("GET", "/v1/hosts"),
  addHost: (h: HostRequest) => request<HostResponse>("POST", "/v1/hosts", h),
  editHost: (name: string, h: HostRequest) => request<HostResponse>("PUT", `/v1/hosts/${encodeURIComponent(name)}`, h),
  // removeHost without a token answers with the Confirm to show; with it,
  // removes the host.
  removeHost: (name: string) => confirmFirst<void>("DELETE", `/v1/hosts/${encodeURIComponent(name)}`),
  confirmRemoveHost: (name: string, token: string) =>
    request<void>("DELETE", `/v1/hosts/${encodeURIComponent(name)}?confirm=${encodeURIComponent(token)}`),
  addInclude: () => confirmFirst<IncludeResponse>("POST", "/v1/ssh/include"),
  confirmAddInclude: (token: string) => request<IncludeResponse>("POST", `/v1/ssh/include?confirm=${encodeURIComponent(token)}`),
  // removeInclude and confirmRemoveInclude take that line out again.
  removeInclude: () => confirmFirst<IncludeResponse>("DELETE", "/v1/ssh/include"),
  confirmRemoveInclude: (token: string) => request<IncludeResponse>("DELETE", `/v1/ssh/include?confirm=${encodeURIComponent(token)}`),
  keys: () => request<KeysResponse>("GET", "/v1/keys"),
  awsStatus: () => request<AWSStatus>("GET", "/v1/aws/status"),
  awsRefresh: (profile = "") =>
    request<AWSStatus>("POST", "/v1/aws/status/refresh", { profile }),
  awsSetDefault: (profile: string) =>
    request<AWSSettings>("PUT", "/v1/aws/settings", { default_profile: profile }),
  awsSSO: () => request<{ sessions: AWSSSOSession[] }>("GET", "/v1/aws/sso"),
  awsAddSSO: (
    session: { name: string; start_url: string; region: string; scopes?: string[] },
    apply = false,
    diff = ""
  ) => request<AWSEdit>("POST", "/v1/aws/sso", { session, apply, diff }),
  awsLogin: (name: string) =>
    request<{ started: boolean }>("POST", `/v1/aws/sso/${encodeURIComponent(name)}/login`),
  awsLoginState: (name: string) =>
    request<AWSLogin>("GET", `/v1/aws/sso/${encodeURIComponent(name)}/login`),
  awsAccounts: (name: string) =>
    request<AWSAccounts>("GET", `/v1/aws/sso/${encodeURIComponent(name)}/accounts`),
  awsAddProfiles: (profiles: AWSRoleProfile[], apply = false, diff = "") =>
    request<AWSEdit>("POST", "/v1/aws/profiles", { profiles, apply, diff }),
  notifications: () =>
    request<NotificationList>("GET", "/v1/notifications?limit=50"),
  readNotification: (id: number) =>
    request<void>("POST", `/v1/notifications/${id}/read`),
  dismissNotification: (id: number) =>
    request<void>("POST", `/v1/notifications/${id}/dismiss`),
  readAllNotifications: () =>
    request<void>("POST", "/v1/notifications/read-all"),
  dismissAllNotifications: () =>
    request<void>("POST", "/v1/notifications/dismiss-all"),
  // This tab shows the page that a desktop notification is about.
  takeShow: (id: string, url: string) =>
    request<void>("POST", `/v1/tabs/show/${encodeURIComponent(id)}`, { url }),
  notifyPrefs: () =>
    request<{ prefs: NotifyPref[] }>("GET", "/v1/notifications/prefs"),
  setNotifyPrefs: (modes: Partial<Record<NotificationKind, NotifyMode>>) =>
    request<{ prefs: NotifyPref[] }>("PUT", "/v1/notifications/prefs", modes),
}

// The live stream of new and updated notifications (server-sent events).
export const notificationStreamURL = "/v1/notifications/stream"

// A "change" event on the same stream (notify.Change): something a screen
// shows changed, so it asks again now instead of at its next poll. Not
// kept, never a toast. "forward.log" and "forward.history" carry the
// forward's id (T-66); the "sync." ones have none (T-81).
export type DaemonChange = {
  kind:
    | "forward.log"
    | "forward.history"
    | "sync.tenants"
    | "sync.snapshots"
    | "sync.tasks"
    | "sync.scrub"
    | (string & {})
  id?: number
}
