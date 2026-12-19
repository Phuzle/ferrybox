// The daemon routes behind the AWS Databases screen. Types mirror the Go
// structs: aws.Database, aws.Instance (T-42), sshm.ForwardStatus and
// sshm.AddForwardRequest (T-16, T-41). There is no IAM token here: the
// browser never receives one; the screen shows `fbx aws db token` instead.

import { ApiError, request } from "@/lib/api"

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
    request<{ forward: Forward; warning?: string }>("POST", "/v1/forwards", {
      via: "ssm",
      host: profile,
      kind: "L",
      instance,
      spec,
      region: region || undefined,
    }),
  switchForward: (id: number, on: boolean) =>
    request<unknown>("POST", `/v1/forwards/${id}/${on ? "on" : "off"}`),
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
