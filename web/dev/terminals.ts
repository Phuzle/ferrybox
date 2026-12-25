// The mock's terminals (/v1/terminals): the whole API, with a small fake
// shell behind it. No ssh, no shell, no process: every byte is made here.
// "help" in a terminal lists what it knows. The password is the mock's
// ("mock password").

import type { HostsResponse } from "../src/lib/api"
import type { Terminal, TerminalList } from "../src/lib/terminals"
import { iso } from "./fixtures/types"
import { checkPassword, type SettingsState } from "./settings"

export const lockAfter = 15 * 60_000
const most = 8
// As the daemon: the newest 1 MiB of output is kept.
const kept = 1024 * 1024
const inputMost = 64 * 1024

// key is the page that the stream is for.
type Client = { key: string; event: (text: string) => void; close: () => void }

// What of it changes while the mock runs.
// keys are the pages that typed the password: until when, and the timer.
export type MockTerminals = { keys: Map<string, { until: number; timer?: ReturnType<typeof setTimeout> }>; list: Shell[]; n: number }

type TerminalsState = SettingsState & { hosts: HostsResponse; terminals?: MockTerminals; terminalsNotHere?: string }
type TerminalsCtx = { req: Request; url: URL; s: TerminalsState; p: Record<string, string>; body: <T>() => Promise<T> }
type TerminalsRoute = { method: string; pattern: string; handle: (c: TerminalsCtx) => Response | Promise<Response> }

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json", "Cache-Control": "no-store" } })
const fail = (status: number, error: string, code?: string) => json(status, { error, code })
const done = () => new Response(null, { status: 204 })

const enc = new TextEncoder()
const dec = new TextDecoder()

function base64(bytes: Uint8Array): string {
  let s = ""
  for (let i = 0; i < bytes.length; i += 0x8000) s += String.fromCharCode(...bytes.subarray(i, i + 0x8000))
  return btoa(s)
}

const event = (name: string, data: unknown, id?: number) => `event: ${name}\n${id === undefined ? "" : `id: ${id}\n`}data: ${typeof data === "string" ? data : JSON.stringify(data)}\n\n`

const files = ["backup.sh", "docker-compose.yml", "logs", "README.md", "site", "uploads"]
const words = ["busy", "clear", "colors", "exit", "help", "links", "lock", "ls", "paste", "seq", "tricks", "uptime", "yes"]

const help: [string, string][] = [
  ["ls", "list some files"],
  ["colors", "all 16 colours, then all 256"],
  ["seq N", "count to N: much output"],
  ["yes", "output without an end, until Ctrl+C"],
  ["links", "a web address, a named link, and one that is no web address"],
  ["paste on|off", "ask for bracketed paste, or not"],
  ["tricks", "try to set the page's title and the clipboard, and ask who the terminal is"],
  ["busy", "take no input for 20 seconds (503)"],
  ["lock", "lock the terminals now"],
  ["exit [N]", "end, with an exit code"],
]

// Shell is one terminal: a line editor, a few commands, and its output.
export class Shell {
  readonly t: Terminal
  readonly #onLock: () => void
  #chunks: Uint8Array[] = []
  #first = 0
  #total = 0
  #line = ""
  #esc = ""
  #timers = new Set<ReturnType<typeof setTimeout>>()
  #running = false
  #bracketed = false
  size: { cols: number; rows: number }
  busyUntil = 0
  readonly clients = new Set<Client>()

