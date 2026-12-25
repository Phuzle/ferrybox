// The terminals without React (lib/terminals): what is typed, what is shown,
// pasting, links and the store of terminals; and the mock's routes.

import { describe, expect, test } from "bun:test"
import { readFileSync } from "node:fs"

import { ApiError } from "@/lib/api"
import {
  cleanPaste,
  endedText,
  EventReader,
  fromBase64,
  inputHeld,
  inputLimit,
  InputQueue,
  isAnswer,
  isBoxKey,
  isDockKey,
  linksIn,
  OutputStream,
  PageKey,
  pasteOf,
  pollEvery,
  readAhead,
  retryAfter,
  tabNames,
  Terminals,
  terminalsApiWith,
  webLink,
  type Terminal,
  type TerminalList,
  type TerminalsApi,
} from "@/lib/terminals"
import { terminalRoutes } from "../dev/terminals"

const text = (b: Uint8Array) => new TextDecoder().decode(b)
const bytes = (s: string) => new TextEncoder().encode(s)
const base64 = (s: string) => btoa(String.fromCharCode(...bytes(s)))
// settle lets everything that waits on an answer go on.
const settle = async () => {
  for (let i = 0; i < 3; i++) await new Promise((r) => setTimeout(r, 0))
}
const refusal = (status: number, code?: string) => new ApiError(status, "no", code ? { code } : undefined)

// fakeClock runs a timer when the test says that its time has come.
function fakeClock() {
  let now = 0
  let n = 0
  const timers = new Map<number, { at: number; f: () => void }>()
  return {
    clock: {
      setTimeout: (f: () => void, ms: number) => {
        timers.set(++n, { at: now + ms, f })
        return n
      },
      clearTimeout: (id: unknown) => void timers.delete(id as number),
    },
    now: () => now,
    pass: async (ms: number) => {
      const end = now + ms
      for (;;) {
        const due = [...timers].filter(([, t]) => t.at <= end).sort((a, b) => a[1].at - b[1].at)[0]
        if (!due) break
        timers.delete(due[0])
        now = due[1].at
        due[1].f()
        await settle()
      }
      now = end
    },
    waits: () => [...timers.values()].map((t) => t.at - now),
  }
}

// ---- what is typed

// daemon answers one request at a time, when the test says so.
function daemon() {
  const got: Uint8Array[] = []
  const open: { yes: () => void; no: (e: unknown) => void }[] = []
  const told: string[] = []
  const queue = new InputQueue(
    (b) => {
      got.push(b)
      return new Promise<void>((yes, no) => open.push({ yes, no }))
    },
    { stopped: () => told.push("stopped"), held: () => told.push("held"), refused: () => told.push("refused") }
  )
  return {
    queue,
    told,
    got,
    sent: () => got.map(text),
    yes: async () => {
      open.shift()!.yes()
      await settle()
    },
    no: async (e: unknown) => {
      open.shift()!.no(e)
      await settle()
    },
  }
}

describe("what is typed", () => {
  test("one request at a time, in order; what comes meanwhile is joined", async () => {
    const d = daemon()
    for (const k of "ls -la") d.queue.push(k)
    expect(d.sent()).toEqual(["l"])
    await d.yes()
    expect(d.sent()).toEqual(["l", "s -la"])
    d.queue.push("\r")
    expect(d.got).toHaveLength(2)
    await d.yes()
    expect(d.sent()).toEqual(["l", "s -la", "\r"])
    await d.yes()
    expect(d.got).toHaveLength(3)
  })

  test("what was pushed at once is never cut to fill a request", async () => {
    const d = daemon()
    const answer = "\x1b[12;40R"
    d.queue.push("x")
    d.queue.push("a".repeat(inputLimit - 3))
    d.queue.push(answer)
    d.queue.push("b")
    d.queue.push("c".repeat(inputLimit + 5))
    for (let i = 0; i < 4; i++) await d.yes()
    expect(d.sent().map((t) => (t.length > 20 ? t.length : t))).toEqual(["x", inputLimit - 3, answer + "b", inputLimit, "ccccc"])
  })

  test("much is split at the daemon's limit, and nothing is lost", async () => {
    const d = daemon()
    const all = "é".repeat(inputLimit) // two bytes each
    d.queue.push(all)
    d.queue.push("end")
    await d.yes()
    await d.yes()
    await d.yes()
    expect(d.got.map((b) => b.length)).toEqual([inputLimit, inputLimit, 3])
    const joined = new Uint8Array(2 * inputLimit + 3)
    d.got.forEach((b, i) => joined.set(b, i * inputLimit))
    expect(text(joined)).toBe(all + "end")
  })

  test("a lock, an end and a lost terminal stop it, and what waited is dropped", async () => {
    for (const status of [423, 409, 404]) {
      const d = daemon()
      d.queue.push("a")
      d.queue.push("b")
      await d.no(refusal(status))
      expect(d.told).toEqual(["stopped"])
      d.queue.push("c")
      expect(d.sent()).toEqual(["a"])
      expect(d.queue.waiting).toBe(0)
      // Unlocked: only what is typed from now on.
      d.queue.resume()
      d.queue.push("d")
      expect(d.sent()).toEqual(["a", "d"])
    }
  })

  test("a busy program or a daemon that is away: it waits for the next key", async () => {
    for (const e of [refusal(503, "busy"), refusal(0)]) {
      const d = daemon()
      d.queue.push("ab")
      d.queue.push("c")
      await d.no(e)
      expect(d.told).toEqual(["held"])
      expect(d.got).toHaveLength(1)
      expect(d.queue.waiting).toBe(3)
      d.queue.push("d")
      expect(d.sent()).toEqual(["ab", "abcd"])
      await d.yes()
      expect(d.queue.waiting).toBe(0)
    }
  })

  test("what the daemon never takes is dropped, said, and the rest goes on", async () => {
    const d = daemon()
    d.queue.push("a")
    d.queue.push("b")
    await d.no(refusal(400))
    expect(d.told).toEqual(["refused"])
    expect(d.sent()).toEqual(["a", "b"])
  })

  test("the toast tells a busy program from a daemon that is away", () => {
    expect(inputHeld("web", refusal(503, "busy")).title).toContain("does not read")
    expect(inputHeld("web", refusal(0)).title).toContain("does not reach")
  })
})

