// A mock of the ferrybox daemon's HTTP API, for looking at dashboard screens
// in a browser without running ferrybox, ssh or aws at all:
//
//	bun run mock        # this server, on 127.0.0.1:7499 (MOCK_PORT)
//	bun run dev:mock    # vite, with /v1 proxied to it
//
// Pick a scenario with ?fixture=<name> on the page's address (it is read
// from the Referer and kept in a cookie), or for every client with
// POST /__mock/fixture?name=<name>. Scenarios are in dev/fixtures. State
// (hosts added, keys removed, notifications read) lives in memory per
// scenario until POST /__mock/reset or a restart.
//
// POST /__mock/event pushes a notification down the SSE stream (a toast):
//
//	curl -X POST 127.0.0.1:7499/__mock/event -d '{"title":"web-prod is down","kind":"host.down","severity":"error"}'
//
// With "forward" it writes to that tunnel's log instead (and, with
// "event", its history), and sends the change event a database's page
// follows live (T-66):
//
//	curl -X POST 127.0.0.1:7499/__mock/event -d '{"forward":1,"line":"Connection accepted for session [me-1]","stream":"stdout"}'
//	curl -X POST 127.0.0.1:7499/__mock/event -d '{"forward":1,"event":"dropped","line":"exit status 1: connection reset by peer"}'
//
// Routes the real daemon keeps off HTTP (SocketOnly) are served too, so
// screens that will need them can be looked at; MOCK_STRICT=1 answers them
// 404 as the daemon's HTTP listener does. The host check (login test) is
// on HTTP since T-68. The forwards routes are on HTTP since T-58 (loopback forwards only; DELETE
// asks for a confirm token first). The IAM token route is not mocked: the
// browser never gets a token. EKS clusters, the kubeconfig's contexts
// (health "checking" settles after a couple of polls) and kubectl
// port-forwards (POST /v1/forwards with via "kubectl") are mocked too
// (T-43, T-54; fixtures eks and nokubectl show every state).
//
// This file and dev/fixtures are never imported by src/, so they are not in
// the production build or the Go embed.

import { alertsRoutes } from "./alerts"
import { appsRoutes } from "./apps"
import { dnsRoutes } from "./dns"
import { cancelCleanup, cancelCompose, cancelDockerRun, dockerActivity, dockerRoutes } from "./docker"
import { hostsHistory, isRange, storageHistory, timeline, tunnelsHistory } from "./history"
import type {
  AWSEdit,
  AWSLogin,
  AWSLoginSummary,
  Confirm,
  HostRequest,
  HostStatus,
  IncludeResponse,
  LoginCheck,
  Notification,
  NotificationKind,
  NotifyMode,
  Severity,
  UpdateJob,
} from "../src/lib/api"
import type { ActivityAction, ActivityItem, ActivityList, ActivityState } from "../src/lib/activity"
import { sizeText, type DropInfo, type DropStarted } from "../src/lib/drop"
import { fixtures } from "./fixtures"
import type {
  AddForwardResponse,
  Forward,
  HistoryEntry,
  LogStream,
  RemoveForwardConfirm,
  SetProfileRequest,
  TunnelHistory,
  TunnelLog,
} from "../src/lib/aws-databases"
import type { AWSLogout, AWSProfileConfig, AWSProfiles, AWSSetting } from "../src/lib/aws"
import type { KeysAction, KeysPreview, KeysResult } from "../src/lib/aws-keys"
import type {
  AWSConflict,
  AWSHistoryEntry,
  AWSNotice,
  AWSRevertPreview,
  AWSRevertResult,
  AWSSectionChange,
  AWSTunnelRef,
  SSODeletePreview,
  SSODeleteResult,
} from "../src/lib/aws-history"
import type { HostKnownHosts } from "../src/lib/hosts"
import type { HostConfirm, KeyDetail, KeyJob, KeyList, KeyType } from "../src/lib/keys-api"
import { noPluginMessage } from "./fixtures/tunnel-log"
import { noSync } from "./fixtures/sync-data"
import { cli, iso, type Fixture, type MockHistory, type MockKube } from "./fixtures/types"
import { pullCLI, type PullChange } from "./pulls"
import { answeredMonitor, monitorRoutes } from "./monitor"
import { answeredRotation, cancelRotation, rotating, rotationActivity, rotationRoutes } from "./rotation"
import { cancelSetup, setupActivity, setupRoutes } from "./setup"
import { answerDraft } from "./drafts"
import { settingsRoutes, type MockSettings } from "./settings"
import { endTerminals, terminalRoutes, type MockTerminals } from "./terminals"
import { appOut, syncAct, syncActivity, syncRoutes } from "./sync"
import type { KubeconfigConfirm, KubeconfigResult, KubeContext, KubeContexts, RemoveContextAsk } from "../src/lib/aws-clusters"

const port = Number(Bun.env.MOCK_PORT ?? 7499)
const strict = Bun.env.MOCK_STRICT === "1"
let defaultScenario = Bun.env.MOCK_FIXTURE ?? "default"
if (!fixtures[defaultScenario]) throw new Error(`MOCK_FIXTURE: no fixture ${defaultScenario}`)

// The dashboard's window for answering a held prompt (T-49).
const promptWindow = 2 * 60_000
const confirmFor = 2 * 60_000
const cookieName = "mock_fixture"

type Client = { send: (text: string) => boolean; close: () => void }

type State = Fixture & {
  name: string
  startedAt: number
  confirms: Map<string, { target: string; expires: number }>
  refusedOnce: Set<string>
  // Hosts that took a password since the mock started: ssh asks once.
  answered: Set<string>
  logins: Map<string, AWSLogin>
  // The timers that finish running sign-ins (cleared by a cancel).
  loginTimers: Map<string, ReturnType<typeof setTimeout>>
  // Finished activity dismissed, by id: the updated time it had.
  dismissedActivity: Map<string, string>
  // The upgrade started from the dashboard (GET /v1/update job).
  updateJob?: UpdateJob
  clients: Set<Client>
  nextId: number
  history: MockHistory[]
  // How many more GET /v1/kube/contexts a "checking" context waits before
  // it settles, by context name.
  kubeWaits: Map<string, number>
  // Drop folders saved, by host (T-89).
  dropFolders?: Record<string, string>
  // Settings > General (dev/settings.ts).
  settings?: MockSettings
  // The terminals of the one browser session there is (dev/terminals.ts).
  terminals?: MockTerminals
  // Profiles whose static keys were moved into the Keychain (T-44).
  movedKeys: Set<string>
}

// The download of the mock's upgrade, by scenario of MOCK_UPGRADE: it takes
// about 12 s, or with "slow" goes at 9 KB/s, with "stalled" stops halfway,
// or with "failed" ferrybox cannot download it and brew fails as it does.
const upgradeSize = 9_603_159
const upgradeMode = Bun.env.MOCK_UPGRADE ?? ""
let upgradeTimer: ReturnType<typeof setInterval> | undefined

// startUpgrade runs the upgrade job step by step, then the "daemon" waits
// for its restart and comes back as the new version.
function startUpgrade(s: State) {
  const job: UpdateJob = { running: true, log: "$ git -C /opt/homebrew/Library/Taps/phuzle/homebrew-tap pull --ff-only --quiet\n", started: iso(Date.now()) }
  s.updateJob = job
  const u = s.status.update!
  const latest = (u.latest ?? "0.2.0").replace(/^v/, "")
  u.upgrading = true
  u.progress = { step: "formula", since: iso(Date.now()), cancellable: true }
  let tick = 0
  let moved = 0
  upgradeTimer = setInterval(() => {
    tick++
    const p = u.progress!
    if (p.step === "formula" && tick === 3) {
      job.log += `$ brew upgrade phuzle/tap/ferrybox\n==> Fetching phuzle/tap/ferrybox\n`
      u.progress = { step: "download", since: iso(Date.now()), cancellable: true, done_bytes: 0, total_bytes: upgradeSize, idle_seconds: 0 }
      moved = tick
    } else if (p.step === "download" && upgradeMode === "failed") {
      if (tick === 4) Object.assign(p, { connecting: true })
      if (tick === 6) {
        job.log += `==> ferrybox could not download it (GitHub answered 503 Service Unavailable); Homebrew downloads it now\n`
        Object.assign(p, { note: "Homebrew downloads it: GitHub answered 503 Service Unavailable" })
      }
      if (tick === 9) {
        clearInterval(upgradeTimer)
        const error = `Error: Failed to download resource "ferrybox (${latest})"`
        job.log += `$ brew upgrade phuzle/tap/ferrybox\n==> Downloading https://github.com/Phuzle/ferrybox/releases/download/v${latest}/ferrybox_${latest}_darwin_arm64.tar.gz\n${error}\nDownload failed: https://github.com/Phuzle/ferrybox/releases/download/v${latest}/ferrybox_${latest}_darwin_arm64.tar.gz\n`
        Object.assign(job, { running: false, ended: iso(Date.now()), error: `${error} (brew upgrade phuzle/tap/ferrybox: exit status 1)` })
        Object.assign(u, { upgrading: false, progress: undefined })
      }
    } else if (p.step === "download") {
      const rate = upgradeMode === "slow" ? 9_000 : 800_000
      const stop = upgradeMode === "stalled" && (p.done_bytes ?? 0) > upgradeSize * 0.25
      if (!stop) moved = tick
      Object.assign(p, { done_bytes: Math.min(upgradeSize, (p.done_bytes ?? 0) + (stop ? 0 : rate)), bytes_per_second: stop ? undefined : rate, idle_seconds: (tick - moved) * (upgradeMode === "stalled" ? 5 : 1) })
      if (p.done_bytes === upgradeSize) {
        job.log += `==> Upgrading 1 outdated package:\nphuzle/tap/ferrybox ${u.current} -> ${latest}\n`
        u.progress = { step: "install", since: iso(Date.now()) }
        tick = 1000
      }
    } else if (p.step === "install" && tick === 1003) {
      clearInterval(upgradeTimer)
      job.log += `🍺  /opt/homebrew/Cellar/ferrybox/${latest}: 9 files, 31.2MB\n`
      Object.assign(job, { running: false, ended: iso(Date.now()), installed: latest })
      Object.assign(u, { upgrading: false, progress: undefined, available: false, pending_restart: true, available_version: latest })
      setTimeout(() => {
        s.status = { ...s.status, version: latest, update: { ...u, current: latest, pending_restart: false, available_version: undefined } }
      }, 3000)
    }
  }, 1000)
}

function cancelUpgrade(s: State) {
  clearInterval(upgradeTimer)
  Object.assign(s.updateJob!, { running: false, cancelled: true, ended: iso(Date.now()) })
  Object.assign(s.status.update!, { upgrading: false, progress: undefined })
}

const states = new Map<string, State>()

function load(name: string): State {
  const now = Date.now()
  const f = fixtures[name](now)
  const ids = f.notifications.map((n) => n.id)
  const copy = structuredClone(f)
  return {
    ...copy,
    name,
    startedAt: now,
    confirms: new Map(),
    refusedOnce: new Set(),
    answered: new Set(),
    logins: new Map(Object.entries(copy.signIns ?? {})),
    loginTimers: new Map(),
    dismissedActivity: new Map(),
    clients: states.get(name)?.clients ?? new Set(),
    nextId: Math.max(100, ...ids) + 1,
    history: copy.awsHistory ?? [],
    kubeWaits: new Map(),
    movedKeys: new Set(),
  }
}

function state(name: string): State {
  let s = states.get(name)
  if (!s) {
    s = load(name)
    states.set(name, s)
  }
  return s
}

// ---- answers

const enc = new TextEncoder()

function json(status: number, body: unknown, headers: Record<string, string> = {}): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json", "Cache-Control": "no-store", ...headers },
  })
}

const fail = (status: number, error: string, extra: Record<string, unknown> = {}) => json(status, { error, ...extra })

// loginSummary is a sign-in without its output (aws.LoginJSON).
// eslint-disable-next-line @typescript-eslint/no-unused-vars
const loginSummary = ({ output, ...l }: AWSLogin): AWSLoginSummary => l

const noContent = () => new Response(null, { status: 204 })

// Go's mux answers an unknown route in plain text; screens tell "no such
// route" (routeMissing) from a JSON 404 by it.
const notFound = () => new Response("404 page not found\n", { status: 404, headers: { "Content-Type": "text/plain; charset=utf-8" } })

const signedOut = (profile: string) =>
  fail(409, `the AWS sign-in for ${profile} has ended; sign in again`, { code: "aws_signed_out", profile })

const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms))

const token = () => crypto.randomUUID().replaceAll("-", "")

// startLogin is the daemon's `aws sso login`: it waits on the browser for
// 3 s, then signs in (unless cancelled from the activity).
function startLogin(s: State, name: string) {
  const ss = s.aws.sso.find((x) => x.name === name)
  if (!ss) return
  // A start URL with "slow" in it waits a minute (time to Hide, reload
  // and cancel).
  const wait = ss.start_url.includes("slow") ? 60_000 : 3000
  const login: AWSLogin = {
    session: ss.name,
    running: true,
    output:
      "Attempting to automatically open the SSO authorization page in your default browser.\n" +
      `If the browser does not open, open the following URL:\n\nhttps://device.sso.eu-west-1.amazonaws.com/?user_code=MOCK-CODE\n(mock: signing in in ${wait / 1000} s)\n`,
    started: iso(Date.now()),
    token: ss.token,
  }
  s.logins.set(ss.name, login)
  ss.login_running = true
  s.loginTimers.set(
    ss.name,
    setTimeout(() => {
      s.loginTimers.delete(ss.name)
      const exp = Date.now() + 8 * 3600_000
      ss.token = { session: ss.name, signed_in: true, expires_at: iso(exp) }
      ss.login_running = false
      Object.assign(login, { running: false, ended: iso(Date.now()), token: ss.token, output: login.output + "Successfully signed in.\n" })
      for (const p of s.aws.status.profiles) {
        if (p.sso_session !== ss.name) continue
        Object.assign(p, { healthy: true, needs_sign_in: false, error: undefined, sign_in_expires: iso(exp), sign_in_expires_in: 8 * 3600, checked_at: iso(Date.now()) })
        s.aws.signedOut = s.aws.signedOut.filter((x) => x !== p.profile)
        for (const f of s.forwards) if (f.host === p.profile && f.state === "needs-aws-sign-in") Object.assign(f, { state: "connected", since: iso(Date.now()) })
      }
      for (const n of s.notifications) if (n.key === `aws:session:${ss.name}`) n.dismissed = true
    }, wait)
  )
}

// cancelLogin ends a running sign-in, as Watcher.CancelLogin.
function cancelLogin(s: State, name: string): boolean {
  const login = s.logins.get(name)
  if (!login?.running) return false
  clearTimeout(s.loginTimers.get(name))
  s.loginTimers.delete(name)
  Object.assign(login, { running: false, ended: iso(Date.now()), cancelled: true, error: "sign-in cancelled" })
  const ss = s.aws.sso.find((x) => x.name === name)
  if (ss) ss.login_running = false
  return true
}

// ---- activity (internal/activity), from the mock's state as the daemon
// builds it from its subsystems', plus the fixture's other jobs.

const activityKeep = 10 * 60_000

const forwardActivity: Record<string, ActivityState> = {
  starting: "running",
  connected: "up",
  retrying: "retrying",
  "port-in-use": "retrying",
  "waiting-for-you": "waiting",
  "needs-aws-sign-in": "waiting",
  "not-allowed": "failed",
  "needs-tool": "failed",
}

// syncOf is the scenario's backups (none when the fixture has none).
const syncOf = (s: State) => (s.sync ??= noSync(s.startedAt))

