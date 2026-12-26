// A container's log, live: the daemon's events, read into lines, and the
// stream that goes on where it broke. No React in here (bun test drives this).

import { ApiError } from "@/lib/api"
import type { Acted, LogLine } from "@/lib/docker-api"
import { EventReader, retryAfter, type Clock, type StreamEvent } from "@/lib/terminals"

export type LogRow = LogLine & { id: number }

export type LogState = {
  rows: LogRow[]
  // away: the stream broke, and is tried again.
  link: "connecting" | "live" | "away" | "ended"
  // The rows before this id are not all there are: it wrote too fast.
  skippedAt?: number
  // Where to go on: the time of the last line.
  last?: string
  // The container once it has stopped.
  container?: Acted
  // Why there is no more, when it is not that.
  why?: string
}

export const newLog: LogState = { rows: [], link: "connecting" }

// How many lines the page keeps, and how many it begins with.
export const mostRows = 2_000
export const firstRows = 500

function read<T>(data: string): T | undefined {
  try {
    return JSON.parse(data) as T
  } catch {
    return undefined
  }
}

// logEvent is the log after one of the stream's events.
export function logEvent(s: LogState, e: StreamEvent): LogState {
  switch (e.name) {
    case "start":
      return { ...s, link: "live", why: undefined, container: undefined }
    case "lines": {
      const lines = read<LogLine[]>(e.data)
      if (!Array.isArray(lines) || lines.length === 0) return s
      const next = (s.rows[s.rows.length - 1]?.id ?? 0) + 1
      return { ...s, rows: [...s.rows, ...lines.map((l, i) => ({ ...l, id: next + i }))].slice(-mostRows), last: e.id ?? s.last }
    }
    case "skipped":
      return { ...s, skippedAt: (s.rows[s.rows.length - 1]?.id ?? 0) + 1 }
    case "end": {
      const end = read<{ container: Acted | null; why?: string }>(e.data)
      return { ...s, link: "ended", container: end?.container ?? undefined, why: end?.why }
    }
  }
  return s
}

// A log has no levels that all programs share: these words are what most of
// them write. stderr says nothing, as many write everything there.
const calm = /\b(?:no|0|without|zero) (?:errors?|warnings?)\b|\berrors?["']?\s*[=:]\s*["']?(?:0|null|nil|none|false)\b/gi
const bad = /\b(?:errors?|err|fatal|panic|exception|critical|emerg|traceback|failed|failure)\b|\bexit status [1-9]/i
const poor = /\bwarn(?:ing)?s?\b/i
export function levelOf(text: string): "info" | "warn" | "error" {
  const t = text.replace(calm, "")
  return bad.test(t) ? "error" : poor.test(t) ? "warn" : "info"
}

type LogStreamOptions = {
  // connect asks for the log, or for what came after a line's time.
  connect: (after: string | undefined, signal: AbortSignal) => Promise<Response>
  onChange: (s: LogState) => void
  clock?: Clock
}

// Refusals that another try does not change.
const final = (e: unknown) => e instanceof ApiError && e.status >= 400 && e.status < 500 && e.status !== 408

// LogStream follows one container's log until it ends or is stopped.
export class LogStream {
  readonly #o: LogStreamOptions
  readonly #clock: Clock
  #state: LogState = newLog
  #reading: AbortController | undefined
  #timer: unknown
  #tries = 0

  constructor(o: LogStreamOptions) {
    this.#o = o
    this.#clock = o.clock ?? { setTimeout: (f, ms) => globalThis.setTimeout(f, ms), clearTimeout: (id) => globalThis.clearTimeout(id as ReturnType<typeof setTimeout>) }
  }

  // start begins, or goes on after the last line there is.
  start() {
    this.stop()
    this.#tries = 0
    void this.#read()
  }

  // wake starts it again when it had ended: the container may run again.
  wake() {
    if (this.#state.link === "ended") this.start()
  }

  stop() {
    this.#clock.clearTimeout(this.#timer)
    this.#reading?.abort()
    this.#reading = undefined
  }

  #set(s: LogState) {
    if (s === this.#state) return
    this.#state = s
    this.#o.onChange(s)
  }

  async #read() {
    const mine = new AbortController()
    this.#reading = mine
    const current = () => this.#reading === mine
    try {
      const res = await this.#o.connect(this.#state.last, mine.signal)
      const reader = res.body!.getReader()
      const events = new EventReader()
      while (current()) {
        const { value, done } = await reader.read()
        if (done || !current()) break
        this.#set(events.feed(value).reduce(logEvent, this.#state))
        this.#tries = 0
        if (this.#state.link === "ended") {
          this.#reading = undefined
          void reader.cancel().catch(() => {})
        }
      }
    } catch (e) {
      if (current() && final(e)) {
        this.#reading = undefined
        return this.#set({ ...this.#state, link: "ended", why: (e as Error).message })
      }
    }
    if (!current()) return
    this.#set({ ...this.#state, link: "away" })
    this.#timer = this.#clock.setTimeout(() => void this.#read(), retryAfter[Math.min(this.#tries++, retryAfter.length - 1)])
  }
}
