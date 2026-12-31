// The Apps API (docs: apps-api section 1), as the dashboard uses it. Types
// mirror internal/apps/types.go; the ones that file does not have yet
// (templates, databases, a host's check) are marked "screens' own": the
// parts that serve them may name things differently.

import { ApiError, request, send } from "@/lib/api"
import { buildPath, withSearch } from "@/lib/paths"
import { unlockHeaders } from "@/lib/terminals"

export type Kind = "web" | "worker" | "job" | "data"
export type Platform = "linux/amd64" | "linux/arm64"
export type SourceKind = "template" | "image" | "compose" | "code"

export type SourceRef = {
  kind: SourceKind
  template?: string
  answers?: Record<string, string>
  image?: string
  compose?: string
  repo?: string
  branch?: string
}

export type Container = {
  host: string
  environment: string
  name: string
  version: number
  state: string
  health?: string
  started: string
}

export type Service = {
  name: string
  kind: Kind
  port?: number
  parallel: boolean
  volumes?: string[]
  runtime?: string
  path?: string
  env?: string[]
  containers?: Container[]
}

export type State = "waiting" | "checking" | "fetching" | "backing_up" | "rehearsing" | "migrating" | "switching" | "verifying" | "live" | "went_back" | "stopped" | "broken" | "unknown"

export type Step = { state: State; service?: string; started: string; ended?: string; note?: string }

export type Deployment = {
  id: number
  run: string
  app: string
  environment: string
  host: string
  from: number
  to: number
  state: State
  known?: State
  steps: Step[]
  why: string
  code?: string
  error?: string
  started: string
  ended?: string
  heard?: string
}

export type DomainCheck = {
  state: "ok" | "missing" | "wrong" | "unchecked" | "no_ports" | "no_address"
  want: { name: string; type: string; values: string[]; ttl: number }
  have?: string[]
  ports: boolean
  closed?: string[]
  checked: string
}

export type Certificate = { domain: string; issuer: string; not_before: string; not_after: string; renew_error?: string }

export type Domain = {
  name: string
  service?: string
  redirect_to?: string
  http?: boolean
  password?: boolean
  dns: DomainCheck
  certificate?: Certificate
  // In GET /v1/apps/domains and a new domain's answer: what to do, in Go's words.
  advice?: string
}

export type Environment = {
  id: number
  app: string
  name: string
  hosts: { host: string }[]
  domains: Domain[]
  current: number
  variables_revision: number
  updates: "tell" | "deploy"
  deployment?: Deployment
  // proxy_error: the last load of its sites into Caddy failed (why); the host
  // serves the older site until a load works.
  proxy_error?: string
  // stopped: Stop stopped it; Start brings the version back.
  stopped?: boolean
  // seen: when its host last said which containers run; not there: not yet.
  seen?: string
  created: string
}

export type App = {
  id: number
  name: string
  title: string
  source: SourceRef
  services: Service[]
  environments: Environment[]
  created: string
}

export type ImagePin = { service: string; ref: string; digest: string; platform: Platform }

export type Version = {
  id: number
  app: string
  environment: string
  number: number
  sum: string
  compose?: string
  changed?: string[]
  images: ImagePin[]
  services: Service[]
  variables_revision: number
  from: { source: SourceRef; revision?: string; copy_of?: { environment: string; number: number }; back?: { environment: string; number: number } }
  made: string
}

export type Variable = { name: string; secret: boolean; value?: string; set?: boolean; revision: number; changed: string }
export type VariableChange = { name: string; value?: string; secret?: boolean; remove?: boolean }
export type VariableDiff = { name: string; change: "added" | "changed" | "removed"; secret: boolean; old?: string; new?: string }
// undo: undo can go back to it (its secrets are still kept).
export type VariableRevision = { revision: number; made: string; changes: VariableDiff[]; undo?: boolean }
export type Variables = { revision: number; variables: Variable[] }

export type PlanChange = { service: string; kind: Kind; change: string; old?: string; new?: string; gap?: boolean }

