// Which rows of the timeline can still be taken back, and where that is
// asked. A row says what happened then; whether it still holds is read from
// how things are now, so an old row never offers to undo something newer.

import type { AWSHistoryEntry } from "@/lib/aws-history"
import { revertPath } from "@/lib/aws-history"
import type { HostStatus } from "@/lib/api"
import type { TimelineEvent } from "@/lib/history"
import type { KeyDetail } from "@/lib/keys-api"
import { removeFromHostPath, removeHostPath } from "@/lib/undo"

export type Now = { keys?: KeyDetail[]; hosts?: HostStatus[]; aws?: AWSHistoryEntry[] }

type Row = Pick<TimelineEvent, "id" | "at" | "kind" | "object" | "result" | "text" | "detail" | "link">

export type EventUndo = { href: string; label: string }

const installedOn = /^Key installed on (.+)$/

// what names the thing a row changed: only the newest row about it may
// offer its undo.
function undoOf(e: Row, now: Now): (EventUndo & { what: string }) | undefined {
  if (e.kind === "key" && e.result === "ok") {
    const host = installedOn.exec(e.text)?.[1]
    // Nothing was added when it was there already.
    if (!host || e.detail) return undefined
    const id = /^\/keys\/([^/?]+)$/.exec(e.link ?? "")?.[1]
    const k = now.keys?.find((x) => x.id === (id && decodeURIComponent(id)))
    if (!k?.hosts?.includes(host)) return undefined
    return { what: `key ${k.id} ${host}`, href: removeFromHostPath(k.id, host), label: `Undo: remove ${k.name} from ${host}` }
  }
  if (e.kind !== "change") return undefined
  if (e.text === "Host added") {
    const h = now.hosts?.find((x) => x.name === e.object && !x.shadowed)
    // A host of the user's own config is theirs to edit.
    if (h?.source !== "ferrybox") return undefined
    return { what: `host ${h.name}`, href: removeHostPath(h.name), label: `Undo: remove the host ${h.name}` }
  }
  if (e.link === "/aws/history") {
    const at = Date.parse(e.at)
    const entry = now.aws?.find((x) => x.summary === e.text && Math.abs(Date.parse(x.time) - at) < 1000)
    if (!entry?.backup || now.aws?.some((x) => x.revert_of === entry.id)) return undefined
    return { what: `aws ${entry.id}`, href: revertPath(entry.id), label: `Undo: ${entry.summary}` }
  }
  return undefined
}

// timelineUndo is the undo of each row that has one, by the row's id. Rows
// are newest first.
export function timelineUndo(events: Row[], now: Now): Map<number, EventUndo> {
  const out = new Map<number, EventUndo>()
  const seen = new Set<string>()
  for (const e of events) {
    const u = undoOf(e, now)
    if (!u || seen.has(u.what)) continue
    seen.add(u.what)
    out.set(e.id, { href: u.href, label: u.label })
  }
  return out
}
