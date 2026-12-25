// Commands to copy start with the program that reaches this daemon.

import { describe, expect, test } from "bun:test"

import { rankCommands } from "@/lib/commands"
import { tokenCommand } from "@/lib/db-connect"
import { draftCommand, emptyDraft, switchOnRefusal } from "@/lib/forwards"
import { allPages, pageKeywords } from "@/lib/nav"
import { program, programLine, shellWord } from "@/lib/program"
import { pullCommands } from "@/lib/pulls"
import { QueryCache, queryCache } from "@/lib/query"

const dev = "FERRYBOX_WORKSPACE='/x y/z' ~/bin/ferrybox"

// The page's own cache, which the other tests share.
function asDev(f: () => void) {
  queryCache.set("/v1/status", { program: dev })
  try {
    f()
  } finally {
    queryCache.clear()
  }
}

test("a word is quoted unless it is plain", () => {
  expect(["shop", "/srv/a-b_c.d", "a=/x", "PG@1:2"].map(shellWord)).toEqual(["shop", "/srv/a-b_c.d", "a=/x", "PG@1:2"])
  expect(shellWord("")).toBe("''")
  expect(shellWord("~/x")).toBe("'~/x'")
  expect(shellWord("=ls")).toBe("'=ls'") // zsh expands it
  expect(shellWord("it's $(x) `y`")).toBe("'it'\\''s $(x) `y`'")
  expect(shellWord("a\nb")).toBe("'a\nb'")
})

test("the program is the status's, and ferrybox without one", () => {
  const cache = new QueryCache()
  expect(program(cache)).toBe("ferrybox")
  // An older daemon: its namespace is no program's name.
  cache.set("/v1/status", { namespace: "ferrybox-dev" })
  expect(program(cache)).toBe("ferrybox")
  cache.set("/v1/status", { namespace: "ferrybox-dev", program: dev })
  expect(programLine("keys ls", cache)).toBe(`${dev} keys ls`)
})

describe("with a development build's program", () => {
  test("commands start with it as it is, and quote only what follows", () =>
    asDev(() => {
      expect(pullCommands.addConnection("vps", "web 1")).toBe(`${dev} sync connections add vps 'web 1'`)
      expect(pullCommands.prompts()).toBe(`${dev} prompts`)
      expect(tokenCommand("my profile", "orders")).toBe(`${dev} aws db token -copy 'my profile' orders`)
      expect(draftCommand({ ...emptyDraft("web"), bindAddr: "*", bindPort: "80", targetPort: "80" })).toBe(`${dev} forwards add web -L '*:80:localhost:80' -public`)
      expect(switchOnRefusal({ id: 3, kind: "R", bindAddr: "", public: false })).toContain(`${dev} forwards on 3.`)
    }))

  test("a page is found by its command, as in the docs and as it is run", () =>
    asDev(() => {
      const items = allPages.map((p) => ({ id: p.path, group: "Pages", label: p.title, keywords: pageKeywords(p) }))
      expect(rankCommands(items, "ferrybox keys ls")[0].items[0].id).toBe("/keys")
      expect(rankCommands(items, "~/bin/ferrybox keys ls")[0].items[0].id).toBe("/keys")
    }))
})