export type Plan = {
  app: string
  environment: string
  host: string
  from: number
  to: Version | null
  services: PlanChange[]
  variables?: VariableDiff[]
  room: { disk_free: number; disk_needed: number; memory_free: number; memory_needed: number }
  backups?: string[]
  rehearsal: boolean
  gap: boolean
  warnings?: string[]
  refused?: string
  confirm?: string
  expires?: string
  // Screens' own: the domains of a new app, with their DNS check.
  domains?: Domain[]
  // reads: the variables the file reads; missing: those it needs that have
  // no value (the plan is refused until they have one).
  reads?: string[]
  missing?: string[]
}

export type AppsHost = {
  host: string
  on: boolean
  since?: string
  platform?: Platform
  proxy?: string
  blocked?: string
  apps: number
  // The host did not answer the last look, as a sentence.
  unreachable?: string
  // The running or last job (switch on or off) since ferrybox started.
  job?: HostJob
}

// HostJob is what POST /v1/apps/hosts/{host}/on and DELETE …/{host} answer
// (202), and a host's job in the list: its steps as they go.
export type HostJobStep = { id: string; text: string; state: "waiting" | "running" | "done" | "skipped" | "failed"; detail?: string }
export type HostJob = {
  host: string
  action: string
  state: "running" | "done" | "failed"
  steps: HostJobStep[]
  error?: string
  started: string
  ended?: string
  platform?: Platform
  proxy?: string
}

// HostCheck (screens' own) is what "Use this host for apps" finds and will do.
export type HostCheck = {
  host: string
  checks: { name: string; ok: boolean | "fix"; detail: string }[]
  will: string[]
  refused?: string
  confirm?: string
  expires?: string
}

// Template (screens' own; part 6 makes them).
export type TemplateQuestion = { name: string; label: string; secret?: boolean; default?: string; made_up?: boolean }
export type Template = { name: string; title: string; what: string; kinds: Kind[]; questions?: TemplateQuestion[]; kept?: Kept[] }
// Kept is a value a saved template keeps: a variable's, or one written in a
// service's environment. ask: it looks private, so the dialog starts it as
// "ask for it".
// cant_ask: why it can't be asked for (a command, a label, a value that
// reads other variables): it stays as it is.
export type Kept = { name: string; value: string; service?: string; ask?: boolean; cant_ask?: string }
export type SaveTemplate = { name: string; title: string; what?: string; ask?: string[]; preview?: boolean; replace?: boolean }

// Database (screens' own; part 9): a data service and its backups in Sync.
export type Snapshot = { tag: string; made: string; size: number }
export type Database = {
  service: string
  engine: string
  sync_app?: string
  schedule?: string
  state: "ok" | "late" | "failed" | "off"
  why?: string
  last?: string
  size?: number
  snapshots: Snapshot[]
}

// Restore (apps-api section 10; part 9): a dump loaded into a new
// database. T-119 gives a number id, progress as a word while it swaps or
// goes back ("Swapping"), and whether the old database is still there to go
// back to. A table's now is -1 when the database in use has no such table.
export type Restore = {
  id: number
  service: string
  snapshot: string
  // unknown: a swap or the way back whose end ferrybox did not see; it asks
  // the host again in the background, and nothing can be done meanwhile.
  state: "loading" | "ready" | "swapped" | "thrown_away" | "failed" | "unknown"
  progress?: number | string
  // now_about: now is the server's estimate, not counted; now_unknown: the
  // table is there, its rows are not known (now is -1). backup -1: not known.
  tables?: { name: string; backup: number; now: number; now_about?: boolean; now_unknown?: boolean }[]
  error?: string
  // warning: what went wrong that did not stop it ("…: if it is stopped,
  // start it" shows Start beside it).
  warning?: string
  // not_copied: what the database in use has beside its tables that the
  // restored one has not (settings, who may connect), as sentences.
  not_copied?: string
  confirm?: string
  can_go_back?: boolean
  old_removed?: boolean
  made?: string
}

export type AppPatch = {
  title?: string
  services?: ({ name: string } & Partial<Pick<Service, "kind" | "port" | "parallel">>)[]
}

export type NewApp = {
  name: string
  host: string
  source: SourceRef
  services?: Pick<Service, "name" | "kind" | "port">[]
  domains?: { name: string; service: string; http?: boolean }[]
  // variables: saved with the app as its first revision.
  variables?: VariableChange[]
}

