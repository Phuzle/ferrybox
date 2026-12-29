// The shape of a mock scenario. Each fixture file builds one from "now", so
// times (expiries, ages) are always relative to when the mock starts or is
// reset. Every part is typed with the dashboard's own types (src/lib/api.ts,
// keys-api.ts, aws-databases.ts), so a change there that the fixtures no
// longer match fails `bun run typecheck`.

import type { Rotation } from "../../src/lib/key-rotation"
import type { ActivityItem } from "../../src/lib/activity"
import type { AWSHistoryEntry } from "../../src/lib/aws-history"
import type {
  AWSAccounts,
  AWSLogin,
  AWSProfile,
  AWSSSOSession,
  AWSStatus,
  HostsResponse,
  Notification,
  NotificationKind,
  NotifyMode,
  NotifyPref,
  SessionInfo,
  Status,
} from "../../src/lib/api"
import type { AWSCluster, KubeContext, KubeHealth } from "../../src/lib/aws-clusters"
import type { AWSDatabase, AWSInstance, Forward, HistoryEntry, LogLine } from "../../src/lib/aws-databases"
import type { KnownHost } from "../../src/lib/hosts"
import type { MockServer } from "../docker-servers"
import type { MockSetups } from "../setup"
import type { MockSync } from "./sync-data"
import type { MockPast } from "../history"
import type { FoundKey, KeyDetail, KeyJob, Prompt, SecretStore } from "../../src/lib/keys-api"

// One change to ~/.aws/config in the mock's history. undo is what
// reverting it puts back into the mock's state (and takes out); outsideEdit:
// ~/.aws/config was edited outside ferrybox after it; unavailable: its
// backup is gone.
export type MockHistory = {
  entry: AWSHistoryEntry
  undo?: { sso?: AWSSSOSession[]; profiles?: AWSProfile[]; removeSSO?: string[]; removeProfiles?: string[] }
  // A keys.move or keys.restore: reverting it puts the profile's keys
  // back where they were (moved: in the Keychain).
  undoKeys?: { profile: string; moved: boolean }
  diff?: string
  outsideEdit?: boolean
  unavailable?: string
}

export type Fixture = {
  session: SessionInfo
  status: Status
  hosts: HostsResponse
  keys: KeyDetail[]
  sshDir: FoundKey[]
  // Where the daemon keeps private keys (GET /v1/keys secret_store).
  secretStore: SecretStore
  jobs: KeyJob[]
  prompts: Prompt[]
  // Key rotations, newest first (GET /v1/key-rotations; T-90). Absent: none.
  rotations?: Rotation[]
  notifications: Notification[]
  prefs: NotifyPref[]
  aws: {
    status: AWSStatus
    sso: AWSSSOSession[]
    accounts: Record<string, AWSAccounts> // by SSO session
    databases: Record<string, AWSDatabase[]> // by profile
    instances: AWSInstance[]
    // Profiles whose sign-in is gone: their AWS routes answer 409
    // {code: "aws_signed_out"} until a sign-in (POST .../login) succeeds.
    signedOut: string[]
    // Profiles whose role AWS refuses Session Manager (no
    // ssm:StartSession): their tunnels end up "not-allowed".
    notAllowed?: string[]
    // session-manager-plugin is not installed: SSM tunnels end up
    // "needs-tool" without running aws, Try again included.
    noPlugin?: boolean
    // EKS clusters by profile (GET /v1/aws/clusters; T-43).
    clusters?: Record<string, AWSCluster[]>
  }
  // The kubeconfig (GET /v1/kube/contexts; T-43). Absent: kubectl is
  // installed and the kubeconfig has no contexts.
  kube?: MockKube
  forwards: Forward[]
  // The changes ferrybox made to ~/.aws/config, newest first (GET
  // /v1/aws/config/history).
  awsHistory?: MockHistory[]
  // known_hosts entries by host name (GET /v1/hosts/{name}/known-hosts).
  knownHosts?: Record<string, KnownHost[]>
  // Hosts whose server refuses every key: a login check answers
  // auth_failed (POST /v1/hosts/{name}/check).
  loginRefused?: string[]
  // Each forward's log (oldest line first) and connection history (newest
  // entry first), by forward id (T-66; built with dev/fixtures/tunnel-log).
  forwardLogs: Record<number, LogLine[]>
  forwardHistory: Record<number, HistoryEntry[]>
  // A key install or removal asks for the server's password (a held
  // prompt) before it finishes, the first time on each host.
  installAsks: boolean
  // Hosts whose authorized_keys has ferrybox keys only: removing the last
  // of them is refused, unless forced.
  onlyKeys?: string[]
  // Routes that fail, by "METHOD /v1/path" (exact path, no query).
  errors?: Record<string, { status: number; error: string }>
  // Every answer waits this long (the "slow" scenario).
  delayMs?: number
  // Routes that wait longer, by "METHOD pattern" as in mock.ts's routes
  // ("GET /v1/aws/databases"): the ones that ask AWS.
  routeDelayMs?: Record<string, number>
  // Sign-ins already running or ended when the mock starts, by SSO
  // session (GET /v1/aws/sso/{name}/login; they show in the activity).
  signIns?: Record<string, AWSLogin>
  // Background jobs the mock cannot derive from its state (login checks
  // and AWS profile checks running or ended): GET /v1/activity lists them
  // after the sign-ins and the forwards that are switched on.
  activity?: ActivityItem[]
  // What ferrybox remembers (T-97). Absent: a first day.
  past?: MockPast
  // Server setups by host (M4b). Absent: nobody looked yet.
  setups?: MockSetups
  // The servers whose Docker ferrybox looks after (dev/docker-servers.ts).
  dockerServers?: MockServer[]
  // This daemon has monitoring and its alerts (dev/monitor.ts, dev/alerts.ts).
  // Absent: an older one, which answers 404.
  monitor?: boolean
  // Backups (T-82). Absent: no apps.
  sync?: MockSync
  // config.json does not load as it is now (GET /v1/settings problem).
  configProblem?: string
  // Why no terminal opens in this dashboard (GET /v1/terminals reason).
  // Absent: they do.
  terminalsNotHere?: string
  // Confirm tokens are refused once ("unknown, used or expired: ask
  // again"), as when the target changed after the dialog opened.
  staleConfirm?: boolean
}

