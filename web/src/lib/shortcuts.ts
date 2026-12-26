// Every keyboard shortcut of the dashboard, in one table. What listens for a
// key asks pressed(), and the list (components/shortcuts.tsx) shows the same
// table, so that the list cannot say what is not so. Without the page
// (bun test drives this), but for whereIs and pageSearch, which read it.

import * as React from "react"

import { isMac } from "@/lib/platform"

// A Press is one key with what is held. mod is Command on a Mac and Ctrl
// elsewhere; ctrl is Ctrl everywhere.
export type Press = {
  key: string // KeyboardEvent.key, a letter in lower case
  mod?: true
  ctrl?: true
  // code finds a key that has another sign on other keyboards.
  code?: string
  // only leaves it out on the other system.
  only?: "mac" | "other"
  // quiet: it works too, but the list has enough without it.
  quiet?: true
}

export const groups = ["General", "Go to", "Terminal", "Lists and tabs"] as const

// place is where a shortcut works. "page" is the page itself, "anywhere" also
// a text field; the others have the focus.
export type Place = "page" | "anywhere" | "a terminal's tab" | "the terminals' top edge" | "the command box" | "a tab group" | "a chart" | "a row of backups" | "the guide"

export type Shortcut = {
  id: string
  group: (typeof groups)[number]
  does: string
  place: Place
  // where is said in the list when it is not plain.
  where?: string
  // Any one of these.
  keys: readonly Press[]
  // to is the page it goes to: G first, then one of keys.
  to?: string
}

const goTo = (key: string, to: string, does: string): Shortcut => ({ id: `go:${to}`, group: "Go to", does, place: "page", keys: [{ key }], to })

const ends = [{ key: "Home" }, { key: "End" }] as const satisfies readonly Press[]

export const goKey: Press = { key: "g" }

const named = [
  { id: "help", group: "General", does: "Show the keyboard shortcuts", place: "page", keys: [{ key: "?" }] },
  { id: "command", group: "General", does: "Find a page, a host or a key, or start an action", place: "anywhere", where: isMac ? undefined : "Not in a terminal", keys: [{ key: "k", mod: true }] },
  { id: "search", group: "General", does: "Search the list on this page, or everything", place: "page", keys: [{ key: "/" }] },
  { id: "refresh", group: "General", does: "Read this page again", place: "page", keys: [{ key: "r" }] },
  { id: "sidebar", group: "General", does: "Show or hide the side panel", place: "anywhere", where: "Not in a terminal", keys: [{ key: "b", mod: true }] },
  { id: "theme", group: "General", does: "Switch between light and dark", place: "page", keys: [{ key: "d" }] },
  { id: "guide.close", group: "General", does: "Close the guide", place: "the guide", where: "As in every dialog and menu", keys: [{ key: "Escape" }] },

  { id: "terminals", group: "Terminal", does: "Show or hide the terminals", place: "anywhere", keys: [{ key: "`", code: "Backquote", ctrl: true }] },
  { id: "terminal.tab", group: "Terminal", does: "Go to another terminal", place: "a terminal's tab", where: "On a terminal's tab", keys: [{ key: "ArrowLeft" }, { key: "ArrowRight" }, ...ends] },
  {
    id: "terminal.close",
    group: "Terminal",
    does: "Close a terminal",
    place: "a terminal's tab",
    where: "On its tab",
    keys: [
      { key: "Backspace", only: "mac" },
      { key: "Delete", only: "mac", quiet: true },
      { key: "Delete", only: "other" },
      { key: "Backspace", only: "other", quiet: true },
    ],
  },
  {
    id: "terminal.height",
    group: "Terminal",
    does: "Make the terminals higher or lower",
    place: "the terminals' top edge",
    where: "On their top edge",
    keys: [{ key: "ArrowUp" }, { key: "ArrowDown" }, { key: "PageUp", quiet: true }, { key: "PageDown", quiet: true }],
  },

  {
    id: "command.move",
    group: "Lists and tabs",
    does: "Move through what was found",
    place: "the command box",
    where: "In the command box",
    keys: [{ key: "ArrowUp" }, { key: "ArrowDown" }, { key: "p", ctrl: true, quiet: true }, { key: "n", ctrl: true, quiet: true }, { key: "Home", ctrl: true, quiet: true }, { key: "End", ctrl: true, quiet: true }],
  },
  { id: "command.open", group: "Lists and tabs", does: "Open what is marked", place: "the command box", where: "In the command box", keys: [{ key: "Enter" }] },
  { id: "tabs", group: "Lists and tabs", does: "Move between tabs", place: "a tab group", where: "In a group of tabs, as in Settings", keys: [{ key: "ArrowLeft" }, { key: "ArrowRight" }, ...ends] },
  { id: "chart", group: "Lists and tabs", does: "Read a chart point by point", place: "a chart", where: "On the chart", keys: [{ key: "ArrowLeft" }, { key: "ArrowRight" }, ...ends] },
  {
    id: "backups",
    group: "Lists and tabs",
    does: "Pick an older or a newer backup",
    place: "a row of backups",
    where: "On the bars of a job's backups",
    keys: [{ key: "ArrowLeft" }, { key: "ArrowRight" }, { key: "ArrowDown", quiet: true }, { key: "ArrowUp", quiet: true }, ...ends],
  },
] as const satisfies readonly Shortcut[]

