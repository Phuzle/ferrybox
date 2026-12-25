// Settings > General: what the daemon can change from here (daemon/settings.go,
// sshm/keepalive.go, web/password.go), and the words for it.

import { ApiError, request } from "@/lib/api"
import { countdown, plural } from "@/lib/format"

export type Settings = {
  terminal: string
  /** found: the app is in one of the usual folders. */
  terminals: { id: string; found: boolean }[]
  hold_for: string
  workspace: string
  config: string
  address: string
  https_url?: string
  short_name: boolean
  /** Why config.json does not load as it is now. */
  problem?: string
}

export type KeepAlive = {
  on: string[]
  off: string[]
  /** Hosts with other values than the switch writes; it leaves them alone. */
  own: string[]
  lines: string[]
  file: string
  changed?: string[]
  backup?: string
}

export const settingsKeys = {
  settings: "/v1/settings",
  keepAlive: "/v1/ssh/keepalive",
  sessions: "/v1/auth/sessions",
}

export const settingsApi = {
  save: (change: { terminal?: string; hold_for?: string }) => request<Settings>("PATCH", settingsKeys.settings, change),
  keepAlive: (on: boolean, hosts?: string[]) => request<KeepAlive>("PUT", settingsKeys.keepAlive, { on, hosts }),
  signOutOthers: () => request<{ signed_out: number }>("DELETE", settingsKeys.sessions),
}

const terminalNames: Record<string, string> = {
  terminal: "Terminal",
  iterm2: "iTerm2",
  ghostty: "Ghostty",
  warp: "Warp",
  print: "None, print the command",
}

export const terminalName = (id: string) => terminalNames[id] ?? id

// keepAliveText says for how many of ferrybox's hosts keep-alive is on.
export function keepAliveText(k: KeepAlive): string {
  const all = k.on.length + k.off.length + k.own.length
  const own = k.own.length > 0 ? `, ${k.own.length} with ${k.own.length === 1 ? "its" : "their"} own values` : ""
  if (all === 0) return "No host added in ferrybox yet"
  if (k.on.length === all) return `On for ${all === 1 ? "the one host" : `all ${all} hosts`}`
  if (k.on.length === 0) return `Off for ${k.off.length === all ? (all === 1 ? "the one host" : `all ${all} hosts`) : `${k.off.length} of ${all}`}${own}`
  return `On for ${k.on.length} of ${all}${own}`
}

// keepAliveValue is the side of the switch that is true for every host it is
// for, "" when they differ.
export function keepAliveValue(k: KeepAlive): "on" | "off" | "" {
  if (k.on.length > 0 && k.off.length === 0) return "on"
  if (k.on.length === 0 && k.off.length > 0) return "off"
  return ""
}

const units: Record<string, number> = { h: 3600, m: 60, s: 1 }

// durationSeconds reads a Go duration ("12h", "1h30m0s").
export const durationSeconds = (d: string) => [...d.matchAll(/(\d+(?:\.\d+)?)([hms])/g)].reduce((sum, [, n, unit]) => sum + Number(n) * units[unit], 0)

const holds = ["1h", "4h", "12h", "24h", "72h"]

// holdText is "4 hours", "3 days", or for a value from config.json that is not
// a round one, "1 h 30 min".
export function holdText(d: string): string {
  const s = durationSeconds(d)
  if (s % 86400 === 0) return plural(s / 86400, "day")
  if (s % 3600 === 0) return plural(s / 3600, "hour")
  return countdown(s)
}

// holdChoices are the values to pick, and the one there is now if it is
// another. value is now's name in that list.
export function holdChoices(now: string): { value: string; choices: string[] } {
  const same = holds.find((h) => durationSeconds(h) === durationSeconds(now))
  if (same) return { value: same, choices: holds }
  return { value: now, choices: [...holds, now].sort((a, b) => durationSeconds(a) - durationSeconds(b)) }
}

// The rules for a new password, as the daemon has them (web.CheckPassword).
export const minPassword = 8
export const maxPassword = 256

export type PasswordProblem = { field: "current" | "new" | "again" | "form"; text: string }

// newPasswordProblem is what is wrong with the form before it is sent.
export function newPasswordProblem(next: string, again: string): PasswordProblem | undefined {
  const n = [...next].length
  if (n < minPassword) return { field: "new", text: `Use at least ${minPassword} characters.` }
  if (n > maxPassword) return { field: "new", text: `Use at most ${maxPassword} characters.` }
  if (next !== again) return { field: "again", text: "This is not the same as the new password." }
  return undefined
}

// passwordAnswer is what the daemon's refusal means, and for which field.
export function passwordAnswer(e: unknown): PasswordProblem {
  const text = e instanceof Error ? e.message : String(e)
  if (!(e instanceof ApiError)) return { field: "form", text }
  switch ((e.body as { code?: string } | undefined)?.code) {
    case "password_wrong":
      return { field: "current", text: "That is not the current password." }
    case "password_wait":
      return { field: "current", text: "Too many wrong passwords. Try again in a minute." }
  }
  return { field: e.status === 400 ? "new" : "form", text }
}

// signedOutText says what became of the other browsers.
export const signedOutText = (n: number) => (n === 0 ? "No other browser was signed in" : `${plural(n, "other browser")} ${n === 1 ? "was" : "were"} signed out`)
