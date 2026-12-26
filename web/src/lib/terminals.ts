// The terminals of the dashboard, without React (bun test drives this): the
// API, the store of terminals and which one is shown, what is typed on its
// way to the daemon, the output on its way to the screen, and pasting.
//
// What is typed or shown stays between xterm.js and the daemon. It is never
// logged, kept in the browser's storage, or put in a toast.

import * as React from "react"

import { runAction as realRunAction } from "@/lib/actions"
import { ApiError, request, send } from "@/lib/api"
import { errorCode } from "@/lib/sync"

// ---- the API

export type Terminal = {
  id: string
  host: string
  started_at: string
  state: "running" | "ended"
  exit_code?: number
}

export type TerminalList = {
  // available false: reason says why no terminal opens here.
  available: boolean
  reason: string
  unlocked_until: string | null
  terminals: Terminal[]
}

export type Size = { cols: number; rows: number }

const base = "/v1/terminals"
const at = (id: string) => `${base}/${encodeURIComponent(id)}`

// What unlocks the terminals: the password gets this page a key, which goes
// with every request. The cookie alone, copied to another browser, opens
// nothing. It is in this tab's sessionStorage, so that a reload stays
// unlocked; never in a cookie, in localStorage or in an address.
const keyHeader = "Ferrybox-Terminal-Key"
const keyItem = "terminal-key"

export class PageKey {
  readonly #storage: Pick<Storage, "getItem" | "setItem" | "removeItem"> | undefined
  #key: string | undefined

  constructor(storage?: Pick<Storage, "getItem" | "setItem" | "removeItem">) {
    this.#storage = storage
    try {
      this.#key = storage?.getItem(keyItem) ?? undefined
    } catch {
      // no storage: a reload asks for the password again
    }
  }

  get = () => this.#key

  set(key: string) {
    this.#key = key
    try {
      this.#storage?.setItem(keyItem, key)
    } catch {
      // as above
    }
  }

  forget() {
    this.#key = undefined
    try {
      this.#storage?.removeItem(keyItem)
    } catch {
      // as above
    }
  }
}

const keyHeaders = (key: string | undefined): Record<string, string> => (key ? { [keyHeader]: key } : {})

export const terminalsApiWith = (key: () => string | undefined) => {
  const headers = () => keyHeaders(key())
  const ask = <T,>(method: string, path: string, body?: unknown) => request<T>(method, path, body, { headers: headers() })
  return {
    list: () => ask<TerminalList>("GET", base),
    unlock: (password: string) => ask<{ unlocked_until: string; key: string }>("POST", `${base}/unlock`, { password }),
    lock: () => ask<void>("POST", `${base}/lock`),
    open: (host: string, size: Size) => ask<Terminal>("POST", base, { host, ...size }),
    // stream answers once the daemon has begun it: EventSource could not send
    // the key.
    stream: (id: string, from: number, signal: AbortSignal) => send("GET", `${at(id)}/stream?from=${from}`, undefined, { headers: headers(), signal }),
    input: (id: string, bytes: Uint8Array<ArrayBuffer>) => ask<void>("POST", `${at(id)}/input`, new Blob([bytes], { type: "application/octet-stream" })),
    resize: (id: string, size: Size) => ask<void>("POST", `${at(id)}/resize`, size),
    close: (id: string) => ask<void>("DELETE", at(id)),
  }
}

export type TerminalsApi = ReturnType<typeof terminalsApiWith>

const statusOf = (e: unknown) => (e instanceof ApiError ? e.status : undefined)

// ---- what is typed

// inputLimit is the most the daemon takes in one request.
export const inputLimit = 64 * 1024

const utf8 = new TextEncoder()

export type InputEvents = {
  // The daemon takes no more: locked (423), ended (409), gone (404).
  stopped: (e: unknown) => void
  // It was not taken now, and waits here for the next key.
  held: (e: unknown) => void
  // The daemon will never take it: it is dropped.
  refused: (e: unknown) => void
}