// ---- what is shown

const sse = (name: string, data: unknown, id?: number) => `event: ${name}\n${id === undefined ? "" : `id: ${id}\n`}data: ${typeof data === "string" ? data : JSON.stringify(data)}\n\n`

// streaming is a stream whose daemon is the test: what it answers to each
// request, and when.
function streaming(o: { seenBefore?: number } = {}) {
  const time = fakeClock()
  const drawn: string[] = []
  const told: string[] = []
  const draws: (() => void)[] = []
  const at = { hold: false, refuse: undefined as unknown }
  const asked: { from: number; signal: AbortSignal; emit: (name: string, data?: unknown, id?: number) => Promise<void>; end: () => Promise<void>; fail: () => Promise<void> }[] = []
  const stream = new OutputStream({
    id: "a",
    screen: {
      write: (b, seen, done) => {
        drawn.push((seen ? "again:" : "") + text(b))
        if (at.hold) draws.push(done)
        else done()
      },
      clear: () => drawn.push("CLEAR"),
    },
    connect: async (from, signal) => {
      let c!: ReadableStreamDefaultController<Uint8Array>
      const body = new ReadableStream<Uint8Array>({ start: (x) => void (c = x) })
      const then = async (f: () => void) => {
        try {
          f()
        } catch {
          // the page has given it up
        }
        await settle()
      }
      asked.push({
        from,
        signal,
        emit: (name, data = {}, id) => then(() => c.enqueue(bytes(sse(name, data, id)))),
        end: () => then(() => c.close()),
        fail: () => then(() => c.error(new Error("cut"))),
      })
      if (at.refuse) throw at.refuse
      return new Response(body)
    },
    seenBefore: o.seenBefore,
    onEnd: (code) => told.push(`end ${code}`),
    onLocked: () => told.push("locked"),
    onRefused: () => told.push("refused"),
    onLink: (l) => told.push(l),
    clock: time.clock,
  })
  const start = async () => {
    stream.start()
    await settle()
  }
  return { stream, start, time, asked, drawn, told, draws, at, last: () => asked.at(-1)! }
}

describe("server-sent events", () => {
  const all = `: hello\n\n${sse("start", { from: 0 })}: ping\n\nevent: out\r\nid: 7\r\ndata: né€\r\n\r\ndata: a\ndata:b\nretry: 5\n\nevent: nothing\n\n`
  const want = [
    { name: "start", data: '{"from":0}', id: undefined },
    { name: "out", data: "né€", id: "7" },
    { name: "message", data: "a\nb", id: undefined },
  ]
  test("cut anywhere, also inside a character, they are the same", () => {
    const b = bytes(all)
    for (let size = 1; size <= b.length; size++) {
      const r = new EventReader()
      const got = []
      for (let i = 0; i < b.length; i += size) got.push(...r.feed(b.subarray(i, i + size)))
      expect(got).toEqual(want)
    }
  })

  test("one without its end is not given", () => {
    const r = new EventReader()
    expect(r.feed(bytes("event: out\ndata: eA=="))).toEqual([])
    expect(r.feed(bytes("\n"))).toEqual([])
    expect(r.feed(bytes("\n"))).toHaveLength(1)
  })
})

