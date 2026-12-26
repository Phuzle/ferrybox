// The mock's Settings > General: the daemon's settings, keep-alive on the
// scenario's own hosts, the dashboard password ("mock password") and the
// other browsers that are signed in.

import type { HostsResponse } from "../src/lib/api"
import { durationSeconds, maxPassword, minPassword, type KeepAlive, type Settings } from "../src/lib/settings"
import type { Fixture } from "./fixtures/types"

export type SettingsState = Pick<Fixture, "status" | "configProblem"> & { hosts: HostsResponse; settings?: MockSettings }

// What of it changes while the mock runs.
export type MockSettings = { on: Set<string>; own: Set<string>; password: string; wrong: number[]; others: number }

type SettingsCtx = { s: SettingsState; body: <T>() => Promise<T> }
type SettingsRoute = { method: string; pattern: string; handle: (c: SettingsCtx) => Response | Promise<Response> }

const json = (status: number, body: unknown, headers: Record<string, string> = {}) =>
  new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json", "Cache-Control": "no-store", ...headers } })
const fail = (status: number, error: string, code?: string) => json(status, { error, code }, status === 429 ? { "Retry-After": "60" } : {})

const ours = (s: SettingsState) => s.hosts.hosts.filter((h) => h.source === "ferrybox" && !h.shadowed).map((h) => h.name)

// At first one of three hosts is off, and the third has its own values.
function of(s: SettingsState): MockSettings {
  const names = ours(s)
  return (s.settings ??= {
    on: new Set(names.filter((_, i) => i % 3 !== 1 && i !== 2)),
    own: new Set(names.slice(2, 3)),
    password: "mock password",
    wrong: [],
    others: 2,
  })
}

// checkPassword is undefined for the dashboard's password, and the refusal
// for any other.
export function checkPassword(s: SettingsState, password: string): Response | undefined {
  const m = of(s)
  m.wrong = m.wrong.filter((t) => t > Date.now() - 60_000)
  if (m.wrong.length >= 5) return fail(429, "too many wrong passwords: wait a minute", "password_wait")
  if (password === m.password) return undefined
  m.wrong.push(Date.now())
  return fail(403, "wrong password", "password_wrong")
}

const settings = (s: SettingsState): Settings => ({
  terminal: s.status.terminal,
  terminals: ["terminal", "iterm2", "ghostty", "warp", "print"].map((id) => ({ id, found: id !== "ghostty" && id !== "warp" })),
  hold_for: s.status.hold_for,
  workspace: s.status.workspace,
  config: `${s.status.workspace}/config.json`,
  address: `http://${s.status.http_addr}`,
  // A development build has no fbx.
  https_url: s.status.namespace === "ferrybox" ? "https://ferrybox.localhost" : undefined,
  short_name: s.status.namespace === "ferrybox",
  problem: s.configProblem,
})

const keepAlive = (s: SettingsState): KeepAlive => {
  const { on, own } = of(s)
  const names = ours(s)
  return {
    on: names.filter((n) => on.has(n)),
    off: names.filter((n) => !on.has(n) && !own.has(n)),
    own: names.filter((n) => own.has(n)),
    lines: ["ServerAliveInterval 60", "ServerAliveCountMax 3"],
    file: "/Users/you/.ssh/ferrybox/config",
  }
}

export const settingsRoutes: SettingsRoute[] = [
  { method: "GET", pattern: "/v1/settings", handle: (c) => json(200, settings(c.s)) },
  {
    method: "PATCH",
    pattern: "/v1/settings",
    handle: async (c) => {
      const req = await c.body<{ terminal?: string; hold_for?: string }>()
      if (c.s.configProblem) return fail(500, c.s.configProblem)
      if (Object.keys(req).some((k) => k !== "terminal" && k !== "hold_for")) return fail(400, "the body can have terminal and hold_for, no other settings")
      if (req.terminal !== undefined && !settings(c.s).terminals.some((t) => t.id === req.terminal)) return fail(400, `terminal: "${req.terminal}" is not one of terminal, iterm2, ghostty, warp, print`)
      if (req.hold_for !== undefined && durationSeconds(req.hold_for) < 60) return fail(400, `hold_for: "${req.hold_for}": use a duration from 1m to 720h, such as "12h"`)
      Object.assign(c.s.status, req)
      return json(200, settings(c.s))
    },
  },
  { method: "GET", pattern: "/v1/ssh/keepalive", handle: (c) => json(200, keepAlive(c.s)) },
  {
    method: "PUT",
    pattern: "/v1/ssh/keepalive",
    handle: async (c) => {
      const req = await c.body<{ on: boolean; hosts?: string[] }>()
      const was = keepAlive(c.s)
      const changed = (req.on ? was.off : was.on).filter((n) => !req.hosts || req.hosts.includes(n))
      for (const n of changed) of(c.s).on[req.on ? "add" : "delete"](n)
      return json(200, { ...keepAlive(c.s), changed, backup: changed.length > 0 ? "/Users/you/.ssh/ferrybox/backups/ssh_ferrybox_config-20261225T090000Z" : undefined })
    },
  },
  {
    method: "POST",
    pattern: "/v1/auth/password",
    handle: async (c) => {
      const req = await c.body<{ current: string; new: string }>()
      const m = of(c.s)
      const n = [...req.new].length
      if (n < minPassword) return fail(400, `the password needs at least ${minPassword} characters`)
      if (n > maxPassword) return fail(400, `the password can have at most ${maxPassword} characters`)
      const no = checkPassword(c.s, req.current)
      if (no) return no
      const signed_out = m.others
      Object.assign(m, { password: req.new, others: 0 })
      return json(200, { signed_out })
    },
  },
  { method: "GET", pattern: "/v1/auth/sessions", handle: (c) => json(200, { others: of(c.s).others }) },
  {
    method: "DELETE",
    pattern: "/v1/auth/sessions",
    handle: (c) => {
      const m = of(c.s)
      const signed_out = m.others
      m.others = 0
      return json(200, { signed_out })
    },
  },
]
