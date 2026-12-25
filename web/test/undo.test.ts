import { beforeEach, describe, expect, test } from "bun:test"
import { toast } from "sonner"

import { addedContext } from "../src/lib/aws-clusters"
import type { AWSHistoryEntry } from "../src/lib/aws-history"
import type { HostStatus } from "../src/lib/api"
import { runAction } from "../src/lib/actions"
import { removeDropCommand } from "../src/lib/drop"
import { editRequest, sameLogin } from "../src/lib/hosts"
import { destinationProblem, hostKeys, keyHosts, listed, placeFor, removalRisk } from "../src/lib/key-hosts"
import type { KeyDetail } from "../src/lib/keys-api"
import { sameTiming, timingFrom, type Schedule } from "../src/lib/pulls"
import { timelineUndo } from "../src/lib/timeline-undo"
import { changedSince, removeContextPath, removeFromHostPath, removeHostPath, undoIf } from "../src/lib/undo"

const host = (name: string, x: Partial<HostStatus> = {}): HostStatus =>
  ({ name, source: "ferrybox", file: "/f", line: 1, hostname: `${name}.example.com`, user: "deploy", port: 22, health: { state: "up" }, ...x }) as HostStatus
const key = (id: string, name: string, hosts: string[] = [], x: Partial<KeyDetail> = {}): KeyDetail =>
  ({ id, name, type: "ed25519", bits: 256, fingerprint: `SHA256:${id}`, comment: "", public_key: "ssh-ed25519 AAAA", created: "", location: "store", encrypted: false, hosts, ...x }) as KeyDetail
const uses = (id: string) => ({ identity_files: [`/Users/you/.ssh/ferrybox/pubkeys/${id}.pub`] })

const A = "aaaaaaaaaaaa"
const B = "bbbbbbbbbbbb"

describe("the hosts of a key", () => {
  const hosts = [host("web", uses(A)), host("db"), host("old", { shadowed: true })]
  test("are those it is installed on and those that log in with it", () => {
    const rows = keyHosts(key(A, "deploy", ["db", "me@203.0.113.7"]), hosts)
    expect(rows.map((r) => [r.dest, !!r.host, r.installed, r.logsIn])).toEqual([
      ["db", true, true, false],
      ["me@203.0.113.7", false, true, false],
      ["web", true, false, true],
    ])
  })
  test("the keys of a host include one installed by its address", () => {
    const on = hostKeys(hosts[0], hosts, [key(A, "deploy"), key(B, "backup", ["deploy@web.example.com"]), key("cccccccccccc", "other", ["db"])])
    expect(on.map((x) => [x.key.name, x.dest, x.installed, x.logsIn])).toEqual([
      ["deploy", "web", false, true],
      ["backup", "deploy@web.example.com", true, false],
    ])
  })
})

describe("placeFor", () => {
  test("reads names, user@name, addresses and ssh URLs", () => {
    const hosts = [host("web", { port: 2222 })]
    expect(placeFor("web", hosts)).toEqual({ address: "web.example.com", port: 2222, user: "deploy", via: "" })
    expect(placeFor("root@web", hosts)).toEqual({ address: "web.example.com", port: 2222, user: "root", via: "" })
    expect(placeFor("me@203.0.113.7", hosts)).toEqual({ address: "203.0.113.7", port: 22, user: "me", via: "" })
    expect(placeFor("ssh://me@Example.com:2200", hosts)).toEqual({ address: "example.com", port: 2200, user: "me", via: "" })
    expect(placeFor("ssh://[::1]:2200", hosts)).toEqual({ address: "::1", port: 2200, user: undefined, via: "" })
  })
})

describe("removalRisk", () => {
  const web = host("web", uses(A))
  test("names the logins that break and the keys that are left", () => {
    const same = host("web-alias", { ...uses(A), hostname: "web.example.com" })
    const other = host("web-root", { ...uses(A), hostname: "web.example.com", user: "root" })
    const r = removalRisk(key(A, "deploy", ["web"]), "web", [web, same, other], [key(A, "deploy", ["web"]), key(B, "backup", ["web"])])
    expect(r).toEqual({ loses: ["web", "web-alias"], others: ["backup"], unknown: false })
  })
  test("the same private address behind another host is another server", () => {
    const x = host("x", { hostname: "10.0.0.5", proxy_jump: "a", ...uses(A) })
    const y = host("y", { hostname: "10.0.0.5", proxy_jump: "b", ...uses(A) })
    expect(removalRisk(key(A, "deploy"), "x", [x, y], []).loses).toEqual(["x"])
  })
  test("a host that is gone is unknown and breaks nothing", () => {
    expect(removalRisk(key(A, "deploy", ["gone"]), "gone", [web], [])).toEqual({ loses: [], others: [], unknown: true })
  })
})

test("destinationProblem refuses what ssh would take as an option", () => {
  expect(destinationProblem("me@203.0.113.7")).toBeUndefined()
  expect(destinationProblem("")).toBeDefined()
  expect(destinationProblem("-oProxyCommand=x")).toBeDefined()
  expect(destinationProblem("a b")).toBeDefined()
})

test("listed makes a sentence of names", () => {
  expect([[], ["a"], ["a", "b"], ["a", "b", "c"], ["a", "b", "c", "d"]].map(listed)).toEqual(["", "a", "a and b", "a, b and c", "a, b and 2 more"])
})

