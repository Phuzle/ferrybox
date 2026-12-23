// What the mockup draws over time and the daemon does not keep yet: today it
// knows how a host is now, not how it was yesterday. The mock serves it at
// GET /v1/mockup/history. T-95 needs a real route for it (see the
// "/about" page).

export type SpanState = "up" | "slow" | "down" | "unknown"

/** A stretch of time in one state. No `to`: it still goes on. */
export type Span = { from: string; to?: string; state: SpanState }

export type MockupHistory = {
  /**
   * By host name: 7 days of states, oldest first, and its answer times in
   * ms, evenly spaced and ending now; null where nothing was measured.
   */
  hosts: Record<string, { spans: Span[]; week: (number | null)[]; day: (number | null)[] }>
  /** By SSO session: when each sign-in began and ended. */
  signIns: Record<string, { from: string; to?: string }[]>
  /** By forward id: when it was connected, and when it was trying. */
  tunnels: Record<string, Span[]>
  /** What the backups hold on this Mac: bytes by app, one value a day, ending today. */
  storage?: { disk: number; free: number; apps: Record<string, number[]> }
}
