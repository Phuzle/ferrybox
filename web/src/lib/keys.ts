// The Keys screens' shared parts without React (bun test drives them): the
// cache keys, paths, finding a key by its address, which keys are hidden,
// which hosts log in with a key, and the command box's keys.
//
// Hiding (T-67) is display only: a hidden key still signs in the agent and
// stays on its hosts. The Keys list leaves hidden keys out unless "Show
// hidden" is on; that switch is a preference of this browser, kept in
// localStorage, because the command box follows it too, on every page.

import { KeyRoundIcon, PlusIcon, UploadIcon } from "lucide-react"

import { runAction, type ActionResult } from "@/lib/actions"
import { registerCommandProvider, type CommandItem } from "@/lib/commands"
import { keysApi, type FoundKey, type HiddenKey, type KeyDetail, type KeyList, type KeyType } from "@/lib/keys-api"
import { buildPath, withSearch } from "@/lib/paths"
import type { QueryCache } from "@/lib/query"

export const keysKeys = {
  list: "/v1/keys",
  jobs: "/v1/key-jobs",
}

// keyPath is a key's own page. A key file in ~/.ssh that is not imported
// has one too, by the same kind of ID (from its public key).
export const keyPath = (id: string) => buildPath("/keys/:id", { id })

// The Hosts list filtered to the hosts that log in with a key; one host's
// own page is hostPath (lib/hosts).
export const hostsWithKeyPath = (id: string) => withSearch("/ssh/hosts", { key: id })
export { hostPath } from "@/lib/hosts"

export const typeLabel: Record<KeyType, string> = {
  ed25519: "Ed25519",
  rsa: "RSA",
  ecdsa: "ECDSA",
  "ed25519-sk": "Ed25519-SK",
  "ecdsa-sk": "ECDSA-SK",
}

export function typeText(t: KeyType, bits: number) {
  return t === "rsa" || t === "ecdsa" ? `${typeLabel[t]} ${bits}` : (typeLabel[t] ?? t)
}

export function baseName(path: string) {
  return path.split("/").pop() ?? path
}

// AnyKey is what a key's page shows: a ferrybox key, or a key file in
// ~/.ssh that ferrybox has not imported.
export type AnyKey = { kind: "key"; key: KeyDetail } | { kind: "found"; found: FoundKey }

// findAnyKey finds the key a page address names: by ID first, then by name
// or fingerprint (links people write by hand).
export function findAnyKey(list: KeyList | undefined, id: string): AnyKey | undefined {
  if (!list) return undefined
  const fp = id.startsWith("SHA256:") ? id : `SHA256:${id}`
  const key =
    list.keys.find((k) => k.id === id) ?? list.keys.find((k) => k.name === id) ?? list.keys.find((k) => k.fingerprint === fp)
  if (key) return { kind: "key", key }
  const outside = (list.ssh_dir ?? []).filter((f) => !f.imported)
  const found = outside.find((f) => f.ID === id) ?? outside.find((f) => f.Fingerprint === fp)
  return found ? { kind: "found", found } : undefined
}

// hiddenCount is how many listed keys (ferrybox's and those in ~/.ssh) are
// hidden.
export function hiddenCount(list: KeyList | undefined): number {
  if (!list) return 0
  return list.keys.filter((k) => k.hidden).length + (list.ssh_dir ?? []).filter((f) => !f.imported && f.hidden).length
}

// hideKey hides or shows again a key (with a toast), by ID for a ferrybox
// key and by fingerprint for a file in ~/.ssh.
export function hideKey(k: AnyKey, hide: boolean): Promise<ActionResult<HiddenKey>> {
  const ref = k.kind === "key" ? k.key.id : k.found.Fingerprint
  const name = k.kind === "key" ? k.key.name : baseName(k.found.Path)
  return runAction(() => (hide ? keysApi.hide(ref) : keysApi.unhide(ref)), {
    success: hide
      ? { title: `Hid ${name}`, description: "It still works: the agent signs with it and hosts keep using it. “Show hidden” lists it.", undo: { undo: () => void hideKey(k, false) } }
      : `Showing ${name} again`,
    error: hide ? `Could not hide ${name}` : `Could not show ${name} again`,
    invalidate: keysKeys.list,
  })
}

// ---- the "Show hidden" preference

const showHiddenItem = "ferrybox.keys.show-hidden"
const listeners = new Set<() => void>()

function readShowHidden(): boolean {
  try {
    return globalThis.localStorage?.getItem(showHiddenItem) === "1"
  } catch {
    return false
  }
}

