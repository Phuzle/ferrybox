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

// sentence starts a message from the daemon (Go errors are lower case) with
// a capital letter.
export function sentence(s: string): string {
  return s.charAt(0).toUpperCase() + s.slice(1)
}

// versionLabel is "v1.2.0" for releases and "dev" for local builds.
export function versionLabel(v: string): string {
  return /^\d/.test(v) ? `v${v}` : v
}