function activityItems(s: State): ActivityItem[] {
  const out: ActivityItem[] = []
  for (const [name, l] of s.logins) {
    const it: ActivityItem = {
      id: `sso-login:${name}`,
      kind: "sso-login",
      ref: name,
      title: `Sign in to ${name}`,
      state: "done",
      started: l.started,
      updated: l.ended ?? l.started,
      link: `/aws/sso/${encodeURIComponent(name)}`,
      actions: [],
    }
    if (l.running) {
      const waiting = l.output.includes("https://")
      Object.assign(it, { state: waiting ? "waiting" : "running", detail: waiting ? "Waiting for you to approve in the browser" : "Starting aws sso login", actions: ["cancel"] })
    } else if (l.error === "sign-in cancelled") {
      Object.assign(it, { state: "stopped", detail: "Cancelled", actions: ["retry"] })
    } else if (l.error) {
      Object.assign(it, { state: "failed", detail: l.error, actions: ["retry"] })
    } else {
      it.detail = "Signed in"
    }
    out.push(it)
  }
  for (const f of s.forwards) {
    if (!f.enabled) continue
    const state = forwardActivity[f.state] ?? "retrying"
    const ssm = f.via === "ssm"
    const kubectl = f.via === "kubectl"
    const target = f.targetHost?.split(".")[0] || f.instance
    const local = `${f.bindAddr || "localhost"}:${f.bindPort}`
    const detail =
      f.state === "connected"
        ? `Connected, listening on ${local}`
        : f.state === "waiting-for-you"
          ? `ssh asked a question: answer it on Home or with ${cli(s, "prompts")}`
          : f.state === "needs-aws-sign-in"
            ? `Needs an AWS sign-in for profile ${forwardProfile(f)}`
            : f.state === "starting"
              ? "Connecting"
              : f.lastError
    const started = f.since ?? iso(s.startedAt)
    out.push({
      id: `forward:${f.id}`,
      // A kubectl port-forward is a "forward" too, as the daemon says
      // (T-54); a forward of another via as a kind the dashboard may not
      // know yet.
      kind: !f.via || ssm || kubectl ? "forward" : `${f.via}-forward`,
      ref: String(f.id),
      title: kubectl
        ? `Port-forward to ${f.resource} on ${f.kubeCluster ?? f.host}`
        : ssm
          ? `Tunnel to ${target} via ${f.host}`
          : `Forward -${f.kind} ${f.bindPort}${f.kind === "D" ? "" : `:${f.targetHost}:${f.targetPort}`} through ${f.host}`,
      detail,
      state,
      started,
      updated: f.lastErrorAt ?? started,
      link: kubectl
        ? kubectlLink(f)
        : ssm
          ? `/aws/databases/${encodeURIComponent(target ?? "")}?profile=${encodeURIComponent(f.host)}`
          : `/tunnels/${f.id}`,
      actions: state === "up" || state === "running" || f.state === "waiting-for-you" ? ["stop"] : ["retry", "stop"],
    })
  }
  out.push(...(s.activity ?? []), ...syncActivity(syncOf(s)), ...rotationActivity(s), ...setupActivity(s), ...dockerActivity())
  return out
}

// startDrop adds a drop's job (sshm.Drops), which ends after 5 s.
function startDrop(s: State, h: HostStatus, folder: string, files: { name: string; size: number }[]): DropStarted {
  const now = iso(Date.now())
  const bytes = files.reduce((n, f) => n + f.size, 0)
  const what = files.length === 1 ? "1 file" : `${files.length} files`
  const job: ActivityItem = {
    id: `drop:${s.nextId++}`,
    kind: "drop",
    ref: h.name,
    title: `Drop ${files.length === 1 ? files[0].name : what} on ${h.name}`,
    detail: "Connecting",
    state: "running",
    started: now,
    updated: now,
    link: `/ssh/hosts/${encodeURIComponent(h.name)}`,
    actions: ["cancel"],
  }
  ;(s.activity ??= []).push(job)
  const taken = files.filter((f) => f.name.includes("taken")).map((f) => f.name)
  const step = (ms: number, change: () => Partial<ActivityItem>) =>
    setTimeout(() => {
      if (job.state === "running") Object.assign(job, change(), { updated: iso(Date.now()) })
    }, ms)
  const ends = (state: ActivityState, detail: string) => (): Partial<ActivityItem> => ({ state, detail, actions: [] })
  if (h.health.state === "down") step(1000, ends("failed", `ssh: connect to host ${h.hostname} port ${h.port}: Connection refused`))
  else if (taken.length) step(1000, ends("failed", `already in ${h.name}:${folder}, and not overwritten: ${taken.join(", ")}`))
  for (let i = 1; i < 5; i++)
    step(i * 1000, () => ({ detail: `Sending to ${h.name}:${folder}: ${sizeText((bytes * i) / 5)} of ${sizeText(bytes)} (${i * 20}%)` }))
  step(5000, ends("done", `${what} sent to ${h.name}:${folder}`))
  return { activity: job.id, host: h.name, folder, files: files.length, bytes }
}

const finished = (st: ActivityState) => st === "failed" || st === "done" || st === "stopped"

// activityList is GET /v1/activity: finished jobs older than 10 minutes or
// dismissed are left out, the rest can be dismissed.
function activityList(s: State): ActivityList {
  const now = Date.now()
  const items: ActivityItem[] = []
  for (const it of activityItems(s)) {
    if (finished(it.state)) {
      if (now - Date.parse(it.updated) > activityKeep) continue
      const d = s.dismissedActivity.get(it.id)
      if (d && Date.parse(it.updated) <= Date.parse(d)) continue
      items.push({ ...it, actions: [...it.actions.filter((a) => a !== "dismiss"), "dismiss"] })
    } else {
      items.push(it)
    }
  }
  return { items, running: items.filter((i) => i.state === "running" || i.state === "waiting" || i.state === "retrying").length }
}

// activityAct is POST /v1/activity/{id}/{action}.
function activityAct(s: State, id: string, action: ActivityAction): Response {
  if (!["cancel", "stop", "retry", "dismiss"].includes(action)) return fail(400, `unknown action "${action}": cancel, stop, retry or dismiss`)
  const it = activityList(s).items.find((i) => i.id === id)
  if (!it) return fail(404, `no such activity: ${id}`)
  if (!it.actions.includes(action)) {
    return fail(409, action === "dismiss" ? `that action is not available: ${it.title} is still running; cancel or stop it first` : `that action is not available: ${it.title} cannot be ${action === "stop" ? "stopped" : action + "ed"} now`)
  }
  const now = iso(Date.now())
  if (action === "dismiss") {
    s.dismissedActivity.set(id, it.updated)
  } else if (it.kind === "sso-login") {
    if (action === "cancel") cancelLogin(s, it.ref)
    else startLogin(s, it.ref)
  } else if (it.kind === "forward" || it.kind.endsWith("-forward")) {
    const f = s.forwards.find((x) => String(x.id) === it.ref)!
    if (action === "stop") Object.assign(f, { enabled: false, state: "off", since: undefined })
    else {
      Object.assign(f, { state: "starting", lastError: undefined, lastErrorAt: undefined, since: now })
      setTimeout(() => {
        if (f.enabled && f.state === "starting") Object.assign(f, { state: "connected", since: iso(Date.now()), retries: 0 })
      }, 1500)
    }
  } else if (it.kind === "key-rotation") {
    cancelRotation(s, it.ref)
  } else if (it.kind === "server-setup") {
    cancelSetup(s, it.ref)
  } else if (it.kind === "docker-run") {
    cancelDockerRun(it.ref)
  } else if (it.kind === "docker-compose") {
    cancelCompose(it.ref)
  } else if (it.kind === "docker-cleanup") {
    cancelCleanup(it.ref)
  } else if (it.kind.startsWith("sync-")) {
    syncAct(syncOf(s), it.id, it.ref, action, (kind) => syncChange(s, kind))
    syncChange(s, "sync.tasks")
  } else {
    const extra = s.activity?.find((x) => x.id === id)
    if (extra && action === "cancel") Object.assign(extra, { state: "stopped", detail: "Cancelled", updated: now, actions: [] })
    if (extra && action === "retry") Object.assign(extra, { state: "running", started: now, updated: now, actions: ["cancel"] })
    if (extra && action === "stop") s.activity = s.activity?.filter((x) => x !== extra)
  }
  return json(200, activityList(s))
}

// ---- routes

type Ctx = {
  req: Request
  url: URL
  s: State
  p: Record<string, string>
  body: <T>() => Promise<T>
}

type Route = {
  method: string
  pattern: string
  socketOnly?: boolean
  handle: (c: Ctx) => Response | Promise<Response>
}

function match(pattern: string, path: string): Record<string, string> | undefined {
  const a = pattern.split("/")
  const b = path.split("/")
  if (a.length !== b.length) return undefined
  const p: Record<string, string> = {}
  for (let i = 0; i < a.length; i++) {
    if (a[i].startsWith("{")) {
      if (!b[i]) return undefined
      p[a[i].slice(1, -1)] = decodeURIComponent(b[i])
    } else if (a[i] !== b[i]) {
      return undefined
    }
  }
  return p
}

// confirmed is the daemon's confirm-token check (T-47, T-46): with no
// ?confirm= it answers 409 with a new token from ask; with a token for
// target it answers nothing (undefined) and the change goes ahead.
function confirmed(
  c: Ctx,
  target: string,
  ask: (confirm: string, expires: string) => Response,
  extra: Record<string, unknown> = {}
): Response | undefined {
  const now = Date.now()
  for (const [t, v] of c.s.confirms) if (v.expires < now) c.s.confirms.delete(t)
  const sent = c.url.searchParams.get("confirm")
  if (!sent) {
    const t = token()
    c.s.confirms.set(t, { target, expires: now + confirmFor })
    return ask(t, iso(now + confirmFor))
  }
  const v = c.s.confirms.get(sent)
  c.s.confirms.delete(sent)
  const stale = "that confirmation is unknown, used, expired or for something else: ask again"
  if (!v || v.target !== target) return fail(409, stale, extra)
  if (c.s.staleConfirm && !c.s.refusedOnce.has(target)) {
    c.s.refusedOnce.add(target)
    return fail(409, stale, extra)
  }
  return undefined
}

// notify keeps a notification and sends it down the stream, as the daemon's
// notify.Service.Post does: a kind set to Off is neither kept nor sent.
function notify(
  s: State,
  n: { kind: NotificationKind; severity: Severity; title: string; body?: string; link?: string; key?: string }
): Notification | undefined {
  if (s.prefs.find((p) => p.kind === n.kind)?.mode === "off") return undefined
  const now = iso(Date.now())
  let out = n.key ? s.notifications.find((x) => x.key === n.key && !x.dismissed) : undefined
  if (out) {
    Object.assign(out, n, { count: out.count + 1, updatedAt: now, read: false })
  } else {
    out = { id: s.nextId++, ...n, count: 1, createdAt: now, updatedAt: now, read: false, dismissed: false }
    s.notifications.unshift(out)
  }
  const data = `event: notification\nid: ${out.id}\ndata: ${JSON.stringify(out)}\n\n`
  for (const cl of s.clients) if (!cl.send(data)) s.clients.delete(cl)
  return out
}

// ---- tunnel logs and history (T-66), as sshm.Forwards writes them

const stamp = (ms = Date.now()) => new Date(ms).toISOString()

// change sends a "change" event down the stream, as notify.Service.Changed.
function change(s: State, kind: "forward.log" | "forward.history", id: number) {
  const data = `event: change\ndata: ${JSON.stringify({ kind, id })}\n\n`
  for (const cl of s.clients) if (!cl.send(data)) s.clients.delete(cl)
}

// syncChange is a Sync change event: no id (T-81).
function syncChange(s: State, kind: string) {
  const data = `event: change\ndata: ${JSON.stringify({ kind })}\n\n`
  for (const cl of s.clients) if (!cl.send(data)) s.clients.delete(cl)
}

const lastId = (xs: { id: number }[]) => Math.max(0, ...xs.map((x) => x.id))

function logLine(s: State, f: Forward, stream: LogStream, text: string) {
  const all = Object.values(s.forwardLogs).flat()
  const lines = (s.forwardLogs[f.id] ??= [])
  lines.push({ id: lastId(all) + 1, at: stamp(), stream, text })
  if (lines.length > 500) lines.splice(0, lines.length - 500)
  change(s, "forward.log", f.id)
}

function historyEntry(s: State, f: Forward, e: Omit<HistoryEntry, "id" | "at" | "count">, line?: string) {
  const all = Object.values(s.forwardHistory).flat()
  const list = (s.forwardHistory[f.id] ??= [])
  const last = list[0]
  if (e.event === "failed" && last?.event === "failed" && last.reason === e.reason) {
    last.count++
    last.lastAt = stamp()
  } else {
    list.unshift({ ...e, id: lastId(all) + 1, at: stamp(), count: 1 })
    if (list.length > 200) list.length = 200
  }
  change(s, "forward.history", f.id)
  if (line) logLine(s, f, "ferrybox", line)
}

const upFor = (f: Forward) => (f.state === "connected" && f.since ? Date.now() - new Date(f.since).getTime() : 0)

// kubeOf is the scenario's kubeconfig (an empty one with kubectl when the
// fixture has none).
function kubeOf(s: State): MockKube {
  return (s.kube ??= { file: "/Users/you/.kube/config", kubectl: true, contexts: [] })
}

// forwardProfile is the AWS profile a forward's sign-in comes from: an SSM
// tunnel's own, a kubectl port-forward's context's.
const forwardProfile = (f: Forward) => (f.via === "kubectl" ? f.awsProfile : f.host)

// kubectlLink is where a kubectl port-forward's notification and activity
// open (notify.Page's link for it).
const kubectlLink = (f: Forward) =>
  f.kubeCluster && f.awsProfile
    ? `/aws/clusters/${encodeURIComponent(f.kubeCluster)}?profile=${encodeURIComponent(f.awsProfile)}`
    : "/aws/clusters"

function describe(f: Forward) {
  if (f.via === "kubectl")
    return `localhost:${f.bindPort} to ${f.resource}:${f.targetPort}${f.namespace ? ` in ${f.namespace}` : ""} with kubectl, context ${f.host}`
  return f.via === "ssm"
    ? `localhost:${f.bindPort} to ${f.targetHost}:${f.targetPort} through ${f.instance} as AWS profile ${f.host}${f.region ? ` in ${f.region}` : ""}`
    : `-${f.kind} ${f.bindPort}${f.kind === "D" ? "" : `:${f.targetHost}:${f.targetPort}`} through ${f.host}`
}

// deniedMessage is what the daemon says of an SSM forward AWS refused
// (sshm.NotAllowedError), from aws's AccessDeniedException.
function deniedMessage(s: State, f: Forward): string {
  const p = s.aws.status.profiles.find((x) => x.profile === f.host)
  const who =
    p?.role && p.account ? ` (role ${p.role} in account ${p.account})` : p?.role ? ` (role ${p.role})` : ""
  return (
    `AWS did not allow profile ${f.host}${who} to start this tunnel: it may not use ssm:StartSession on instance ${f.instance}. ` +
    `A tunnel needs ssm:StartSession on instance ${f.instance} and on the document AWS-StartPortForwardingSessionToRemoteHost. ` +
    "Pick a profile whose role allows that."
  )
}

