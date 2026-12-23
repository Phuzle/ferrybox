// What the mockup draws over time and the daemon does not keep yet: today it
// knows how a host is now, not how it was yesterday. The mock serves it at
// GET /v1/mockup/history. T-95 needs a real route for it (see the
// directions page, "What it needs").

export type SpanState = "up" | "slow" | "down" | "unknown"

/** A stretch of time in one state. No `to`: it still goes on. */
export type Span = { from: string; to?: string; state: SpanState }

export type MockupHistory = {
  /** By host name: 7 days, oldest first. */
  hosts: Record<string, { spans: Span[]; latency: number[] }>
  /** By SSO session: when each sign-in began and ended. */
  signIns: Record<string, { from: string; to?: string }[]>
  /** By forward id: when it was connected, and when it was trying. */
  tunnels: Record<string, Span[]>
}