describe("what is shown", () => {
  test("base64 is bytes, not text", () => {
    expect([...fromBase64("AP+AGw==")]).toEqual([0, 255, 128, 27])
  })

  test("it counts bytes, not characters", async () => {
    const s = streaming()
    await s.start()
    expect(s.last().from).toBe(0)
    await s.last().emit("start", { from: 0 })
    await s.last().emit("out", base64("né"), 3)
    await s.last().emit("out", base64("!"))
    expect(s.drawn).toEqual(["né", "!"])
    expect(s.stream.seen).toBe(4)
  })

  test("a gap clears the screen first; a stop gives the request up", async () => {
    const s = streaming()
    await s.start()
    await s.last().emit("start", { from: 0 })
    await s.last().emit("out", base64("old"), 3)
    s.stream.stop()
    expect(s.asked[0].signal.aborted).toBeTrue()
    await s.start()
    expect(s.last().from).toBe(3)
    // What the old request still brings is not shown.
    await s.asked[0].emit("out", base64("late"), 7)
    await s.last().emit("start", { from: 1000 })
    await s.last().emit("out", base64("new"), 1003)
    expect(s.drawn).toEqual(["old", "CLEAR", "new"])
    expect(s.stream.seen).toBe(1003)
  })

  test("a broken stream goes on where it was, and waits longer each time", async () => {
    const s = streaming()
    await s.start()
    await s.last().emit("start", { from: 0 })
    await s.last().emit("out", base64("abc"), 3)
    await s.last().fail()
    expect(s.time.waits()).toEqual([retryAfter[0]])
    expect(s.told).not.toContain("away")
    s.at.refuse = refusal(0)
    for (const wait of [...retryAfter.slice(1), retryAfter.at(-1)!]) {
      await s.time.pass(s.time.waits()[0])
      expect(s.time.waits()).toEqual([wait])
      expect(s.told.at(-1)).toBe("away")
    }
    // It answers again: the next break starts from the shortest wait.
    s.at.refuse = undefined
    await s.time.pass(retryAfter.at(-1)!)
    expect(s.last().from).toBe(3)
    await s.last().emit("start", { from: 3 })
    expect(s.told.at(-1)).toBe("live")
    await s.last().end()
    expect(s.time.waits()).toEqual([retryAfter[0]])
    expect(s.drawn).toEqual(["abc"])
  })

  test("no reconnect after the end", async () => {
    const s = streaming()
    await s.start()
    await s.last().emit("start", { from: 0 })
    await s.last().emit("end", { exit_code: 3 })
    await s.last().end()
    await s.start()
    expect(s.told).toContain("end 3")
    expect(s.stream.over).toBeTrue()
    expect(s.asked).toHaveLength(1)
    expect(s.time.waits()).toEqual([])
  })

  test("no reconnect after a lock; unlocked, from where it was", async () => {
    const s = streaming()
    await s.start()
    await s.last().emit("start", { from: 0 })
    await s.last().emit("out", base64("abc"), 3)
    await s.last().emit("locked")
    await s.last().emit("out", base64("secret"), 9)
    await s.last().end()
    expect(s.told.at(-1)).toBe("locked")
    expect(s.time.waits()).toEqual([])
    expect(s.drawn).toEqual(["abc"])
    await s.start()
    expect(s.asked).toHaveLength(2)
    expect(s.last().from).toBe(3)
  })

  test("a refusal says what it is, and is not asked again", async () => {
    for (const [status, says] of [[423, "locked"], [404, "refused"], [401, "off"]] as const) {
      const s = streaming()
      s.at.refuse = refusal(status)
      await s.start()
      expect([status, s.told.at(-1), s.time.waits().length]).toEqual([status, says, 0])
    }
    const busy = streaming()
    busy.at.refuse = refusal(500)
    await busy.start()
    expect(busy.time.waits()).toEqual([retryAfter[0]])
  })

  test("a stop while it waits to try again wins", async () => {
    const s = streaming()
    await s.start()
    await s.last().fail()
    s.stream.stop()
    expect(s.time.waits()).toEqual([])
    await s.start()
    expect(s.asked).toHaveLength(2)
  })

  test("more than the screen can draw: it reads on once that is drawn", async () => {
    const s = streaming()
    s.at.hold = true
    await s.start()
    await s.last().emit("start", { from: 0 })
    const piece = base64("x".repeat(600_000))
    let n = 0
    while (!s.asked[0].signal.aborted) await s.last().emit("out", piece, (n += 600_000))
    expect(n).toBeGreaterThan(readAhead.most)
    expect(s.asked).toHaveLength(1)
    s.draws.forEach((done) => done())
    await settle()
    expect(s.asked).toHaveLength(2)
    expect(s.last().from).toBe(n)
  })

  test("what an earlier page has shown is marked, to the byte", async () => {
    const s = streaming({ seenBefore: 4 })
    await s.start()
    await s.last().emit("start", { from: 0 })
    await s.last().emit("out", base64("abcdef"), 6)
    await s.last().emit("out", base64("gh"), 8)
    expect(s.drawn).toEqual(["again:abcd", "ef", "gh"])
  })

  test("the terminal's own answers are told from keys", () => {
    for (const a of ["\x1b[?1;2c", "\x1b[>0;276;0c", "\x1b[12;40R", "\x1b[0n", "\x1b[?2004;2$y", "\x1b]11;rgb:0d0d/1010/1313\x1b\\", "\x1bP1$r0m\x1b\\", "\x1b[8;24;80t"]) expect(isAnswer(a)).toBeTrue()
    for (const k of ["a", "\r", "\x1b", "\x1b[A", "\x1bOP", "\x1b[3~", "\x1b[200~x\x1b[201~", "\x1bb", "\x03", "cR"]) expect(isAnswer(k)).toBeFalse()
  })
})