// Paths of the dashboard.
export const appsPath = "/apps"
export const newAppPath = (host?: string) => withSearch("/apps/new", { host })
export const appPath = (app: string, tab?: string, env?: string) =>
  withSearch(tab ? buildPath("/apps/:app/:tab", { app, tab }) : buildPath("/apps/:app", { app }), { env: env && env !== "production" ? env : undefined })
export const deploymentPath = (id: number) => buildPath("/apps/deployments/:id", { id: String(id) })
export const hostForAppsPath = (name: string) => buildPath("/apps/hosts/:name", { name })
export const restorePath = (app: string, env: string, service: string) => withSearch(buildPath("/apps/:app/backups/restore", { app }), { env: env !== "production" ? env : undefined, db: service })

export const domainHref = (d: { name: string; http?: boolean }) => `${d.http ? "http" : "https"}://${d.name}`

// Keys of the API.
const A = (app: string) => `/v1/apps/${encodeURIComponent(app)}`
const E = (app: string, env: string) => `${A(app)}/environments/${encodeURIComponent(env)}`
export const appsKeys = {
  list: "/v1/apps",
  app: A,
  env: E,
  versions: (app: string, env: string) => `${E(app, env)}/versions`,
  deployments: (app: string, env: string) => withSearch("/v1/apps/deployments", { app, env, limit: "10" }),
  deployment: (id: number | string) => `/v1/apps/deployments/${id}`,
  log: (id: number | string) => `/v1/apps/deployments/${id}/log`,
  variables: (app: string, env: string) => `${E(app, env)}/variables`,
  history: (app: string, env: string) => `${E(app, env)}/variables/history`,
  resources: (app: string, env: string) => `${E(app, env)}/resources`,
  databases: (app: string, env: string) => `${E(app, env)}/databases`,
  hosts: "/v1/apps/hosts",
  domains: "/v1/apps/domains",
  templates: "/v1/apps/templates",
}

// errorCode is the daemon's machine word for a failed call: every Apps
// error answers {code, error}, error being a sentence for people.
export function errorCode(e: unknown): string | undefined {
  if (!(e instanceof ApiError)) return undefined
  return (e.body as { code?: string } | undefined)?.code
}

// The code part 4 answers when an image needs a registry login (part 12).
export const needsLogin = (e: unknown) => errorCode(e) === "image_login"
export const isLocked = (e: unknown) => e instanceof ApiError && e.status === 423

// ask is the first call of a confirmed action: it changes nothing and
// answers the plan (or 409 confirm_needed) with a token.
async function ask<T>(method: string, path: string, body?: unknown): Promise<T> {
  try {
    return await request<T>(method, path, body)
  } catch (e) {
    if (errorCode(e) === "confirm_needed") return (e as ApiError).body as T
    throw e
  }
}
// confirmed adds the token to a path that may have a query already.
export const confirmed = (path: string, token: string, more: Record<string, string | undefined> = {}) => {
  const [base, query = ""] = path.split("?")
  return withSearch(base, { ...more, confirm: token }, query)
}

// FirstAnswer is what the first call of a confirmed action answers: the
// token, Go's sentence, and what must be read before the yes.
export type FirstAnswer = { confirm: string; error?: string; code?: string; forget?: boolean; stays?: string[]; warnings?: string[]; warning?: string }
// saysMore: the first answer says more than "sure?" (a warning, a forget,
// what stays on the host): the screen shows it and asks again before it
// sends the token (T-116 must 5).
export const saysMore = (a: FirstAnswer) => !!(a.forget || a.stays?.length || a.warnings?.length || a.warning)
// Stepped is a confirmed action's outcome: done, or asked (show it, then go
// again with its token).
export type Stepped<T> = { done: T; asked?: undefined } | { asked: FirstAnswer; done?: undefined }
// askThenGo asks for a token and goes with it at once, unless the answer
// says more, or the call with the token asks a second yes: then it gives
// that answer back to be shown. With a token (the user read it) it goes.
export async function askThenGo<T>(ask: () => Promise<unknown>, go: (token: string) => Promise<T>, token?: string): Promise<Stepped<T>> {
  let t = token
  if (!t) {
    const a = (await ask()) as FirstAnswer
    if (!a.confirm || saysMore(a)) return { asked: a }
    t = a.confirm
  }
  try {
    return { done: await go(t) }
  } catch (e) {
    if (errorCode(e) === "confirm_needed") return { asked: (e as ApiError).body as FirstAnswer }
    throw e
  }
}