// The mock's kubeconfig. A context whose health is "checking" settles to
// settle[name] after a couple of GETs, as the daemon's background check;
// kubectl false: kubectl is not installed (contexts are not listed and
// kubectl port-forwards end up "needs-tool").
export type MockKube = {
  file: string
  kubectl: boolean
  install?: string
  contexts: KubeContext[]
  settle?: Record<string, KubeHealth>
}

export type FixtureFn = (now: number) => Fixture

export const iso = (ms: number) => new Date(ms).toISOString()
export const min = 60_000
export const hour = 60 * min
export const day = 24 * hour

const kinds: NotificationKind[] = [
  "prompt.waiting",
  "host.down",
  "host.up",
  "forward.dropped",
  "forward.back",
  "aws.session.expiring",
  "aws.session.expired",
  "key.installed",
  "key.install_failed",
  "sync.backup.failed",
  "sync.backup.late",
  "sync.backup.recovered",
  "sync.test.failed",
  "setup.failed",
  "setup.done",
  "docker.alert",
  "docker.recovered",
  "docker.rule",
  "server.alert",
  "server.recovered",
  "apps.deploy.live",
  "apps.deploy.went_back",
  "apps.deploy.stopped",
  "apps.deploy.broken",
  "apps.deploy.unknown",
  "apps.version.new",
  "apps.cert.renew_failed",
  "apps.cert.expiring",
  "apps.login.expiring",
  "ferrybox.update",
]

const defaultMode: Record<NotificationKind, NotifyMode> = {
  "prompt.waiting": "alert",
  "host.down": "alert",
  "host.up": "in-app",
  "forward.dropped": "alert",
  "forward.back": "in-app",
  "aws.session.expiring": "alert",
  "aws.session.expired": "alert",
  "key.installed": "in-app",
  "key.install_failed": "alert",
  "sync.backup.failed": "alert",
  "sync.backup.late": "alert",
  "sync.backup.recovered": "in-app",
  "sync.test.failed": "alert",
  "setup.failed": "alert",
  "setup.done": "in-app",
  "docker.alert": "alert",
  "docker.recovered": "in-app",
  "docker.rule": "alert",
  "server.alert": "alert",
  "server.recovered": "in-app",
  "apps.deploy.live": "in-app",
  "apps.deploy.went_back": "alert",
  "apps.deploy.stopped": "alert",
  "apps.deploy.broken": "alert",
  "apps.deploy.unknown": "alert",
  "apps.version.new": "in-app",
  "apps.cert.renew_failed": "alert",
  "apps.cert.expiring": "alert",
  "apps.login.expiring": "alert",
  "ferrybox.update": "alert",
}

export function prefs(overrides: Partial<Record<NotificationKind, NotifyMode>> = {}): NotifyPref[] {
  return kinds.map((kind) => ({ kind, mode: overrides[kind] ?? defaultMode[kind], default: defaultMode[kind] }))
}

export function status(now: number): Status {
  return {
    version: "0.1.0-mock",
    commit: "mock",
    namespace: "ferrybox",
    ssh_dir: "~/.ssh/ferrybox",
    pid: 4242,
    started_at: iso(now - 3 * hour),
    uptime_seconds: 3 * 60 * 60,
    workspace: "/Users/you/ferrybox",
    socket: "/Users/you/ferrybox/ferrybox.sock",
    http_addr: "127.0.0.1:7319",
    schema: { core: 3, keys: 2, sshm: 4, notify: 2, sync: 5 },
    terminal: "terminal",
    hold_for: "12h",
    // Up to date, checked two hours ago (the update fixture has a newer
    // release; dev, a development build, has no update check).
    update: {
      current: "0.1.0-mock",
      latest: "0.1.0-mock",
      available: false,
      install_method: "brew",
      checked_at: iso(now - 2 * hour),
    },
  }
}

// cli is a command as the scenario's daemon writes it in its messages.
export const cli = (s: Pick<Fixture, "status">, args: string) => `${s.status.program ?? "ferrybox"} ${args}`

export const signedIn: SessionInfo = { authenticated: true, password_set: true }
