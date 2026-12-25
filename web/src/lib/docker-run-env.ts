// The text of a .env file, and which values are secret.

import type { RunEnv } from "@/lib/docker-run-command"

// readEnvText reads NAME=value lines the way Docker Compose does: comments,
// "export", quotes. bad is every line that is none of these.
export function readEnvText(text: string): { env: Required<RunEnv>[]; bad: string[] } {
  const s = text.replace(/\r\n?/g, "\n")
  const env = new Map<string, string>()
  const bad: string[] = []
  let i = 0
  while (i < s.length) {
    const end = s.indexOf("\n", i) < 0 ? s.length : s.indexOf("\n", i)
    const line = s.slice(i, end)
    const m = /^\s*(?:export\s+)?([A-Za-z_][\w.-]*)\s*=[ \t]*/.exec(line)
    if (!m) {
      if (line.trim() && !line.trim().startsWith("#")) bad.push(line.trim())
      i = end + 1
      continue
    }
    const start = i + m[0].length
    const mark = s[start]
    // A value in quotes can go over several lines.
    const quoted = mark === '"' ? /^"((?:[^"\\]|\\[\s\S])*)"/.exec(s.slice(start)) : mark === "'" ? /^'([^']*)'/.exec(s.slice(start)) : null
    if (quoted) {
      const escapes: Record<string, string> = { n: "\n", t: "\t", r: "\r" }
      env.set(m[1], mark === '"' ? quoted[1].replace(/\\([\s\S])/g, (all, c: string) => escapes[c] ?? ('"\\$'.includes(c) ? c : all)) : quoted[1])
      const after = s.indexOf("\n", start + quoted[0].length)
      i = after < 0 ? s.length : after + 1
    } else {
      env.set(m[1], s.slice(start, end).replace(/(^|\s)#.*$/, "").trim())
      i = end + 1
    }
  }
  return { env: [...env].map(([name, value]) => ({ name, value })), bad }
}

// isSecret: its name looks like it, or its value is an address with a
// password in it. Better one too many than one too few.
const secretName = /pass(word|wd|phrase|code)?s?([_-]|$|\d)|pwd|secret|token|credential|private|auth(?!or|_method)|jwt|dsn|salt|api_?key|(^|[_-])keys?([_-]|$)|[a-z]Key$|(database|db|postgres|mysql|mongo(db)?)_?(url|uri)$/i
export const isSecret = (name: string, value = "") => secretName.test(name) || /:\/\/[^/\s:@]*:[^/\s@]+@/.test(value)
