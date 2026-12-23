// Proposed: one list of everything that happened, by day (T-94).

import * as React from "react"
import { SearchIcon } from "lucide-react"

import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Switch } from "@/components/ui/switch"
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group"
import { plural } from "@/lib/format"
import { Nothing, State } from "@/mockup/bits"
import { useParts } from "@/mockup/parts"
import { to, useGo, useRoute } from "@/mockup/route"
import { useWorld, type Tone } from "@/mockup/world"

import { byDay, eventKinds, exampleEvents, filterEvents, fold, kindLabels, type EventKind, type FoldedEvent, type Result } from "./model"
import { useNothing } from "./shared"

const tones: Record<Result, Tone> = { ok: "ok", failed: "bad", info: "idle" }
const words: Record<Result, string> = { ok: "Done", failed: "Failed", info: "Changed" }
const wordOf = (e: FoldedEvent) => {
  if (e.kind === "host") return e.result === "ok" ? "Up" : "Down"
  if (e.kind === "sign-in" && e.result === "failed") return "Ended"
  if (e.kind === "tunnel" && e.result === "failed") return "Dropped"
  return words[e.result]
}

const target = (e: FoldedEvent) => {
  const name = e.object.split("/")[0]
  if (e.kind === "backup") return to.backup(name)
  if (e.kind === "host") return to.server(name)
  if (e.kind === "sign-in") return to.signIn(name)
  if (e.kind === "tunnel") return to.tunnels
  if (e.kind === "key") return to.keys
  return undefined
}

export function Timeline() {
  const { Section, Row } = useParts()
  const { now } = useWorld()
  const { params } = useRoute()
  const go = useGo()
  const nothing = useNothing()
  const searchID = React.useId()
  const failedID = React.useId()

  const kinds = (params.get("kinds") ?? "").split(",").filter((k): k is EventKind => (eventKinds as string[]).includes(k))
  const failed = params.get("failed") === "1"
  const query = params.get("q") ?? ""
  // The filter is in the address, so a view can be sent or kept as a bookmark.
  const show = (next: { kinds?: EventKind[]; failed?: boolean; query?: string }) => {
    const f = { kinds, failed, query, ...next }
    const q = new URLSearchParams()
    if (f.kinds.length) q.set("kinds", f.kinds.join(","))
    if (f.failed) q.set("failed", "1")
    if (f.query) q.set("q", f.query)
    const s = q.toString()
    go(to.proposed("timeline") + (s ? `?${s}` : ""), { replace: true })
  }

  if (nothing)
    return (
      <Nothing title="Nothing has happened yet">Backups, sign-ins, dropped tunnels, servers that go down and changes you make are listed here, and kept for 90 days.</Nothing>
    )

  // Filter first: a filter can bring two repeats next to each other.
  const events = fold(filterEvents(exampleEvents(now), { kinds, failed, query }))
  const days = byDay(events, now)
  return (
    <>
      <div className="flex flex-wrap items-center gap-x-5 gap-y-3">
        <ToggleGroup type="multiple" variant="outline" spacing={1} aria-label="Show only" value={kinds} onValueChange={(v) => show({ kinds: v as EventKind[] })} className="max-w-full flex-wrap">
          {eventKinds.map((k) => (
            <ToggleGroupItem key={k} value={k} className="data-[state=on]:border-foreground">
              {kindLabels[k]}
            </ToggleGroupItem>
          ))}
        </ToggleGroup>
        <div className="flex items-center gap-2">
          <Switch id={failedID} checked={failed} onCheckedChange={(v) => show({ failed: v })} />
          <Label htmlFor={failedID}>Problems only</Label>
        </div>
        <div className="relative w-full sm:ml-auto sm:w-64">
          <Label htmlFor={searchID} className="sr-only">
            Search the timeline
          </Label>
          <SearchIcon className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" aria-hidden />
          <Input id={searchID} type="search" className="pl-8" placeholder="A server, an app, a key" value={query} onChange={(e) => show({ query: e.target.value })} />
        </div>
      </div>
      <p role="status" className="sr-only">
        {plural(events.length, "event")}
      </p>
      {days.map((d) => (
        <Section key={d.label} title={d.label} note={plural(d.events.length, "event")}>
          {d.events.map((e) => (
            <Row
              key={e.id}
              to={target(e)}
              title={e.object}
              detail={`${hm(e.at)}, ${kindLabels[e.kind].toLowerCase()}`}
              middle={
                <div className="text-sm">
                  <span className="font-medium">
                    {e.text}
                    {e.times > 1 && ` ${e.times} times`}
                  </span>
                  <span className="block text-muted-foreground">{e.times > 1 ? `From ${hm(e.first)} to ${hm(e.at)}. ${e.detail}` : e.detail}</span>
                </div>
              }
              state={<State tone={tones[e.result]} className="min-w-20">{wordOf(e)}</State>}
            />
          ))}
        </Section>
      ))}
      {events.length === 0 && (
        <Nothing title="Nothing matches" action={<Button variant="outline" onClick={() => show({ kinds: [], failed: false, query: "" })}>Show everything</Button>}>
          No event of the last 90 days fits these filters.
        </Nothing>
      )}
      <p className="max-w-[70ch] text-sm text-muted-foreground">Kept for 90 days on this Mac. It holds names and results only: no commands, no file names from your backups and no secrets.</p>
    </>
  )
}

const hm = (at: number) => new Date(at).toLocaleTimeString("en-GB", { hour: "2-digit", minute: "2-digit" })
