import { expect, test } from "bun:test"

import { answer, busy, touch } from "@/lib/show"

const here = { origin: "http://localhost:7419", pathname: "/docker/overview", search: "", href: "http://localhost:7419/docker/overview#x" }
const free = { querySelector: () => null }

async function ask(show: Parameters<typeof answer>[0], isBusy = false, taken = false) {
  const did: string[] = []
  await answer(show, here, {
    isBusy: () => isBusy,
    take: async (id, url) => {
      did.push(`take ${id} ${url}`)
      if (taken) throw new Error("409")
    },
    go: (to) => did.push(`go ${to}`),
  })
  return did
}

test("a free tab takes the page and goes there", async () => {
  expect(await ask({ id: "a", path: "/alerts/7?x=1" })).toEqual(["take a http://localhost:7419/alerts/7?x=1", "go /alerts/7?x=1"])
})

test("a tab stays where it is when it is busy, or another one was faster", async () => {
  expect(await ask({ id: "a", path: "/alerts/7" }, true)).toEqual([])
  expect(await ask({ id: "a", path: "/alerts/7" }, false, true)).toEqual(["take a http://localhost:7419/alerts/7"])
})

test("a tab that is there already is shown as it is, also when it is busy", async () => {
  expect(await ask({ id: "a", path: "/docker/overview" }, true)).toEqual(["take a http://localhost:7419/docker/overview#x"])
  expect(await ask({ id: "a", path: "/", stay: true }, true)).toEqual(["take a http://localhost:7419/docker/overview#x"])
})

test("only the dashboard's own pages", async () => {
  for (const path of ["//example.com", "https://example.com", ""]) expect(await ask({ id: "a", path })).toEqual([])
})

test("busy: a dialog, or something typed that is still there", () => {
  expect(busy(free)).toBe(false)
  expect(busy({ querySelector: () => ({}) as Element })).toBe(true)
  const field = { isConnected: true, value: "a" }
  touch(field)
  expect(busy(free)).toBe(true)
  field.value = ""
  expect(busy(free)).toBe(false)
  field.value = "b"
  field.isConnected = false
  expect(busy(free)).toBe(false)
  touch({ isConnected: true, value: "x", type: "search" })
  touch({ isConnected: true, value: "x", className: "xterm-helper-textarea" })
  expect(busy(free)).toBe(false)
})