// startTunnel runs a forward that was just added, switched on or given
// another profile: connected after a moment, or, for a profile AWS refuses,
// not-allowed with one notification and no retries.
function startTunnel(s: State, f: Forward) {
  Object.assign(f, {
    state: "starting",
    since: undefined,
    retries: 0,
    lastError: undefined,
    lastErrorAt: undefined,
    nextTry: undefined,
    needsTool: undefined,
    install: undefined,
  })
  historyEntry(s, f, { event: "starting", localPort: f.bindPort, profile: f.via === "ssm" ? f.host : undefined }, `Starting ${describe(f)}`)
  setTimeout(() => {
    if (!f.enabled || f.state !== "starting") return
    if (f.via === "kubectl") {
      startKubectl(s, f)
      return
    }
    if (f.via === "ssm" && s.aws.noPlugin) {
      // As the daemon: no session-manager-plugin, so aws is not run.
      Object.assign(f, {
        state: "needs-tool",
        retries: 1,
        lastError: noPluginMessage,
        lastErrorAt: iso(Date.now()),
        needsTool: "session-manager-plugin",
        install: "brew install --cask session-manager-plugin",
      })
      historyEntry(
        s,
        f,
        { event: "needs-tool", reason: f.lastError },
        `Cannot start: ${f.lastError}. Not retried until it is switched on again.`
      )
      notify(s, {
        kind: "forward.dropped",
        severity: "error",
        title: "ferrybox: session-manager-plugin is not installed",
        body: "Tunnels through AWS Session Manager need it. Install it with: brew install --cask session-manager-plugin, then press Try again on the tunnel.",
        link: `/aws/databases/${encodeURIComponent(f.targetHost?.split(".")[0] ?? "")}?profile=${encodeURIComponent(f.host)}`,
        key: "tool:session-manager-plugin",
      })
    } else if (f.via === "ssm" && s.aws.notAllowed?.includes(f.host)) {
      Object.assign(f, { state: "not-allowed", retries: 1, lastError: deniedMessage(s, f), lastErrorAt: iso(Date.now()) })
      logLine(
        s,
        f,
        "stderr",
        `aws: [ERROR]: An error occurred (AccessDeniedException) when calling the StartSession operation: User: arn:aws:sts::444455556666:assumed-role/AWSReservedSSO_ReadOnly_0123456789abcdef/you@example.com is not authorized to perform: ssm:StartSession on resource: arn:aws:ec2:eu-west-1:444455556666:instance/${f.instance}`
      )
      historyEntry(
        s,
        f,
        { event: "not-allowed", reason: f.lastError },
        `Not allowed by AWS: ${f.lastError} Not retried until it is changed or switched on again.`
      )
      notify(s, {
        kind: "forward.dropped",
        severity: "error",
        title: `ferrybox: AWS did not allow the tunnel through ${f.host}`,
        body: `${f.lastError} ferrybox does not retry it until you change its profile or switch it on again.`,
        link: `/aws/databases/${encodeURIComponent(f.targetHost?.split(".")[0] ?? "")}?profile=${encodeURIComponent(f.host)}`,
        key: `forward:${f.id}`,
      })
    } else if (!f.via && s.hosts.hosts.find((h) => h.name === f.host && !h.shadowed)?.health.state === "down") {
      // An ssh forward through a host that does not answer: ssh fails and
      // the daemon tries again with backoff.
      const h = s.hosts.hosts.find((x) => x.name === f.host && !x.shadowed)!
      const reason = `exit status 255: ssh: connect to host ${h.hostname} port ${h.port || 22}: ${h.health.error?.split(": ").pop() ?? "Connection refused"}`
      Object.assign(f, { state: "retrying", retries: 1, lastError: reason, lastErrorAt: iso(Date.now()), nextTry: iso(Date.now() + 30_000) })
      logLine(s, f, "stderr", reason.replace(/^exit status 255: /, ""))
      historyEntry(s, f, { event: "failed", reason }, `Could not connect: ${reason}. Trying again in 30s.`)
    } else {
      Object.assign(f, { state: "connected", since: iso(Date.now()) })
      if (!f.via) logLine(s, f, "stderr", `Authenticated to ${f.host} using "publickey".`)
      if (f.via === "ssm") {
        const id = `me-${Date.now().toString(16)}`
        logLine(s, f, "stdout", `Starting session with SessionId: ${id}`)
        logLine(s, f, "stdout", `Port ${f.bindPort} opened for sessionId ${id}.`)
        logLine(s, f, "stdout", "Waiting for connections...")
      }
      historyEntry(s, f, { event: "connected", localPort: f.bindPort }, `Connected: listening on localhost:${f.bindPort}`)
    }
  }, 1500)
}

// startKubectl is how a kubectl port-forward that is starting turns out:
// needs-tool without kubectl, needs-aws-sign-in when its context's AWS
// sign-in is gone, else connected.
function startKubectl(s: State, f: Forward) {
  const kube = kubeOf(s)
  if (!kube.kubectl) {
    const message = "kubectl is not installed. Install it with: brew install kubectl, then press Try again"
    Object.assign(f, {
      state: "needs-tool",
      retries: 1,
      lastError: message,
      lastErrorAt: iso(Date.now()),
      needsTool: "kubectl",
      install: kube.install ?? "brew install kubectl",
    })
    historyEntry(s, f, { event: "needs-tool", reason: message }, `Cannot start: ${message}. Not retried until it is switched on again.`)
    notify(s, {
      kind: "forward.dropped",
      severity: "error",
      title: "ferrybox: kubectl is not installed",
      body: "Port-forwards run kubectl. Install it with: brew install kubectl, then press Try again on the port-forward.",
      link: kubectlLink(f),
      key: "tool:kubectl",
    })
    return
  }
  if (f.awsProfile && s.aws.signedOut.includes(f.awsProfile)) {
    const reason = "needs AWS sign-in: exit status 1: Error when retrieving token from sso: Token has expired and refresh failed"
    Object.assign(f, { state: "needs-aws-sign-in", retries: 1, lastError: reason, lastErrorAt: iso(Date.now()) })
    logLine(s, f, "stderr", "Error when retrieving token from sso: Token has expired and refresh failed")
    historyEntry(s, f, { event: "failed", reason }, `Could not connect: ${reason}. Waiting for an AWS sign-in.`)
    return
  }
  Object.assign(f, { state: "connected", since: iso(Date.now()) })
  logLine(s, f, "stdout", `Forwarding from 127.0.0.1:${f.bindPort} -> ${f.targetPort}`)
  logLine(s, f, "stdout", `Forwarding from [::1]:${f.bindPort} -> ${f.targetPort}`)
  historyEntry(s, f, { event: "connected", localPort: f.bindPort }, `Connected: listening on localhost:${f.bindPort}`)
}

// kubeContexts is GET /v1/kube/contexts: contexts still "checking" settle
// after a couple of asks (refresh starts every check again).
function kubeContexts(s: State, refresh: boolean): KubeContexts {
  const kube = kubeOf(s)
  if (!kube.kubectl) return { file: kube.file, kubectl: false, install: kube.install ?? "brew install kubectl", contexts: [] }
  const settle = (kube.settle ??= {})
  for (const c of kube.contexts) {
    if (refresh && c.health.state !== "checking") {
      settle[c.name] = { state: c.health.state, error: c.health.error }
      c.health = { state: "checking" }
      s.kubeWaits.set(c.name, 2)
    }
    if (c.health.state !== "checking") continue
    const left = s.kubeWaits.get(c.name) ?? 2
    if (left > 0) {
      s.kubeWaits.set(c.name, left - 1)
      continue
    }
    s.kubeWaits.delete(c.name)
    c.health = { ...(settle[c.name] ?? { state: "ok" }), checked: iso(Date.now()) }
    delete settle[c.name]
  }
  return {
    file: kube.file,
    kubectl: true,
    current: kube.contexts.find((c) => c.current)?.name,
    contexts: kube.contexts,
  }
}

const shows = new Map<string, (url: string) => void>()

function stream(c: Ctx): Response {
  let client: Client | undefined
  let ping: ReturnType<typeof setInterval> | undefined
  const done = () => {
    clearInterval(ping)
    if (client) c.s.clients.delete(client)
  }
  const body = new ReadableStream<Uint8Array>({
    start(ctrl) {
      client = {
        send: (text) => {
          try {
            ctrl.enqueue(enc.encode(text))
            return true
          } catch {
            done()
            return false
          }
        },
        close: () => {
          done()
          try {
            ctrl.close()
          } catch {
            // already closed
          }
        },
      }
      c.s.clients.add(client)
      client.send("retry: 5000\n: ferrybox notifications (mock)\n\n")
      ping = setInterval(() => client?.send(": ping\n\n"), 15_000)
    },
    cancel: done,
  })
  c.req.signal.addEventListener("abort", done)
  return new Response(body, {
    headers: { "Content-Type": "text/event-stream", "Cache-Control": "no-store", "X-Accel-Buffering": "no" },
  })
}

const findKey = (s: State, ref: string): KeyDetail | undefined =>
  s.keys.find((k) => k.id === ref || k.name === ref || k.fingerprint === ref)

const hostByName = (s: State, name: string): HostStatus | undefined =>
  s.hosts.hosts.find((h) => h.name === name && !h.shadowed)

function hostFrom(req: HostRequest, name: string, s: State, old?: HostStatus): HostStatus | Response {
  let address = (req.address ?? "").trim()
  let user = req.user
  if (address.includes("@")) [user, address] = [address.slice(0, address.indexOf("@")), address.slice(address.indexOf("@") + 1)]
  if (!address) return fail(400, "bad request: address is required")
  if (/\s/.test(address)) return fail(400, `bad request: address ${JSON.stringify(address)} has a space`)
  const port = req.port ?? old?.port ?? 22
  if (port < 1 || port > 65535) return fail(400, `bad request: port ${port} is not 1-65535`)
  let identity: string[] | undefined
  if (req.key) {
    const k = findKey(s, req.key)
    if (!k) return fail(400, `no such ferrybox key: ${req.key}`)
    // As the daemon writes it: a security key by its handle file, the rest
    // by their public key in ~/.ssh/ferrybox/pubkeys/<id>.pub.
    identity = [k.location === "security-key" && k.path ? k.path : `/Users/you/.ssh/ferrybox/pubkeys/${k.id}.pub`]
  }
  return {
    ...(old ?? { source: "ferrybox", file: "/Users/you/.ssh/ferrybox/config", line: s.hosts.hosts.length * 6 + 1 }),
    name,
    hostname: address,
    user: user || old?.user || "you",
    port,
    identity_files: identity ?? old?.identity_files,
    health: old?.health ?? { state: "unknown" },
  }
}

function startJob(s: State, k: KeyDetail, host: string, action: "install" | "uninstall", force = false): KeyJob {
  const job: KeyJob = {
    id: `j_${token().slice(0, 8)}`,
    action,
    key: k.name,
    key_id: k.id,
    host,
    state: "running",
    started: iso(Date.now()),
  }
  s.jobs.unshift(job)
  setTimeout(() => {
    // Like the daemon: ssh gets any name, and says what is wrong with it.
    const at = hostByName(s, host)
    if (!at && !host.includes("@")) return finishJob(s, job, false, `keys: ssh ${host}: exit status 255: ssh: Could not resolve hostname ${host}: nodename nor servname provided, or not known`)
    if (at?.health.state === "down") return finishJob(s, job, false, `keys: ssh ${host}: exit status 255: ssh: connect to host ${at.hostname} port ${at.port}: Connection refused`)
    if (action === "uninstall" && !force && s.onlyKeys?.includes(host) && !s.keys.some((x) => x !== k && x.hosts?.includes(host))) {
      job.last_key = true
      return finishJob(s, job, false, `keys: that is the last key in the server's authorized_keys on ${host}: removing "${k.name}" would leave no key, which can lock you out (use -force to remove it anyway)`)
    }
    if (s.installAsks && !s.answered.has(host)) {
      job.state = "waiting-for-you"
      const h = hostByName(s, host)
      const now = Date.now()
      const id = `p_${token().slice(0, 8)}`
      s.prompts.push({
        id,
        host,
        job: `key ${action} ${k.name}`,
        kind: "password",
        text: `${h?.user ?? "you"}@${h?.hostname ?? host}'s password:`,
        state: "waiting",
        created: iso(now),
        expires: iso(now + promptWindow),
      })
      notify(s, {
        kind: "prompt.waiting",
        severity: "warning",
        title: `${host} is asking for a password`,
        body: `key ${action} ${k.name}`,
        link: "/keys",
        key: `prompt:${id}`,
      })
      return
    }
    finishJob(s, job, true)
  }, 1200)
  return job
}

function finishJob(s: State, job: KeyJob, ok: boolean, error?: string) {
  job.state = ok ? "done" : "failed"
  job.finished = iso(Date.now())
  const k = s.keys.find((x) => x.id === job.key_id)
  if (ok) {
    const on = k?.hosts?.includes(job.host)
    job.result = job.action === "install" ? (on ? "present" : "added") : on || hostByName(s, job.host)?.identity_files?.some((f) => f.includes(job.key_id)) ? "removed" : "absent"
    if (k && job.action === "install" && !k.hosts?.includes(job.host)) k.hosts = [...(k.hosts ?? []), job.host]
    if (k && job.action === "uninstall") k.hosts = (k.hosts ?? []).filter((h) => h !== job.host)
  } else {
    job.error = error
  }
  if (job.action === "install") {
    notify(
      s,
      ok
        ? { kind: "key.installed", severity: "success", title: `${job.key} is on ${job.host}`, link: `/keys/${job.key_id}` }
        : { kind: "key.install_failed", severity: "error", title: `${job.key} was not installed on ${job.host}`, body: error, link: `/keys/${job.key_id}` }
    )
  }
}

function heldPrompt(c: Ctx): { prompt: State["prompts"][number] } | Response {
  const pr = c.s.prompts.find((x) => x.id === c.p.id && x.state === "waiting")
  if (!pr) return fail(404, `no prompt ${c.p.id}`)
  if (Date.parse(pr.created) + promptWindow < Date.now() || Date.parse(pr.expires) < Date.now())
    return fail(410, `this question is older than 2 minutes; answer it with "${cli(c.s, "prompts answer")}" in a terminal`)
  return { prompt: pr }
}

function awsStatus(s: State) {
  return s.aws.status
}

function awsDiff(file: string, lines: string[]): string {
  return `--- ${file}\n+++ ${file}\n@@ -1,0 +1,${lines.length} @@\n` + lines.map((l) => `+${l}`).join("\n") + "\n"
}


// ---- deleting an SSO session and the config history (sso_delete.go,
// history_api.go)

const awsConfigFile = "/Users/you/.aws/config"
const awsCredentialsFile = "/Users/you/.aws/credentials"

// ---- static keys in the Keychain (T-44)

const credentialLine = (profile: string) => `"/opt/homebrew/opt/ferrybox/bin/ferrybox" aws credentials ${profile}`

function keysPreview(s: State, profile: string, action: KeysAction): KeysPreview | undefined {
  const p = s.aws.status.profiles.find((x) => x.profile === profile)
  if (!p) return undefined
  const moved = s.movedKeys.has(profile)
  const base: KeysPreview = {
    action,
    profile,
    file: awsCredentialsFile,
    backup_dir: "/Users/you/.aws/ferrybox/backups",
    store: "keychain",
    store_encrypted: true,
    diff: "",
    changes: [],
    warnings: [],
  }
  if (action === "move") {
    if (moved) return { ...base, blocked: `The keys of ${profile} are in the Keychain already: its credential_process runs ferrybox.` }
    if (p.kind !== "keys") return { ...base, blocked: `Profile ${profile} has no access keys in ${awsCredentialsFile} or ${awsConfigFile}.` }
    const line = credentialLine(profile)
    return {
      ...base,
      access_key_id: "AKIA…MPLE",
      credential_process: line,
      diff: `  [${profile}]\n- aws_access_key_id = AKIA…MPLE\n- aws_secret_access_key = (hidden)\n+ credential_process = ${line}\n`,
      changes: [
        {
          kind: "profile",
          name: profile,
          change: "changed",
          fields: [
            { key: "aws_access_key_id", from: "AKIA…MPLE" },
            { key: "aws_secret_access_key", from: "(hidden)" },
            { key: "credential_process", to: line },
          ],
        },
      ],
      warnings: [
        `Tools that read ${awsCredentialsFile} themselves, rather than through the AWS CLI or an AWS SDK, will no longer find these keys.`,
        "The AWS CLI runs /opt/homebrew/opt/ferrybox/bin/ferrybox each time it needs the keys: keep ferrybox installed there.",
        "The backup in /Users/you/.aws/ferrybox/backups keeps the keys in plaintext (readable only by you) until it is pruned; reverting the move needs it.",
      ],
      confirm: hashOf({ profile, action, n: s.history.length }),
    }
  }
  if (!moved) return { ...base, blocked: `Profile ${profile} does not get its keys from ferrybox.` }
  return {
    ...base,
    access_key_id: "AKIA…MPLE",
    credential_process: credentialLine(profile),
    diff: `  [${profile}]\n- credential_process = ${credentialLine(profile)}\n+ aws_access_key_id = AKIA…MPLE\n+ aws_secret_access_key = (hidden)\n`,
    warnings: [`The keys go back into ${awsCredentialsFile} in plaintext.`, "Once they are written and read back, ferrybox deletes them from the Keychain."],
    confirm: hashOf({ profile, action, n: s.history.length }),
  }
}

