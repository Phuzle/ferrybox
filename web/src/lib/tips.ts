// Tips on the pages, on or off for this browser. Settings > General has the
// switch; the pages' tips read it with useTips. A page whose own tips were put
// away has a key "ferrybox-tips-hidden:<page>".

import * as React from "react"

export const tipsKey = "ferrybox-tips"
export const hiddenTipsPrefix = "ferrybox-tips-hidden:"

const listeners = new Set<() => void>()

function subscribe(changed: () => void) {
  listeners.add(changed)
  // Another tab changed it.
  window.addEventListener("storage", changed)
  return () => {
    listeners.delete(changed)
    window.removeEventListener("storage", changed)
  }
}

const say = () => listeners.forEach((f) => f())

// tipsOn: on unless switched off.
export const tipsOn = (store: Storage = localStorage) => store.getItem(tipsKey) !== "off"

export function setTips(on: boolean, store: Storage = localStorage) {
  store.setItem(tipsKey, on ? "on" : "off")
  say()
}

function hiddenKeys(store: Storage): string[] {
  return Array.from({ length: store.length }, (_, i) => store.key(i) ?? "").filter((k) => k.startsWith(hiddenTipsPrefix))
}

// hiddenTips is how many pages have their tips put away.
export const hiddenTips = (store: Storage = localStorage) => hiddenKeys(store).length

export function showHiddenTips(store: Storage = localStorage) {
  for (const k of hiddenKeys(store)) store.removeItem(k)
  say()
}

export function useTips(): [boolean, (on: boolean) => void] {
  return [React.useSyncExternalStore(subscribe, () => tipsOn()), setTips]
}

export const useHiddenTips = (): number => React.useSyncExternalStore(subscribe, () => hiddenTips())