const pages = [
  // Hosts has the H; Home is the overview.
  goTo("o", "/", "Home, the overview"),
  goTo("h", "/ssh/hosts", "Hosts"),
  goTo("t", "/tunnels", "Tunnels"),
  goTo("k", "/keys", "Keys"),
  goTo("c", "/docker/containers", "Containers"),
  goTo("b", "/sync/apps", "Backups, by app"),
  goTo("d", "/aws/databases", "Databases"),
  goTo("a", "/activity", "Activity"),
  goTo("s", "/settings", "Settings"),
]

export const shortcuts: readonly Shortcut[] = [...named, ...pages]

type Named = (typeof named)[number]["id"]
const byId = new Map<string, Shortcut>(shortcuts.map((s) => [s.id, s]))

// ---- is it this key?

export type KeyPress = Pick<KeyboardEvent, "key" | "code" | "ctrlKey" | "metaKey" | "altKey" | "shiftKey">

const isLetter = (s: string) => /^[a-z]$/i.test(s)

// keyOf is the key as the table writes it. A keyboard for Greek or Russian
// has no Latin letters: there the key's place says which one is meant.
function keyOf(e: KeyPress): string {
  if (isLetter(e.key)) return e.key.toLowerCase()
  const at = /^Key([A-Z])$/.exec(e.code)
  return at && [...e.key].length === 1 && /\p{L}/u.test(e.key) && !/\p{Script=Latin}/u.test(e.key) ? at[1].toLowerCase() : e.key
}

// here are the presses of this system.
const here = (keys: readonly Press[], mac: boolean) => keys.filter((p) => !p.only || (p.only === "mac") === mac)

function hits(p: Press, e: KeyPress, mac: boolean) {
  const meta = !!p.mod && mac
  const ctrl = !!p.ctrl || (!!p.mod && !mac)
  if (e.metaKey !== meta || e.ctrlKey !== ctrl || e.altKey) return false
  // Where ? and / are depends on the keyboard, and so whether Shift is held.
  const sign = p.key.length === 1 && !isLetter(p.key) && !meta && !ctrl
  if (e.shiftKey && !sign) return false
  return keyOf(e) === p.key || (!!p.code && e.code === p.code)
}

// pressed: is this event that shortcut?
export function pressed(id: Named, e: KeyPress, mac = isMac): boolean {
  return here(byId.get(id)!.keys, mac).some((p) => hits(p, e, mac))
}

