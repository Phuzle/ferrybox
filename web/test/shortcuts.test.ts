// The keyboard shortcuts' table, when a plain key may be one, and G with the
// letter after it (lib/shortcuts).

import { describe, expect, test } from "bun:test"
import { readdirSync, readFileSync } from "node:fs"
import { join } from "node:path"

import { pageFor } from "@/lib/nav"
import {
  caps,
  findShortcuts,
  goKey,
  GoTo,
  goWait,
  groups,
  inWords,
  isSingle,
  keysText,
  mayFire,
  pressed,
  setSingleKeys,
  shortcuts,
  shown,
  singleKeysOn,
  whereIs,
  type Press,
  type Shortcut,
} from "@/lib/shortcuts"

const key = (k: string, over: Partial<KeyboardEvent> = {}) => ({ key: k, code: "", ctrlKey: false, metaKey: false, altKey: false, shiftKey: false, repeat: false, isComposing: false, defaultPrevented: false, ...over })
const nowhere = { typing: false, terminal: false, covered: false }

describe("the table", () => {
  const systems = [true, false]

  // Written out as what is pressed: "ctrl+k".
  const written = (p: Press, mac: boolean) => [p.mod && (mac ? "meta" : "ctrl"), p.ctrl && "ctrl", p.key].filter(Boolean).join("+")
  const all = (s: Shortcut, mac: boolean) => s.keys.filter((p) => !p.only || (p.only === "mac") === mac).map((p) => (s.to ? "g " : "") + written(p, mac))

  test("no two clash in the same place", () => {
    const general = (s: Shortcut) => s.place === "page" || s.place === "anywhere"
    for (const mac of systems) {
      for (const s of shortcuts) {
        const near = shortcuts.filter((o) => o !== s && (o.place === s.place || o.place === "anywhere" || s.place === "anywhere" || (general(o) && general(s))))
        const taken = new Set(near.flatMap((o) => all(o, mac)))
        expect(all(s, mac).filter((k) => taken.has(k))).toEqual([])
      }
      // G waits for a letter, so it is nothing by itself.
      expect(shortcuts.filter((s) => general(s) && all(s, mac).includes(goKey.key))).toEqual([])
    }
  })

  test("every one has an id of its own, words, a group and keys to show", () => {
    expect(new Set(shortcuts.map((s) => s.id)).size).toBe(shortcuts.length)
    expect(new Set(shortcuts.map((s) => s.does)).size).toBe(shortcuts.length)
    for (const s of shortcuts) {
      expect(s.does.length).toBeGreaterThan(3)
      expect(groups).toContain(s.group)
      for (const mac of systems) {
        expect(shown(s, mac).length).toBeGreaterThan(0)
        expect(inWords(s, mac)).not.toContain("undefined")
      }
    }
  })

  test("what works in one place only says where", () => {
    expect(shortcuts.filter((s) => s.place !== "page" && s.place !== "anywhere" && !s.where)).toEqual([])
  })

  test("G goes to pages that are there", () => {
    const go = shortcuts.filter((s) => s.to)
    expect(go).toHaveLength(9)
    expect(go.filter((s) => !pageFor(s.to!))).toEqual([])
  })

  test("the keys of this system", () => {
    expect(keysText("command", true)).toBe("⌘K")
    expect(keysText("command", false)).toBe("Ctrl+K")
    expect(keysText("terminals", true)).toBe("⌃`")
    expect(keysText("terminals", false)).toBe("Ctrl+`")
    const close = shortcuts.find((s) => s.id === "terminal.close")!
    expect(shown(close, true).map((p) => caps(p, true))).toEqual([["⌫"]])
    expect(shown(close, false).map((p) => caps(p, false))).toEqual([["Delete"]])
    expect(inWords(shortcuts.find((s) => s.id === "go:/keys")!)).toBe("G then K")
    expect(inWords(shortcuts.find((s) => s.id === "command")!, true)).toBe("Command K")
  })

  test("is found by its words and its keys", () => {
    const ids = (q: string, mac = true) => findShortcuts(q, mac).flatMap((g) => g.items.map((s) => s.id))
    expect(ids("")).toHaveLength(shortcuts.length)
    expect(ids("dark")).toEqual(["theme"])
    expect(ids("command k")).toContain("command")
    expect(ids("go hosts")).toEqual(["go:/ssh/hosts"])
    expect(ids("nothing at all")).toEqual([])
  })
})

