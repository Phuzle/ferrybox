// Key rotations' pure parts (lib/key-rotation, T-90): which rotation a key's
// page shows, its progress, the states' words, the keys to choose from.

import { describe, expect, test } from "bun:test"

import { activityInvalidations, kindInfo } from "@/lib/activity"
import {
  askText,
  canRotateTo,
  otherNames,
  pollFor,
  progress,
  rotationOf,
  serverState,
  shortAddress,
  splitServers,
  type Rotation,
  type RotationServer,
} from "@/lib/key-rotation"

const server = (over: Partial<RotationServer>): RotationServer => ({
  id: 1,
  dest: "web",
  kind: "host",
  address: "me@web:22",
  hosts: [{ name: "web", source: "ferrybox" }],
  state: "pending",
  attempts: 0,
  updated: "2026-12-22T00:00:00Z",
  added: false,
  ...over,
})

const rotation = (over: Partial<Rotation>): Rotation => ({
  id: "r1",
  old: "old",
  old_name: "laptop",
  new: "new",
  new_name: "laptop-2",
  state: "active",
  created: "2026-12-22T00:00:00Z",
  servers: [],
  running: false,
  waiting: false,
  ...over,
})

describe("rotationOf", () => {
  const list = [rotation({ id: "3", old: "new", new: "newer", state: "cancelled" }), rotation({ id: "2" }), rotation({ id: "1", state: "finished" })]
  test("an active one first, from either key's page", () => {
    expect(rotationOf(list, "old")?.id).toBe("2")
    expect(rotationOf(list, "new")?.id).toBe("2")
  })
  test("else the newest", () => {
    expect(rotationOf(list, "newer")?.id).toBe("3")
    expect(rotationOf([list[0], list[2]], "new")?.id).toBe("3")
  })
  test("none for another key, or before the first answer", () => {
    expect(rotationOf(list, "x")).toBeUndefined()
    expect(rotationOf(undefined, "old")).toBeUndefined()
  })
})

test("progress counts done and skipped", () => {
  expect(progress(rotation({ servers: [server({ state: "done" }), server({ state: "skipped" }), server({ state: "undone" })] }))).toEqual({ done: 2, total: 3 })
})

test("an edited server is ready to finish; an unknown state shows as it is", () => {
  expect(serverState(server({ state: "needs-edit" }))).toEqual({ label: "Needs your edit", tone: "you" })
  expect(serverState(server({ state: "needs-edit", edited: true }))).toEqual({ label: "Ready to finish", tone: "good" })
  expect(serverState(server({ state: "new-state" as never })).label).toBe("new-state")
})

test("pollFor asks often only while something can change", () => {
  expect(pollFor(undefined)).toBe(10_000)
  expect(pollFor([rotation({ running: true })])).toBe(1_000)
  expect(pollFor([rotation({ servers: [server({ state: "needs-edit" })] })])).toBe(3_000)
  expect(pollFor([rotation({ servers: [server({ state: "needs-edit", edited: true })] })])).toBe(10_000)
  expect(pollFor([rotation({ state: "cancelled", servers: [server({ state: "needs-edit" })] })])).toBe(10_000)
})

test("canRotateTo leaves out the key itself, security keys and public keys", () => {
  expect(canRotateTo({ id: "b", location: "store" }, "a")).toBe(true)
  expect(canRotateTo({ id: "b", location: "file" }, "a")).toBe(true)
  expect(canRotateTo({ id: "a", location: "store" }, "a")).toBe(false)
  expect(canRotateTo({ id: "b", location: "security-key" }, "a")).toBe(false)
  expect(canRotateTo({ id: "b", location: "public-only" }, "a")).toBe(false)
})

test("names, addresses and the server field", () => {
  expect(otherNames(server({ hosts: [{ name: "web" }, { name: "www" }] }))).toEqual(["www"])
  expect(shortAddress("me@web:22")).toBe("me@web:22")
  expect(shortAddress("me@web:22 via jump")).toBe("me@web:22 via jump")
  expect(shortAddress("me@i-1:22 via aws ssm start-session --target i-1 --document x")).toBe("me@i-1:22 via a command")
  expect(splitServers(" a, me@b\nc a ")).toEqual(["a", "me@b", "c"])
  expect(splitServers("")).toEqual([])
})

test("askText leaves out the API's instructions", () => {
  expect(askText({ error: "this stops counting web. Send the request again with ?confirm=<token>." })).toBe("This stops counting web.")
})

test("the activity knows the kind", () => {
  expect(kindInfo("key-rotation").label).toBe("Key rotation")
  expect(activityInvalidations({ kind: "key-rotation" })).toContain("/v1/key-rotations")
})