// InputQueue sends one terminal's input in order: one request at a time, and
// what is typed meanwhile goes together in the next one. What was pushed at
// once is never cut, unless it alone is over the limit (a paste): the daemon
// must see the terminal's own answers whole, as it does not count them as keys.
export class InputQueue {
  readonly #post: (bytes: Uint8Array<ArrayBuffer>) => Promise<unknown>
  readonly #on: InputEvents
  #waiting: Uint8Array[] = []
  #sending = false
  #stopped = false

  constructor(post: (bytes: Uint8Array<ArrayBuffer>) => Promise<unknown>, on: InputEvents) {
    this.#post = post
    this.#on = on
  }

  push(input: string | Uint8Array) {
    if (this.#stopped) return
    const bytes = typeof input === "string" ? utf8.encode(input) : input
    if (bytes.length === 0) return
    this.#waiting.push(bytes)
    void this.#run()
  }

  // stop forgets what waits: after a lock it must not go out by itself.
  stop() {
    this.#stopped = true
    this.#waiting = []
  }

  resume() {
    this.#stopped = false
  }

  get waiting(): number {
    return this.#waiting.reduce((n, b) => n + b.length, 0)
  }

  // take is the next request's bytes.
  #take(): Uint8Array<ArrayBuffer> {
    const first = this.#waiting[0]
    if (first.length > inputLimit) {
      this.#waiting[0] = first.subarray(inputLimit)
      return first.slice(0, inputLimit)
    }
    let count = 0
    let size = 0
    while (count < this.#waiting.length && size + this.#waiting[count].length <= inputLimit) size += this.#waiting[count++].length
    const out = new Uint8Array(size)
    let n = 0
    for (const part of this.#waiting.splice(0, count)) {
      out.set(part, n)
      n += part.length
    }
    return out
  }

  async #run() {
    if (this.#sending) return
    this.#sending = true
    try {
      while (!this.#stopped && this.#waiting.length > 0) {
        const bytes = this.#take()
        try {
          await this.#post(bytes)
        } catch (e) {
          if (this.#stopped) break
          const status = statusOf(e) ?? 0
          if ([401, 403, 404, 409, 423].includes(status)) {
            this.stop()
            this.#on.stopped(e)
          } else if (status >= 400 && status < 500 && status !== 408 && status !== 429) {
            this.#on.refused(e)
          } else {
            // The program there does not read (503), or the daemon is away.
            this.#waiting.unshift(bytes)
            this.#on.held(e)
            break
          }
        }
      }
    } finally {
      this.#sending = false
    }
  }
}

// ---- what is shown

export function fromBase64(text: string): Uint8Array {
  const s = atob(text)
  const out = new Uint8Array(s.length)
  for (let i = 0; i < s.length; i++) out[i] = s.charCodeAt(i)
  return out
}

// A Screen is xterm.js, as the stream sees it.
export type Screen = {
  // seen: an earlier page has shown these bytes, so what they ask of the
  // terminal has been answered. done is called once they are drawn.
  write: (bytes: Uint8Array, seen: boolean, done: () => void) => void
  // clear empties the screen, after what was written before.
  clear: () => void
}

export type StreamEvent = { name: string; data: string; id?: string }

// EventReader takes server-sent events out of a response's bytes, which are
// cut anywhere: between two events, in a line, inside a character. An event
// ends with an empty line; one that never got its end is not given.
export class EventReader {
  readonly #decoder = new TextDecoder()
  #rest = ""
  #name = ""
  #data: string[] = []
  #id: string | undefined

  feed(bytes: Uint8Array): StreamEvent[] {
    const out: StreamEvent[] = []
    // Only what is new can hold the line's end.
    let look = this.#rest.length
    const text = this.#rest + this.#decoder.decode(bytes, { stream: true })
    let line = 0
    for (;;) {
      const end = text.indexOf("\n", look)
      if (end < 0) break
      const event = this.#line(text.slice(line, text[end - 1] === "\r" && end > line ? end - 1 : end))
      if (event) out.push(event)
      line = look = end + 1
    }
    this.#rest = text.slice(line)
    return out
  }

  #line(line: string): StreamEvent | undefined {
    if (line === "") {
      const event = this.#data.length > 0 ? { name: this.#name || "message", data: this.#data.join("\n"), id: this.#id } : undefined
      this.#name = ""
      this.#data = []
      this.#id = undefined
      return event
    }
    const colon = line.indexOf(":")
    // A comment: the daemon says that it is still there.
    if (colon === 0) return undefined
    const field = colon < 0 ? line : line.slice(0, colon)
    const value = colon < 0 ? "" : line.slice(line[colon + 1] === " " ? colon + 2 : colon + 1)
    if (field === "event") this.#name = value
    else if (field === "data") this.#data.push(value)
    else if (field === "id") this.#id = value
    return undefined
  }
}

export type Clock = {
  setTimeout: (f: () => void, ms: number) => unknown
  clearTimeout: (id: unknown) => void
}

const realClock: Clock = {
  setTimeout: (f, ms) => globalThis.setTimeout(f, ms),
  clearTimeout: (id) => globalThis.clearTimeout(id as ReturnType<typeof setTimeout>),
}

// How long a stream that broke waits before it tries again.
export const retryAfter = [500, 1_000, 2_000, 4_000, 8_000, 15_000]

// More output than this waiting to be drawn: stop reading, and go on once it
// is down to the lower mark. The daemon keeps the newest 1 MiB meanwhile.
export const readAhead = { most: 8 * 1024 * 1024, least: 256 * 1024 }

export type Link = "off" | "connecting" | "live" | "away"

export type StreamOptions = {
  id: string
  screen: Screen
  // connect asks for the output from a byte on. It rejects with an ApiError
  // when the daemon refuses.
  connect: (from: number, signal: AbortSignal) => Promise<Response>
  // seenBefore is how many bytes an earlier page has shown.
  seenBefore?: number
  onEnd: (exitCode: number) => void
  onLocked: () => void
  // The daemon has no such terminal, or does not show it here.
  onRefused: () => void
  onLink?: (link: Link) => void
  onSeen?: (bytes: number) => void
  clock?: Clock
}

// OutputStream brings one terminal's output to its screen, and knows how much
// of it the screen has, so that a broken stream goes on where it was.
export class OutputStream {
  readonly #o: StreamOptions
  readonly #clock: Clock
  // reading ends the request that is on its way or being read.
  #reading: AbortController | undefined
  #timer: unknown
  #on = false
  #over = false
  #full = false
  #tries = 0
  #seen = 0
  #drawing = 0

