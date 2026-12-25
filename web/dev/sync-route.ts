// What the mock's Sync routes (dev/sync.ts, dev/pulls.ts) share.

import type { MockSync } from "./fixtures/sync-data"

export type SyncCtx = {
  req: Request
  url: URL
  sync: MockSync
  p: Record<string, string>
  body: <T>() => Promise<T>
  // cli is a command as the daemon writes it in its answers.
  cli: (args: string) => string
  // changed sends a change event of that kind.
  changed: (kind: string) => void
  // confirm answers the confirm_needed 409 (with extra), the confirm_stale
  // one, or nothing when the request carries a good token for target.
  confirm: (target: string, error: string, extra: Record<string, unknown>) => Response | undefined
}

export type SyncRoute = { method: string; pattern: string; handle: (c: SyncCtx) => Response | Promise<Response> }

export const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json", "Cache-Control": "no-store" } })
export const fail = (status: number, code: string, error: string) => json(status, { error, code })

// A thrown Response is the answer (the lookups below).
export const need = <T>(v: T | undefined, code: string, error: string): T => {
  if (v === undefined) throw fail(404, code, error)
  return v
}

export function num(c: SyncCtx, key: string, def: number, max: number): number {
  const v = c.url.searchParams.get(key)
  if (v === null) return def
  if (!/^\d+$/.test(v) || Number(v) > max) throw fail(400, "bad_request", `${key}: want a number up to ${max}`)
  return Number(v)
}