// ---- pasting and links

describe("pasting", () => {
  test("more than one line asks, unless the program asked for bracketed paste", () => {
    expect(pasteOf("a\nb\r\nc\rd", false)).toEqual({ text: "a\nb\nc\nd", lines: 4, ask: true })
    expect(pasteOf("a\nb", true).ask).toBeFalse()
    expect(pasteOf("ls -la", false)).toEqual({ text: "ls -la", lines: 1, ask: false })
  })

  test("one line does not run by its own line end", () => {
    expect(pasteOf("rm -rf x\n", false)).toEqual({ text: "rm -rf x", lines: 1, ask: false })
    expect(pasteOf("\n", false).text).toBe("")
  })

  test("hidden control characters are taken out", () => {
    expect(cleanPaste("ls\x1b[201~\nrm\x00\x7f\x9b1m\tx")).toBe("ls[201~\nrm1m\tx")
  })
})

describe("links", () => {
  test("only http and https", () => {
    expect(webLink("https://a.example/x")).toBe("https://a.example/x")
    for (const no of ["javascript:alert(1)", "file:///etc/passwd", "data:text/html,x", "ssh://a", "nothing", ""]) expect(webLink(no)).toBeUndefined()
  })

  test("found in a line, without what stands around them", () => {
    expect(linksIn("See https://a.example/docs. (or http://b.example/x_(y)?z=1), ftp://c")).toEqual([
      { text: "https://a.example/docs", start: 4 },
      { text: "http://b.example/x_(y)?z=1", start: 32 },
    ])
    expect(linksIn("no link http:// here")).toEqual([])
  })
})

describe("keys and words", () => {
  const key = (over: Partial<KeyboardEvent>) => ({ key: "", code: "", ctrlKey: false, metaKey: false, altKey: false, shiftKey: false, ...over })
  test("Ctrl+` is the dock's, Cmd+K the command box's, Ctrl+K the terminal's", () => {
    expect(isDockKey(key({ code: "Backquote", key: "`", ctrlKey: true }))).toBeTrue()
    expect(isDockKey(key({ code: "Backquote", key: "Dead", ctrlKey: true }))).toBeTrue()
    expect(isDockKey(key({ code: "Backquote", key: "`", metaKey: true }))).toBeFalse()
    expect(isDockKey(key({ code: "Backquote", key: "`" }))).toBeFalse()
    expect(isBoxKey(key({ key: "k", metaKey: true }))).toBeTrue()
    expect(isBoxKey(key({ key: "k", ctrlKey: true }))).toBeFalse()
  })

  test("a host's second terminal has a number", () => {
    expect([...tabNames([{ id: "1", host: "web" }, { id: "2", host: "db" }, { id: "3", host: "web" }]).values()]).toEqual(["web", "db", "web 2"])
  })

  test("the exit code only when there is something to say", () => {
    expect(endedText(0)).toBe("Connection closed")
    expect(endedText(undefined)).toBe("Connection closed")
    expect(endedText(255)).toBe("Connection closed, exit code 255")
  })
})

// ---- the store

const terminal = (id: string, over: Partial<Terminal> = {}): Terminal => ({ id, host: "web", started_at: "2026-12-25T09:00:00Z", state: "running", ...over })

function kept(items: Record<string, string> = {}) {
  return { items, getItem: (k: string) => items[k] ?? null, setItem: (k: string, v: string) => void (items[k] = v), removeItem: (k: string) => void delete items[k] }
}