  constructor(o: StreamOptions) {
    this.#o = o
    this.#clock = o.clock ?? realClock
  }

  // seen is how many bytes of output the screen has.
  get seen() {
    return this.#seen
  }

  // over: the terminal has ended and all of its output is here.
  get over() {
    return this.#over
  }

  start() {
    if (this.#on || this.#over) return
    this.#on = true
    this.#tries = 0
    this.#full = false
    this.#connect()
  }

  stop() {
    this.#on = false
    this.#drop()
    this.#o.onLink?.("off")
  }

  #drop() {
    this.#clock.clearTimeout(this.#timer)
    this.#reading?.abort()
    this.#reading = undefined
  }

  #connect() {
    if (this.#tries === 0) this.#o.onLink?.("connecting")
    const reading = new AbortController()
    this.#reading = reading
    void this.#read(reading)
  }

  async #read(mine: AbortController) {
    // What comes for a request that was given up is not for the screen.
    const current = () => this.#reading === mine
    let failed: unknown
    try {
      const res = await this.#o.connect(this.#seen, mine.signal)
      const reader = res.body!.getReader()
      const events = new EventReader()
      while (current()) {
        const { value, done } = await reader.read()
        if (done || !current()) break
        for (const e of events.feed(value)) {
          this.#event(e)
          if (!current()) break
        }
      }
      if (!current()) void reader.cancel().catch(() => {})
    } catch (e) {
      failed = e
    }
    if (current()) this.#broke(failed)
  }

