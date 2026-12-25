import { expect, test } from "bun:test"

import { tipAfter, tips, tipsFor, tipToday, type TipSources } from "../src/lib/good-to-know"
import { allPages } from "../src/lib/nav"

const busy = {
  hosts: [{ name: "vps" }, { name: "web" }],
  keys: { keys: [{ id: "k1", hosts: ["vps"] }], ssh_dir: [{ HasPrivate: true, Path: "/Users/you/.ssh/id_rsa" }], secret_store: "keychain" },
  apps: [{ name: "blog", snapshots: 3 }],
  forwards: [],
  tests: { apps: [{ tenant: "blog", often: "off", jobs: [] }], running: null },
  aws: [{ profile: "dev", kind: "keys" }],
} as unknown as TipSources
const ids = (s: TipSources) => tipsFor(s).map((t) => t.id)

test("a tip needs something here to use it with", () => {
  expect(ids({})).toEqual(["alerts"])
  expect(ids({ hosts: busy.hosts })).toEqual(["server-setup", "alerts", "send-files", "timeline"])
  expect(ids(busy)).toEqual(tips.map((t) => t.id))
})

test("what is in use is no tip any more", () => {
  const used = {
    ...busy,
    rotations: 1,
    keys: { ...busy.keys!, ssh_dir: [] },
    forwards: [{ via: "ssm" }, { via: "kubectl" }],
    tests: { apps: [{ tenant: "blog", often: "week", jobs: [] }], running: null },
  } as unknown as TipSources
  const gone = ["import-key", "test-often", "database-tunnel", "rotate", "cluster-forward"]
  expect(ids(used)).toEqual(tips.map((t) => t.id).filter((id) => !gone.includes(id)))
  // Without a Keychain there is nowhere to move a key file to.
  expect(ids({ ...busy, keys: { ...busy.keys!, secret_store: "file" } }).includes("import-key")).toBeFalse()
})

test("one tip a day, the next one tomorrow, and round again", () => {
  const list = tipsFor(busy)
  const first = tipToday(list, undefined, "Mon")!
  expect(first.id).toBe(tips[0].id)
  const at = { id: first.id, day: "Mon" }
  expect(tipToday(list, at, "Mon")?.id).toBe(first.id)
  expect(tipToday(list, at, "Tue")?.id).toBe(tips[1].id)
  // It is in use since: the one after it, not the first again.
  expect(tipToday(list.slice(2), { id: tips[1].id, day: "Mon" }, "Mon")?.id).toBe(tips[2].id)
  expect(tipAfter(list, tips.at(-1)!.id)?.id).toBe(tips[0].id)
  expect(tipToday([], at, "Mon")).toBeUndefined()
})

test("every tip links to a page there is, in plain words", () => {
  const paths = allPages.map((p) => p.path)
  for (const t of tips) {
    const href = typeof t.href === "string" ? t.href : t.href(busy)
    expect(paths).toContain(href.split("?")[0])
    expect(t.text.length).toBeLessThan(150)
    expect(t.text.includes("\u2014")).toBeFalse()
  }
  expect(new Set(tips.map((t) => t.id)).size).toBe(tips.length)
})
