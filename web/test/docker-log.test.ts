import { describe, expect, test } from "bun:test"

import { ApiError } from "../src/lib/api"
import { levelOf, logEvent, LogStream, mostRows, newLog, type LogState } from "../src/lib/docker-log"

const line = (text: string, at = "2026-12-26T10:00:00.5Z") => ({ at, stream: "stdout" as const, text })
const lines = (list: object[], id = "2026-12-26T10:00:00.5Z") => `event: lines\nid: ${id}\ndata: ${JSON.stringify(list)}\n\n`
const start = `retry: 2000\nevent: start\ndata: {"name":"web","state":"running"}\n\n`
const texts = (s: LogState) => s.rows.map((r) => r.text)

// answer is the daemon's stream, cut where the test wants it.
const answer = (...parts: string[]) =>
  new Response(
    new ReadableStream({
      start(c) {
        const enc = new TextEncoder()
        for (const p of parts) c.enqueue(enc.encode(p))
        c.close()
      },
    })
  )

// follow runs a stream over these answers. Each wait before another try is
// over at once, until there is no answer left.
async function follow(answers: (() => Response)[]) {
  const asked: (string | undefined)[] = []
  const waits: number[] = []
  let last = newLog
  let done = () => {}
  const finished = new Promise<void>((r) => (done = r))
  const s = new LogStream({
    connect: async (after) => {
      asked.push(after)
      return answers[asked.length - 1]()
    },
    onChange: (x) => {
      last = x
      if (x.link === "ended") done()
    },
    clock: {
      setTimeout: (f, ms) => {
        waits.push(ms)
        if (asked.length < answers.length) queueMicrotask(f)
        else done()
        return 0
      },
      clearTimeout: () => {},
    },
  })
  s.start()
  await finished
  s.stop()
  return { last, asked, waits }
}

describe("a log's stream", () => {
  test("is read into lines, wherever it is cut", async () => {
    const whole = start + lines([line("a"), line("b <script>")]) + ": ping\n\n" + lines([line("ü")]) + `event: end\ndata: {"container":{"name":"web","state":"stopped"}}\n\n`
    for (const cut of [1, 20, 75, 140, whole.length - 3]) {
      const { last, waits } = await follow([() => answer(whole.slice(0, cut), whole.slice(cut))])
      expect(texts(last)).toEqual(["a", "b <script>", "ü"])
      expect(last).toMatchObject({ link: "ended", container: { state: "stopped" } })
      expect(waits).toEqual([])
    }
  })
  test("goes on after the last line when it breaks", async () => {
    const { last, asked, waits } = await follow([() => answer(start, lines([line("a")], "T1")), () => answer(start, lines([line("b")], "T2"), `event: end\ndata: {"container":null,"why":"the container was removed"}\n\n`)])
    expect(asked).toEqual([undefined, "T1"])
    expect(waits).toEqual([500])
    expect(texts(last)).toEqual(["a", "b"])
    expect(last).toMatchObject({ link: "ended", why: "the container was removed" })
  })
  test("does not ask again after a refusal", async () => {
    const { last, asked } = await follow([
      () => {
        throw new ApiError(429, "8 logs are open already", {})
      },
      () => answer(start),
    ])
    expect(asked).toHaveLength(1)
    expect(last).toMatchObject({ link: "ended", why: "8 logs are open already" })
  })
})

describe("its events", () => {
  test("skipped marks where lines are missing", () => {
    const one = logEvent(newLog, { name: "lines", data: JSON.stringify([line("a"), line("b")]), id: "T" })
    const s = logEvent(logEvent(one, { name: "skipped", data: "{}" }), { name: "lines", data: JSON.stringify([line("c")]), id: "U" })
    expect(s.skippedAt).toBe(3)
    expect(s.rows.map((r) => r.id)).toEqual([1, 2, 3])
  })
  test("only the newest lines are kept, and their ids go on", () => {
    const many = JSON.stringify(Array.from({ length: mostRows }, (_, i) => line(String(i))))
    const s = [1, 2].reduce((x) => logEvent(x, { name: "lines", data: many }), newLog)
    expect([s.rows.length, s.rows[s.rows.length - 1].id]).toEqual([mostRows, mostRows * 2])
  })
  test("what is not understood changes nothing", () => {
    for (const e of [{ name: "lines", data: "{" }, { name: "lines", data: "{}" }, { name: "new", data: "{}" }]) expect(logEvent(newLog, e)).toBe(newLog)
  })
})

test("a line's level is read from its words", () => {
  const level = (l: string) => levelOf(l)
  expect(["ERROR: no such table", "panic: nil", "exit status 1", `{"level":"error"}`].map(level)).toEqual(["error", "error", "error", "error"])
  expect(["WARN slow", "2 warnings"].map(level)).toEqual(["warn", "warn"])
  expect(["GET /terror 200", "finished with 0 errors", `{"errors":0,"error":null}`, "ok"].map(level)).toEqual(["info", "info", "info", "info"])
})