// setKeysMoved moves profile's keys into the Keychain or back.
function setKeysMoved(s: State, profile: string, moved: boolean) {
  const p = s.aws.status.profiles.find((x) => x.profile === profile)
  if (moved) s.movedKeys.add(profile)
  else s.movedKeys.delete(profile)
  if (p) p.kind = moved ? "process" : "keys"
}
// hashOf is a short FNV-1a hash of v's JSON: the mock's confirm tokens.
function hashOf(v: unknown): string {
  let h = 0x811c9dc5
  for (const ch of JSON.stringify(v) ?? "") {
    h ^= ch.charCodeAt(0)
    h = Math.imul(h, 0x01000193) >>> 0
  }
  return h.toString(16)
}
const historyId = (ms = Date.now()) => new Date(ms).toISOString().replace(/[-:]/g, "").replace(/\.\d+Z$/, "Z")

function tunnelTitle(f: Forward) {
  return `localhost:${f.bindPort} → ${f.targetHost?.split(".")[0] ?? f.instance ?? f.host}`
}

const profileExists = (s: State, name: string) => s.aws.status.profiles.some((p) => p.profile === name)

function deletePreview(s: State, name: string): SSODeletePreview | undefined {
  const ss = s.aws.sso.find((x) => x.name === name)
  if (!ss) return undefined
  const profiles = s.aws.status.profiles.filter((p) => p.sso_session === name).map((p) => p.profile)
  const forwards: AWSTunnelRef[] = s.forwards
    .filter((f) => f.via === "ssm" && profiles.includes(f.host))
    .map((f) => ({ id: f.id, title: tunnelTitle(f), profile: f.host, state: f.state, enabled: f.enabled }))
  const signedIn = !!ss.token.signed_in
  const blocked: AWSNotice[] = []
  if (s.logins.get(name)?.running)
    blocked.push({ code: "sign_in_running", action: "cancel_sign_in", message: `A sign-in to ${name} is running. Cancel it (or let it finish) first.` })
  const def = s.aws.status.settings.default_profile
  if (def && profiles.includes(def))
    blocked.push({
      code: "default_profile",
      message: "A default profile uses this session.",
      items: [`${def} is ferrybox's default profile: pick another default on the AWS Profiles page (or ${cli(s, "aws default -clear")}) first`],
    })
  const effects: AWSNotice[] = []
  if (signedIn)
    effects.push({ code: "sign_out", message: "You are signed in: you will be signed out on this machine (the cached token and role credentials are removed; nothing is revoked at AWS)." })
  if (profiles.length)
    effects.push({ code: "remove_profiles", items: profiles, message: `${profiles.length === 1 ? "1 profile is" : `${profiles.length} profiles are`} removed from ${awsConfigFile}: a profile whose SSO session is gone breaks aws.` })
  const on = forwards.filter((f) => f.enabled).map((f) => `${f.title} (profile ${f.profile}, ${f.state})`)
  const off = forwards.filter((f) => !f.enabled).map((f) => `${f.title} (profile ${f.profile}, ${f.state})`)
  if (on.length)
    effects.push({ code: "stop_tunnels", items: on, message: `${on.length === 1 ? "1 tunnel is" : `${on.length} tunnels are`} switched off. They are kept: pick another profile for them to use them again.` })
  if (off.length)
    effects.push({ code: "unlink_tunnels", items: off, message: `${off.length === 1 ? "1 switched-off tunnel needs" : `${off.length} switched-off tunnels need`} another profile before it can run again.` })
  if (profiles.length) effects.push({ code: "drop_cache", message: "The databases and instances listed for these profiles are dropped from ferrybox's cache." })
  if (ss.owner === "yours")
    effects.push({ code: "not_ferrybox", message: `ferrybox did not create this SSO session: you (or another tool) wrote it in ${awsConfigFile}.` })
  effects.push({ code: "backup", message: `A backup of ${awsConfigFile} is saved first, and the change can be reverted from the history.` })
  const p = { session: name, owner: ss.owner, blocked, effects, profiles, forwards, signed_in: signedIn, confirm_name: signedIn || on.length > 0, confirm: "" }
  p.confirm = hashOf({ blocked, profiles, f: forwards.map((f) => [f.id, f.profile, f.enabled]), signedIn })
  return p
}

function invertChanges(changes: AWSSectionChange[] = []): AWSSectionChange[] {
  return changes.map((c) => ({
    ...c,
    change: c.change === "added" ? "removed" : c.change === "removed" ? "added" : "changed",
    fields: c.fields?.map((f) => ({ key: f.key, from: f.to, to: f.from })),
  }))
}

function diffOf(changes: AWSSectionChange[]): string {
  return changes
    .flatMap((c) => {
      const header = c.kind === "profile" ? `[profile ${c.name}]` : `[${c.kind} ${c.name}]`
      if (c.change === "changed") return [`  ${header}`, ...(c.fields ?? []).flatMap((f) => [...(f.from ? [`- ${f.key} = ${f.from}`] : []), ...(f.to ? [`+ ${f.key} = ${f.to}`] : [])])]
      const mark = c.change === "added" ? "+" : "-"
      return [`${mark} ${header}`, ...(c.fields ?? []).map((f) => `${mark} ${f.key} = ${c.change === "added" ? f.to : f.from}`)]
    })
    .join("\n")
}

function revertPreview(s: State, id: string): AWSRevertPreview | undefined {
  const i = s.history.findIndex((h) => h.entry.id === id)
  if (i < 0) return undefined
  const h = s.history[i]
  const empty = { entry: h.entry, changes: [], diff: "", tunnels: [], cannot_undo: [], conflicts: [], confirm: "" }
  if (h.unavailable) return { ...empty, unavailable: h.unavailable }
  const changes = invertChanges(h.entry.changes)
  const comesBack = new Set((h.undo?.profiles ?? []).map((p) => p.profile))
  const tunnels = (h.entry.tunnels ?? []).map((t) => {
    const f = s.forwards.find((x) => x.id === t.id)
    const reason = !t.was_on
      ? "it was already switched off"
      : !f
        ? "it was deleted since"
        : f.host !== t.profile
          ? `it uses profile ${f.host} now`
          : f.enabled
            ? "it is switched on already"
            : !comesBack.has(t.profile) && !profileExists(s, t.profile)
              ? `profile ${t.profile} does not come back with this revert`
              : undefined
    return { ...t, restore: !reason, reason }
  })
  const conflicts: AWSConflict[] = []
  for (let j = i - 1; j >= 0; j--) {
    const later = s.history[j]
    conflicts.push({ kind: "entry", entry: later.entry, message: `“${later.entry.summary}” (${new Date(later.entry.time).toLocaleString()}) is undone too.` })
  }
  if (s.history.slice(0, i + 1).some((x) => x.outsideEdit))
    conflicts.push({ kind: "outside", message: `${awsConfigFile} was edited outside ferrybox since; those edits are undone too.` })
  const p: AWSRevertPreview = {
    ...empty,
    changes,
    diff: h.diff ?? diffOf(changes),
    tunnels,
    cannot_undo: (h.entry.signed_out ?? []).map((x) => `You will need to sign in to ${x} again: a sign-out cannot be reverted.`),
    notes:
      h.entry.action === "keys.move"
        ? [`The keys of ${h.entry.keys_profile} come back in plaintext from the backup. The copy in ferrybox's secret store stays; remove it with ferrybox aws keys forget ${h.entry.keys_profile}.`]
        : h.entry.action === "keys.restore"
          ? [`Profile ${h.entry.keys_profile} reads its keys from the Keychain again; the plaintext keys go from ${awsCredentialsFile}.`]
          : [],
    conflicts,
  }
  p.confirm = hashOf({ id, n: s.history.length, t: tunnels.map((t) => [t.id, t.restore]), c: conflicts.length })
  return p
}

function record(s: State, h: MockHistory) {
  let id = historyId()
  for (let n = 2; s.history.some((x) => x.entry.id === id); n++) id = `${historyId()}-${n}`
  h.entry.id = id
  s.history.unshift(h)
  return h.entry
}

const badRange = () => fail(400, "range must be 24h, 7d or 30d")
const pastRoutes: Route[] = [
  { method: "GET", pattern: "/v1/timeline", handle: (c) => json(200, timeline(c.s.past, c.url.searchParams)) },
  {
    method: "GET",
    pattern: "/v1/history/hosts",
    handle: (c) => {
      const range = c.url.searchParams.get("range") ?? "24h"
      return isRange(range) ? json(200, hostsHistory(c.s.past, range, Date.now())) : badRange()
    },
  },
  {
    method: "GET",
    pattern: "/v1/history/hosts/{name}",
    handle: (c) => {
      const range = c.url.searchParams.get("range") ?? "24h"
      return isRange(range) ? json(200, hostsHistory(c.s.past, range, Date.now(), c.p.name)) : badRange()
    },
  },
  {
    method: "GET",
    pattern: "/v1/history/tunnels",
    handle: (c) => {
      const range = c.url.searchParams.get("range") ?? "24h"
      return isRange(range) ? json(200, tunnelsHistory(c.s.past, range, Date.now())) : badRange()
    },
  },
  { method: "GET", pattern: "/v1/history/storage", handle: (c) => json(200, storageHistory(c.s.past, Number(c.url.searchParams.get("days") ?? 90), Date.now(), syncOf(c.s).apps.map((a) => ({ app: a.name, bytes: appOut(syncOf(c.s), a.name).storedBytes })))) },
]

const historyRoutes: Route[] = [
  ...(["move", "restore"] as const).flatMap((action): Route[] => [
    {
      method: "GET",
      pattern: `/v1/aws/profiles/{name}/keys/${action}`,
      handle: (c) => {
        const p = keysPreview(c.s, c.p.name, action)
        return p ? json(200, p) : fail(404, `no such AWS profile: "${c.p.name}"`)
      },
    },
    {
      method: "POST",
      pattern: `/v1/aws/profiles/{name}/keys/${action}`,
      handle: async (c) => {
        const profile = c.p.name
        const p = keysPreview(c.s, profile, action)
        if (!p) return fail(404, `no such AWS profile: "${profile}"`)
        const req = await c.body<{ confirm?: string }>()
        if (p.blocked) return fail(409, `cannot be done now: ${p.blocked}`, { preview: p })
        if (req.confirm !== p.confirm) return fail(409, "something changed since the preview; look again", { preview: p })
        const moving = action === "move"
        setKeysMoved(c.s, profile, moving)
        const backup = `/Users/you/.aws/ferrybox/backups/credentials-${historyId()}`
        const summary = moving ? `Moved the keys of profile ${profile} to the Keychain` : `Put the keys of profile ${profile} back in ${awsCredentialsFile}`
        const entry = record(c.s, {
          entry: {
            id: "",
            time: iso(Date.now()),
            file: awsCredentialsFile,
            file_kind: "aws-credentials",
            action: moving ? "keys.move" : "keys.restore",
            summary,
            backup,
            before: hashOf(Math.random()),
            after: hashOf(Math.random()),
            keys_profile: profile,
            changes: p.changes,
          },
          diff: p.diff,
          undoKeys: { profile, moved: !moving },
        })
        return json(200, {
          done: true,
          action,
          profile,
          file: awsCredentialsFile,
          summary,
          credential_process: moving ? p.credential_process : undefined,
          backup,
          history: entry.id,
          warnings: moving ? [`The backup ${backup} still holds the keys in plaintext; delete it once the profile works, if you will not revert.`] : undefined,
        } satisfies KeysResult)
      },
    },
  ]),
  {
    method: "GET",
    pattern: "/v1/aws/sso/{name}/delete",
    handle: (c) => {
      const p = deletePreview(c.s, c.p.name)
      return p ? json(200, p) : fail(404, `no sso-session "${c.p.name}"`)
    },
  },
  {
    method: "DELETE",
    pattern: "/v1/aws/sso/{name}",
    handle: async (c) => {
      const name = c.p.name
      const p = deletePreview(c.s, name)
      if (!p) return fail(404, `no sso-session "${name}"`)
      const req = await c.body<{ confirm?: string }>()
      if (p.blocked.length) return fail(409, `this SSO session cannot be deleted now: ${p.blocked[0].message}`, { preview: p })
      if (req.confirm !== p.confirm) return fail(409, "something changed since the preview; look again", { preview: p })
      const ss = c.s.aws.sso.find((x) => x.name === name)!
      const removed = c.s.aws.status.profiles.filter((x) => x.sso_session === name)
      c.s.aws.sso = c.s.aws.sso.filter((x) => x.name !== name)
      c.s.aws.status.profiles = c.s.aws.status.profiles.filter((x) => x.sso_session !== name)
      c.s.logins.delete(name)
      const stopped: number[] = []
      for (const f of c.s.forwards) {
        if (f.via !== "ssm" || !p.profiles.includes(f.host)) continue
        if (f.enabled) {
          stopped.push(f.id)
          historyEntry(c.s, f, { event: "stopped", reason: `switched off: its AWS profile went with the SSO session ${name}`, durationMs: upFor(f) || undefined }, `Stopped: its AWS profile went with the SSO session ${name}`)
        }
        Object.assign(f, { enabled: false, state: "off", since: undefined })
      }
      const extra = [
        p.profiles.length ? `removed ${p.profiles.length === 1 ? "1 profile" : `${p.profiles.length} profiles`}` : "",
        stopped.length ? `stopped ${stopped.length === 1 ? "1 tunnel" : `${stopped.length} tunnels`}` : "",
        p.signed_in ? "signed out" : "",
      ].filter(Boolean)
      const backup = `/Users/you/.aws/ferrybox/backups/config-${historyId()}`
      const changes: AWSSectionChange[] = [
        ...removed.map((x) => ({ kind: "profile", name: x.profile, change: "removed" as const, fields: [{ key: "sso_session", from: name }] })),
        { kind: "sso-session", name, change: "removed", owner: ss.owner, fields: [{ key: "sso_start_url", from: ss.start_url }, { key: "sso_region", from: ss.region }] },
      ]
      const entry: AWSHistoryEntry = record(c.s, {
        entry: {
          id: "",
          time: iso(Date.now()),
          file: awsConfigFile,
          file_kind: "aws-config",
          action: "sso.delete",
          summary: `Deleted SSO session ${name}${extra.length ? ": " + extra.join(", ") : ""}`,
          backup,
          before: hashOf(Math.random()),
          after: hashOf(Math.random()),
          tunnels: p.forwards.map((f) => ({ id: f.id, title: f.title, profile: f.profile, was_on: f.enabled })),
          removed_profiles: p.profiles,
          signed_out: p.signed_in ? [name] : undefined,
          changes,
        },
        undo: { sso: [{ ...ss, token: { session: name, signed_in: false }, login_running: false, login: undefined }], profiles: removed },
      })
      return json(200, {
        deleted: true,
        session: name,
        backup,
        history: entry.id,
        stopped_forwards: stopped,
        removed_profiles: p.profiles,
        signed_out: p.signed_in,
      } satisfies SSODeleteResult)
    },
  },
  {
    method: "GET",
    pattern: "/v1/aws/config/history",
    handle: (c) => json(200, { file: awsConfigFile, entries: c.s.history.map((h) => h.entry) }),
  },
  {
    method: "GET",
    pattern: "/v1/aws/config/history/{id}/revert",
    handle: (c) => {
      const p = revertPreview(c.s, c.p.id)
      return p ? json(200, p) : fail(404, `${c.p.id}: no such change in the history`)
    },
  },
  {
    method: "POST",
    pattern: "/v1/aws/config/history/{id}/revert",
    handle: async (c) => {
      const p = revertPreview(c.s, c.p.id)
      if (!p) return fail(404, `${c.p.id}: no such change in the history`)
      const req = await c.body<{ confirm?: string; restore_forwards?: boolean; acknowledge?: boolean }>()
      if (p.unavailable) return fail(409, p.unavailable, { preview: p })
      if (req.confirm !== p.confirm) return fail(409, "something changed since the preview; look again", { preview: p })
      if (p.conflicts.length && !req.acknowledge) return fail(409, "later changes are lost too: acknowledge them to revert", { preview: p })
      const h = c.s.history.find((x) => x.entry.id === c.p.id)!
      const u = h.undo ?? {}
      // What the revert takes out, so reverting the revert puts it back.
      const takenSSO = c.s.aws.sso.filter((x) => (u.removeSSO ?? []).includes(x.name))
      const takenProfiles = c.s.aws.status.profiles.filter((x) => (u.removeProfiles ?? []).includes(x.profile))
      c.s.aws.sso = c.s.aws.sso.filter((x) => !(u.removeSSO ?? []).includes(x.name))
      c.s.aws.status.profiles = c.s.aws.status.profiles.filter((x) => !(u.removeProfiles ?? []).includes(x.profile))
      for (const ss of u.sso ?? []) if (!c.s.aws.sso.some((x) => x.name === ss.name)) c.s.aws.sso.push(structuredClone(ss))
      for (const pr of u.profiles ?? []) if (!profileExists(c.s, pr.profile)) c.s.aws.status.profiles.push(structuredClone(pr))
      if (h.undoKeys) setKeysMoved(c.s, h.undoKeys.profile, h.undoKeys.moved)
      const restored: number[] = []
      if (req.restore_forwards) {
        for (const t of p.tunnels) {
          const f = c.s.forwards.find((x) => x.id === t.id)
          if (!t.restore || !f) continue
          f.enabled = true
          historyEntry(c.s, f, { event: "restarted", reason: "switched on again: its AWS profile came back with a revert" }, "Starting again: its AWS profile came back with a revert")
          if (c.s.aws.signedOut.includes(f.host) || !c.s.aws.status.profiles.find((x) => x.profile === f.host)?.healthy) Object.assign(f, { state: "needs-aws-sign-in" })
          else startTunnel(c.s, f)
          restored.push(f.id)
        }
      }
      const credentials = h.entry.file === awsCredentialsFile
      const backup = `/Users/you/.aws/ferrybox/backups/${credentials ? "credentials" : "config"}-${historyId()}`
      const summary = `Reverted: ${h.entry.summary}`
      const entry = record(c.s, {
        entry: {
          id: "",
          time: iso(Date.now()),
          file: h.entry.file,
          file_kind: h.entry.file_kind,
          action: "revert",
          summary,
          backup,
          before: hashOf(Math.random()),
          after: hashOf(Math.random()),
          revert_of: h.entry.id,
          changes: p.changes,
        },
        undoKeys: h.undoKeys ? { profile: h.undoKeys.profile, moved: !h.undoKeys.moved } : undefined,
        undo: {
          sso: takenSSO,
          profiles: takenProfiles,
          removeSSO: (u.sso ?? []).map((x) => x.name),
          removeProfiles: (u.profiles ?? []).map((x) => x.profile),
        },
      })
      return json(200, { reverted: true, summary, backup, history: entry.id, restored_forwards: restored } satisfies AWSRevertResult)
    },
  },
]

