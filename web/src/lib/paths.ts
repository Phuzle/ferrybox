// Paths for the router (lib/router.tsx), without React: detail-page
// patterns ("/aws/databases/:id") and query strings.

// matchPath matches path against pattern ("/aws/databases/:id"): the
// params, decoded, or undefined. A trailing slash is ignored.
export function matchPath(pattern: string, path: string): Record<string, string> | undefined {
  const trim = (s: string) => (s.length > 1 ? s.replace(/\/+$/, "") : s)
  const a = trim(pattern).split("/")
  const b = trim(path).split("/")
  if (a.length !== b.length) return undefined
  const params: Record<string, string> = {}
  for (let i = 0; i < a.length; i++) {
    if (a[i].startsWith(":")) {
      if (!b[i]) return undefined
      try {
        params[a[i].slice(1)] = decodeURIComponent(b[i])
      } catch {
        return undefined
      }
    } else if (a[i] !== b[i]) {
      return undefined
    }
  }
  return params
}

// buildPath fills a pattern's params, encoded: buildPath("/keys/:id", {id}).
export function buildPath(pattern: string, params: Record<string, string>): string {
  return pattern.replace(/:([A-Za-z_][A-Za-z0-9_]*)/g, (_, name: string) => encodeURIComponent(params[name] ?? ""))
}

// withSearch is path with params set (undefined or "" removes one).
export function withSearch(path: string, params: Record<string, string | undefined>, search = ""): string {
  const q = new URLSearchParams(search)
  for (const [k, v] of Object.entries(params)) {
    if (v === undefined || v === "") q.delete(k)
    else q.set(k, v)
  }
  const s = q.toString()
  return s ? `${path}?${s}` : path
}