describe("pressed", () => {
  test("Command on a Mac, Ctrl elsewhere, and nothing more", () => {
    expect(pressed("command", key("k", { metaKey: true }), true)).toBeTrue()
    expect(pressed("command", key("k", { ctrlKey: true }), true)).toBeFalse()
    expect(pressed("command", key("k", { ctrlKey: true }), false)).toBeTrue()
    expect(pressed("command", key("K", { ctrlKey: true, shiftKey: true }), false)).toBeFalse()
    // The browser's: the bookmarks bar, and Back.
    expect(pressed("sidebar", key("b", { metaKey: true, shiftKey: true }), true)).toBeFalse()
    expect(pressed("tabs", key("ArrowLeft", { altKey: true }), false)).toBeFalse()
    expect(pressed("tabs", key("ArrowLeft"), false)).toBeTrue()
  })

  test("other keyboards", () => {
    // ? and / by what they write, wherever the key is.
    expect(pressed("help", key("?", { code: "Minus", shiftKey: true }))).toBeTrue()
    expect(pressed("help", key("/", { code: "Slash" }))).toBeFalse()
    expect(pressed("search", key("/", { code: "Digit7", shiftKey: true }))).toBeTrue()
    expect(pressed("search", key("-", { code: "Slash" }))).toBeFalse()
    // Letters by what they write; by their place where there are no Latin ones.
    expect(pressed("theme", key("D"))).toBeTrue()
    expect(pressed("theme", key("D", { shiftKey: true }))).toBeFalse()
    expect(pressed("theme", key("e", { code: "KeyD" }))).toBeFalse()
    expect(pressed("theme", key("в", { code: "KeyD" }))).toBeTrue()
    expect(pressed("theme", key("ß", { code: "KeyD" }))).toBeFalse()
  })
})

describe("a plain key may be a shortcut", () => {
  test("only on the page, on its own, and when it is switched on", () => {
    expect(mayFire(key("d"), nowhere, true)).toBeTrue()
    expect(mayFire(key("d"), nowhere, false)).toBeFalse()
    for (const w of ["typing", "terminal", "covered"]) expect(mayFire(key("d"), { ...nowhere, [w]: true }, true)).toBeFalse()
    for (const o of ["repeat", "isComposing", "defaultPrevented", "metaKey", "ctrlKey", "altKey"]) expect(mayFire(key("d", { [o]: true }), nowhere, true)).toBeFalse()
  })

  test("where the focus is, and what covers the page", () => {
    // A stand-in for an element: the selectors it, or one around it, matches.
    const el = (...own: string[]) => ({ closest: (s: string) => (s.split(", ").some((x) => own.includes(x)) ? {} : null) }) as unknown as EventTarget
    const page = (...open: string[]) => ({ querySelector: (s: string) => (open.some((o) => s.includes(o)) ? {} : null) }) as unknown as Document
    expect(whereIs(el("a"), page())).toEqual(nowhere)
    expect(whereIs(null, page())).toEqual(nowhere)
    for (const f of ["input", "textarea", "select", "[role=combobox]"]) expect(whereIs(el(f), page()).typing).toBeTrue()
    expect(whereIs({ isContentEditable: true } as unknown as EventTarget, page()).typing).toBeTrue()
    expect(whereIs(el("[data-terminal-dock]"), page()).terminal).toBeTrue()
    for (const r of ["dialog", "alertdialog", "menu", "listbox"]) expect(whereIs(el("a"), page(`[role=${r}]`)).covered).toBeTrue()
  })

  test("the switch covers every plain character, and no other", () => {
    const single = shortcuts.filter(isSingle).map((s) => s.id)
    expect(single.filter((id) => !id.startsWith("go:"))).toEqual(["help", "search", "refresh", "theme"])
    expect(single).toHaveLength(13)
  })

  test("the switch is on until switched off", () => {
    const kept = new Map<string, string>()
    const store = { getItem: (k: string) => kept.get(k) ?? null, setItem: (k: string, v: string) => void kept.set(k, v) }
    expect(singleKeysOn(store)).toBeTrue()
    setSingleKeys(false, store)
    expect(singleKeysOn(store)).toBeFalse()
    setSingleKeys(true, store)
    expect(singleKeysOn(store)).toBeTrue()
    // Storage is blocked: it holds for this page.
    const blocked = { setItem: () => { throw new Error("blocked") } }
    setSingleKeys(false, blocked)
    expect(singleKeysOn(store)).toBeFalse()
    setSingleKeys(true, store)
  })
})