// ---- one plain key

// isSingle: a shortcut that starts with one plain character. They can be
// switched off (WCAG 2.1.4): who speaks to the computer, or hits a key by
// mistake, would set them off.
export const isSingle = (s: Shortcut) => !!s.to || s.keys.some((p) => p.key.length === 1 && !p.mod && !p.ctrl)

// Where says what else could want the key.
export type Where = { typing: boolean; terminal: boolean; covered: boolean }

type Doc = Pick<Document, "querySelector">

// A closed select takes letters too, to pick by name.
const fields = "input, textarea, select, [contenteditable]:not([contenteditable='false']), [role=textbox], [role=searchbox], [role=combobox], [role=spinbutton]"
const covers = ["dialog", "alertdialog", "menu", "listbox"].map((r) => `[role=${r}]:not([data-state=closed])`).join(", ")

export function whereIs(target: EventTarget | null, doc: Doc): Where {
  const el = target as (Partial<HTMLElement> & EventTarget) | null
  return {
    typing: !!el?.isContentEditable || !!el?.closest?.(fields),
    terminal: !!el?.closest?.("[data-terminal-dock]"),
    covered: !!doc.querySelector(covers),
  }
}

type PlainPress = KeyPress & Pick<KeyboardEvent, "repeat" | "isComposing" | "defaultPrevented">

// mayFire: may a plain key be a shortcut now?
export const mayFire = (e: PlainPress, w: Where, on: boolean) =>
  on && !e.defaultPrevented && !e.repeat && !e.isComposing && !e.metaKey && !e.ctrlKey && !e.altKey && !w.typing && !w.terminal && !w.covered

// ---- G, then a letter

// goWait is how long G waits for its letter.
export const goWait = 1500

export type Step =
  | { is: "wait" } // G: a letter comes next
  | { is: "go"; to: string; does: string }
  | { is: "drop" } // it waited, and this was no page's letter
  | { is: "other" } // nothing to do with it

const alone = ["Shift", "Control", "Alt", "Meta", "AltGraph", "CapsLock"]

export class GoTo {
  #until = 0

  // press takes a key: may is mayFire's answer, now the time in ms.
  press(e: PlainPress, now: number, may: boolean): Step {
    // G held a little long, or Shift on its own, changes nothing.
    if (e.repeat || alone.includes(e.key)) return { is: "other" }
    const waited = now < this.#until
    this.#until = 0
    if (!may) return { is: waited ? "drop" : "other" }
    const page = waited && shortcuts.find((s) => s.to && s.keys.some((p) => hits(p, e, isMac)))
    if (page) return { is: "go", to: page.to!, does: page.does }
    if (hits(goKey, e, isMac)) {
      this.#until = now + goWait
      return { is: "wait" }
    }
    // Who asks for help gets it.
    return { is: waited && !pressed("help", e) ? "drop" : "other" }
  }

  // stop forgets the G.
  stop() {
    this.#until = 0
  }
}

// ---- the page's own search

// pageSearch is the search field of the page's list, when it has one that can
// be used now.
export function pageSearch(doc: Pick<Document, "querySelectorAll">): HTMLInputElement | undefined {
  return [...doc.querySelectorAll<HTMLInputElement>('[data-page] input:is([type="search"], [aria-label^="Search"])')].find((i) => !i.disabled && !i.closest("[inert]") && i.offsetParent !== null)
}

// ---- the keys in words

const signs: Record<string, string> = { ArrowUp: "↑", ArrowDown: "↓", ArrowLeft: "←", ArrowRight: "→", Enter: "↵", Escape: "Esc" }
const spoken: Record<string, string> = { ArrowUp: "Up arrow", ArrowDown: "Down arrow", ArrowLeft: "Left arrow", ArrowRight: "Right arrow", "?": "Question mark", "/": "Slash", "`": "Backquote", Backspace: "Delete" }