  #event(e: StreamEvent) {
    switch (e.name) {
      case "start": {
        const from = Number(field(e.data, "from") ?? this.#seen)
        if (from !== this.#seen) this.#o.screen.clear()
        this.#seen = from
        this.#tries = 0
        this.#o.onLink?.("live")
        return
      }
      case "out":
        return this.#out(e)
      case "end":
        this.#over = true
        this.stop()
        return this.#o.onEnd(Number(field(e.data, "exit_code") ?? 0))
      case "locked":
        this.stop()
        return this.#o.onLocked()
    }
  }

  #out(e: StreamEvent) {
    let bytes: Uint8Array
    try {
      bytes = fromBase64(e.data)
    } catch {
      return
    }
    const first = this.#seen
    const after = Number(e.id)
    this.#seen = e.id && Number.isFinite(after) ? after : first + bytes.length
    // Up to old, an earlier page has shown them.
    const old = Math.min(Math.max((this.#o.seenBefore ?? 0) - first, 0), bytes.length)
    if (old > 0) this.#draw(bytes.subarray(0, old), true)
    if (old < bytes.length) this.#draw(bytes.subarray(old), false)
    this.#o.onSeen?.(this.#seen)
    if (this.#drawing > readAhead.most) {
      this.#full = true
      this.#drop()
    }
  }

  #draw(bytes: Uint8Array, seen: boolean) {
    this.#drawing += bytes.length
    this.#o.screen.write(bytes, seen, () => {
      this.#drawing -= bytes.length
      if (!this.#full || this.#drawing > readAhead.least) return
      this.#full = false
      if (this.#on) this.#connect()
    })
  }

  // broke: the daemon refused (failed says how), or the stream ended without
  // a word.
  #broke(failed: unknown) {
    this.#drop()
    const status = statusOf(failed)
    if (status && status >= 400 && status < 500 && status !== 408 && status !== 429) {
      this.stop()
      // A 401 is the dashboard's: signed out.
      if (status === 423) this.#o.onLocked()
      else if (status !== 401) this.#o.onRefused()
      return
    }
    // One break is no news yet.
    if (failed && this.#tries > 0) this.#o.onLink?.("away")
    const wait = retryAfter[Math.min(this.#tries++, retryAfter.length - 1)]
    this.#timer = this.#clock.setTimeout(() => this.#connect(), wait)
  }
}

// field is one field of an event's JSON.
function field(data: unknown, name: string): unknown {
  try {
    return (JSON.parse(String(data)) as Record<string, unknown> | null)?.[name]
  } catch {
    return undefined
  }
}

// isAnswer: what xterm.js says by itself when a program asks it something
// (which terminal it is, where the cursor is, its colours). When output is
// shown again after a reload, the program must not get those a second time:
// the shell would take them for typed text.
export const isAnswer = (data: string) =>
  // eslint-disable-next-line no-control-regex
  /^\x1b(?:\[[?>=]?[\d;]*(?:[cnRt]|\$y)|[\]P])/.test(data)

// ---- pasting

// cleanPaste takes the control characters out. A page can hide them in what
// one copies: an escape code there could end a bracketed paste early, and the
// rest would run as if it was typed.
export function cleanPaste(text: string): string {
  // eslint-disable-next-line no-control-regex
  return text.replace(/\r\n?/g, "\n").replace(/[\x00-\x08\x0b-\x1f\x7f-\x9f]/g, "")
}

// pasteOf is what to paste. ask: it has more than one line, and the program
// would take each line end for Enter, so the user is asked first. A single
// line loses its line end, so that nothing runs before the user says so.
export function pasteOf(text: string, bracketed: boolean): { text: string; lines: number; ask: boolean } {
  const clean = cleanPaste(text)
  if (bracketed) return { text: clean, lines: clean.split("\n").length, ask: false }
  const body = clean.replace(/\n+$/, "")
  const lines = body.split("\n").length
  return lines > 1 ? { text: clean, lines, ask: true } : { text: body, lines, ask: false }
}

// ---- links

// webLink is uri when a browser may open it: http and https only.
export function webLink(uri: string): string | undefined {
  try {
    const u = new URL(uri)
    return u.protocol === "http:" || u.protocol === "https:" ? u.href : undefined
  } catch {
    return undefined
  }
}

// linksIn finds the web addresses in a line of output.
export function linksIn(line: string): { text: string; start: number }[] {
  const out: { text: string; start: number }[] = []
  for (const m of line.matchAll(/https?:\/\/[^\s"'<>`{}|\\^]+/g)) {
    let text = m[0].replace(/[.,;:!?]+$/, "")
    // A bracket around the address is not part of it.
    while (/[)\]]$/.test(text)) {
      const [open, close] = text.endsWith(")") ? ["(", ")"] : ["[", "]"]
      if (text.split(open).length >= text.split(close).length) break
      text = text.slice(0, -1).replace(/[.,;:!?]+$/, "")
    }
    if (webLink(text)) out.push({ text, start: m.index })
  }
  return out
}

// ---- keys

type Key = Pick<KeyboardEvent, "key" | "code" | "ctrlKey" | "metaKey" | "altKey" | "shiftKey">

// isDockKey: Ctrl+` shows and hides the terminals, from anywhere.
export const isDockKey = (e: Key) => e.ctrlKey && !e.metaKey && !e.altKey && !e.shiftKey && (e.code === "Backquote" || e.key === "`")

// isBoxKey: Cmd+K stays the command box. Ctrl+K is the terminal's.
export const isBoxKey = (e: Key) => e.metaKey && !e.ctrlKey && !e.altKey && !e.shiftKey && e.key.toLowerCase() === "k"

// ---- words

// tabNames are the tabs' names: the host, numbered from its second terminal.
export function tabNames(list: Pick<Terminal, "id" | "host">[]): Map<string, string> {
  const n = new Map<string, number>()
  return new Map(
    list.map((t) => {
      const i = (n.get(t.host) ?? 0) + 1
      n.set(t.host, i)
      return [t.id, i === 1 ? t.host : `${t.host} ${i}`]
    })
  )
}

export const endedText = (exitCode: number | undefined) => (exitCode ? `Connection closed, exit code ${exitCode}` : "Connection closed")

// ---- the store

export type DockState = {
  // read: the daemon has said which terminals there are.
  read: boolean
  error?: string
  available: boolean
  reason: string
  locked: boolean
  terminals: Terminal[]
  // current is the terminal whose tab is chosen.
  current?: string
  shown: boolean
  full: boolean
  height: number
  // opening is a host whose terminal is on its way; want one that opens once
  // the terminals are unlocked.
  opening?: string
  want?: string
  // focus counts the times the user asked for the terminal, which then gets
  // the focus. A reload does not take it.
  focus: number
}

export const dockHeight = { least: 140, usual: 320 }

type Kept = Pick<Storage, "getItem" | "setItem">

export type StoreDeps = {
  api: TerminalsApi
  key: PageKey
  run: typeof realRunAction
  // local outlives the window (the height), session is this window's (what
  // was shown before a reload).
  local?: Kept
  session?: Kept
  clock?: Clock
  now?: () => number
}

const heightItem = "terminal-dock-height"
const dockItem = "terminal-dock"
const seenItem = "terminal-seen"
const readerItem = "terminal-screen-reader"

function read<T>(s: Kept | undefined, item: string): T | undefined {
  try {
    return (JSON.parse(s?.getItem(item) ?? "null") as T | null) ?? undefined
  } catch {
    return undefined
  }
}

function keep(s: Kept | undefined, item: string, value: unknown) {
  try {
    s?.setItem(item, JSON.stringify(value))
  } catch {
    // no storage: it is not remembered
  }
}

// pollEvery: the list is asked this often while there are terminals, shown or
// not. It is how the daemon knows that the page is still open, and how the
// page knows that a terminal in the background has ended.
export const pollEvery = 60_000

type Shown = { shown?: boolean; full?: boolean; current?: string }

const first = (height: number): DockState => ({
  read: false,
  available: true,
  reason: "",
  locked: true,
  terminals: [],
  shown: false,
  full: false,
  height,
  focus: 0,
})

export class Terminals {
  readonly #d: StoreDeps
  readonly #clock: Clock
  readonly #now: () => number
  readonly #listeners = new Set<() => void>()
  #state: DockState
  // size is what the last terminal on screen had, for the next one.
  size: Size = { cols: 100, rows: 18 }
  // seen: how many bytes of each terminal this browser has shown.
  #seen: Record<string, number>
  #seenKept = true
  #poll: unknown
  #lockAt: unknown
  #running = false
  #focused = 0
  // kept is what was shown before a reload, until the list is read.
  #kept: Shown | undefined
  // changes counts what was done here: a list asked before it is stale.
  #changes = 0

  constructor(d: StoreDeps) {
    this.#d = d
    this.#clock = d.clock ?? realClock
    this.#now = d.now ?? Date.now
    const h = Number(read<number>(d.local, heightItem))
    this.#state = first(h >= dockHeight.least ? h : dockHeight.usual)
    this.#seen = read<Record<string, number>>(d.local, seenItem) ?? {}
  }

  get = () => this.#state

  subscribe = (f: () => void) => {
    this.#listeners.add(f)
    return () => void this.#listeners.delete(f)
  }

  #set(change: Partial<DockState>) {
    const was = this.#state
    this.#state = { ...was, ...change }
    if (this.#running && (was.shown !== this.#state.shown || was.full !== this.#state.full || was.current !== this.#state.current))
      keep(this.#d.session, dockItem, { shown: this.#state.shown, full: this.#state.full, current: this.#state.current })
    this.#listeners.forEach((f) => f())
  }

  // start reads the list and keeps asking; the returned function ends it (the
  // page is signed out).
  start(): () => void {
    this.#running = true
    this.#kept = read<Shown>(this.#d.session, dockItem)
    void this.refresh()
    const tick = () => {
      this.#poll = this.#clock.setTimeout(() => {
        if (this.#state.terminals.length > 0 || !this.#state.read) void this.refresh()
        tick()
      }, pollEvery)
    }
    this.#clock.clearTimeout(this.#poll)
    tick()
    return () => {
      this.#running = false
      this.#changes++
      this.#clock.clearTimeout(this.#poll)
      this.#clock.clearTimeout(this.#lockAt)
      this.keepSeen()
      this.#focused = 0
      this.#set(first(this.#state.height))
    }
  }

  // signedOut: the page shows the sign-in, and its key opens nothing.
  signedOut = () => this.#d.key.forget()

  // refresh asks the daemon for the list. It answers whether it could.
  refresh = async (): Promise<boolean> => {
    for (;;) {
      const at = this.#changes
      let list: TerminalList
      try {
        list = await this.#d.api.list()
      } catch (e) {
        if (!this.#running) return false
        // A daemon from before terminals has no such route.
        if (statusOf(e) === 404) {
          this.#set({ read: true, available: false, reason: "This ferrybox is too old to open terminals here.", error: undefined })
          return true
        }
        this.#set({ error: e instanceof Error ? e.message : String(e) })
        return false
      }
      if (!this.#running) return false
      if (at !== this.#changes) continue
      this.#take(list)
      return true
    }
  }

  #take(list: TerminalList) {
    const { terminals: had, current } = this.#state
    // The tabs stay where they are; new ones come after them.
    const now = new Map(list.terminals.map((t) => [t.id, t]))
    const terminals = had.flatMap((t) => now.get(t.id) ?? [])
    for (const t of list.terminals) if (!had.some((x) => x.id === t.id)) terminals.push(t)
    const kept = this.#kept
    this.#kept = undefined
    const before = !!kept && !this.#state.shown && terminals.length > 0
    this.#set({
      read: true,
      error: undefined,
      available: list.available,
      reason: list.reason,
      terminals,
      current: next(had, terminals, before && now.has(kept.current ?? "") ? kept.current : current),
      ...(before ? { shown: !!kept.shown, full: !!kept.full } : {}),
      ...this.#until(list.unlocked_until),
    })
    this.#seen = Object.fromEntries(Object.entries(this.#seen).filter(([id]) => now.has(id)))
  }

  // until says when they lock; not at all: this page's key is worth nothing
  // (any more). At that time the daemon is asked: a key typed
  // since has moved it. When it does not answer, they are locked here.
  #until(t: string | null): Pick<DockState, "locked"> {
    this.#clock.clearTimeout(this.#lockAt)
    const left = t ? Date.parse(t) - this.#now() : 0
    if (!(left > 0)) {
      this.#d.key.forget()
      return { locked: true }
    }
    const ask = async () => {
      if (!(await this.refresh())) this.locked()
    }
    this.#lockAt = this.#clock.setTimeout(() => void ask(), left + 1_000)
    return { locked: false }
  }

  // ---- what the user does

  // openHere opens a terminal on host in the dock, once it is unlocked.
  openHere = async (host: string) => {
    this.#set({ shown: true, want: host, focus: this.#state.focus + 1 })
    if (!(await this.refresh())) return
    await this.#goOn()
  }

  // goOn opens the host that was asked for, when it can.
  async #goOn() {
    const { want, available, locked } = this.#state
    if (!want) return
    if (!available) return this.#set({ want: undefined })
    if (!locked) await this.#open(want)
  }

  // again opens the host of a terminal that ended, in its place.
  again = async (id: string) => {
    const old = this.#state.terminals.find((t) => t.id === id)
    if (old) await this.#open(old.host, old)
  }

  async #open(host: string, old?: Terminal) {
    if (this.#state.opening) return
    this.#set({ opening: host, want: undefined })
    const r = await this.#d.run(
      () =>
        this.#d.api.open(host, this.size).catch((e: unknown) => {
          // Locked meanwhile: the password field asks, and then it opens.
          if (statusOf(e) !== 423) throw e
          return undefined
        }),
      { error: `Could not open a terminal on ${host}` }
    )
    this.#changes++
    if (!r.ok) {
      this.#set({ opening: undefined })
      void this.refresh()
      return this.#goOn()
    }
    const t = r.value
    if (!t) {
      this.#set({ opening: undefined, want: host })
      return this.locked()
    }
    const { terminals, focus } = this.#state
    this.#set({
      opening: undefined,
      terminals: old && terminals.some((x) => x.id === old.id) ? terminals.map((x) => (x.id === old.id ? t : x)) : [...terminals, t],
      current: t.id,
      focus: focus + 1,
    })
    if (old) await this.#d.api.close(old.id).catch(() => {})
    // For when they lock.
    void this.refresh()
    // Another host was asked for meanwhile.
    await this.#goOn()
  }

  // unlock sends the password and keeps nothing of it. What it throws is for
  // the password's field.
  unlock = async (password: string) => {
    const { unlocked_until, key } = await this.#d.api.unlock(password)
    this.#changes++
    this.#d.key.set(key)
    this.#set({ ...this.#until(unlocked_until), focus: this.#state.focus + 1 })
    void this.#goOn()
  }

  // lock covers the terminals at once, and then tells the daemon, which locks
  // them in every tab.
  lock = async () => {
    this.#changes++
    this.#clock.clearTimeout(this.#lockAt)
    // The focus goes to the password's field: the button that had it is gone.
    this.#set({ locked: true, focus: this.#state.focus + 1 })
    const key = this.#d.key.get()
    await this.#d.run(() => this.#d.api.lock(), { error: "Could not lock the terminals" })
    this.#changes++
    // Not before: the request needs the key. A list that was asked meanwhile
    // may have called them unlocked. Another key: the password was typed again.
    if (this.#d.key.get() === key) this.locked()
  }

  // locked: the daemon says so.
  locked = () => {
    this.#clock.clearTimeout(this.#lockAt)
    this.#d.key.forget()
    if (!this.#state.locked) this.#set({ locked: true })
  }

  ended = (id: string, exitCode: number) => {
    this.#changes++
    this.#set({ terminals: this.#state.terminals.map((t) => (t.id === id ? { ...t, state: "ended", exit_code: exitCode } : t)) })
  }

  close = async (id: string) => {
    const t = this.#state.terminals.find((x) => x.id === id)
    if (!t) return
    const r = await this.#d.run(
      () =>
        this.#d.api.close(id).catch((e: unknown) => {
          if (statusOf(e) !== 404) throw e
        }),
      { error: `Could not close the terminal on ${t.host}` }
    )
    this.#changes++
    if (!r.ok) return
    const left = this.#state.terminals.filter((x) => x.id !== id)
    this.#set({ terminals: left, current: next(this.#state.terminals, left, this.#state.current), shown: this.#state.shown && left.length > 0, focus: this.#state.focus + 1 })
  }

  // takeFocus is true once for each time the user asked for the terminal: for
  // what is there to take the focus, a screen or the password's field.
  takeFocus = (): boolean => {
    const asked = this.#state.focus !== this.#focused
    this.#focused = this.#state.focus
    return asked
  }

  // ask gives the focus to the terminal again, after a dialog.
  ask = () => this.#set({ focus: this.#state.focus + 1 })

  // select shows a terminal. focus false: the focus stays on the tabs.
  select = (id: string, focus = true) => this.#set({ current: id, focus: this.#state.focus + (focus ? 1 : 0) })

  show = () => {
    this.#set({ shown: true, focus: this.#state.focus + 1 })
    void this.refresh().then((ok) => (ok ? this.#goOn() : undefined))
  }

  hide = () => this.#set({ shown: false, want: undefined })

  toggle = () => (this.#state.shown ? this.hide() : this.show())

  setFull = (full: boolean) => this.#set({ full })

  setHeight = (height: number, done = true) => {
    this.#set({ height })
    if (done) keep(this.#d.local, heightItem, Math.round(height))
  }

  // ---- what an earlier page has shown

  seenBefore = (id: string) => this.#seen[id] ?? 0

  saw = (id: string, bytes: number) => {
    if (bytes <= this.seenBefore(id)) return
    this.#seen[id] = bytes
    if (!this.#seenKept) return
    this.#seenKept = false
    this.#clock.setTimeout(this.keepSeen, 1_000)
  }

  keepSeen = () => {
    if (this.#seenKept) return
    this.#seenKept = true
    keep(this.#d.local, seenItem, this.#seen)
  }

  // ---- screen readers

  readerMode = () => read<boolean>(this.#d.local, readerItem) === true

  setReaderMode = (on: boolean) => keep(this.#d.local, readerItem, on)
}

// next is the terminal to show once the list has changed: the same one, or
// the one that took its place.
function next(had: Terminal[], now: Terminal[], current: string | undefined): string | undefined {
  if (now.some((t) => t.id === current)) return current
  const i = had.findIndex((t) => t.id === current)
  return (i < 0 ? now.at(-1) : now[Math.min(i, now.length - 1)])?.id
}

// inputHeld is the toast for keys that were not taken yet. It never says
// which.
export const inputHeld = (host: string, e: unknown): { title: string; description: string } =>
  errorCode(e) === "busy"
    ? { title: `${host} does not read what you type`, description: "The program there is busy. What you typed waits here and goes with your next key." }
    : { title: `What you type does not reach ${host}`, description: "The ferrybox daemon did not take it. It waits here and goes with your next key." }

const storage = (name: "localStorage" | "sessionStorage") => {
  try {
    return globalThis[name] as Storage | undefined
  } catch {
    return undefined
  }
}

const pageKey = new PageKey(storage("sessionStorage"))

export const terminalsApi = terminalsApiWith(pageKey.get)

// unlockHeaders are for other requests that the daemon only takes from a page
// that typed the password (a container with a folder of this computer).
export const unlockHeaders = () => keyHeaders(pageKey.get())

export const terminals = new Terminals({ api: terminalsApi, key: pageKey, run: realRunAction, local: storage("localStorage"), session: storage("sessionStorage") })

export const useTerminals = () => React.useSyncExternalStore(terminals.subscribe, terminals.get)