const routes: Route[] = [
  ...pastRoutes,
  ...historyRoutes,
  // Dashboard sign-in: the mock is always signed in.
  { method: "GET", pattern: "/v1/auth/session", handle: (c) => json(200, c.s.session) },
  { method: "POST", pattern: "/v1/auth/login", handle: () => noContent() },
  {
    method: "POST",
    pattern: "/v1/auth/logout",
    handle: (c) => {
      endTerminals(c.s)
      return noContent()
    },
  },

  {
    method: "GET",
    pattern: "/v1/status",
    handle: (c) => json(200, { ...c.s.status, uptime_seconds: c.s.status.uptime_seconds + Math.round((Date.now() - c.s.startedAt) / 1000) }),
  },

  // The update check and the upgrade. A status with no update (the dev
  // fixture: a development build, or an older daemon) has no such routes.
  {
    method: "GET",
    pattern: "/v1/update",
    handle: (c) => (c.s.status.update ? json(200, { update: c.s.status.update, job: c.s.updateJob }) : notFound()),
  },
  {
    method: "POST",
    pattern: "/v1/update/check",
    handle: (c) => {
      const u = c.s.status.update
      if (!u) return notFound()
      u.checked_at = iso(Date.now())
      delete u.error
      return json(200, u)
    },
  },
  {
    method: "POST",
    pattern: "/v1/update/upgrade",
    handle: (c) => {
      const u = c.s.status.update
      if (!u) return notFound()
      if (c.s.updateJob?.running) return fail(409, "an upgrade is already running")
      if (u.install_method !== "brew") return fail(409, "this ferrybox was not installed with Homebrew, so it cannot upgrade itself")
      if (!u.available || !u.latest) return fail(409, "ferrybox is up to date")
      startUpgrade(c.s)
      return json(202, { update: u, job: c.s.updateJob })
    },
  },
  {
    method: "POST",
    pattern: "/v1/update/cancel",
    handle: (c) => {
      const u = c.s.status.update
      if (!u) return notFound()
      if (!c.s.updateJob?.running) return fail(409, "no upgrade is running")
      if (!u.progress?.cancellable) return fail(409, "Homebrew is installing the new version already; it finishes in a moment")
      cancelUpgrade(c.s)
      return json(202, { update: u, job: c.s.updateJob })
    },
  },

  // Hosts (T-47).
  { method: "GET", pattern: "/v1/hosts", handle: (c) => json(200, c.s.hosts) },
  {
    method: "GET",
    pattern: "/v1/hosts/{name}",
    handle: (c) => {
      const h = hostByName(c.s, c.p.name)
      return h ? json(200, h) : fail(404, `no host named ${c.p.name}`)
    },
  },
  {
    method: "POST",
    pattern: "/v1/hosts",
    handle: async (c) => {
      const req = await c.body<HostRequest>()
      const name = (req.name ?? "").trim()
      if (!/^[A-Za-z0-9][A-Za-z0-9._-]*$/.test(name)) return fail(400, `bad request: ${JSON.stringify(name)} is not a host name`)
      const old = hostByName(c.s, name)
      if (old?.source === "ferrybox") return fail(409, `ferrybox already has a host named ${name}; change it with PUT /v1/hosts/${name}`)
      if (old) return fail(409, `${name} is already in your config (${old.file}:${old.line}); ferrybox does not edit that file`)
      const h = hostFrom(req, name, c.s)
      if (h instanceof Response) return h
      c.s.hosts.hosts.push(h)
      return json(200, { host: h, link: c.s.hosts.link })
    },
  },
  {
    method: "PUT",
    pattern: "/v1/hosts/{name}",
    handle: async (c) => {
      const old = hostByName(c.s, c.p.name)
      if (!old) return fail(404, `no host named ${c.p.name}`)
      if (old.source !== "ferrybox") return fail(409, `${old.name} is in your config (${old.file}:${old.line}); ferrybox does not edit that file`)
      const req = await c.body<HostRequest>()
      const name = req.name?.trim() || old.name
      if (name !== old.name && hostByName(c.s, name)) return fail(409, `there is already a host named ${name}`)
      const h = hostFrom(req, name, c.s, old)
      if (h instanceof Response) return h
      c.s.hosts.hosts[c.s.hosts.hosts.indexOf(old)] = h
      return json(200, { host: h, link: c.s.hosts.link })
    },
  },
  {
    method: "DELETE",
    pattern: "/v1/hosts/{name}",
    handle: (c) => {
      const h = hostByName(c.s, c.p.name)
      if (!h) return fail(404, `no host named ${c.p.name}`)
      if (h.source !== "ferrybox") return fail(409, `${h.name} is in your config (${h.file}:${h.line}); ferrybox does not edit that file`)
      const asked = confirmed(c, `host:${h.name}`, (confirm, expires) =>
        json(409, {
          error: `this removes ${h.name} from ${h.file} (its group and saved login go too). Send the request again with ?confirm=<token>.`,
          confirm,
          expires,
          host: h,
        } satisfies Confirm & { host: HostStatus })
      )
      if (asked) return asked
      c.s.hosts.hosts = c.s.hosts.hosts.filter((x) => x !== h)
      // The host of the same name in ~/.ssh/config, if any, is ssh's now.
      for (const x of c.s.hosts.hosts) if (x.name === h.name) x.shadowed = false
      // A key's list of hosts keeps the name, as the daemon's does.
      return noContent()
    },
  },
  {
    // Opens nothing here: only answers as the daemon does.
    method: "POST",
    pattern: "/v1/hosts/{name}/open",
    handle: async (c) => {
      const h = hostByName(c.s, c.p.name)
      if (!h) return fail(404, `no host named ${c.p.name}`)
      await sleep(300)
      const terminal = c.s.status.terminal
      if (terminal === "print") return json(200, { terminal, command: `/opt/homebrew/bin/ferrybox ssh -workspace ${c.s.status.workspace} -- ${h.name}` })
      if (terminal === "ghostty") return fail(502, "opening ghostty: Unable to find application named 'Ghostty'; pick another terminal in Settings, General")
      return json(200, { terminal })
    },
  },
  {
    // A real ssh login in BatchMode (T-68: on HTTP for "Test connection").
    // A host that is down cannot be reached; one with no key the server
    // knows is refused (the fixture's loginRefused).
    method: "POST",
    pattern: "/v1/hosts/{name}/check",
    handle: async (c) => {
      const h = hostByName(c.s, c.p.name)
      if (!h) return fail(404, `no host named ${c.p.name}`)
      await sleep(900)
      const at = iso(Date.now())
      const check: LoginCheck =
        h.health.state === "down"
          ? { result: "unreachable", message: `ssh: connect to host ${h.hostname} port ${h.port}: Connection refused`, duration_ms: 40, checked_at: at }
          : c.s.loginRefused?.includes(h.name)
            ? { result: "auth_failed", message: `${h.user}@${h.hostname}: Permission denied (publickey).`, duration_ms: 610, checked_at: at }
            : { result: "ok", duration_ms: 420 + Math.round(Math.random() * 300), checked_at: at }
      h.login_check = check
      return json(200, check)
    },
  },
  {
    method: "GET",
    pattern: "/v1/hosts/{name}/known-hosts",
    handle: (c) => {
      const h = hostByName(c.s, c.p.name)
      if (!h) return fail(404, `no host named ${c.p.name}`)
      return json(200, {
        name: h.hostname || h.name,
        port: h.port || 22,
        proxied: !!h.proxy_jump || !!h.proxy_command,
        files: ["/Users/you/.ssh/known_hosts", "/Users/you/.ssh/known_hosts2"],
        entries: c.s.knownHosts?.[h.name] ?? [],
      } satisfies HostKnownHosts)
    },
  },

  // Quick drop (T-89): the job runs for a few seconds in the activity. A
  // host that is down fails, and so does a file whose name has "taken".
  {
    method: "GET",
    pattern: "/v1/hosts/{name}/drop",
    handle: (c) =>
      hostByName(c.s, c.p.name)
        ? json(200, { folder: c.s.dropFolders?.[c.p.name] ?? "~/uploads", max_bytes: 2 * 1024 ** 3, max_files: 100 } satisfies DropInfo)
        : fail(404, `no host named ${c.p.name}`),
  },
  {
    method: "POST",
    pattern: "/v1/hosts/{name}/drop",
    handle: async (c) => {
      const h = hostByName(c.s, c.p.name)
      if (!h) return fail(404, `no host named ${c.p.name}`)
      const form = await c.req.formData()
      const req = JSON.parse(String(form.get("drop"))) as { folder: string; save: boolean; files: { name: string; size: number }[] }
      if (form.getAll("file").length !== req.files.length) return fail(400, "the upload was cut off: unexpected EOF")
      if (req.save) c.s.dropFolders = { ...c.s.dropFolders, [h.name]: req.folder }
      return json(202, startDrop(c.s, h, req.folder, req.files))
    },
  },

  // The Include line in ~/.ssh/config (T-47).
  {
    method: "GET",
    pattern: "/v1/ssh/include",
    handle: (c) =>
      json(200, {
        link: c.s.hosts.link,
        line: "Include ~/.ssh/ferrybox/config",
        file: "/Users/you/.ssh/config",
        changed: false,
      } satisfies IncludeResponse),
  },
  {
    method: "POST",
    pattern: "/v1/ssh/include",
    handle: (c) => {
      const file = "/Users/you/.ssh/config"
      const line = "Include ~/.ssh/ferrybox/config"
      if (c.s.hosts.link.problem) return fail(409, c.s.hosts.link.problem)
      if (c.s.hosts.link.linked) return json(200, { link: c.s.hosts.link, line, file, changed: false } satisfies IncludeResponse)
      const asked = confirmed(c, "include", (confirm, expires) =>
        json(409, {
          error: `this adds "${line}" at the top of ${file} (after a backup). Send the request again with ?confirm=<token>.`,
          confirm,
          expires,
          line,
          file,
        } satisfies Confirm)
      )
      if (asked) return asked
      c.s.hosts.link = { linked: true, file, line: 1, at_top: true }
      return json(200, {
        link: c.s.hosts.link,
        line,
        file,
        backup: "/Users/you/.ssh/ferrybox/backups/config." + new Date().toISOString().replace(/[:.]/g, "-"),
        changed: true,
      } satisfies IncludeResponse)
    },
  },
  {
    method: "DELETE",
    pattern: "/v1/ssh/include",
    handle: (c) => {
      const file = "/Users/you/.ssh/config"
      const line = "Include ~/.ssh/ferrybox/config"
      if (!c.s.hosts.link.linked) return json(200, { link: c.s.hosts.link, line, file, changed: false } satisfies IncludeResponse)
      if (!c.s.hosts.link.at_top) return fail(409, `ferrybox did not write the Include line in ${file}:${c.s.hosts.link.line}: remove it there yourself`)
      const asked = confirmed(c, "include:remove", (confirm, expires) =>
        json(409, { error: `this removes "${line}" from ${file}. Send the request again with ?confirm=<token>.`, confirm, expires, line, file } satisfies Confirm)
      )
      if (asked) return asked
      c.s.hosts.link = { linked: false, file, at_top: false }
      return json(200, { link: c.s.hosts.link, line, file, backup: "/Users/you/.ssh/ferrybox/backups/config." + new Date().toISOString().replace(/[:.]/g, "-"), changed: true } satisfies IncludeResponse)
    },
  },

  // Keys (T-46).
  { method: "GET", pattern: "/v1/keys", handle: (c) => json(200, { keys: c.s.keys, ssh_dir: c.s.sshDir, secret_store: c.s.secretStore } satisfies KeyList) },
  {
    method: "GET",
    pattern: "/v1/keys/{ref}",
    handle: (c) => {
      const k = findKey(c.s, c.p.ref)
      return k ? json(200, k) : fail(404, `no such ferrybox key: ${c.p.ref}`)
    },
  },
  {
    method: "GET",
    pattern: "/v1/keys/{ref}/pub",
    handle: (c) => {
      const k = findKey(c.s, c.p.ref)
      return k ? json(200, { public_key: k.public_key }) : fail(404, `no such ferrybox key: ${c.p.ref}`)
    },
  },
  {
    method: "POST",
    pattern: "/v1/keys",
    handle: async (c) => {
      const req = await c.body<{ name?: string; type?: KeyType; bits?: number; comment?: string; passphrase?: string; file?: boolean }>()
      const name = (req.name ?? "").trim()
      if (!name) return fail(400, "bad request: name is required")
      if (c.s.keys.some((k) => k.name === name)) return fail(409, `there is already a key named ${name}`)
      if (req.type?.endsWith("-sk")) return fail(400, `security keys are made with "${cli(c.s, "keys new -type ed25519-sk")}" in a terminal`)
      const type = req.type ?? "ed25519"
      const k: KeyDetail = {
        id: token().slice(0, 12),
        name,
        type,
        bits: req.bits ?? (type === "rsa" ? 4096 : 256),
        fingerprint: `SHA256:mock${token()}`.slice(0, 50),
        comment: req.comment ?? "you@mac",
        public_key: `ssh-${type} AAAAMock${token()} ${req.comment ?? "you@mac"}`,
        created: iso(Date.now()),
        location: req.file ? "file" : "store",
        path: req.file ? `/Users/you/ferrybox/keys/${name}` : undefined,
        encrypted: !!req.passphrase,
        hosts: [],
      }
      c.s.keys.push(k)
      return json(200, k)
    },
  },
  {
    method: "POST",
    pattern: "/v1/keys/import",
    handle: async (c) => {
      const req = await c.body<{ data?: string; pub?: string; filename?: string; name?: string; passphrase?: string }>()
      if (!req.data) return fail(400, "bad request: data is required")
      const name = (req.name || req.filename || "imported").replace(/\.pub$/, "")
      if (req.data.includes("ENCRYPTED") && !req.passphrase)
        return fail(400, "keys: the private key is passphrase protected")
      const k: KeyDetail = {
        id: token().slice(0, 12),
        name,
        type: "ed25519",
        bits: 256,
        fingerprint: `SHA256:mock${token()}`.slice(0, 50),
        comment: "imported",
        public_key: req.pub ?? `ssh-ed25519 AAAAMock${token()} imported`,
        created: iso(Date.now()),
        location: req.data.startsWith("ssh-") ? "public-only" : "store",
        encrypted: !!req.passphrase,
        hosts: [],
      }
      c.s.keys.push(k)
      return json(200, k)
    },
  },
  {
    method: "DELETE",
    pattern: "/v1/keys/{ref}",
    handle: (c) => {
      const k = findKey(c.s, c.p.ref)
      if (!k) return fail(404, `no such ferrybox key: ${c.p.ref}`)
      if (rotating(c.s, k.id)) return fail(409, "that key is being rotated: finish or cancel the rotation first")
      const asked = confirmed(c, `key:${k.id}`, (confirm, expires) =>
        json(409, {
          error: `this removes the key ${k.name} (used on ${k.hosts?.length ?? 0} hosts). Send the request again with ?confirm=<token>.`,
          confirm,
          expires,
          key: k,
        })
      )
      if (asked) return asked
      c.s.keys = c.s.keys.filter((x) => x !== k)
      return noContent()
    },
  },
  // Hiding (T-67): display only. By a key's ID, name or fingerprint, or a
  // ~/.ssh file's path, name or fingerprint.
  ...(["hide", "unhide"] as const).map(
    (action): Route => ({
      method: "POST",
      pattern: `/v1/keys/${action}`,
      handle: async (c) => {
        const { key } = await c.body<{ key?: string }>()
        if (!key?.trim()) return fail(400, "bad request: no key")
        const k = findKey(c.s, key)
        const f = k ? undefined : c.s.sshDir.find((x) => x.Path === key || x.Path.split("/").pop() === key || x.Fingerprint === key || x.ID === key)
        const target = k ?? f
        if (!target) return fail(404, `keys: no such key: "${key}"`)
        const hidden = !!target.hidden
        if (action === "unhide" && !hidden) return fail(404, `keys: key is not hidden: "${key}"`)
        target.hidden = action === "hide"
        return json(200, {
          fingerprint: k ? k.fingerprint : f!.Fingerprint,
          label: k ? k.name : f!.Path.split("/").pop()!,
          hidden_at: iso(Date.now()),
        } satisfies import("../src/lib/keys-api").HiddenKey)
      },
    })
  ),
  ...(["install", "uninstall", "forget"] as const).map(
    (action): Route => ({
      method: "POST",
      pattern: `/v1/keys/{ref}/${action}`,
      handle: async (c) => {
        const k = findKey(c.s, c.p.ref)
        if (!k) return fail(404, `no such ferrybox key: ${c.p.ref}`)
        const { host = "", force = false } = await c.body<{ host?: string; force?: boolean }>()
        if (!host || host.startsWith("-") || /\s/.test(host)) return fail(400, `keys: invalid host: ${JSON.stringify(host)}`)
        if (action === "install") return json(202, startJob(c.s, k, host, action))
        if (action === "forget" && !k.hosts?.includes(host)) return fail(404, `${host} is not on the list of ${k.name}`)
        const what = action === "forget" ? `this takes ${host} off the list of ${k.name}, and changes nothing on the host` : `this removes the key ${k.name} from ${host}`
        const asked = confirmed(c, `${action}:${k.id}:${host}:${force}`, (confirm, expires) =>
          json(409, { error: `${what}. Send the request again with ?confirm=<token>.`, confirm, expires, key: k, host } satisfies HostConfirm)
        )
        if (asked) return asked
        if (action === "uninstall") return json(202, startJob(c.s, k, host, action, force))
        k.hosts = k.hosts!.filter((h) => h !== host)
        return json(200, k)
      },
    })
  ),
  { method: "GET", pattern: "/v1/key-jobs", handle: (c) => json(200, { jobs: c.s.jobs }) },
  {
    method: "GET",
    pattern: "/v1/key-jobs/{id}",
    handle: (c) => {
      const j = c.s.jobs.find((x) => x.id === c.p.id)
      return j ? json(200, j) : fail(404, `no job ${c.p.id}`)
    },
  },

  // Held ssh questions (T-49: password prompts only, 2 minutes).
  {
    method: "GET",
    pattern: "/v1/prompts",
    handle: (c) => {
      const now = Date.now()
      const live = c.s.prompts
        .filter((p) => p.state === "waiting" && Date.parse(p.created) + promptWindow > now && Date.parse(p.expires) > now)
        .map((p) => ({ ...p, expires: iso(Math.min(Date.parse(p.expires), Date.parse(p.created) + promptWindow)) }))
      return json(200, { prompts: live })
    },
  },
  {
    method: "POST",
    pattern: "/v1/prompts/{id}/answer",
    handle: async (c) => {
      const held = heldPrompt(c)
      if (held instanceof Response) return held
      const { answer, save } = await c.body<{ answer?: string; save?: boolean }>()
      if (save) return fail(400, "the dashboard never saves an answer")
      if (held.prompt.kind !== "password") return fail(403, `answer this question with "${cli(c.s, "prompts answer")}" in a terminal`)
      if (!answer) return fail(400, "bad request: answer is empty")
      held.prompt.state = "answered"
      answeredRotation(c.s, held.prompt)
      answeredMonitor(c.s, held.prompt.id, answer)
      const job = c.s.jobs.find((j) => j.host === held.prompt.host && `key ${j.action} ${j.key}` === held.prompt.job)
      if (job) {
        c.s.answered.add(job.host)
        job.state = "running"
        setTimeout(() => finishJob(c.s, job, true), 800)
      }
      return json(200, { state: "answered" })
    },
  },
  {
    method: "POST",
    pattern: "/v1/prompts/{id}/dismiss",
    handle: (c) => {
      const held = heldPrompt(c)
      if (held instanceof Response) return held
      held.prompt.state = "dismissed"
      answeredMonitor(c.s, held.prompt.id)
      const job = c.s.jobs.find((j) => j.host === held.prompt.host && `key ${j.action} ${j.key}` === held.prompt.job)
      if (job) finishJob(c.s, job, false, "you skipped the password question")
      return json(200, { state: "dismissed" })
    },
  },

  // Notifications (T-45, T-48).
  {
    method: "GET",
    pattern: "/v1/notifications",
    handle: (c) => {
      const limit = Number(c.url.searchParams.get("limit") ?? 50)
      const shown = c.s.notifications.filter((n) => !n.dismissed)
      return json(200, { notifications: shown.slice(0, limit), unread: shown.filter((n) => !n.read).length })
    },
  },
  { method: "GET", pattern: "/v1/notifications/stream", handle: stream },
  {
    // The daemon has this on its socket alone. To try it: POST {"path": "/keys"}.
    method: "POST",
    pattern: "/v1/tabs/show",
    handle: async (c) => {
      const id = crypto.randomUUID()
      const ask = (await c.req.json()) as { path: string; stay?: boolean }
      const url = new Promise<string>((done) => {
        shows.set(id, done)
        setTimeout(() => done(""), 900)
      })
      for (const cl of c.s.clients) cl.send(`event: show\ndata: ${JSON.stringify({ id, ...ask })}\n\n`)
      const at = await url
      shows.delete(id)
      return json(200, { url: at })
    },
  },
  {
    method: "POST",
    pattern: "/v1/tabs/show/{id}",
    handle: async (c) => {
      const done = shows.get(c.p.id)
      if (!done) return json(409, { error: "another tab shows it" })
      shows.delete(c.p.id)
      done(((await c.req.json()) as { url: string }).url)
      return new Response(null, { status: 204 })
    },
  },
  {
    method: "POST",
    pattern: "/v1/notifications/{id}/read",
    handle: (c) => {
      const n = c.s.notifications.find((x) => x.id === Number(c.p.id))
      if (!n) return fail(404, `no notification ${c.p.id}`)
      n.read = true
      return noContent()
    },
  },
  {
    method: "POST",
    pattern: "/v1/notifications/{id}/dismiss",
    handle: (c) => {
      const n = c.s.notifications.find((x) => x.id === Number(c.p.id))
      if (!n) return fail(404, `no notification ${c.p.id}`)
      n.dismissed = true
      n.read = true
      return noContent()
    },
  },
  {
    method: "POST",
    pattern: "/v1/notifications/read-all",
    handle: (c) => {
      for (const n of c.s.notifications) n.read = true
      return noContent()
    },
  },
  {
    method: "POST",
    pattern: "/v1/notifications/dismiss-all",
    handle: (c) => {
      for (const n of c.s.notifications) Object.assign(n, { read: true, dismissed: true })
      return noContent()
    },
  },
  { method: "GET", pattern: "/v1/notifications/prefs", handle: (c) => json(200, { prefs: c.s.prefs }) },
  {
    method: "PUT",
    pattern: "/v1/notifications/prefs",
    handle: async (c) => {
      const modes = await c.body<Partial<Record<NotificationKind, NotifyMode>>>()
      for (const [kind, mode] of Object.entries(modes)) {
        const p = c.s.prefs.find((x) => x.kind === kind)
        if (!p) return fail(400, `bad request: unknown kind ${kind}`)
        if (!["off", "in-app", "alert"].includes(mode as string)) return fail(400, `bad request: mode ${mode} is not off, in-app or alert`)
        p.mode = mode as NotifyMode
      }
      return json(200, { prefs: c.s.prefs })
    },
  },

  // AWS sign-ins (T-39, T-40, T-51).
  { method: "GET", pattern: "/v1/aws/status", handle: (c) => json(200, awsStatus(c.s)) },
  {
    method: "POST",
    pattern: "/v1/aws/status/refresh",
    handle: async (c) => {
      const { profile } = await c.body<{ profile?: string }>()
      for (const p of c.s.aws.status.profiles) if (!profile || p.profile === profile) p.checked_at = iso(Date.now())
      return json(200, awsStatus(c.s))
    },
  },
  { method: "GET", pattern: "/v1/aws/settings", handle: (c) => json(200, c.s.aws.status.settings) },
  {
    method: "PUT",
    pattern: "/v1/aws/settings",
    handle: async (c) => {
      const set = await c.body<{ default_profile?: string; warn_minutes?: number }>()
      if (set.default_profile !== undefined) {
        if (set.default_profile && !c.s.aws.status.profiles.some((p) => p.profile === set.default_profile))
          return fail(400, `no AWS profile named ${set.default_profile}`)
        c.s.aws.status.settings.default_profile = set.default_profile || undefined
        for (const p of c.s.aws.status.profiles) p.default = p.profile === set.default_profile
      }
      if (set.warn_minutes !== undefined) {
        c.s.aws.status.settings.warn_minutes = set.warn_minutes
        c.s.aws.status.warn_minutes_effective = set.warn_minutes
      }
      return json(200, c.s.aws.status.settings)
    },
  },
  {
    method: "GET",
    pattern: "/v1/aws/profiles",
    handle: (c) =>
      json(200, {
        profiles: c.s.aws.status.profiles.map((p, i): AWSProfileConfig => {
          const line = i * 6 + 1
          const region = p.kind === "sso" ? "eu-west-1" : undefined
          const settings: AWSSetting[] =
            p.kind === "sso"
              ? [
                  { key: "sso_session", value: p.sso_session ?? "", line: line + 1 },
                  { key: "sso_account_id", value: p.account ?? "", line: line + 2 },
                  { key: "sso_role_name", value: p.role ?? "", line: line + 3 },
                  { key: "region", value: region!, line: line + 4 },
                ]
              : c.s.movedKeys.has(p.profile)
                ? [{ key: "credential_process", value: credentialLine(p.profile), line: 2 }]
                : [
                    { key: "aws_access_key_id", value: "AKIA…MPLE", line: 2 },
                    { key: "aws_secret_access_key", value: "(hidden)", line: 3 },
                  ]
          const keys = p.kind === "keys" ? "plaintext" : c.s.movedKeys.has(p.profile) ? "ferrybox" : undefined
          return {
            name: p.profile,
            kind: p.kind,
            sso_session: p.sso_session,
            account_id: p.kind === "sso" ? p.account : undefined,
            role_name: p.kind === "sso" ? p.role : undefined,
            region,
            owner: p.kind === "sso" && p.profile !== "dev" ? "ferrybox" : "yours",
            settings,
            files: p.kind === "sso" ? [`/Users/you/.aws/config:${line}`] : [`/Users/you/.aws/credentials:1`],
            keys,
            keys_file: keys ? awsCredentialsFile : undefined,
          }
        }),
        warnings: [],
      } satisfies AWSProfiles),
  },
  { method: "GET", pattern: "/v1/activity", handle: (c) => json(200, activityList(c.s)) },
  {
    method: "POST",
    pattern: "/v1/activity/{id}/{action}",
    handle: (c) => activityAct(c.s, c.p.id, c.p.action as ActivityAction),
  },
  {
    method: "GET",
    pattern: "/v1/aws/sso",
    handle: (c) =>
      json(200, {
        sessions: c.s.aws.sso.map((ss) => {
          const l = c.s.logins.get(ss.name)
          return l ? { ...ss, login_running: l.running, login: loginSummary(l) } : ss
        }),
      }),
  },
  {
    method: "GET",
    pattern: "/v1/aws/sso/logins",
    handle: (c) =>
      json(200, {
        logins: [...c.s.logins.values()].map(loginSummary).sort((a, b) => b.started.localeCompare(a.started)),
      }),
  },
  {
    method: "POST",
    pattern: "/v1/aws/sso/{name}/login/cancel",
    handle: (c) => {
      const l = c.s.logins.get(c.p.name)
      if (!l) return fail(404, "no sign-in started")
      if (!l.running) return fail(409, "the sign-in is not running", { login: loginSummary(l) })
      clearTimeout(c.s.loginTimers.get(c.p.name))
      Object.assign(l, { running: false, cancelled: true, error: "sign-in cancelled", ended: iso(Date.now()) })
      const ss = c.s.aws.sso.find((x) => x.name === c.p.name)
      if (ss) ss.login_running = false
      return json(200, { cancelled: true, login: loginSummary(l) })
    },
  },
  {
    method: "POST",
    pattern: "/v1/aws/sso",
    handle: async (c) => {
      const req = await c.body<{ session?: { name: string; start_url: string; region: string; scopes?: string[] }; apply?: boolean; diff?: string }>()
      const ss = req.session
      if (!ss?.name || !ss.start_url || !ss.region) return fail(400, "bad request: name, start_url and region are required")
      if (c.s.aws.sso.some((x) => x.name === ss.name)) return fail(409, `there is already an sso-session ${ss.name}`)
      const file = "/Users/you/.aws/config"
      const diff = awsDiff(file, [
        `[sso-session ${ss.name}]`,
        `sso_start_url = ${ss.start_url}`,
        `sso_region = ${ss.region}`,
        `sso_registration_scopes = ${(ss.scopes ?? ["sso:account:access"]).join(",")}`,
      ])
      if (!req.apply) return json(200, { file, diff, applied: false } satisfies AWSEdit)
      if (req.diff !== diff) return fail(409, "the change is no longer the one shown; look again", { result: { file, diff, applied: false } })
      c.s.aws.sso.push({ ...ss, owner: "ferrybox", token: { session: ss.name, signed_in: false }, login_running: false })
      return json(200, { file, diff, applied: true, backup: `/Users/you/.aws/ferrybox/backups/config.${Date.now()}` } satisfies AWSEdit)
    },
  },
  {
    method: "POST",
    pattern: "/v1/aws/sso/{name}/login",
    handle: (c) => {
      const ss = c.s.aws.sso.find((x) => x.name === c.p.name)
      if (!ss) return fail(404, `no sso-session ${c.p.name}`)
      if (c.s.logins.get(ss.name)?.running) return fail(409, "a sign-in for this session is already running")
      startLogin(c.s, ss.name)
      return json(202, { started: true })
    },
  },
  {
    method: "POST",
    pattern: "/v1/aws/sso/{name}/logout",
    handle: (c) => {
      const ss = c.s.aws.sso.find((x) => x.name === c.p.name)
      if (!ss) return fail(404, `no sso-session ${c.p.name}`)
      if (ss.login_running) return fail(409, "a sign-in for this session is running; wait for it to end")
      const removed = ss.token.expires_at ? 1 : 0
      ss.token = { session: ss.name, signed_in: false }
      for (const p of c.s.aws.status.profiles) {
        if (p.sso_session !== ss.name) continue
        Object.assign(p, {
          healthy: false,
          needs_sign_in: true,
          error: "needs AWS sign-in: Error loading SSO Token: Token for " + ss.name + " does not exist",
          sign_in_expires: undefined,
          sign_in_expires_in: undefined,
          role_expires: undefined,
          role_expires_in: undefined,
          checked_at: iso(Date.now()),
        })
        if (!c.s.aws.signedOut.includes(p.profile)) c.s.aws.signedOut.push(p.profile)
        for (const f of c.s.forwards) if (f.host === p.profile && f.enabled) Object.assign(f, { state: "needs-aws-sign-in", since: iso(Date.now()) })
      }
      return json(200, { signed_out: true, removed } satisfies AWSLogout)
    },
  },
  {
    method: "GET",
    pattern: "/v1/aws/sso/{name}/login",
    handle: (c) => {
      const l = c.s.logins.get(c.p.name)
      return l ? json(200, l) : fail(404, `no sign-in running for ${c.p.name}`)
    },
  },
  {
    method: "GET",
    pattern: "/v1/aws/sso/{name}/accounts",
    handle: (c) => {
      const ss = c.s.aws.sso.find((x) => x.name === c.p.name)
      if (!ss) return fail(404, `no sso-session ${c.p.name}`)
      if (!ss.token.signed_in) return signedOut(ss.name)
      return json(200, c.s.aws.accounts[ss.name] ?? { accounts: [], profiles: {}, stale: [] })
    },
  },
  {
    method: "POST",
    pattern: "/v1/aws/profiles",
    handle: async (c) => {
      const req = await c.body<{ profiles?: { name: string; session: string; account_id: string; role_name: string; region?: string }[]; apply?: boolean; diff?: string }>()
      const ps = req.profiles ?? []
      if (!ps.length) return fail(400, "bad request: no profiles")
      const file = "/Users/you/.aws/config"
      const diff = awsDiff(
        file,
        ps.flatMap((p) => [
          "# managed by ferrybox",
          `[profile ${p.name}]`,
          `sso_session = ${p.session}`,
          `sso_account_id = ${p.account_id}`,
          `sso_role_name = ${p.role_name}`,
          ...(p.region ? [`region = ${p.region}`] : []),
        ])
      )
      if (!req.apply) return json(200, { file, diff, applied: false } satisfies AWSEdit)
      if (req.diff !== diff) return fail(409, "the change is no longer the one shown; look again", { result: { file, diff, applied: false } })
      for (const p of ps) {
        c.s.aws.status.profiles.push({ profile: p.name, kind: "sso", sso_session: p.session, healthy: true, account: p.account_id, role: p.role_name })
        const acc = c.s.aws.accounts[p.session]
        if (acc) acc.profiles[`${p.account_id}/${p.role_name}`] = p.name
      }
      return json(200, { file, diff, applied: true, backup: `/Users/you/.aws/ferrybox/backups/config.${Date.now()}` } satisfies AWSEdit)
    },
  },

  // AWS databases (T-42, T-52).
  {
    method: "GET",
    pattern: "/v1/aws/databases",
    handle: (c) => {
      const profile = c.url.searchParams.get("profile") || c.s.aws.status.settings.default_profile || ""
      if (!c.s.aws.status.profiles.some((p) => p.profile === profile)) return fail(400, `no AWS profile named ${profile}`)
      if (c.s.aws.signedOut.includes(profile)) return signedOut(profile)
      return json(200, { profile, region: "eu-west-1", databases: c.s.aws.databases[profile] ?? [] })
    },
  },
  {
    method: "GET",
    pattern: "/v1/aws/databases/{id}/tunnels",
    handle: (c) => {
      const profile = c.url.searchParams.get("profile") ?? ""
      if (c.s.aws.signedOut.includes(profile)) return signedOut(profile)
      const db = (c.s.aws.databases[profile] ?? []).find((d) => d.id === c.p.id)
      if (!db) return fail(404, `no database ${c.p.id} in ${profile}`)
      return json(200, {
        database: db,
        region: "eu-west-1",
        instances: c.s.aws.instances.map((i) => ({ ...i, same_vpc: i.vpc === db.vpc })),
      })
    },
  },
  // EKS clusters and the kubeconfig (T-43).
  {
    method: "GET",
    pattern: "/v1/aws/clusters",
    handle: (c) => {
      const profile = c.url.searchParams.get("profile") || c.s.aws.status.settings.default_profile || ""
      const region = c.url.searchParams.get("region") || undefined
      if (!c.s.aws.status.profiles.some((p) => p.profile === profile)) return fail(400, `no AWS profile named ${profile}`)
      if (c.s.aws.signedOut.includes(profile)) return signedOut(profile)
      const clusters = (c.s.aws.clusters?.[profile] ?? []).filter((x) => !region || x.region === region)
      return json(200, { profile, region, kubeconfig: kubeOf(c.s).file, clusters })
    },
  },
  {
    method: "POST",
    pattern: "/v1/aws/clusters/{name}/kubeconfig",
    handle: (c) => {
      const profile = c.url.searchParams.get("profile") ?? ""
      const alias = c.url.searchParams.get("alias") || undefined
      if (!c.s.aws.status.profiles.some((p) => p.profile === profile)) return fail(400, `no AWS profile named ${profile}`)
      if (c.s.aws.signedOut.includes(profile)) return signedOut(profile)
      const cl = (c.s.aws.clusters?.[profile] ?? []).find((x) => x.name === c.p.name)
      if (!cl) return fail(404, `no EKS cluster ${c.p.name} in ${profile}`)
      const region = c.url.searchParams.get("region") || cl.region
      const kube = kubeOf(c.s)
      const backupDir = kube.file.replace(/\/[^/]*$/, "/ferrybox/backups")
      const command = `aws eks update-kubeconfig --name ${cl.name} --region ${region} --profile ${profile}${alias ? ` --alias ${alias}` : ""} --kubeconfig ${kube.file}`
      const asked = confirmed(c, `kubeconfig:${cl.name}:${profile}:${region}:${alias ?? ""}`, (confirm, expires) =>
        json(409, {
          error: `this backs up ${kube.file} to ${backupDir} and runs ${command}. Send the request again with ?confirm=<token>.`,
          confirm,
          expires,
          command,
          file: kube.file,
          backup_dir: backupDir,
        } satisfies KubeconfigConfirm)
      )
      if (asked) return asked
      const name = alias ?? cl.arn
      cl.context = name
      const known = kube.contexts.some((x) => x.name === name)
      if (!kube.contexts.some((x) => x.name === name)) {
        const ctx: KubeContext = {
          name,
          cluster: cl.arn,
          user: cl.arn,
          server: cl.endpoint,
          current: false,
          profile,
          eks_cluster: cl.name,
          region,
          health: { state: "checking" },
        }
        kube.contexts.push(ctx)
        ;(kube.settle ??= {})[name] = { state: "ok" }
        c.s.kubeWaits.set(name, 2)
      }
      // update-kubeconfig makes the new context the current one.
      for (const x of kube.contexts) x.current = x.name === name
      return json(200, {
        cluster: cl.name,
        context: name,
        file: kube.file,
        backup: `${backupDir}/config-${historyId()}`,
        output: `${known ? "Updated" : "Added new"} context ${name} ${known ? "in" : "to"} ${kube.file}`,
      } satisfies KubeconfigResult)
    },
  },
  {
    method: "GET",
    pattern: "/v1/kube/contexts",
    handle: (c) => json(200, kubeContexts(c.s, c.url.searchParams.get("refresh") === "1")),
  },
  {
    method: "POST",
    pattern: "/v1/kube/current",
    handle: async (c) => {
      const kube = kubeOf(c.s)
      if (!kube.kubectl) return fail(503, "kubectl is not installed: brew install kubectl")
      const req = await c.body<{ context?: string }>()
      const ctx = kube.contexts.find((x) => x.name === req.context)
      if (!ctx) return fail(404, `no context "${req.context ?? ""}" in ${kube.file}`)
      for (const x of kube.contexts) x.current = x === ctx
      return json(200, { current: ctx.name })
    },
  },
  {
    method: "DELETE",
    pattern: "/v1/kube/contexts/{name}",
    handle: (c) => {
      const kube = kubeOf(c.s)
      if (!kube.kubectl) return fail(503, "kubectl is not installed: brew install kubectl")
      const ctx = kube.contexts.find((x) => x.name === c.p.name)
      if (!ctx) return fail(404, `no context ${c.p.name} in the kubeconfig`)
      const others = kube.contexts.filter((x) => x !== ctx)
      const what = {
        file: kube.file,
        context: ctx.name,
        cluster: others.some((x) => x.cluster === ctx.cluster) ? undefined : ctx.cluster,
        user: others.some((x) => x.user === ctx.user) ? undefined : ctx.user,
        current: !!ctx.current,
      }
      const backup_dir = kube.file.replace(/\/[^/]*$/, "/ferrybox/backups")
      const asked = confirmed(c, `context:${ctx.name}`, (confirm, expires) =>
        json(409, { error: `this backs up ${kube.file} into ${backup_dir} and removes the context ${ctx.name} from it. Send the request again with ?confirm=<token>.`, confirm, expires, backup_dir, ...what } satisfies RemoveContextAsk)
      )
      if (asked) return asked
      kube.contexts = others
      for (const l of Object.values(c.s.aws.clusters ?? {})) for (const cl of l) if (cl.context === ctx.name) cl.context = undefined
      return json(200, { ...what, backup: `${backup_dir}/config-${historyId()}` })
    },
  },
  // Forwards and tunnels (T-16, T-41), on HTTP since T-58.
  {
    method: "GET",
    pattern: "/v1/forwards",
    handle: (c) => {
      for (const f of c.s.forwards) f.profileMissing = f.via === "ssm" && !profileExists(c.s, f.host) ? true : undefined
      return json(200, { forwards: c.s.forwards })
    },
  },
  {
    method: "GET",
    pattern: "/v1/forwards/{id}/log",
    handle: (c) => {
      const f = c.s.forwards.find((x) => x.id === Number(c.p.id))
      if (!f) return fail(404, `forward ${c.p.id}: no such forward`)
      const since = Number(c.url.searchParams.get("since") ?? 0)
      const limit = Number(c.url.searchParams.get("limit") ?? 500)
      if (!Number.isInteger(since) || since < 0) return fail(400, "since must be a number, 0 or more")
      if (!Number.isInteger(limit) || limit < 0 || limit > 500) return fail(400, "limit must be a number from 0 to 500")
      const all = c.s.forwardLogs[f.id] ?? []
      const lines = since > 0 ? all.filter((l) => l.id > since).slice(0, limit || 500) : all.slice(-(limit || 500))
      // enabled: a reader following the log stops once it is off (T-78).
      return json(200, { lines, next: lines.length ? lines[lines.length - 1].id : since, enabled: f.enabled } satisfies TunnelLog)
    },
  },
  {
    method: "GET",
    pattern: "/v1/forwards/{id}/history",
    handle: (c) => {
      const f = c.s.forwards.find((x) => x.id === Number(c.p.id))
      if (!f) return fail(404, `forward ${c.p.id}: no such forward`)
      return json(200, { entries: c.s.forwardHistory[f.id] ?? [] } satisfies TunnelHistory)
    },
  },
  {
    method: "POST",
    pattern: "/v1/forwards",
    handle: async (c) => {
      const req = await c.body<{
        host?: string
        kind?: string
        spec?: string
        via?: string
        instance?: string
        region?: string
        public?: boolean
        namespace?: string
        resource?: string
      }>()
      if (req.via === "kubectl") return addKubectlForward(c, req)
      // As the daemon from the dashboard: loopback only, never -R or public.
      const loopback = "the dashboard opens forwards on loopback only"
      const kind = (req.kind ?? "L").toUpperCase().replace(/^-/, "")
      if (req.public) return fail(400, `${loopback}: this one is public; use ${cli(c.s, "forwards")} for that`)
      if (kind === "R") return fail(400, `${loopback}: a -R forward listens on the server; add it with ${cli(c.s, "forwards add")}`)
      if (kind !== "L" && kind !== "D") return fail(400, `forward kind "${req.kind}": use L, R or D`)
      if (req.via === "ssm" && kind !== "L") return fail(400, `SSM forwards are -L only (not -${kind})`)
      // -D is [bind:]port, as the daemon's ParseForward; matched as an -L
      // with no target below.
      const spec = kind === "D" ? `${req.spec ?? ""}:-:1` : (req.spec ?? "")
      const m = /^(?:(127\.0\.0\.1|localhost|\[::1\]):)?(\d+):([^:\s]+):(\d+)$/.exec(spec)
      if (!m && /^[^:]+:\d+:[^:]+:\d+$/.test(spec))
        return fail(400, `${loopback} (127.0.0.1, localhost or ::1), not ${spec.split(":")[0]}`)
      if (!req.host || !m)
        return fail(400, kind === "D" ? `forward "${req.spec ?? ""}": -D takes [bind_address:]port` : "bad request: host and spec (port:host:port) are required")
      if (req.via === "ssm" && !/^(i|mi)-[0-9a-f]{8,17}$/.test(req.instance ?? ""))
        return fail(400, `instance "${req.instance ?? ""}": want i-0123456789abcdef0`)
      const [, bindAddr, bindPort, targetHost, targetPort] = m
      if (Number(bindPort) < 1 || Number(bindPort) > 65535) return fail(400, `port "${bindPort}": want 1 to 65535`)
      if (c.s.forwards.some((f) => f.bindPort === Number(bindPort) && f.enabled))
        return fail(409, `127.0.0.1:${bindPort} is already used by another forward`)
      if (req.via === "ssm" && c.s.aws.signedOut.includes(req.host)) return signedOut(req.host)
      const f: Forward = {
        id: Math.max(0, ...c.s.forwards.map((x) => x.id)) + 1,
        host: req.host,
        kind,
        bindAddr: bindAddr?.replace(/^\[|\]$/g, ""),
        bindPort: Number(bindPort),
        targetHost: kind === "D" ? undefined : targetHost,
        targetPort: kind === "D" ? undefined : Number(targetPort),
        via: req.via,
        instance: req.instance,
        region: req.region,
        enabled: true,
        created: iso(Date.now()),
        state: "starting",
        retries: 0,
      }
      c.s.forwards.push(f)
      startTunnel(c.s, f)
      return json(201, { forward: f } satisfies AddForwardResponse)
    },
  },
  ...(["on", "off"] as const).map(
    (sw): Route => ({
      method: "POST",
      pattern: `/v1/forwards/{id}/${sw}`,
      handle: (c) => {
        const f = c.s.forwards.find((x) => x.id === Number(c.p.id))
        if (!f) return fail(404, `no forward ${c.p.id}`)
        if (sw === "on" && f.via === "ssm" && !profileExists(c.s, f.host))
          return fail(409, `AWS profile ${f.host} is no longer in the AWS config: pick another profile for this tunnel first`)
        if (sw === "on" && f.public) return fail(403, `the dashboard opens forwards on loopback only: -${f.kind} ${f.bindPort} is public; use ${cli(c.s, "forwards")} for that`)
        if (sw === "off") {
          if (f.enabled) {
            const up = upFor(f)
            const reason = "switched off from the dashboard"
            historyEntry(c.s, f, { event: "stopped", reason, durationMs: up || undefined }, `Stopped: ${reason}`)
          }
          Object.assign(f, { enabled: false, state: "off", since: undefined })
        } else if (c.s.aws.signedOut.includes(forwardProfile(f) ?? "")) Object.assign(f, { enabled: true, state: "needs-aws-sign-in" })
        else if (!f.enabled || f.state === "not-allowed" || f.state === "needs-tool") {
          // As the daemon: switching on a refused tunnel (or one waiting
          // for session-manager-plugin) tries once more.
          if (f.enabled) historyEntry(c.s, f, { event: "restarted", reason: "switched on again from the dashboard" }, "Starting again: switched on again from the dashboard")
          f.enabled = true
          startTunnel(c.s, f)
        }
        return json(200, f satisfies Forward)
      },
    })
  ),
  {
    method: "POST",
    pattern: "/v1/forwards/{id}/profile",
    handle: async (c) => {
      const f = c.s.forwards.find((x) => x.id === Number(c.p.id))
      if (!f) return fail(404, `forward ${c.p.id}: no such forward`)
      const req = await c.body<Partial<SetProfileRequest>>()
      if (!/^[A-Za-z0-9][A-Za-z0-9_.@+-]*$/.test(req.profile ?? ""))
        return fail(400, `AWS profile "${req.profile ?? ""}": use letters, digits and - _ . @ +`)
      if (f.via !== "ssm") return fail(400, `forward ${f.id}: not an SSM forward: only those have an AWS profile`)
      if (f.host !== req.profile) {
        const reason = `from ${f.host} to ${req.profile}, from the dashboard`
        historyEntry(c.s, f, { event: "profile-changed", profile: req.profile, reason, durationMs: upFor(f) || undefined }, `Profile changed: ${reason}`)
      }
      f.host = req.profile!
      f.profileMissing = !profileExists(c.s, f.host) || undefined
      if (f.enabled) {
        if (c.s.aws.signedOut.includes(f.host)) Object.assign(f, { state: "needs-aws-sign-in" })
        else startTunnel(c.s, f)
      }
      return json(200, f satisfies Forward)
    },
  },
  {
    method: "DELETE",
    pattern: "/v1/forwards/{id}",
    handle: (c) => {
      const f = c.s.forwards.find((x) => x.id === Number(c.p.id))
      if (!f) return fail(404, `forward ${c.p.id}: no such forward`)
      // The daemon binds the token to the forward's id and what it is.
      const what =
        f.via === "kubectl"
          ? `-${f.kind} ${f.bindPort}:${f.resource}:${f.targetPort}${f.namespace ? ` in ${f.namespace}` : ""}`
          : `-${f.kind} ${f.bindAddr ? `${f.bindAddr}:` : ""}${f.bindPort}${f.kind === "D" ? "" : `:${f.targetHost}:${f.targetPort}`}`
      const asked = confirmed(c, `forward:${f.id}:${f.host} ${what}`, (confirm, expires) =>
        json(409, {
          error: `this stops and deletes the forward ${what}${f.instance ? ` via SSM ${f.instance}` : ""} through ${f.host}. Send the request again with ?confirm=<token>.`,
          confirm,
          expires,
          forward: f,
        } satisfies RemoveForwardConfirm)
      )
      if (asked) return asked
      c.s.forwards = c.s.forwards.filter((x) => x !== f)
      delete c.s.forwardLogs[f.id]
      delete c.s.forwardHistory[f.id]
      return json(200, {})
    },
  },
]