  constructor(id: string, host: string, size: { cols: number; rows: number }, onLock: () => void) {
    this.t = { id, host, started_at: iso(Date.now()), state: "running" }
    this.size = size
    this.#onLock = onLock
    this.#later(() => {
      this.write(`Welcome to Ubuntu 24.04.2 LTS (a mock of ${host})\r\n\r\nNothing here is real. Type help.\r\n\r\n`)
      this.#prompt()
    }, 350)
  }

  #later(f: () => void, ms: number) {
    const t = setTimeout(() => {
      this.#timers.delete(t)
      f()
    }, ms)
    this.#timers.add(t)
  }

  write(text: string) {
    const bytes = enc.encode(text)
    this.#chunks.push(bytes)
    this.#total += bytes.length
    while (this.#total - this.#first > kept) this.#first += this.#chunks.shift()!.length
    for (const c of this.clients) c.event(event("out", base64(bytes), this.#total))
  }

  #prompt() {
    this.#running = false
    this.write(`${this.#bracketed ? "\x1b[?2004h" : ""}\x1b[1;32mdeploy@${this.t.host}\x1b[0m:\x1b[1;34m~\x1b[0m$ `)
  }

  // follow sends what the page does not have yet, and from then on the rest.
  follow(c: Client, from: number) {
    const at = from < this.#first || from > this.#total ? this.#first : from
    c.event(event("start", { from: at }))
    let n = this.#first
    for (const chunk of this.#chunks) {
      const end = n + chunk.length
      if (end > at) c.event(event("out", base64(chunk.subarray(Math.max(0, at - n))), end))
      n = end
    }
    if (this.t.state === "ended") {
      c.event(event("end", { exit_code: this.t.exit_code ?? 0 }))
      c.close()
      return
    }
    this.clients.add(c)
  }

  end(code: number) {
    if (this.t.state === "ended") return
    this.stopTimers()
    Object.assign(this.t, { state: "ended", exit_code: code })
    for (const c of this.clients) {
      c.event(event("end", { exit_code: code }))
      c.close()
    }
    this.clients.clear()
  }

  // cut closes the streams (those of one page): with an event, or as a
  // daemon that went away.
  cut(name?: string, key?: string) {
    for (const c of this.clients) {
      if (key !== undefined && c.key !== key) continue
      if (name) c.event(event(name, {}))
      c.close()
      this.clients.delete(c)
    }
  }

  stopTimers() {
    for (const t of this.#timers) clearTimeout(t)
    this.#timers.clear()
  }

  type(bytes: Uint8Array) {
    for (const ch of dec.decode(bytes)) this.#key(ch)
  }

  #key(ch: string) {
    // An escape code (an arrow key, an answer of the terminal) is left out.
    if (this.#esc) {
      this.#esc += ch
      // eslint-disable-next-line no-control-regex
      if (/^\x1b(\[[\d;?>]*[@-~]|O.|[^[O\]P])$/.test(this.#esc) || (/^\x1b[\]P]/.test(this.#esc) && /(\x07|\x1b\\)$/.test(this.#esc))) this.#esc = ""
      return
    }
    if (ch === "\x1b") return void (this.#esc = ch)
    if (ch === "\x03") {
      this.stopTimers()
      this.#line = ""
      this.write("^C\r\n")
      return this.#prompt()
    }
    if (this.#running) return
    if (ch === "\r" || ch === "\n") {
      const line = this.#line
      this.#line = ""
      this.write("\r\n")
      return this.#runLine(line.trim())
    }
    if (ch === "\x7f" || ch === "\b") {
      if (!this.#line) return
      this.#line = [...this.#line].slice(0, -1).join("")
      return this.write("\b \b")
    }
    if (ch === "\x04") return this.#line ? undefined : this.#runLine("exit")
    if (ch === "\x15") {
      this.write("\b \b".repeat([...this.#line].length))
      this.#line = ""
      return
    }
    if (ch === "\x0c") {
      this.write("\x1b[2J\x1b[H")
      const line = this.#line
      this.#prompt()
      return this.write(line)
    }
    if (ch === "\t") return this.#complete()
    if (ch < " ") return
    this.#line += ch
    this.write(ch)
  }

  #complete() {
    const word = this.#line.split(" ").at(-1) ?? ""
    const from = this.#line.includes(" ") ? files : words
    const fit = from.filter((w) => word && w.startsWith(word))
    if (fit.length === 0) return this.write("\x07")
    let common = fit[0]
    while (!fit.every((w) => w.startsWith(common))) common = common.slice(0, -1)
    const rest = common.slice(word.length) + (fit.length === 1 ? " " : "")
    if (rest) {
      this.#line += rest
      return this.write(rest)
    }
    this.write(`\r\n${fit.join("  ")}\r\n`)
    const line = this.#line
    this.#prompt()
    this.write(line)
  }

  #runLine(line: string) {
    const [cmd = "", arg = ""] = line.split(/\s+/)
    this.#running = true
    if (this.#bracketed) this.write("\x1b[?2004l")
    switch (cmd) {
      case "":
        break
      case "help":
        this.write(help.map(([c, what]) => `  \x1b[1m${c.padEnd(14)}\x1b[0m${what}\r\n`).join(""))
        break
      case "ls":
        this.write(files.map((f) => (f.includes(".") ? (f.endsWith(".sh") ? `\x1b[32m${f}\x1b[0m` : f) : `\x1b[1;34m${f}\x1b[0m`)).join("  ") + "\r\n")
        break
      case "uptime":
        this.write(" 09:12:44 up 41 days,  3:07,  1 user,  load average: 0.12, 0.09, 0.05\r\n")
        break
      case "clear":
        this.write("\x1b[H\x1b[2J\x1b[3J")
        break
      case "colors":
        this.write(colors())
        break
      case "seq": {
        const n = Math.min(Number(arg) || 10, 2_000_000)
        return this.#count(1, n)
      }
      case "yes":
        return this.#yes()
      case "links":
        this.write(
          "See https://ferrybox.example/docs (or http://localhost:8080/a?b=c).\r\n" +
            "A named one: \x1b]8;;https://ferrybox.example/named\x1b\\the manual\x1b]8;;\x1b\\\r\n" +
            "Not for a browser: \x1b]8;;javascript:alert(1)\x1b\\click me\x1b]8;;\x1b\\, file:///etc/passwd\r\n"
        )
        break
      case "tricks":
        // A title, the clipboard (OSC 52), and questions: device attributes,
        // the cursor's place, the background's colour.
        this.write(`\x1b]0;PWNED\x07\x1b]2;PWNED\x07\x1b]52;c;${btoa("PWNED")}\x07\x1b[c\x1b[6n\x1b]11;?\x07<img src=x onerror=alert(1)>\r\n`)
        break
      case "paste":
        this.#bracketed = arg === "on"
        this.write(`Bracketed paste is ${this.#bracketed ? "on" : "off"}.\r\n${this.#bracketed ? "" : "\x1b[?2004l"}`)
        break
      case "busy":
        this.busyUntil = Date.now() + 20_000
        this.write("No input is taken for 20 seconds.\r\n")
        break
      case "lock":
        this.write("Locking.\r\n")
        this.#prompt()
        this.#onLock()
        return
      case "exit":
        this.write("logout\r\n")
        return this.end(Math.min(Math.abs(Math.trunc(Number(arg) || 0)), 255))
      default:
        this.write(`${cmd.replace(/[^\x20-\x7e]/g, "?")}: command not found. Type help.\r\n`)
    }
    this.#prompt()
  }

  #count(from: number, to: number) {
    const lines: string[] = []
    let i = from
    for (; i <= to && lines.length < 4_000; i++) lines.push(String(i))
    this.write(lines.join("\r\n") + "\r\n")
    if (i > to) return this.#prompt()
    this.#later(() => this.#count(i, to), 1)
  }

  #yes() {
    this.write("y\r\n".repeat(20_000))
    this.#later(() => this.#yes(), 5)
  }
}

function colors(): string {
  const names = ["black", "red", "green", "yellow", "blue", "magenta", "cyan", "white"]
  let s = ""
  names.forEach((n, i) => {
    s += `  \x1b[3${i}m${n.padEnd(9)}\x1b[0m\x1b[9${i}mbright ${n.padEnd(9)}\x1b[0m\x1b[1;3${i}mbold ${n.padEnd(9)}\x1b[0m\x1b[4${i}m        \x1b[0m\x1b[10${i}m        \x1b[0m\r\n`
  })
  s += "\r\n"
  for (let i = 0; i < 256; i++) {
    s += `\x1b[48;5;${i}m  \x1b[0m`
    if (i === 15 || (i > 15 && (i - 15) % 36 === 0)) s += "\r\n"
  }
  return s + "\r\n"
}

// ---- the routes

const of = (s: TerminalsState): MockTerminals => (s.terminals ??= { keys: new Map(), list: [], n: 0 })
const keyOf = (c: TerminalsCtx) => c.req.headers.get("Ferrybox-Terminal-Key") ?? ""
const unlocked = (c: TerminalsCtx) => (of(c.s).keys.get(keyOf(c))?.until ?? 0) > Date.now()

function lockPage(m: MockTerminals, key: string) {
  clearTimeout(m.keys.get(key)?.timer)
  m.keys.delete(key)
  for (const x of m.list) x.cut("locked", key)
}

// lockTerminals locks them in every page.
export function lockTerminals(m: MockTerminals) {
  for (const key of [...m.keys.keys()]) lockPage(m, key)
}

// used moves the time when they lock for this page.
function used(m: MockTerminals, key: string) {
  clearTimeout(m.keys.get(key)?.timer)
  m.keys.set(key, { until: Date.now() + lockAfter, timer: setTimeout(() => lockPage(m, key), lockAfter) })
}

// endTerminals ends them all: the browser session is over.
export function endTerminals(s: { terminals?: MockTerminals }) {
  const m = s.terminals
  if (!m) return
  lockTerminals(m)
  for (const x of m.list) x.stopTimers()
  m.list = []
}

const until = (c: TerminalsCtx) => (unlocked(c) ? iso(of(c.s).keys.get(keyOf(c))!.until) : null)
const locked = () => fail(423, "the terminals are locked: type the dashboard password", "locked")

const find = (c: TerminalsCtx) => of(c.s).list.find((x) => x.t.id === c.p.id)
const gone = () => fail(404, "no such terminal")

function size(v: { cols?: number; rows?: number }): { cols: number; rows: number } | undefined {
  const ok = (n: unknown): n is number => typeof n === "number" && Number.isInteger(n) && n >= 1 && n <= 1000
  return ok(v.cols) && ok(v.rows) ? { cols: v.cols, rows: v.rows } : undefined
}

export const terminalRoutes: TerminalsRoute[] = [
  {
    method: "GET",
    pattern: "/v1/terminals",
    handle: (c) => {
      const m = of(c.s)
      const no = c.s.terminalsNotHere
      return json(200, { available: !no, reason: no ?? "", unlocked_until: no ? null : until(c), terminals: no ? [] : m.list.map((x) => x.t) } satisfies TerminalList)
    },
  },
  {
    method: "POST",
    pattern: "/v1/terminals/unlock",
    handle: async (c) => {
      if (c.s.terminalsNotHere) return fail(403, c.s.terminalsNotHere, "not_here")
      const { password } = await c.body<{ password?: string }>()
      const no = checkPassword(c.s, password ?? "")
      if (no) return no
      const key = crypto.randomUUID()
      used(of(c.s), key)
      return json(200, { unlocked_until: iso(of(c.s).keys.get(key)!.until), key })
    },
  },
  {
    method: "POST",
    pattern: "/v1/terminals/lock",
    handle: (c) => {
      lockTerminals(of(c.s))
      return done()
    },
  },
  {
    method: "POST",
    pattern: "/v1/terminals",
    handle: async (c) => {
      const m = of(c.s)
      if (c.s.terminalsNotHere) return fail(403, c.s.terminalsNotHere, "not_here")
      if (!unlocked(c)) return locked()
      const req = await c.body<{ host?: string; cols?: number; rows?: number }>()
      if (!c.s.hosts.hosts.some((h) => h.name === req.host && !h.shadowed)) return fail(404, `no host ${req.host ?? ""}`)
      const at = size(req)
      if (!at) return fail(400, "cols and rows: want 1 to 1000")
      if (m.list.length >= most) return fail(429, `${most} terminals are open: close one first`, "too_many")
      const x = new Shell(`t${++m.n}`, req.host!, at, () => lockTerminals(m))
      m.list.push(x)
      used(m, keyOf(c))
      return json(201, x.t)
    },
  },
  {
    method: "GET",
    pattern: "/v1/terminals/{id}/stream",
    handle: (c) => {
      const x = find(c)
      if (!x) return gone()
      if (!unlocked(c)) return locked()
      // Last-Event-ID wins, as in the daemon.
      const from = Number(c.req.headers.get("last-event-id") ?? c.url.searchParams.get("from") ?? 0)
      let client: Client | undefined
      let ping: ReturnType<typeof setInterval> | undefined
      const stop = () => {
        clearInterval(ping)
        if (client) x.clients.delete(client)
      }
      const body = new ReadableStream<Uint8Array>({
        start(ctrl) {
          client = {
            key: keyOf(c),
            event: (text) => {
              try {
                ctrl.enqueue(enc.encode(text))
              } catch {
                stop()
              }
            },
            close: () => {
              stop()
              try {
                ctrl.close()
              } catch {
                // already closed
              }
            },
          }
          ping = setInterval(() => client?.event(": ping\n\n"), 15_000)
          x.follow(client, Number.isFinite(from) ? from : 0)
        },
        cancel: stop,
      })
      c.req.signal.addEventListener("abort", stop)
      return new Response(body, { headers: { "Content-Type": "text/event-stream", "Cache-Control": "no-store", "X-Accel-Buffering": "no" } })
    },
  },
  {
    method: "POST",
    pattern: "/v1/terminals/{id}/input",
    handle: async (c) => {
      const x = find(c)
      if (!x) return gone()
      if (!unlocked(c)) return locked()
      if (x.t.state === "ended") return fail(409, "the terminal has ended", "ended")
      const bytes = new Uint8Array(await c.req.arrayBuffer())
      if (bytes.length > inputMost) return fail(413, "at most 64 KiB at once")
      if (x.busyUntil > Date.now()) return fail(503, "the program there does not read its input", "busy")
      used(of(c.s), keyOf(c))
      x.type(bytes)
      return done()
    },
  },
  {
    method: "POST",
    pattern: "/v1/terminals/{id}/resize",
    handle: async (c) => {
      const x = find(c)
      if (!x) return gone()
      if (!unlocked(c)) return locked()
      const at = size(await c.body<{ cols?: number; rows?: number }>())
      if (!at) return fail(400, "cols and rows: want 1 to 1000")
      x.size = at
      return done()
    },
  },
  {
    method: "DELETE",
    pattern: "/v1/terminals/{id}",
    handle: (c) => {
      const x = find(c)
      if (!x) return gone()
      x.end(0)
      const m = of(c.s)
      m.list = m.list.filter((y) => y !== x)
      return done()
    },
  },
]
