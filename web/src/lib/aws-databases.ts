// The daemon routes behind the AWS Databases screen. Types mirror the Go
// structs: aws.Database, aws.Instance (T-42), sshm.ForwardStatus,
// sshm.AddForwardRequest and sshm.RemoveForwardConfirm (T-16, T-41, T-58).
// The forwards routes are on HTTP behind the session (T-58); the daemon
// takes only loopback forwards from the dashboard. There is no IAM token
// here: the browser never receives one; the screen shows
// `fbx aws db token` instead.

import { ApiError, confirmFirst, request, type Confirm } from "@/lib/api"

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
  | "not-running"

export type Forward = {
  id: number
  host: string // the AWS profile, for an SSM forward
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
}

// The answer to POST /v1/forwards.
export type AddForwardResponse = { forward: Forward; warning?: string }

// The 409 body of a first DELETE /v1/forwards/{id}.
export type RemoveForwardConfirm = Confirm & { forward: Forward }

export type AWSLogin = {
  running: boolean
  output: string
  error?: string
  started: string
  token: { session: string; signed_in: boolean; expires_at?: string }
}

function q(profile: string, refresh: boolean) {
  const p = new URLSearchParams({ profile })
  if (refresh) p.set("refresh", "1")
  return p.toString()
}

const enc = encodeURIComponent

export const awsDB = {
  list: (profile: string, refresh = false) =>
    request<AWSDatabases>("GET", `/v1/aws/databases?${q(profile, refresh)}`),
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
  // removeForward changes nothing: it answers with the token to confirm
  // (or, from an older daemon, has already removed it).
  removeForward: (id: number) =>
    confirmFirst<unknown>("DELETE", `/v1/forwards/${id}`) as Promise<
      { confirm: RemoveForwardConfirm } | { done: unknown }
    >,
  confirmRemoveForward: (id: number, token: string) =>
    request<unknown>("DELETE", `/v1/forwards/${id}?confirm=${enc(token)}`),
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
