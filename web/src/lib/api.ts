// The daemon's HTTP API, as the dashboard uses it. Types mirror the Go
// structs: api.Status, sshm.HostsResponse, web.SessionInfo.

export type Status = {
  version: string
  commit: string
  pid: number
  started_at: string
  uptime_seconds: number
  workspace: string
  socket: string
  http_addr: string
  schema: Record<string, number>
}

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
  uncertain?: string[]
  group?: string
  container?: string
  health: Health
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

export type SessionInfo = {
  authenticated: boolean
  password_set: boolean
}

export class ApiError extends Error {
  status: number
  constructor(status: number, message: string) {
    super(message)
    this.status = status
  }
}

// Called when the daemon answers 401: the session ended.
let onSignedOut: () => void = () => {}
export function setSignedOutHandler(f: () => void) {
  onSignedOut = f
}

async function request<T>(method: string, path: string, body?: unknown): Promise<T> {
  let res: Response
  try {
    res = await fetch(path, {
      method,
      credentials: "same-origin",
      headers: body === undefined ? undefined : { "Content-Type": "application/json" },
      body: body === undefined ? undefined : JSON.stringify(body),
    })
  } catch {
    throw new ApiError(0, "The ferrybox daemon is not answering.")
  }
  if (res.status === 401 && !path.startsWith("/v1/auth/")) {
    onSignedOut()
  }
  if (!res.ok) {
    let message = `${res.status} ${res.statusText}`
    try {
      const data = (await res.json()) as { error?: string }
      if (data.error) message = data.error
    } catch {
      // not JSON
    }
    throw new ApiError(res.status, message)
  }
  if (res.status === 204) return undefined as T
  return (await res.json()) as T
}

export const api = {
  session: () => request<SessionInfo>("GET", "/v1/auth/session"),
  login: (password: string) => request<void>("POST", "/v1/auth/login", { password }),
  logout: () => request<void>("POST", "/v1/auth/logout"),
  status: () => request<Status>("GET", "/v1/status"),
  hosts: () => request<HostsResponse>("GET", "/v1/hosts"),
}