describe("G, then a letter", () => {
  test("goes to the page", () => {
    const g = new GoTo()
    expect(g.press(key("g"), 0, true)).toEqual({ is: "wait" })
    expect(g.press(key("h"), goWait - 1, true)).toEqual({ is: "go", to: "/ssh/hosts", does: "Hosts" })
    // Once.
    expect(g.press(key("h"), goWait - 1, true)).toEqual({ is: "other" })
  })

  test("D after G is Databases, not the dark", () => {
    const g = new GoTo()
    g.press(key("g"), 0, true)
    expect(g.press(key("d"), 10, true)).toMatchObject({ is: "go", to: "/aws/databases" })
    expect(g.press(key("d"), 20, true)).toEqual({ is: "other" })
  })

  test("waits a little, and no longer", () => {
    const g = new GoTo()
    g.press(key("g"), 0, true)
    expect(g.press(key("h"), goWait, true)).toEqual({ is: "other" })
    // A second G starts again.
    g.press(key("g"), 2000, true)
    g.press(key("g"), 3000, true)
    expect(g.press(key("t"), 4000, true)).toMatchObject({ is: "go", to: "/tunnels" })
  })

  test("another key ends it and is used up, but ? still helps", () => {
    const g = new GoTo()
    for (const k of ["r", "/", "Escape", "Tab"]) {
      g.press(key("g"), 0, true)
      expect(g.press(key(k), 10, true)).toEqual({ is: "drop" })
      expect(g.press(key("h"), 20, true)).toEqual({ is: "other" })
    }
    g.press(key("g"), 0, true)
    expect(g.press(key("Shift", { shiftKey: true }), 5, true)).toEqual({ is: "other" })
    expect(g.press(key("?", { shiftKey: true }), 10, true)).toEqual({ is: "other" })
  })

  test("a key held down does not end it; one that may not fire does", () => {
    const g = new GoTo()
    g.press(key("g"), 0, true)
    expect(g.press(key("g", { repeat: true }), 500, false)).toEqual({ is: "other" })
    expect(g.press(key("k"), 600, true)).toMatchObject({ is: "go", to: "/keys" })
    g.press(key("g"), 1000, true)
    expect(g.press(key("k"), 1100, false)).toEqual({ is: "drop" })
    expect(g.press(key("k"), 1200, true)).toEqual({ is: "other" })
    expect(g.press(key("g"), 1300, false)).toEqual({ is: "other" })
  })
})

test("/ finds the search field of every page that has one: by its name or type", () => {
  const src = join(import.meta.dirname, "../src/pages")
  const inputs = readdirSync(src, { recursive: true })
    .map(String)
    .filter((f) => f.endsWith(".tsx"))
    .flatMap((f) => [...readFileSync(join(src, f), "utf8").matchAll(/<Input\b[\s\S]*?\/>/g)].map((m) => m[0]))
    .filter((i) => /placeholder="Search/.test(i))
  expect(inputs.length).toBeGreaterThan(5)
  expect(inputs.filter((i) => !/type="search"|aria-label="Search/.test(i))).toEqual([])
})