function docked(o: { list?: Partial<TerminalList>; session?: Record<string, string>; local?: Record<string, string> } = {}) {
  const time = fakeClock()
  const calls: string[] = []
  const fails = new Map<string, unknown>()
  const errors: string[] = []
  const list: TerminalList = { available: true, reason: "", unlocked_until: null, terminals: [], ...o.list }
  const unlocked = () => new Date(time.now() + 15 * 60_000).toISOString()
  const call = <T>(name: string, value: () => T) => {
    calls.push(name)
    if (fails.has(name)) return Promise.reject(fails.get(name))
    return Promise.resolve(value())
  }
  let n = 0
  const api: TerminalsApi = {
    list: () => call("list", () => ({ ...list, terminals: [...list.terminals] })),
    unlock: (password) => {
      calls.push("unlock")
      if (password !== "right") return Promise.reject(refusal(403, "password_wrong"))
      list.unlocked_until = unlocked()
      return Promise.resolve({ unlocked_until: list.unlocked_until, key: `key${++n}` })
    },
    stream: () => call("stream", () => new Response("")),
    lock: () => call("lock", () => void (list.unlocked_until = null)),
    open: (host) =>
      call(`open ${host}`, () => {
        const t = terminal(`n${++n}`, { host })
        list.terminals.push(t)
        return t
      }),
    input: () => call("input", () => undefined),
    resize: () => call("resize", () => undefined),
    close: (id) => call(`close ${id}`, () => void (list.terminals = list.terminals.filter((t) => t.id !== id))),
  }
  const session = kept(o.session)
  const local = kept(o.local)
  const key = new PageKey(session)
  const store = new Terminals({
    api,
    key,
    run: async (fn, opts) => {
      try {
        return { ok: true, value: await fn() }
      } catch (error) {
        errors.push(opts.error)
        return { ok: false, error }
      }
    },
    session,
    local,
    clock: time.clock,
    now: time.now,
  })
  return { store, key, time, calls, fails, errors, list, session, local, unlocked, count: (name: string) => calls.filter((c) => c === name).length }
}

