import { describe, expect, test } from "bun:test"

import { codeName, codeReady, codeRef, noCode } from "../src/pages/apps/code-source"
import { terminals } from "../src/lib/terminals"
import { codeApi, readReturn } from "../src/pages/apps/code-api"
import { sourceText } from "../src/pages/apps/bits"

describe("code as an app's source", () => {
  test("only the picked way's words are sent", () => {
    const d = { ...noCode, repo: "example/shop", folder: "/code/shop", url: "git@git.example.test:a/b.git", branch: " main " }
    expect(codeRef({ ...d, via: "gh" })).toEqual({ kind: "code", via: "gh", repo: "example/shop", branch: "main" })
    expect(codeRef({ ...d, via: "folder" })).toEqual({ kind: "code", via: "folder", folder: "/code/shop", branch: "main" })
    expect(codeRef({ ...d, via: "git", branch: "" })).toEqual({ kind: "code", via: "git", url: "git@git.example.test:a/b.git", branch: undefined })
  })
  test("ready with a place", () => {
    expect(codeReady(noCode)).toBe(false)
    expect(codeReady({ ...noCode, via: "gh", folder: "/code/shop" })).toBe(false)
    expect(codeReady({ ...noCode, via: "folder", folder: "/code/shop" })).toBe(true)
  })
  test("the app is called by the repo", () => {
    expect(codeName({ ...noCode, via: "gh", repo: "example/shop" })).toBe("shop")
    expect(codeName({ ...noCode, via: "folder", folder: "/code/wiki/" })).toBe("wiki")
    expect(codeName({ ...noCode, via: "git", url: "git@git.example.test:shop.git" })).toBe("shop")
    expect(codeName(noCode)).toBe("app")
  })
  test("the source in words", () => {
    expect(sourceText({ kind: "code", via: "gh", repo: "example/shop", branch: "main" })).toBe("example/shop, branch main")
    expect(sourceText({ kind: "code", via: "folder", folder: "/code/shop" })).toBe("/code/shop")
  })
})

describe("the way back from GitHub", () => {
  const kept = JSON.stringify({ state: "s1", key: "k1" })
  test("goes with the word of the tab that began", () => {
    expect(readReturn("?code=c1&state=s1", kept)).toEqual({ code: "c1", state: "s1", key: "k1" })
  })
  test("another tab, or another state, has no word", () => {
    expect(readReturn("?code=c1&state=s1", null)?.key).toBe("")
    expect(readReturn("?code=c1&state=s2", kept)?.key).toBe("")
    expect(readReturn("?code=c1&state=s1", "{")?.key).toBe("")
  })
  test("no way back", () => {
    expect(readReturn("", kept)).toBeUndefined()
    expect(readReturn("?installation_id=5&setup_action=install", kept)).toBeUndefined()
    expect(readReturn("?code=c1", kept)).toBeUndefined()
  })
})

// Without the page's key the daemon asks for the password again and again.
test("what needs an unlocked page carries the page's key", async () => {
  const real = globalThis.fetch
  const seen: [string, string | null][] = []
  globalThis.fetch = ((path: string, init?: RequestInit) => {
    if (path.endsWith("/unlock")) return Promise.resolve(Response.json({ unlocked_until: "2027-01-01T00:00:00Z", key: "page-key" }))
    if (path.startsWith("/v1/apps")) seen.push([`${init?.method} ${path}`, new Headers(init?.headers).get("Ferrybox-Terminal-Key")])
    return Promise.resolve(Response.json({}))
  }) as typeof fetch
  try {
    await terminals.unlock("made up")
    await codeApi.addLogin({ registry: "registry.example.test", username: "deploy", token: "made up" })
    await codeApi.setSource("shop", { kind: "code", via: "gh", repo: "example/shop" })
    await codeApi.updates("shop", "production")
    await codeApi.updatesDeploy("shop", "production", "tok-1")
    await codeApi.githubBegin()
    await codeApi.githubBack({ code: "c1", state: "s1", key: "k1" })
    expect(seen.length).toBe(6)
    for (const [call, key] of seen) expect([call, key]).toEqual([call, "page-key"])
  } finally {
    globalThis.fetch = real
  }
})