// Settings > General (dev/settings.ts).
for (const r of settingsRoutes) routes.push(r)

// Terminals (dev/terminals.ts).
for (const r of terminalRoutes) routes.push(r)

// Monitoring and the alerts (dev/monitor.ts, dev/alerts.ts).
for (const r of [...monitorRoutes, ...alertsRoutes])
  routes.push({
    method: r.method,
    pattern: r.pattern,
    handle: (c) =>
      // An older daemon knows none of these routes.
      c.s.monitor
        ? r.handle({
            ...c,
            confirm: (target, error, more = {}) => confirmed(c, target, (confirm, expires) => json(409, { error, code: "confirm_needed", confirm, expires, ...more })),
            tell: (n) => void notify(c.s, n),
          })
        : new Response("404 page not found\n", { status: 404, headers: { "Content-Type": "text/plain; charset=utf-8" } }),
  })

// Apps (dev/apps.ts): ?apps=<world> picks what there is. DNS (dev/dns.ts): ?dns=<world>.
for (const r of [...appsRoutes, ...dnsRoutes])
  routes.push({
    method: r.method,
    pattern: r.pattern,
    handle: (c) =>
      r.handle({
        ...c,
        confirm: (target, ask) => confirmed(c, target, ask, { code: "confirm_stale" }),
        unlocked: () => (c.s.terminals?.keys.get(c.req.headers.get("Ferrybox-Terminal-Key") ?? "")?.until ?? 0) > Date.now(),
        tell: (n) => void notify(c.s, n),
        changed: (kind, id) => {
          const data = `event: change\ndata: ${JSON.stringify(id === undefined ? { kind } : { kind, id })}\n\n`
          for (const cl of c.s.clients) if (!cl.send(data)) c.s.clients.delete(cl)
        },
      }),
  })