describe("the store of terminals", () => {
  test("a host asked for while locked opens after the password", async () => {
    const d = docked()
    d.store.start()
    await settle()
    expect(d.store.get().shown).toBeFalse()
    await d.store.openHere("db")
    expect(d.store.get()).toMatchObject({ shown: true, locked: true, want: "db" })
    await expect(d.store.unlock("wrong")).rejects.toThrow()
    expect(d.count("open db")).toBe(0)
    await d.store.unlock("right")
    await settle()
    const s = d.store.get()
    expect(s.want).toBeUndefined()
    expect(s.terminals.map((t) => t.host)).toEqual(["db"])
    expect(s.current).toBe(s.terminals[0].id)
  })

  test("the password is not kept anywhere", async () => {
    const d = docked()
    d.store.start()
    await d.store.openHere("db")
    await d.store.unlock("right")
    await settle()
    expect(JSON.stringify([d.store.get(), d.session.items, d.local.items]).includes("right")).toBeFalse()
  })

  test("a reload brings the dock back, and does not take the focus", async () => {
    const d = docked({
      list: { terminals: [terminal("a"), terminal("b")] },
      session: { "terminal-dock": JSON.stringify({ shown: true, full: true, current: "a" }) },
      local: { "terminal-dock-height": "410" },
    })
    d.store.start()
    await settle()
    expect(d.store.get()).toMatchObject({ shown: true, full: true, current: "a", locked: true, height: 410 })
    expect(d.store.takeFocus()).toBeFalse()
  })

  test("a reload with nothing left stays without the dock", async () => {
    const d = docked({ session: { "terminal-dock": JSON.stringify({ shown: true, current: "a" }) } })
    d.store.start()
    await settle()
    expect(d.store.get().shown).toBeFalse()
  })

  test("the list is asked every minute while there are terminals, hidden and locked too", async () => {
    const none = docked()
    none.store.start()
    await settle()
    await none.time.pass(5 * pollEvery)
    expect(none.count("list")).toBe(1)
    const d = docked({ list: { terminals: [terminal("a")] } })
    const end = d.store.start()
    await settle()
    d.list.terminals = [terminal("a", { state: "ended", exit_code: 1 })]
    await d.time.pass(pollEvery)
    expect(d.count("list")).toBe(2)
    expect(d.store.get().terminals[0].state).toBe("ended")
    await d.time.pass(2 * pollEvery)
    expect(d.count("list")).toBe(4)
    end()
    await d.time.pass(5 * pollEvery)
    expect(d.count("list")).toBe(4)
  })

  test("at the time they lock the daemon is asked; when it is away they lock here", async () => {
    const d = docked()
    d.list.unlocked_until = d.unlocked()
    d.store.start()
    await settle()
    expect(d.store.get().locked).toBeFalse()
    // Keys were pressed meanwhile: the time has moved.
    await d.time.pass(10 * 60_000)
    d.list.unlocked_until = d.unlocked()
    await d.time.pass(6 * 60_000)
    expect(d.store.get().locked).toBeFalse()
    d.fails.set("list", refusal(0))
    await d.time.pass(10 * 60_000)
    expect(d.store.get().locked).toBeTrue()
  })

  test("Lock covers them at once, before the daemon has answered", async () => {
    const d = docked()
    d.list.unlocked_until = d.unlocked()
    d.store.start()
    await settle()
    const locking = d.store.lock()
    expect(d.store.get().locked).toBeTrue()
    await locking
    expect(d.calls.at(-1)).toBe("lock")
  })

  test("locked meanwhile: the host is opened after the password", async () => {
    const d = docked()
    d.list.unlocked_until = d.unlocked()
    d.store.start()
    d.fails.set("open web", refusal(423, "locked"))
    await d.store.openHere("web")
    expect(d.store.get()).toMatchObject({ locked: true, want: "web", opening: undefined })
    expect(d.errors).toEqual([])
    d.fails.clear()
    await d.store.unlock("right")
    await settle()
    expect(d.store.get().terminals).toHaveLength(1)
  })

  test("what the daemon refuses is said", async () => {
    const d = docked()
    d.list.unlocked_until = d.unlocked()
    d.store.start()
    d.fails.set("open web", refusal(429, "too_many"))
    await d.store.openHere("web")
    expect(d.errors).toEqual(["Could not open a terminal on web"])
    expect(d.store.get().opening).toBeUndefined()
  })

  test("not here: the dock says why, and nothing is asked for", async () => {
    const d = docked({ list: { available: false, reason: "Only on the Mac." } })
    d.store.start()
    await d.store.openHere("web")
    expect(d.store.get()).toMatchObject({ shown: true, available: false, reason: "Only on the Mac.", want: undefined })
    expect(d.count("open web")).toBe(0)
  })

  test("a daemon without terminals", async () => {
    const d = docked()
    d.fails.set("list", refusal(404))
    d.store.start()
    await d.store.openHere("web")
    expect(d.store.get()).toMatchObject({ read: true, available: false })
  })

  test("closing the one on screen shows its neighbour; the last one takes the dock with it", async () => {
    const d = docked({ list: { terminals: [terminal("a"), terminal("b"), terminal("c")] } })
    d.store.start()
    await settle()
    d.store.show()
    await settle()
    d.store.select("b")
    await d.store.close("b")
    expect(d.store.get()).toMatchObject({ current: "c", shown: true })
    await d.store.close("c")
    expect(d.store.get().current).toBe("a")
    d.fails.set("close a", refusal(404))
    await d.store.close("a")
    expect(d.store.get()).toMatchObject({ terminals: [], shown: false })
    expect(d.errors).toEqual([])
  })

  test("Connect again takes the old one's place", async () => {
    const d = docked({ list: { terminals: [terminal("a"), terminal("b", { state: "ended", host: "db" }), terminal("c")] } })
    d.list.unlocked_until = d.unlocked()
    d.store.start()
    await settle()
    await d.store.again("b")
    await settle()
    expect(d.store.get().terminals.map((t) => t.id)).toEqual(["a", "n1", "c"])
    expect(d.store.get().current).toBe("n1")
    expect(d.calls).toContain("close b")
  })

  test("a list asked before something changed here is asked again", async () => {
    const d = docked({ list: { terminals: [terminal("a")] } })
    d.store.start()
    await settle()
    const asked = d.store.refresh()
    d.store.ended("a", 7)
    d.list.terminals = [terminal("a", { state: "ended", exit_code: 7 })]
    await asked
    expect(d.store.get().terminals[0]).toMatchObject({ state: "ended", exit_code: 7 })
    expect(d.count("list")).toBe(3)
  })

  test("this page's key: kept for a reload, and gone after a lock, a 423 and a sign-out", async () => {
    const unlockedPage = async () => {
      const d = docked()
      d.store.start()
      await d.store.unlock("right")
      await settle()
      expect(d.session.items["terminal-key"]).toBe(d.key.get()!)
      expect(JSON.stringify([d.local.items, d.store.get()])).not.toContain(d.key.get()!)
      // The same tab, reloaded.
      expect(new PageKey(d.session).get()).toBe(d.key.get()!)
      return d
    }
    const gone = (d: Awaited<ReturnType<typeof unlockedPage>>) => [d.key.get(), d.session.items["terminal-key"]]
    const a = await unlockedPage()
    // A list that crossed the lock says that they are unlocked still.
    const until = a.list.unlocked_until
    const locking = a.store.lock()
    expect(a.key.get()).toBeDefined()
    a.list.unlocked_until = until
    await a.store.refresh()
    await locking
    expect(gone(a)).toEqual([undefined, undefined])
    expect(a.store.get().locked).toBeTrue()
    const b = await unlockedPage()
    b.store.locked()
    expect(gone(b)).toEqual([undefined, undefined])
    const c = await unlockedPage()
    c.store.signedOut()
    expect(gone(c)).toEqual([undefined, undefined])
    // Another tab has locked them: the list says so.
    const e = await unlockedPage()
    e.list.unlocked_until = null
    await e.store.refresh()
    expect(gone(e)).toEqual([undefined, undefined])
  })

  test("the key goes with every request, in a header only", async () => {
    const real = globalThis.fetch
    const asked: [string, string | null][] = []
    globalThis.fetch = (async (url: string, init: RequestInit) => {
      asked.push([`${init.method} ${url}`, new Headers(init.headers).get("Ferrybox-Terminal-Key")])
      return new Response("{}")
    }) as unknown as typeof fetch
    try {
      const key = new PageKey()
      const api = terminalsApiWith(key.get)
      await api.list()
      key.set("k1")
      await Promise.all([api.list(), api.open("web", { cols: 1, rows: 1 }), api.stream("a b", 7, new AbortController().signal), api.input("a", new Uint8Array([1])), api.resize("a", { cols: 1, rows: 1 }), api.lock(), api.close("a")])
    } finally {
      globalThis.fetch = real
    }
    expect(asked[0]).toEqual(["GET /v1/terminals", null])
    expect(asked.slice(1).map(([, k]) => k)).toEqual(Array(7).fill("k1"))
    expect(asked.some(([url]) => url.includes("k1"))).toBeFalse()
    expect(asked[3][0]).toBe("GET /v1/terminals/a%20b/stream?from=7")
  })

  test("only how many bytes were shown is kept, for the terminals there are", async () => {
    const d = docked({ list: { terminals: [terminal("a")] }, local: { "terminal-seen": JSON.stringify({ a: 10, old: 99 }) } })
    d.store.start()
    await settle()
    expect(d.store.seenBefore("a")).toBe(10)
    expect(d.store.seenBefore("old")).toBe(0)
    d.store.saw("a", 25)
    d.store.saw("a", 20)
    await d.time.pass(1_000)
    expect(JSON.parse(d.local.items["terminal-seen"])).toEqual({ a: 25 })
  })
})

