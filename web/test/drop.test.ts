// The Drop section's pure parts: the names files are sent under, the
// checks, and the request's body.

import { describe, expect, test } from "bun:test"

import { kindInfo } from "@/lib/activity"
import { addDropFiles, cleanDropName, dropForm, dropsOf, filesProblem, folderProblem, sizeText } from "@/lib/drop"

const file = (name: string, data = "x") => new File([data], name)
const bytes = (s: string) => new TextEncoder().encode(s).length

describe("cleanDropName", () => {
  test("keeps what the daemon takes", () => {
    for (const ok of ["report: final (2).pdf", ".env", "it's $HOME `x`;*.txt", "übung 東京.txt", "a..b"]) expect(cleanDropName(ok)).toBe(ok)
  })
  test("replaces what it refuses", () => {
    expect(cleanDropName("../../etc/passwd")).toBe(".._.._etc_passwd")
    expect(cleanDropName("a\\b")).toBe("a_b")
    expect(cleanDropName("-rf")).toBe("_rf")
    expect(cleanDropName("a\nb\u001b\u202e\u2028.txt")).toBe("a_b___.txt")
    expect(cleanDropName("..")).toBe("_")
    expect(cleanDropName("")).toBe("_")
  })
  test("cuts a long name before its extension, between characters", () => {
    const s = cleanDropName("東".repeat(100) + ".tar")
    expect(bytes(s) <= 255).toBe(true)
    expect(/^東+\.tar$/.test(s)).toBe(true)
  })
})

describe("addDropFiles", () => {
  test("gives each file its own name", () => {
    const got = addDropFiles(addDropFiles([], [file("a.txt")]), [file("a.txt"), file("a.txt"), file("b"), file("b")])
    expect(got.map((f) => f.name)).toEqual(["a.txt", "a-2.txt", "a-3.txt", "b", "b-2"])
  })
  test("also when the names are as long as they may be", () => {
    const got = addDropFiles([], [file("x".repeat(255)), file("x".repeat(255))])
    expect(new Set(got.map((f) => f.name)).size).toBe(2)
    expect(got.every((f) => bytes(f.name) <= 255)).toBe(true)
  })
})

test("folderProblem agrees with the daemon", () => {
  for (const ok of ["~", "~/uploads", "/srv/drop", "a/b"]) expect(folderProblem(ok)).toBeUndefined()
  for (const bad of ["", "~user/x", "a b", "$HOME/x", "~/../etc", "/srv/..", "-rf", "x:y"]) expect(folderProblem(bad)).toBeDefined()
})

test("filesProblem and sizeText", () => {
  const two = addDropFiles([], [file("a", "12345"), file("b", "12345")])
  expect(filesProblem(two, { max_bytes: 10, max_files: 2 })).toBeUndefined()
  expect(filesProblem(two, { max_bytes: 9, max_files: 2 })).toContain("at most 9 bytes")
  expect(filesProblem(two, { max_bytes: 10, max_files: 1 })).toContain("at most 1 file;")
  expect(sizeText(1)).toBe("1 byte")
  expect([sizeText(1023), sizeText(1536), sizeText(2 * 1024 ** 3)]).toEqual(["1023 bytes", "1.5 KB", "2 GB"])
})

test("dropForm has the drop field first, then the files in order, without their names", async () => {
  const form = dropForm(addDropFiles([], [file("-a", "1"), file("b", "22")]), "~/in", true)
  expect([...form.keys()]).toEqual(["drop", "file", "file"])
  expect(JSON.parse(form.get("drop") as string)).toEqual({ folder: "~/in", save: true, files: [{ name: "_a", size: 1 }, { name: "b", size: 2 }] })
  const files = form.getAll("file") as unknown as File[]
  expect(await Promise.all(files.map((f) => f.text()))).toEqual(["1", "22"])
  expect(files[0].name).toBe("file")
})

test("dropsOf and the activity kind", () => {
  const item = { id: "drop:1", kind: "drop", ref: "web", title: "", state: "running" as const, started: "", updated: "", actions: [] }
  expect(dropsOf([item, { ...item, ref: "db" }, { ...item, kind: "host-check" }], "web")).toEqual([item])
  expect(dropsOf(undefined, "web")).toEqual([])
  expect(kindInfo("drop").label).toBe("File drop")
})