// Docker (dev/docker.ts).
for (const r of dockerRoutes) routes.push(r)

// Key rotations (dev/rotation.ts).
for (const r of rotationRoutes)
  routes.push({
    method: r.method,
    pattern: r.pattern,
    handle: (c) => r.handle({ ...c, confirm: (target, ask) => confirmed(c, target, ask) }),
  })

// Server setup (dev/setup.ts).
for (const r of setupRoutes)
  routes.push({
    method: r.method,
    pattern: r.pattern,
    handle: (c) =>
      r.handle({
        ...c,
        tell: { changed: (kind) => syncChange(c.s, kind), notify: (n) => void notify(c.s, n) },
        confirm: (target, ask, refuse) => {
          const no = confirmed(c, target, ask)
          if (!c.url.searchParams.has("confirm") || (!no && !refuse)) return no
          // A token that is no good: a fresh one, with the plan as it is now.
          c.url.searchParams.delete("confirm")
          return confirmed(c, target, (confirm, expires) => ask(confirm, expires, "confirm_stale"))
        },
      }),
  })

// The Sync routes (dev/sync.ts), on the scenario's backups.
for (const r of syncRoutes)
  routes.push({
    method: r.method,
    pattern: r.pattern,
    handle: (c) =>
      r.handle({
        ...c,
        sync: syncOf(c.s),
        cli: (args) => cli(c.s, args),
        changed: (kind) => syncChange(c.s, kind),
        confirm: (target, error, extra) =>
          confirmed(c, target, (confirm, expires) => json(409, { error, code: "confirm_needed", confirm, expires, ...extra }), { code: "confirm_stale" }),
      }),
  })

