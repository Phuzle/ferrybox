// The Keys screens' pure parts (lib/keys, T-67): finding a key by its
// page's address, hidden keys, which hosts use a key, the command box's
// keys, and the /keys/:id route.

import { describe, expect, test } from "bun:test"

import { findAnyKey, hiddenCount, hostsUsing, keyCommands, keyIDOf, keyPath, setShowHiddenKeys, showHiddenKeys, subscribeShowHidden } from "@/lib/keys"
import type { FoundKey, KeyDetail, KeyList } from "@/lib/keys-api"
import { routeFor } from "@/lib/nav"
import { QueryCache } from "@/lib/query"

const key = (over: Partial<KeyDetail>): KeyDetail => ({
  id: "aaaaaaaaaaaa",
  name: "laptop",
  type: "ed25519",
  bits: 256,
  fingerprint: "SHA256:laptop",
  comment: "",
  public_key: "ssh-ed25519 AAAA",
  created: "2026-12-01T00:00:00Z",
  location: "store",
  encrypted: false,
  hosts: [],
  ...over,
})

const found = (over: Partial<FoundKey>): FoundKey => ({
  ID: "ffffffffffff",
  Type: "ed25519",
  Bits: 256,
  Fingerprint: "SHA256:org",
  Comment: "",
  Path: "/Users/you/.ssh/org_managed.pub",
  PubPath: "/Users/you/.ssh/org_managed.pub",
  HasPrivate: false,
  Encrypted: false,
  ...over,
})

const list: KeyList = {
  keys: [key({}), key({ id: "bbbbbbbbbbbb", name: "deploy", fingerprint: "SHA256:deploy", hidden: true })],
  ssh_dir: [
    found({ hidden: true }),
    found({ ID: "cccccccccccc", Fingerprint: "SHA256:old", Path: "/Users/you/.ssh/id_rsa", HasPrivate: true }),
    found({ ID: "aaaaaaaaaaaa", Fingerprint: "SHA256:laptop", Path: "/Users/you/.ssh/laptop", imported: "laptop" }),
  ],
  secret_store: "keychain",
}

describe("findAnyKey", () => {
  test("finds ferrybox keys by ID, name or fingerprint, and ~/.ssh files by ID", () => {
    expect(findAnyKey(list, "aaaaaaaaaaaa")).toEqual({ kind: "key", key: list.keys[0] })
    expect(findAnyKey(list, "deploy")?.kind).toBe("key")
    expect(findAnyKey(list, "SHA256:deploy")?.kind).toBe("key")
    expect(findAnyKey(list, "deploy" + "x")).toBeUndefined()
    const f = findAnyKey(list, "cccccccccccc")
    expect(f?.kind === "found" && f.found.Path).toBe("/Users/you/.ssh/id_rsa")
    expect(findAnyKey(undefined, "aaaaaaaaaaaa")).toBeUndefined()
  })
})

describe("hidden keys", () => {
  test("hiddenCount counts hidden keys and ~/.ssh files that are not imported", () => {
    expect(hiddenCount(list)).toBe(2)
    expect(hiddenCount(undefined)).toBe(0)
  })

  test("the show-hidden switch tells its listeners", () => {
    let heard = 0
    const stop = subscribeShowHidden(() => heard++)
    setShowHiddenKeys(true)
    expect(showHiddenKeys()).toBe(true)
    setShowHiddenKeys(false)
    expect(showHiddenKeys()).toBe(false)
    stop()
    setShowHiddenKeys(true)
    setShowHiddenKeys(false)
    expect(heard).toBe(2)
  })

  test("the command box leaves hidden keys out unless they are shown", () => {
    const cache = new QueryCache({ fetch: async () => list })
    cache.set("/v1/keys", list)
    const labels = (withHidden: boolean) =>
      keyCommands(cache, withHidden)
        .filter((i) => i.group === "Keys")
        .map((i) => i.label)
    expect(labels(false)).toEqual(["laptop", "id_rsa"])
    expect(labels(true)).toEqual(["laptop", "deploy", "org_managed.pub", "id_rsa"])
    const deploy = keyCommands(cache, true).find((i) => i.label === "deploy")
    expect(deploy?.href).toBe("/keys/bbbbbbbbbbbb")
    expect(deploy?.hint).toContain("hidden")
    // And the Keys screen's actions, which open its dialogs.
    expect(keyCommands(cache, false).filter((i) => i.group === "Actions").map((i) => i.href)).toEqual(["/keys?new=generate", "/keys?new=import"])
  })
})

describe("hosts that use a key", () => {
  const hosts = [
    { name: "web", identity_files: ["/Users/you/.ssh/ferrybox/pubkeys/aaaaaaaaaaaa.pub"] },
    { name: "dev-box", identity_files: ["/Users/you/.ssh/ferrybox-dev/pubkeys/aaaaaaaaaaaa.pub"] },
    { name: "old", identity_files: ["/Users/you/.ssh/id_rsa"] },
    { name: "tilde", identity_files: ["~/.ssh/id_rsa"] },
    { name: "shadowed", shadowed: true, identity_files: ["/Users/you/.ssh/ferrybox/pubkeys/aaaaaaaaaaaa.pub"] },
    { name: "none" },
  ]

  test("by ferrybox's IdentityFile, in any namespace", () => {
    expect(keyIDOf(hosts[1])).toBe("aaaaaaaaaaaa")
    expect(hostsUsing({ kind: "key", key: list.keys[0] }, hosts).map((h) => h.name)).toEqual(["web", "dev-box"])
  })

  test("by the file, for a key in ~/.ssh", () => {
    const f = findAnyKey(list, "cccccccccccc")!
    expect(hostsUsing(f, hosts).map((h) => h.name)).toEqual(["old", "tilde"])
  })
})

describe("the key page route", () => {
  test("/keys/:id is a detail page under Keys", () => {
    const r = routeFor(keyPath("aaaaaaaaaaaa"))
    expect(r?.page.path).toBe("/keys")
    expect(r?.detail?.pattern).toBe("/keys/:id")
    expect(r?.params).toEqual({ id: "aaaaaaaaaaaa" })
  })
})