// caps are the caps of a press, one for each key: ⌘ and K.
export function caps(p: Press, mac = isMac): string[] {
  const held = p.mod ? [mac ? "⌘" : "Ctrl"] : p.ctrl ? [mac ? "⌃" : "Ctrl"] : []
  // A Mac's Delete is what others call Backspace.
  const key = p.key === "Backspace" && mac ? "⌫" : (signs[p.key] ?? (isLetter(p.key) ? p.key.toUpperCase() : p.key))
  return [...held, key]
}

const say = (p: Press, mac: boolean) => [...(p.mod ? [mac ? "Command" : "Control"] : p.ctrl ? ["Control"] : []), p.key === "Backspace" && !mac ? "Backspace" : (spoken[p.key] ?? (isLetter(p.key) ? p.key.toUpperCase() : p.key))].join(" ")

// shown are the presses the list has of a shortcut.
export const shown = (s: Shortcut, mac = isMac) => here(s.keys, mac).filter((p) => !p.quiet)

// inWords reads a shortcut's keys out: "Command K", "G then H".
export const inWords = (s: Shortcut, mac = isMac) => (s.to ? "G then " : "") + shown(s, mac).map((p) => say(p, mac)).join(" or ")

// keysText is a shortcut's first press beside a button's name: "⌘K", "Ctrl+K".
export function keysText(id: Named, mac = isMac): string {
  return caps(shown(byId.get(id)!, mac)[0], mac).join(mac ? "" : "+")
}

// keyCaps are the same, one by one.
export const keyCaps = (id: Named, mac = isMac) => caps(shown(byId.get(id)!, mac)[0], mac)

// findShortcuts are the groups that have what is asked for; each word is in
// what the shortcut does, or its keys.
export function findShortcuts(query = "", mac = isMac): { group: string; items: Shortcut[] }[] {
  const words = query.toLowerCase().split(/\s+/).filter(Boolean)
  const text = (s: Shortcut) => [s.group, s.does, s.where, inWords(s, mac), ...(s.to ? ["G"] : []), ...shown(s, mac).flatMap((p) => caps(p, mac))].join(" ").toLowerCase()
  return groups.map((group) => ({ group, items: shortcuts.filter((s) => s.group === group && words.every((w) => text(s).includes(w))) })).filter((g) => g.items.length > 0)
}

// ---- on or off, and the open list; for this browser

export const singleKeysItem = "ferrybox-single-keys"

const listeners = new Set<() => void>()
const changed = () => listeners.forEach((f) => f())

function subscribe(f: () => void) {
  listeners.add(f)
  // Another tab changed it.
  window.addEventListener("storage", f)
  return () => {
    listeners.delete(f)
    window.removeEventListener("storage", f)
  }
}

// Where storage is blocked, the switch holds until the page is loaded again.
let unsaved: boolean | undefined

// singleKeysOn: on unless switched off.
export function singleKeysOn(store?: Pick<Storage, "getItem">): boolean {
  try {
    return unsaved ?? (store ?? localStorage).getItem(singleKeysItem) !== "off"
  } catch {
    return unsaved ?? true
  }
}

export function setSingleKeys(on: boolean, store?: Pick<Storage, "setItem">) {
  try {
    ;(store ?? localStorage).setItem(singleKeysItem, on ? "on" : "off")
    unsaved = undefined
  } catch {
    unsaved = on
  }
  changed()
}

export const useSingleKeys = (): [boolean, (on: boolean) => void] => [React.useSyncExternalStore(subscribe, () => singleKeysOn()), setSingleKeys]

// from is what gets the focus back when the list closes.
let list: { from: Element | null } | undefined
const setList = (l: typeof list) => {
  list = l
  changed()
}

export const openShortcuts = (from: Element | null) => setList({ from })
export const closeShortcuts = () => setList(undefined)
export const useShortcutsList = () => React.useSyncExternalStore(subscribe, () => list)