// ---- the colours (index.css), on the dock's ground

describe("the 16 colours", () => {
  const css = readFileSync(new URL("../src/index.css", import.meta.url), "utf8")
  const light = css.slice(css.indexOf(":root {"), css.indexOf(".dark {"))
  const dark = css.slice(css.indexOf(".dark {"), css.indexOf("@layer base"))
  const token = (block: string, name: string) => new RegExp(`--${name}: (#[0-9a-f]{6});`).exec(block)![1]
  const light1 = (hex: string) => {
    const [r, g, b] = [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16) / 255).map((c) => (c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4))
    return 0.2126 * r + 0.7152 * g + 0.0722 * b
  }
  const contrast = (a: string, b: string) => {
    const [x, y] = [light1(a), light1(b)].sort((p, q) => q - p)
    return (x + 0.05) / (y + 0.05)
  }
  test("each reads as text, light and dark", () => {
    const names = ["black", "red", "green", "yellow", "blue", "magenta", "cyan", "white"].flatMap((c) => [`term-${c}`, `term-bright-${c}`])
    for (const [theme, block] of [["light", light], ["dark", dark]])
      for (const n of names) {
        // Black on the dark ground: xterm lightens it when it is text.
        if (theme === "dark" && n === "term-black") continue
        expect([theme, n, contrast(token(block, n), token(block, "card")) >= 4.5]).toEqual([theme, n, true])
      }
  })
})

// ---- the mock

