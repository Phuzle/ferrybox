export function formatUptime(seconds: number): string {
  if (seconds < 60) return `${Math.max(0, Math.floor(seconds))} s`
  const m = Math.floor(seconds / 60)
  if (m < 60) return `${m} min`
  const h = Math.floor(m / 60)
  if (h < 48) return `${h} h`
  return `${Math.floor(h / 24)} d`
}

export function greeting(now = new Date()): string {
  const h = now.getHours()
  if (h < 5) return "Good night"
  if (h < 12) return "Good morning"
  if (h < 18) return "Good afternoon"
  return "Good evening"
}

export function plural(n: number, one: string, many = one + "s"): string {
  return `${n} ${n === 1 ? one : many}`
}

// Command and program names that stay lower case at the start of a
// sentence ("aws sso login failed", "ssh: connect to host ...").
const commands = new Set(["aws", "ssh", "ssh-keygen", "ssh-agent", "ssh-add", "fbx", "ferrybox", "kubectl", "brew", "sshd"])

// sentence starts a message from the daemon (Go errors are lower case) with
// a capital letter, unless it starts with a command name such as aws or ssh.
export function sentence(s: string): string {
  const first = /^[a-z][a-z0-9-]*/.exec(s)?.[0]
  if (first && commands.has(first)) return s
  return s.charAt(0).toUpperCase() + s.slice(1)
}

// fullStop ends a text that others wrote, so that more can follow it.
export const fullStop = (s: string) => (/[.!?:…]\s*$/.test(s) || !s.trim() ? s : `${s.trimEnd()}.`)

// versionLabel is "v1.2.0" for releases and "dev" for local builds.
export function versionLabel(v: string): string {
  return /^\d/.test(v) ? `v${v}` : v
}

// timeAgo is "just now", "5 min ago", "3 h ago" or "2 d ago".
export function timeAgo(iso: string, now = Date.now()): string {
  const s = (now - new Date(iso).getTime()) / 1000
  if (s < 45) return "just now"
  return `${formatUptime(s)} ago`
}

// oldest is the first of times (ISO): when a list of things checked one by one
// was last checked as a whole.
export function oldest(times: (string | undefined)[]): string | undefined {
  return times.filter((t) => t !== undefined).sort((a, b) => Date.parse(a) - Date.parse(b))[0]
}

// countdown is how long until something expires: "2 h 5 min", "12 min",
// "40 s", or "expired".
export function countdown(seconds: number): string {
  if (seconds <= 0) return "expired"
  const s = Math.floor(seconds)
  if (s < 60) return `${s} s`
  const m = Math.floor(s / 60)
  if (m < 60) return `${m} min`
  const h = Math.floor(m / 60)
  if (h < 48) return m % 60 ? `${h} h ${m % 60} min` : `${h} h`
  return `${Math.floor(h / 24)} d`
}

// dayText is "Dec 23, 2026", and clockText "21:00": the dashboard writes days
// and times one way, whatever the browser's language would do.
export const dayText = (iso: string): string => new Date(iso).toLocaleDateString("en-US", { month: "short", day: "numeric", year: "numeric" })
export const clockText = (iso: string, seconds = false): string => new Date(iso).toLocaleTimeString("en-GB", { hour: "2-digit", minute: "2-digit", ...(seconds && { second: "2-digit" }) })
export const dateTime = (iso: string): string => `${dayText(iso)}, ${clockText(iso)}`