describe("timelineUndo", () => {
  const at = "2026-01-02T03:04:05Z"
  const row = (id: number, x: object) => ({ id, at, kind: "key", object: "deploy", result: "ok" as const, text: "Key installed on web", link: `/keys/${A}`, ...x })
  const now = { keys: [key(A, "deploy", ["web"])], hosts: [host("web"), host("pi", { source: "config" })] }
  const hrefs = (rows: object[], n: Parameters<typeof timelineUndo>[1] = now) => [...timelineUndo(rows as Parameters<typeof timelineUndo>[0], n)].map(([id, u]) => [id, u.href])

  test("a key that is still there", () => {
    expect(hrefs([row(1, {})])).toEqual([[1, removeFromHostPath(A, "web")]])
  })
  test("only the newest row about the same thing", () => {
    expect(hrefs([row(3, {}), row(2, {}), row(1, { text: "Key installed on db" })])).toEqual([[3, removeFromHostPath(A, "web")]])
  })
  test("nothing for a key that was there before, failed, is gone from the host, or is not known", () => {
    expect(hrefs([row(1, { detail: "It was already there" })])).toEqual([])
    expect(hrefs([row(1, { result: "failed" })])).toEqual([])
    expect(hrefs([row(1, {})], { keys: [key(A, "deploy")] })).toEqual([])
    expect(hrefs([row(1, {})], {})).toEqual([])
  })
  test("an added host that ferrybox still has", () => {
    const added = (id: number, object: string) => ({ id, at, kind: "change", object, result: "info", text: "Host added" })
    expect(hrefs([added(3, "web"), added(2, "pi"), added(1, "gone")])).toEqual([[3, removeHostPath("web")]])
  })
  test("an AWS change with a backup that was not reverted", () => {
    const e = { id: "h1", time: at, summary: "Added SSO session work", backup: "/b" } as AWSHistoryEntry
    const r = { id: 1, at, kind: "change", object: "~/.aws/config", result: "info", text: e.summary, link: "/aws/history" }
    expect(hrefs([r], { aws: [e] })).toHaveLength(1)
    expect(hrefs([r], { aws: [{ ...e, backup: "" }] })).toEqual([])
    expect(hrefs([r], { aws: [e, { ...e, id: "h2", summary: "Reverted", revert_of: "h1" }] })).toEqual([])
  })
})

describe("an Undo in a toast", () => {
  beforeEach(() => void toast.dismiss())
  const last = () => toast.getHistory().at(-1) as { title?: string; description?: string; type?: string; action?: { label: string; onClick: () => void } }

  test("runAction shows it, and it runs", async () => {
    let undone = 0
    await runAction(async () => 1, { success: { title: "Did it", undo: { undo: () => undone++ } }, error: "Did not" })
    expect(last().title).toBe("Did it")
    expect(last().action?.label).toBe("Undo")
    last().action?.onClick()
    expect(undone).toBe(1)
  })
  test("undoIf leaves what changed since alone", async () => {
    let ran = false
    const r = await undoIf({ unchanged: async () => false, undo: async () => void (ran = true), success: "Back", error: "Not back", invalidate: "/v1/none" })
    expect(r.ok).toBeFalse()
    expect(ran).toBeFalse()
    expect(last().title).toBe("Not back")
    expect(last().description).toBe(changedSince)
  })
  test("undoIf takes back what is as it was left", async () => {
    const r = await undoIf({ unchanged: async () => true, undo: async () => 7, success: "Back", error: "Not back", invalidate: "/v1/none" })
    expect(r).toEqual({ ok: true, value: 7 })
    expect(last().title).toBe("Back")
  })
})

test("a context's address survives the : and / of an ARN", () => {
  const arn = "arn:aws:eks:eu-west-1:111122223333:cluster/orders"
  expect(new URLSearchParams(removeContextPath(arn).split("?")[1]).get("remove")).toBe(arn)
})

test("only a context that aws added can be taken back", () => {
  expect(addedContext({ output: "Added new context x to /f" })).toBeTrue()
  expect(addedContext({ output: "Updated context x in /f" })).toBeFalse()
})

describe("undoing an edit of a host", () => {
  test("needs the key it had to be a ferrybox key", () => {
    expect(editRequest(host("a", { ...uses(A), port: 2222 }), A)).toEqual({ address: "a.example.com", user: "deploy", port: 2222, key: A })
    expect(editRequest(host("a", { identity_files: ["/Users/you/.ssh/id_rsa"] }), undefined)).toBeUndefined()
    expect(editRequest(host("a"), undefined)).toBeDefined()
  })
  test("sameLogin sees a later edit", () => {
    expect(sameLogin(host("a"), host("a", { port: undefined }))).toBeTrue()
    expect(sameLogin(host("a"), host("a", { user: "root" }))).toBeFalse()
    expect(sameLogin(host("a"), host("a", uses(A)))).toBeFalse()
  })
})

test("a schedule compares by what a save sends", () => {
  const s = { kind: "daily", at: "03:00", hours: 6, alertAfter: 0, tenant: "a", job: "b", paused: false, state: "waiting" } as Schedule
  expect(timingFrom(s)).toEqual({ kind: "daily", at: "03:00", alertAfter: 0 })
  expect(sameTiming(s, { kind: "daily", at: "03:00", alertAfter: 0 })).toBeTrue()
  expect(sameTiming(s, { kind: "daily", at: "04:00", alertAfter: 0 })).toBeFalse()
  expect(sameTiming(undefined, undefined)).toBeTrue()
  expect(sameTiming(s, undefined)).toBeFalse()
})

test("the command that takes dropped files back quotes their names", () => {
  expect(removeDropCommand("web", "~/", ["a.txt"])).toBe("ssh web 'rm -i -- ~/a.txt'")
  expect(removeDropCommand("web", "/srv/in", ["-rf", "a b"])).toContain("/srv/in/-rf")
  // A name cannot end the quoting on the host.
  expect(removeDropCommand("web", "/srv/in", ["a';rm x"])).not.toContain("/a';rm x")
})