let showHidden = readShowHidden()

export function showHiddenKeys(): boolean {
  return showHidden
}

export function setShowHiddenKeys(on: boolean) {
  showHidden = on
  try {
    if (on) globalThis.localStorage?.setItem(showHiddenItem, "1")
    else globalThis.localStorage?.removeItem(showHiddenItem)
  } catch {
    // storage off (private mode): it lasts until the tab closes
  }
  for (const l of [...listeners]) l()
}

export function subscribeShowHidden(cb: () => void): () => void {
  listeners.add(cb)
  return () => listeners.delete(cb)
}

// ---- hosts and keys

type HostLike = { name: string; identity_files?: string[]; shadowed?: boolean }
type KeyLike = { id: string; location: string; path?: string }

// keyIDOf is the ID of the ferrybox key a host logs in with: its
// IdentityFile is the key's public half, ~/.ssh/ferrybox/pubkeys/<id>.pub
// (T-47). It needs no key list.
export function keyIDOf(h: { identity_files?: string[] }): string | undefined {
  for (const f of h.identity_files ?? []) {
    const m = /\/ferrybox(?:-[a-z0-9]+)?\/pubkeys\/([0-9a-f]+)\.pub$/.exec(f)
    if (m) return m[1]
  }
  return undefined
}

// keyOf finds that key in keys. A security key is named by its handle file
// instead (written with % doubled).
export function keyOf<K extends KeyLike>(h: { identity_files?: string[] }, keys: K[]): K | undefined {
  const id = keyIDOf(h)
  const byID = id ? keys.find((k) => k.id === id) : undefined
  if (byID) return byID
  const files = h.identity_files ?? []
  return keys.find(
    (k) => k.location === "security-key" && !!k.path && (files.includes(k.path) || files.includes(k.path.replaceAll("%", "%%")))
  )
}

// hostsUsing are the hosts (not shadowed) that log in with key k: by
// ferrybox's IdentityFile for a ferrybox key, by the file itself for a key
// in ~/.ssh.
export function hostsUsing<H extends HostLike>(k: AnyKey, hosts: H[]): H[] {
  const live = hosts.filter((h) => !h.shadowed)
  if (k.kind === "key") return live.filter((h) => keyOf(h, [k.key])?.id === k.key.id)
  const files = [k.found.Path, k.found.PubPath].filter(Boolean)
  return live.filter((h) => (h.identity_files ?? []).some((f) => files.includes(f) || files.includes(f.replace(/^~/, homeOf(k.found.Path)))))
}

// homeOf guesses the home folder from a path in ~/.ssh, to match a
// host's IdentityFile written as ~/.ssh/...
function homeOf(path: string) {
  const i = path.indexOf("/.ssh/")
  return i > 0 ? path.slice(0, i) : ""
}

// ---- the command box

// keyCommands are the keys the command box finds (hidden ones only with
// "Show hidden" on) and the Keys screen's actions.
export function keyCommands(cache: QueryCache, withHidden: boolean): CommandItem[] {
  const items: CommandItem[] = [
    { id: "act:new-key", group: "Actions", label: "Generate a key", icon: PlusIcon, keywords: ["new key", "ssh-keygen"], href: "/keys?new=generate" },
    { id: "act:import-key", group: "Actions", label: "Import a key", icon: UploadIcon, keywords: ["add key"], href: "/keys?new=import" },
  ]
  for (const { data } of cache.data<KeyList>(keysKeys.list)) {
    for (const k of data.keys) {
      if (k.hidden && !withHidden) continue
      items.push({
        id: `key:${k.id}`,
        group: "Keys",
        label: k.name,
        hint: `${typeText(k.type, k.bits)}${k.hidden ? " · hidden" : ""}`,
        keywords: [k.fingerprint, k.comment].filter(Boolean),
        icon: KeyRoundIcon,
        href: keyPath(k.id),
      })
    }
    for (const f of data.ssh_dir ?? []) {
      if (f.imported || (f.hidden && !withHidden)) continue
      items.push({
        id: `key-file:${f.ID}`,
        group: "Keys",
        label: baseName(f.Path),
        hint: `~/.ssh${f.hidden ? " · hidden" : ""}`,
        keywords: [f.Fingerprint, f.Comment].filter(Boolean),
        icon: KeyRoundIcon,
        href: keyPath(f.ID),
      })
    }
  }
  return items
}

registerCommandProvider("keys", (cache) => keyCommands(cache, showHiddenKeys()))