// addKubectlForward is POST /v1/forwards with via "kubectl" (T-54): host
// is a context of the kubeconfig, resource svc/<name> or pod/<name>, spec
// LOCAL:REMOTE.
function addKubectlForward(c: Ctx, req: { host?: string; spec?: string; namespace?: string; resource?: string }): Response {
  const kube = kubeOf(c.s)
  const ctx = kube.contexts.find((x) => x.name === req.host)
  if (!req.host) return fail(400, "bad request: host (the kubeconfig context) is required")
  if (kube.kubectl && !ctx) return fail(400, `no context "${req.host}" in ${kube.file}`)
  if (!/^(svc|pod)\/[a-z0-9]([-a-z0-9.]*[a-z0-9])?$/.test(req.resource ?? ""))
    return fail(400, `resource "${req.resource ?? ""}": want svc/<name> or pod/<name>`)
  if (req.namespace && !/^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/.test(req.namespace))
    return fail(400, `namespace "${req.namespace}": lower case letters, digits and -`)
  const m = /^(\d+):(\d+)$/.exec(req.spec ?? "")
  if (!m) return fail(400, "bad request: spec is LOCAL:REMOTE (8080:80)")
  const [bindPort, targetPort] = [Number(m[1]), Number(m[2])]
  if (bindPort < 1 || bindPort > 65535 || targetPort < 1 || targetPort > 65535) return fail(400, "ports: want 1 to 65535")
  if (c.s.forwards.some((f) => f.bindPort === bindPort && f.enabled))
    return fail(409, `127.0.0.1:${bindPort} is already used by another forward`)
  const f: Forward = {
    id: Math.max(0, ...c.s.forwards.map((x) => x.id)) + 1,
    host: req.host,
    kind: "L",
    bindAddr: "127.0.0.1",
    bindPort,
    targetPort,
    via: "kubectl",
    namespace: req.namespace || ctx?.namespace,
    resource: req.resource,
    awsProfile: ctx?.profile,
    kubeCluster: ctx?.eks_cluster,
    enabled: true,
    created: iso(Date.now()),
    state: "starting",
    retries: 0,
  }
  c.s.forwards.push(f)
  startTunnel(c.s, f)
  return json(201, { forward: f } satisfies AddForwardResponse)
}

// ---- the mock's own controls (not proxied by vite: call them on MOCK_PORT)

async function control(req: Request, url: URL, name: string): Promise<Response> {
  const pick = url.searchParams.get("fixture") ?? name
  if (!fixtures[pick] && url.pathname !== "/__mock" && url.pathname !== "/__mock/fixture")
    return fail(400, `no fixture ${pick}; one of ${Object.keys(fixtures).join(", ")}`)
  switch (`${req.method} ${url.pathname}`) {
    case "GET /__mock":
      return json(200, { default: defaultScenario, fixtures: Object.keys(fixtures), strict })
    case "POST /__mock/fixture": {
      const next = url.searchParams.get("name") ?? ""
      if (!fixtures[next]) return fail(400, `no fixture ${next}; one of ${Object.keys(fixtures).join(", ")}`)
      defaultScenario = next
      return json(200, { default: defaultScenario })
    }
    case "POST /__mock/reset": {
      const all = url.searchParams.get("all") === "1"
      for (const n of all ? [...states.keys()] : [pick]) {
        const old = states.get(n)
        if (!old) continue
        endTerminals(old)
        states.set(n, load(n))
      }
      return json(200, { reset: all ? [...states.keys()] : [pick] })
    }
    // Every terminal's stream breaks, as when the daemon restarts.
    case "POST /__mock/terminals/drop": {
      const open = state(pick).terminals?.list ?? []
      open.forEach((x) => x.cut())
      return json(200, { dropped: open.length })
    }
    // What the CLI would have changed over the socket: a connection, a
    // pulled app or a job (no event is sent, as from the daemon).
    case "POST /__mock/pulls":
      pullCLI(syncOf(state(pick)), (await req.json()) as PullChange)
      return json(200, {})
    // What "ferrybox approve" would do with the newest draft that waits.
    case "POST /__mock/draft": {
      const s = state(pick)
      const d = answerDraft(syncOf(s), url.searchParams.get("answer") ?? "approved", (kind) => syncChange(s, kind))
      return d ? json(200, d) : fail(404, "no draft waits")
    }
    case "POST /__mock/event": {
      let ev: {
        kind?: NotificationKind
        severity?: Severity
        title?: string
        body?: string
        link?: string
        key?: string
        // A tunnel's log line (and history event) instead of a notification.
        forward?: number
        line?: string
        stream?: LogStream
        event?: HistoryEntry["event"]
      } = {}
      try {
        ev = (await req.json()) as typeof ev
      } catch {
        // an empty body is a sample event
      }
      if (ev.forward !== undefined) {
        const s = state(pick)
        const f = s.forwards.find((x) => x.id === ev.forward)
        if (!f) return fail(404, `no forward ${ev.forward}`)
        if (ev.event) {
          historyEntry(s, f, { event: ev.event, reason: ev.line, durationMs: ev.event === "dropped" ? upFor(f) || undefined : undefined })
          if (ev.event === "dropped") Object.assign(f, { state: "retrying", since: undefined, retries: f.retries + 1, lastError: ev.line, lastErrorAt: stamp() })
          if (ev.event === "connected") Object.assign(f, { state: "connected", since: stamp(), lastError: undefined })
        }
        if (ev.line) logLine(s, f, ev.event ? "ferrybox" : (ev.stream ?? "stdout"), ev.line)
        return json(200, { fixture: pick, forward: f.id, lines: s.forwardLogs[f.id]?.length ?? 0, listeners: s.clients.size })
      }
      const n = notify(state(pick), {
        kind: ev.kind ?? "host.down",
        severity: ev.severity ?? "warning",
        title: ev.title ?? "Mock event",
        body: ev.body,
        link: ev.link,
        key: ev.key,
      })
      return json(200, { fixture: pick, notification: n ?? null, off: !n, listeners: state(pick).clients.size })
    }
  }
  return notFound()
}

// ---- the server

function scenario(req: Request, url: URL): { name: string; remember: boolean } {
  const q = url.searchParams.get("fixture")
  if (q) return { name: q, remember: true }
  const ref = req.headers.get("referer")
  if (ref) {
    try {
      const r = new URL(ref).searchParams.get("fixture")
      if (r) return { name: r, remember: true }
    } catch {
      // not a URL
    }
  }
  const cookie = (req.headers.get("cookie") ?? "")
    .split(";")
    .map((c) => c.trim().split("="))
    .find(([k]) => k === cookieName)?.[1]
  return { name: cookie ? decodeURIComponent(cookie) : defaultScenario, remember: false }
}

async function handle(req: Request): Promise<Response> {
  const url = new URL(req.url)
  const { name, remember } = scenario(req, url)
  if (url.pathname === "/__mock" || url.pathname.startsWith("/__mock/")) return control(req, url, name)
  if (!fixtures[name]) return fail(400, `mock: no fixture ${name}; one of ${Object.keys(fixtures).join(", ")}`)
  const s = state(name)

  let route: Route | undefined
  let params: Record<string, string> | undefined
  let otherMethod = false
  for (const r of routes) {
    const p = match(r.pattern, url.pathname)
    if (!p) continue
    if (r.method !== req.method) {
      otherMethod = true
      continue
    }
    route = r
    params = p
    break
  }
  let res: Response
  if (!route || !params || (strict && route.socketOnly)) {
    res = otherMethod && !(strict && route?.socketOnly) ? new Response("Method Not Allowed\n", { status: 405 }) : notFound()
  } else {
    const failure = s.errors?.[`${req.method} ${url.pathname}`]
    const delay = s.routeDelayMs?.[`${route.method} ${route.pattern}`] ?? s.delayMs
    if (delay && route.pattern !== "/v1/notifications/stream") await sleep(delay)
    if (failure) {
      res = fail(failure.status, failure.error)
    } else {
      const ctx: Ctx = {
        req,
        url,
        s,
        p: params,
        body: async <T>() => {
          try {
            return ((await req.json()) ?? {}) as T
          } catch {
            return {} as T
          }
        },
      }
      res = await route.handle(ctx)
      if (route.socketOnly) res.headers.set("X-Mock-Socket-Only", "1")
    }
  }
  if (remember) res.headers.append("Set-Cookie", `${cookieName}=${encodeURIComponent(name)}; Path=/; SameSite=Lax`)
  console.log(`${new Date().toISOString().slice(11, 19)} ${name.padEnd(10)} ${req.method} ${url.pathname}${url.search} ${res.status}`)
  return res
}

const server = Bun.serve({
  hostname: "127.0.0.1",
  port,
  // The notification stream pings every 15 s.
  idleTimeout: 60,
  fetch: handle,
})

console.log(
  `ferrybox mock API on http://${server.hostname}:${server.port} (fixture ${defaultScenario}${strict ? ", strict" : ""}); ` +
    `fixtures: ${Object.keys(fixtures).join(", ")}`
)
