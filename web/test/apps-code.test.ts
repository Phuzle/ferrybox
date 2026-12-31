import { describe, expect, test } from "bun:test"

import { codeName, codeReady, codeRef, noCode } from "../src/pages/apps/code-source"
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