// LogPart is the next part of a helper's log; offset is the one to ask for next.
const R = (app: string, env: string, service: string, id?: Restore["id"], step?: string) =>
  `${E(app, env)}/databases/${encodeURIComponent(service)}/restore${id === undefined ? "" : `/${encodeURIComponent(String(id))}`}${step ? `/${step}` : ""}`
const restoreStep = (path: string, token?: string) => (token ? request<Restore>("POST", confirmed(path, token)) : ask<{ confirm: string }>("POST", path))

export type LogPart = { text: string; offset: number; done?: boolean }

export const appsApi = {
  // A secret answer (a template's secret question) goes only from an unlocked page.
  // A new app may carry secrets (template answers): only an unlocked page
  // may plan or make one (423 otherwise).
  checkNew: (a: NewApp) => request<Plan>("POST", "/v1/apps/check", a, { headers: unlockHeaders() }),
  // The plan's token makes the app and starts its first deployment.
  create: (a: NewApp, token: string) => request<Deployment>("POST", confirmed("/v1/apps", token), a, { headers: unlockHeaders() }),
  plan: (app: string, env: string) => request<Plan>("POST", `${E(app, env)}/plan`, {}),
  deploy: (app: string, env: string, token: string) => request<Deployment>("POST", confirmed(`${E(app, env)}/deployments`, token)),
  stopDeployment: (id: number) => request<Deployment>("POST", `/v1/apps/deployments/${id}/stop`),
  // take: "take it as it is" for an unknown deployment. The first call
  // answers what runs on the host (409 with a token); the second takes it.
  askTake: (id: number) => ask<FirstAnswer>("POST", `/v1/apps/deployments/${id}/take`),
  take: (id: number, token: string) => request<Deployment>("POST", confirmed(`/v1/apps/deployments/${id}/take`, token)),
  log: (id: number, offset: number) => request<LogPart>("GET", withSearch(appsKeys.log(id), { offset: String(offset) })),
  addEnvironment: (app: string, name: string, host: string) => request<Environment>("POST", `${A(app)}/environments`, { name, host }),
  // PATCH A: title, and per service kind, port and parallel. Takes effect with the next version.
  patchApp: (app: string, patch: AppPatch) => request<App>("PATCH", A(app), patch),
  stop: (app: string, env: string, token?: string) => (token ? request<Environment>("POST", confirmed(`${E(app, env)}/stop`, token)) : ask<{ confirm: string }>("POST", `${E(app, env)}/stop`)),
  start: (app: string, env: string) => request<Environment>("POST", `${E(app, env)}/start`),
  restart: (app: string, env: string, service: string) => request<unknown>("POST", `${E(app, env)}/services/${encodeURIComponent(service)}/restart`),
  remove: (app: string, volumes: string[], token?: string) => {
    const path = withSearch(A(app), {}, volumes.map((v) => `volume=${encodeURIComponent(v)}`).join("&"))
    return token ? request<unknown>("DELETE", confirmed(path, token)) : ask<{ confirm: string }>("DELETE", path)
  },
  saveVariables: (app: string, env: string, revision: number, changes: VariableChange[]) =>
    request<Variables>("PUT", appsKeys.variables(app, env), { revision, changes }, { headers: changes.some((c) => c.secret && c.value) ? unlockHeaders() : {} }),
  undoVariables: (app: string, env: string, revision: number, to: number) => request<Variables>("POST", `${appsKeys.variables(app, env)}/undo`, { revision, to }),
  reveal: (app: string, env: string, names: string[]) => request<{ revision: number; values: Record<string, string> }>("POST", `${appsKeys.variables(app, env)}/reveal`, { names }, { headers: unlockHeaders() }),
  logStream: (app: string, env: string, service: string, after: string | undefined, signal: AbortSignal) =>
    send("GET", withSearch(`${E(app, env)}/logs`, { service }), undefined, { headers: after ? { "Last-Event-ID": after } : {}, signal }),
  addDomain: (app: string, env: string, d: { name: string; service: string; http?: boolean }) => request<Domain>("POST", `${E(app, env)}/domains`, d),
  checkDomain: (app: string, env: string, name: string) => request<Domain>("POST", `${E(app, env)}/domains/${encodeURIComponent(name)}/check`),
  setPassword: (app: string, env: string, name: string, password: string) =>
    request<Domain>("PUT", `${E(app, env)}/domains/${encodeURIComponent(name)}/password`, { password }, { headers: unlockHeaders() }),
  removeDomain: (app: string, env: string, name: string, token?: string) => {
    const path = `${E(app, env)}/domains/${encodeURIComponent(name)}`
    return token ? request<unknown>("DELETE", confirmed(path, token)) : ask<{ confirm: string }>("DELETE", path)
  },
  checkHost: (host: string) => request<HostCheck>("POST", `/v1/apps/hosts/${encodeURIComponent(host)}/check`),
  // lookHost: "Try again", waits for one look at the host.
  lookHost: (host: string) => request<AppsHost>("POST", `/v1/apps/hosts/${encodeURIComponent(host)}/look`),
  // setAddress: the host's public address when ferrybox can't see it
  // (behind NAT or a tunnel); "" forgets it. Domain checks and records use it.
  setAddress: (host: string, address: string) => request<{ address: string }>("PUT", `/v1/apps/hosts/${encodeURIComponent(host)}/address`, { address }),
  useHost: (host: string, token: string) => request<HostJob>("POST", confirmed(`/v1/apps/hosts/${encodeURIComponent(host)}/on`, token)),
  restore: (app: string, env: string, service: string, snapshot: string, token?: string) => {
    const path = withSearch(`${E(app, env)}/databases/${encodeURIComponent(service)}/restore`, { snapshot })
    return token ? request<Restore>("POST", confirmed(path, token, {})) : ask<{ confirm: string }>("POST", path)
  },
  restores: (app: string, env: string, service: string) => request<{ restores: Restore[] }>("GET", R(app, env, service)),
  restoreState: (app: string, env: string, service: string, id: Restore["id"]) => request<Restore>("GET", R(app, env, service, id)),
  // swap, goBack (after a swap, while the old database is there) and
  // removeOld (no way back after it) each ask first, then go with the token.
  swap: (app: string, env: string, service: string, id: Restore["id"], token?: string) => restoreStep(R(app, env, service, id, "swap"), token),
  goBack: (app: string, env: string, service: string, id: Restore["id"], token?: string) => restoreStep(R(app, env, service, id, "back"), token),
  removeOld: (app: string, env: string, service: string, id: Restore["id"], token?: string) => restoreStep(R(app, env, service, id, "remove-old"), token),
  // A swap whose end is not known, on a host that does not answer: the
  // user says how it ended.
  tookPlace: (app: string, env: string, service: string, id: Restore["id"], token?: string) => restoreStep(R(app, env, service, id, "took-place"), token),
  didNotTakePlace: (app: string, env: string, service: string, id: Restore["id"], token?: string) => restoreStep(R(app, env, service, id, "did-not-take-place"), token),
  // throwAway: a copy that was in use (after a way back) Go throws away only
  // after a yes: its 409 comes back as asked, to be shown (T-122 third).
  throwAway: async (app: string, env: string, service: string, id: Restore["id"], token?: string): Promise<Stepped<Restore>> => {
    try {
      return { done: await request<Restore>("DELETE", token ? confirmed(R(app, env, service, id), token) : R(app, env, service, id)) }
    } catch (e) {
      if (errorCode(e) === "confirm_needed") return { asked: (e as ApiError).body as FirstAnswer }
      throw e
    }
  },
  // Save as template: preview answers what would be kept; a taken name is
  // 409 name_taken until replace.
  saveTemplate: (app: string, env: string, t: SaveTemplate) => request<Template>("POST", `${E(app, env)}/save-template`, t),
}