describe("the mock's terminals", () => {
  const s = { status: { http_addr: "" }, hosts: { hosts: [{ name: "web" }] } } as unknown as Parameters<(typeof terminalRoutes)[number]["handle"]>[0]["s"]
  const ask = async (method: string, pattern: string, o: { id?: string; body?: unknown; query?: string; headers?: Record<string, string>; key?: string; s?: typeof s } = {}) => {
    const r = terminalRoutes.find((x) => x.method === method && x.pattern === pattern)!
    const url = new URL(`http://mock${pattern}${o.query ?? ""}`)
    const req = new Request(url, { method, body: method === "POST" ? (typeof o.body === "string" ? o.body : JSON.stringify(o.body ?? {})) : undefined, headers: { ...o.headers, ...(o.key ? { "Ferrybox-Terminal-Key": o.key } : {}) } })
    return r.handle({ req, url, s: o.s ?? s, p: { id: o.id ?? "" }, body: async <T>() => (await req.json()) as T })
  }
  const P = "/v1/terminals"
  const until = async (r: Response, what: string) => {
    const reader = r.body!.getReader()
    let got = ""
    let out = ""
    while (!out.includes(what) && !got.includes(what)) {
      const { value, done } = await reader.read()
      if (done) break
      got += text(value)
      out = [...got.matchAll(/event: out\nid: \d+\ndata: (\S+)/g)].map((m) => text(fromBase64(m[1]))).join("")
    }
    await reader.cancel()
    return { got, out }
  }

  const unlock = async () => ((await (await ask("POST", `${P}/unlock`, { body: { password: "mock password" } })).json()) as { key: string }).key

  test("locked, unlocked, typed into, locked again, ended", async () => {
    expect((await ask("POST", P, { body: { host: "web", cols: 80, rows: 24 } })).status).toBe(423)
    expect(((await (await ask("POST", `${P}/unlock`, { body: { password: "no" } })).json()) as { code: string }).code).toBe("password_wrong")
    let key = await unlock()
    expect((await ask("POST", P, { key, body: { host: "nope", cols: 80, rows: 24 } })).status).toBe(404)
    const made = await ask("POST", P, { key, body: { host: "web", cols: 80, rows: 24 } })
    expect(made.status).toBe(201)
    const { id } = (await made.json()) as Terminal
    await until(await ask("GET", `${P}/{id}/stream`, { id, key }), "$ ")
    // Backspace, and Tab.
    expect((await ask("POST", `${P}/{id}/input`, { id, key, body: "helpx\x7f\rup\t\r" })).status).toBe(204)
    const { got, out } = await until(await ask("GET", `${P}/{id}/stream`, { id, key }), "load average")
    expect(got).toContain('event: start\ndata: {"from":0}')
    expect(out).toContain("list some files")
    expect(out).toContain("uptime")
    // Last-Event-ID wins over from.
    const later = await until(await ask("GET", `${P}/{id}/stream`, { id, key, query: "?from=0", headers: { "last-event-id": "5" } }), "event: start")
    expect(later.got).toContain('{"from":5}')
    await ask("POST", `${P}/lock`, { key })
    expect((await ask("GET", `${P}/{id}/stream`, { id, key })).status).toBe(423)
    expect((await ask("POST", `${P}/{id}/input`, { id, key, body: "x" })).status).toBe(423)
    key = await unlock()
    await ask("POST", `${P}/{id}/input`, { id, key, body: "exit 3\r" })
    expect((await until(await ask("GET", `${P}/{id}/stream`, { id, key }), "event: end")).got).toContain('{"exit_code":3}')
    expect((await ask("POST", `${P}/{id}/input`, { id, key, body: "x" })).status).toBe(409)
    expect((await ask("DELETE", `${P}/{id}`, { id, key })).status).toBe(204)
    expect((await ask("GET", `${P}/{id}/stream`, { id, key })).status).toBe(404)
    await ask("POST", `${P}/lock`, { key })
  })

  test("each page has its own key; without one it sees the list and nothing else", async () => {
    const [a, b] = [await unlock(), await unlock()]
    expect(a).not.toBe(b)
    const { id } = (await (await ask("POST", P, { key: a, body: { host: "web", cols: 80, rows: 24 } })).json()) as Terminal
    const list = async (key?: string) => (await (await ask("GET", P, { key })).json()) as TerminalList
    expect((await list(b)).terminals.map((t) => t.id)).toEqual([id])
    for (const key of [undefined, "made up"]) {
      expect(await list(key)).toMatchObject({ unlocked_until: null, terminals: [{ id }] })
      expect((await ask("POST", P, { key, body: { host: "web", cols: 80, rows: 24 } })).status).toBe(423)
      expect((await ask("GET", `${P}/{id}/stream`, { id, key })).status).toBe(423)
      expect((await ask("POST", `${P}/{id}/input`, { id, key, body: "x" })).status).toBe(423)
      expect((await ask("POST", `${P}/{id}/resize`, { id, key, body: { cols: 80, rows: 24 } })).status).toBe(423)
    }
    // A lock in one tab locks the others.
    const other = await ask("GET", `${P}/{id}/stream`, { id, key: b })
    await ask("POST", `${P}/lock`, { key: a })
    expect((await until(other, "event: locked")).got).toContain("event: locked")
    expect((await list(b)).unlocked_until).toBe(null)
    await ask("DELETE", `${P}/{id}`, { id })
  })

  test("not here", async () => {
    const list = (await (await ask("GET", P, { s: { ...s, terminalsNotHere: "Only on the Mac." } as typeof s })).json()) as TerminalList
    expect(list).toMatchObject({ available: false, reason: "Only on the Mac.", terminals: [] })
  })
})
