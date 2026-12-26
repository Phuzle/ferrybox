// The command box's items (dashboard convention 6): pages, objects the
// cache knows by name, and actions. Objects come from providers: a
// provider reads the query cache and returns items, so a page registers
// one for what it lists and the box finds it once it has been loaded:
//
//	registerCommandProvider("aws-databases", (cache) =>
//	  cache.data<AWSDatabases>("/v1/aws/databases?").flatMap(({ data }) =>
//	    data.databases.map((d) => ({ id: ..., group: "Databases", label: d.id, href: ... }))))
//
// rankCommands is the matching: every word of the query must be found in
// the label, hint or keywords; whole-label, prefix and word-start matches
// of the label rank first, then substrings, then letters in order.

import type { LucideIcon } from "lucide-react"

import type { QueryCache } from "@/lib/query"

export type CommandItem = {
  // id is unique across the box ("page:/keys", "db:dev/orders").
  id: string
  // group heads the item's section: "Pages", "Actions", "Databases"...
  group: string
  label: string
  // hint is the grey text after the label (an engine, a profile).
  hint?: string
  keywords?: string[]
  icon?: LucideIcon
  // href navigates; run does anything else. One of them.
  href?: string
  // from is what had the focus before the box.
  run?: (from: Element | null) => void
  // takesFocus: what run opens has the focus next (a guide), so the box does
  // not give it back to where it was.
  takesFocus?: boolean
}

export type CommandProvider = (cache: QueryCache) => CommandItem[]

const providers = new Map<string, CommandProvider>()

// registerCommandProvider adds (or, with the same id, replaces) a provider;
// the returned function removes it.
export function registerCommandProvider(id: string, provider: CommandProvider): () => void {
  providers.set(id, provider)
  return () => {
    if (providers.get(id) === provider) providers.delete(id)
  }
}

// providedCommands are every provider's items; a provider that throws is
// left out rather than breaking the box.
export function providedCommands(cache: QueryCache): CommandItem[] {
  const out: CommandItem[] = []
  for (const p of providers.values()) {
    try {
      out.push(...p(cache))
    } catch {
      // a provider's bug must not empty the box
    }
  }
  return out
}

// What is on screen can hold the command box closed: a token shown once
// would be lost by going to another page. holdCommandBox holds it until
// the returned function is called.
const holds = new Set<symbol>()
const holdListeners = new Set<() => void>()
const holdsChanged = () => holdListeners.forEach((f) => f())

export function holdCommandBox(): () => void {
  const hold = Symbol()
  holds.add(hold)
  holdsChanged()
  return () => {
    if (holds.delete(hold)) holdsChanged()
  }
}

export const commandBoxHeld = () => holds.size > 0

export function onCommandBoxHold(f: () => void): () => void {
  holdListeners.add(f)
  return () => void holdListeners.delete(f)
}

// scoreText is how well one query word w matches text s (both lower
// case): 0 for no match.
export function scoreText(w: string, s: string): number {
  if (!w || !s) return 0
  if (s === w) return 100
  if (s.startsWith(w)) return 80
  // A word start: after a space, -, _, /, . or :
  const at = s.indexOf(w)
  if (at > 0) {
    if (/[\s\-_/.:@]/.test(s[at - 1])) return 60
    return 40
  }
  // Letters in order ("pgprod" in "pg-prod-1"), denser is better.
  let i = 0
  let first = -1
  let last = -1
  for (let j = 0; j < s.length && i < w.length; j++) {
    if (s[j] === w[i]) {
      if (first < 0) first = j
      last = j
      i++
    }
  }
  if (i < w.length) return 0
  const spread = last - first + 1
  return 10 + Math.round((10 * w.length) / spread)
}

// scoreItem is the item's score for the query, 0 when a word is missing.
export function scoreItem(item: CommandItem, query: string): number {
  const words = query.toLowerCase().split(/\s+/).filter(Boolean)
  if (words.length === 0) return 1
  const label = item.label.toLowerCase()
  const others = [item.hint ?? "", ...(item.keywords ?? []), item.group].map((s) => s.toLowerCase())
  let total = 0
  for (const w of words) {
    const inLabel = scoreText(w, label)
    // Other fields count only as substrings, at a lower weight.
    const inOthers = Math.max(0, ...others.map((s) => (s.includes(w) ? 20 : 0)))
    const best = Math.max(inLabel, inOthers)
    if (best === 0) return 0
    total += best
  }
  return total
}

export type CommandGroup = { group: string; items: CommandItem[] }

// rankCommands filters and orders items for query, in groups: the groups
// in the order of their best item, the items by score (ties keep their
// order). With no query each group shows up to emptyLimit items.
export function rankCommands(items: CommandItem[], query: string, opts: { limit?: number; emptyLimit?: number } = {}): CommandGroup[] {
  const { limit = 50, emptyLimit = 8 } = opts
  const q = query.trim()
  const scored = items
    .map((item, i) => ({ item, i, score: scoreItem(item, q) }))
    .filter((x) => x.score > 0)
    .sort((a, b) => b.score - a.score || a.i - b.i)
  const groups: CommandGroup[] = []
  const byName = new Map<string, CommandGroup>()
  let n = 0
  for (const { item } of scored) {
    let g = byName.get(item.group)
    if (!g) {
      g = { group: item.group, items: [] }
      byName.set(item.group, g)
      groups.push(g)
    }
    if (!q && g.items.length >= emptyLimit) continue
    if (n >= limit) break
    g.items.push(item)
    n++
  }
  return groups.filter((g) => g.items.length > 0)
}
