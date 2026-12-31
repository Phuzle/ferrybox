// What the DNS screens say. No React in here (bun test drives this).

import type { Tone } from "@/lib/tone"
import type { ChangeState, DNSChange, DNSPlan, DNSRecord, ProviderKind, WantRecord } from "@/pages/domains/api"

export const kindName: Record<ProviderKind, string> = { cloudflare: "Cloudflare", route53: "Route 53" }

// The types ferrybox writes, the everyday ones first.
export const recordTypes = ["A", "AAAA", "CNAME", "TXT", "MX", "NS"] as const
export const typeHint: Record<string, string> = {
  A: "An IPv4 address, like 203.0.113.10",
  AAAA: "An IPv6 address, like 2001:db8::1",
  CNAME: "Another name, like shop.example.com",
  TXT: "The text itself, without quotes",
  MX: "A priority and a mail server, like 10 mail.example.com",
  NS: "A name server, like ns1.example.net",
}
export const canProxy = (type: string) => type === "A" || type === "AAAA" || type === "CNAME"

export function ttlText(ttl: number): string {
  if (ttl === 1) return "Automatic"
  if (ttl <= 0) return "None"
  for (const [n, one] of [
    [86400, "day"],
    [3600, "hour"],
    [60, "minute"],
  ] as const)
    if (ttl % n === 0) return `${ttl / n} ${one}${ttl === n ? "" : "s"}`
  return `${ttl} seconds`
}

// ttlChoices are the TTLs to pick from; what is there now is always one.
export function ttlChoices(kind: ProviderKind, now?: number): number[] {
  const list = [...(kind === "cloudflare" ? [1] : []), 60, 300, 3600, 86400]
  return now !== undefined && !list.includes(now) ? [...list, now].sort((a, b) => a - b) : list
}

// fullName makes a record's name of what was typed: "shop", "@" or "" (the
// zone itself), or the whole name.
export function fullName(typed: string, zone: string): string {
  const t = typed.trim().toLowerCase().replace(/\.$/, "")
  if (t === "" || t === "@" || t === zone) return zone
  return t.endsWith(`.${zone}`) ? t : `${t}.${zone}`
}
export const shortName = (name: string, zone: string) => (name === zone ? "@" : name.endsWith(`.${zone}`) ? name.slice(0, -zone.length - 1) : name)

export const valuesOf = (typed: string) => typed.split("\n").map((v) => v.trim()).filter(Boolean)

export function actionOf(p: Pick<DNSPlan, "was" | "want">): "Make" | "Change" | "Delete" {
  return !p.was ? "Make" : !p.want ? "Delete" : "Change"
}

// yesWord is the button: the second yes says that it is one.
export const yesWord = (p: Pick<DNSPlan, "was" | "want" | "step">, undo?: boolean) => {
  const word = undo ? "Put it back" : `${actionOf(p)} the record`
  return p.step === 2 ? `Yes, ${word.charAt(0).toLowerCase()}${word.slice(1)}` : word
}

export const changeWord: Record<ChangeState, string> = { writing: "Being sent", done: "Done", not_done: "Not done", unknown: "Not known", other: "Something else is there" }
export function changeTone(c: Pick<DNSChange, "state" | "undone_by">): Tone {
  switch (c.state) {
    case "done":
      return c.undone_by ? "idle" : "ok"
    case "not_done":
      return "idle"
    case "other":
      return "bad"
  }
  return "warn"
}

const list = (r: Pick<DNSRecord, "values">) => r.values.join(", ")
// changeText is one line of the history.
export function changeText(c: Pick<DNSChange, "was" | "want" | "undo_of">): string {
  const back = c.undo_of ? "Put back: " : ""
  if (!c.was && c.want) return `${back}made ${c.want.type} ${list(c.want)}`
  if (c.was && !c.want) return `${back}deleted ${c.was.type} ${list(c.was)}`
  if (!c.was || !c.want) return ""
  if (list(c.was) === list(c.want) && c.was.type === c.want.type) {
    const parts = [c.was.ttl !== c.want.ttl && `TTL ${ttlText(c.was.ttl)} to ${ttlText(c.want.ttl)}`, !!c.was.proxied !== !!c.want.proxied && `proxy ${c.want.proxied ? "on" : "off"}`].filter(Boolean)
    return `${back}changed ${parts.join(", ") || c.want.type}`
  }
  return `${back}changed ${c.was.type} ${list(c.was)} to ${c.want.type} ${list(c.want)}`
}

// outcome is the toast after a change; bad when a person has to look.
export function outcome(c: DNSChange): { title: string; description?: string; bad?: boolean } {
  if (c.state === "done") return { title: `${c.want ? (c.was ? "Changed" : "Made") : "Deleted"} the ${c.type} record of ${c.name}`, description: "DNS servers that have the old answer keep it for a while." }
  return { title: c.state === "not_done" ? `The record of ${c.name} is as before` : `Look at the record of ${c.name}`, description: c.error, bad: true }
}

// differs: which values and settings of old and new to mark.
export function differs(was?: DNSRecord, want?: DNSRecord | WantRecord) {
  const both = was && want && was.type === want.type ? { was, want } : undefined
  return {
    gone: (v: string) => !both?.want.values.includes(v),
    fresh: (v: string) => !both?.was.values.includes(v),
    ttl: !!was && !!want && was.ttl !== want.ttl,
    proxy: !!was && !!want && !!was.proxied !== !!want.proxied,
  }
}

// found filters a zone's records by what was typed.
export function found(rs: DNSRecord[], typed: string): DNSRecord[] {
  const t = typed.trim().toLowerCase()
  return t ? rs.filter((r) => [r.name, r.type, ...r.values].some((x) => x.toLowerCase().includes(t))) : rs
}
