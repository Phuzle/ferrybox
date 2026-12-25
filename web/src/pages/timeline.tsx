import * as React from "react"
import { ChevronRightIcon, ChevronsLeftIcon, SearchIcon, Undo2Icon } from "lucide-react"

import { EmptyPage, Learn, LearnMore } from "@/components/learn"
import { Failed, Nothing, PageHeader, Reading, Section } from "@/components/page"
import { State } from "@/components/state"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Switch } from "@/components/ui/switch"
import { Table, TableBody, TableCell, TableRow } from "@/components/ui/table"
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group"
import { sentence } from "@/lib/format"
import { eventKinds, eventTone, eventWhen, historyKeys, timelineDays, type Timeline, type TimelineEvent } from "@/lib/history"
import { routeMissing } from "@/lib/aws-databases"
import type { HostsResponse } from "@/lib/api"
import { historyKeys as awsHistoryKeys, historyPath, type AWSHistoryList } from "@/lib/aws-history"
import { hostsKeys } from "@/lib/hosts"
import { keysKeys } from "@/lib/keys"
import type { KeyList } from "@/lib/keys-api"
import { linkPage } from "@/lib/links"
import { Link, rowLink, setSearchParams, useSearchParam } from "@/lib/router"
import { timelineUndo, type EventUndo } from "@/lib/timeline-undo"
import { useNow } from "@/components/aws-bits"
import { useQuery } from "@/lib/use-query"
import { cn } from "@/lib/utils"

const perPage = 50

// TimelinePage (/timeline) is everything that happened, by day. What it
// shows is in the address, so a view can be kept as a bookmark.
export function TimelinePage() {
  const kinds = (useSearchParam("kinds") ?? "").split(",").filter((k) => eventKinds.some((e) => e.id === k))
  const problems = useSearchParam("problems") === "1"
  const q = useSearchParam("q") ?? ""
  const object = useSearchParam("object")
  const before = useSearchParam("before")
  const now = useNow()
  const id = React.useId()
  const list = useQuery<Timeline>(historyKeys.timeline({ limit: perPage, kind: kinds.join(",") || undefined, problems, q: q || undefined, object, before }), { pollMs: before ? undefined : 60_000 })
  // A new filter starts at the newest again.
  const show = (next: Record<string, string | undefined>) => setSearchParams({ before: undefined, ...next }, { replace: true })
  const filtered = kinds.length > 0 || problems || !!q || !!object
  const events = list.data?.events
  const first = !filtered && !before && events?.length === 0

  const undo = useTimelineUndo(events)

  return (
    <>
      <PageHeader title="Timeline" summary={<>What happened in the last 90 days: backups, sign-ins, tunnels, hosts and your changes. <LearnMore slug="dashboard" anchor="timeline" what="the timeline" /></>} />
      {!first && !routeMissing(list.error) && (
        <div className="flex flex-wrap items-center gap-x-5 gap-y-3">
          <ToggleGroup type="multiple" variant="outline" size="sm" spacing={1} aria-label="Show only" value={kinds} onValueChange={(v: string[]) => show({ kinds: v.join(",") || undefined })} className="max-w-full flex-wrap">
            {eventKinds.map((k) => (
              <ToggleGroupItem key={k.id} value={k.id}>
                {k.name}
              </ToggleGroupItem>
            ))}
          </ToggleGroup>
          <div className="flex items-center gap-2">
            <Switch id={`${id}p`} checked={problems} onCheckedChange={(v) => show({ problems: v ? "1" : undefined })} />
            <Label htmlFor={`${id}p`}>Problems only</Label>
          </div>
          <SearchField value={q} onSearch={(v) => show({ q: v || undefined })} />
        </div>
      )}
      {object && (
        <p className="text-muted-foreground">
          Only <span className="text-foreground">{object}</span>.{" "}
          <button type="button" className="text-foreground underline underline-offset-4" onClick={() => show({ object: undefined })}>
            Show everything
          </button>
        </p>
      )}
      {routeMissing(list.error) ? (
        <Nothing>This ferrybox does not keep a timeline yet: upgrade it first</Nothing>
      ) : list.error && !events ? (
        <Failed title="Could not read the timeline" error={list.error} onRetry={() => void list.refresh()} />
      ) : !events ? (
        <Reading what="the timeline" />
      ) : first ? (
        <EmptyPage
          illustration="timeline"
          title="Nothing has happened yet"
          text="This is the log book. Backups, sign-ins, tunnels that drop, hosts that go down and your own changes are written here, and kept for 90 days on this Mac."
          guide={{ slug: "dashboard", anchor: "timeline" }}
        />
      ) : events.length === 0 ? (
        <Nothing>
          Nothing matches.{" "}
          <button type="button" className="text-foreground underline underline-offset-4" onClick={() => show({ kinds: undefined, problems: undefined, q: undefined, object: undefined })}>
            Show everything
          </button>
        </Nothing>
      ) : (
        timelineDays(events, now).map((d) => (
          <Section key={d.label} title={d.label} plain>
            <Table aria-label={d.label} className="border-t">
              <TableBody>
                {d.events.map((e) => (
                  <EventRow key={e.id} e={e} undo={undo.get(e.id)} />
                ))}
              </TableBody>
            </Table>
          </Section>
        ))
      )}
      {(before || list.data?.next) && (
        <div className="flex justify-between">
          {before ? (
            <Button variant="outline" size="sm" onClick={() => setSearchParams({ before: undefined })}>
              <ChevronsLeftIcon data-icon="inline-start" />
              Newest
            </Button>
          ) : (
            <span />
          )}
          {list.data?.next && (
            <Button variant="outline" size="sm" onClick={() => setSearchParams({ before: list.data?.next })}>
              Older
              <ChevronRightIcon data-icon="inline-end" />
            </Button>
          )}
        </div>
      )}
      {!filtered && !before && !list.data?.next && <Learn page="timeline" count={events?.length ?? 0} />}
    </>
  )
}

// useTimelineUndo is what of events can still be taken back. It asks how
// things are now only for the kinds of rows that are there.
function useTimelineUndo(events: TimelineEvent[] | undefined) {
  const has = (f: (e: TimelineEvent) => boolean) => !!events?.some(f)
  const keys = useQuery<KeyList>(has((e) => e.kind === "key") ? keysKeys.list : null).data?.keys
  const hosts = useQuery<HostsResponse>(has((e) => e.text === "Host added") ? hostsKeys.list : null).data?.hosts
  const aws = useQuery<AWSHistoryList>(has((e) => e.link === historyPath) ? awsHistoryKeys.list : null).data?.entries
  return React.useMemo(() => timelineUndo(events ?? [], { keys, hosts, aws }), [events, keys, hosts, aws])
}

function EventRow({ e, undo }: { e: TimelineEvent; undo?: EventUndo }) {
  const href = linkPage(e.link)
  const more = [e.count > 1 && `${e.count} times, ${eventWhen(e)}`, e.detail && sentence(e.detail)].filter(Boolean).join(". ")
  const state = (
    <State tone={eventTone(e.result)} className="whitespace-normal">
      {e.text}
    </State>
  )
  // In the last cell there is: a column of its own would take the room of the
  // names on every row.
  const back = (className: string) =>
    undo && (
      <Button variant="ghost" size="sm" className={cn("-my-1.5 text-muted-foreground", className)} asChild>
        <Link href={undo.href} aria-label={undo.label} title={undo.label}>
          <Undo2Icon data-icon="inline-start" />
          Undo
        </Link>
      </Button>
    )
  return (
    <TableRow {...(href ? rowLink(href) : {})}>
      <TableCell className="w-14 align-top text-muted-foreground">{eventWhen({ ...e, count: 1 })}</TableCell>
      <TableCell className="hidden w-56 align-top sm:table-cell">{state}</TableCell>
      <TableCell className="align-top whitespace-normal">
        {back("float-right ml-2 lg:hidden")}
        <span className="block sm:hidden">{state}</span>
        {href ? (
          <Link href={href} className="font-medium underline-offset-4 wrap-anywhere hover:underline">
            {e.object}
          </Link>
        ) : (
          <span className="font-medium wrap-anywhere">{e.object}</span>
        )}
        {more && <span className="block text-xs text-muted-foreground lg:hidden">{more}</span>}
      </TableCell>
      <TableCell className="hidden w-2/5 align-top whitespace-normal text-muted-foreground lg:table-cell">
        {back("float-right ml-2")}
        {more}
      </TableCell>
    </TableRow>
  )
}

// SearchField asks once the typing stops. A search that changes elsewhere
// ("Show everything", Back) shows here too, but never over what is typed.
function SearchField({ value, onSearch }: { value: string; onSearch: (v: string) => void }) {
  const [text, setText] = React.useState(value)
  const [seen, setSeen] = React.useState(value)
  const [asked, setAsked] = React.useState(value)
  if (value !== seen) {
    setSeen(value)
    if (value !== asked) {
      setAsked(value)
      setText(value)
    }
  }
  const timer = React.useRef<ReturnType<typeof setTimeout>>(undefined)
  React.useEffect(() => () => clearTimeout(timer.current), [])
  return (
    <div className="relative w-full sm:ml-auto sm:w-56">
      <SearchIcon className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" aria-hidden />
      <Input
        type="search"
        className="pl-8"
        placeholder="A host, an app, a key"
        aria-label="Search the timeline"
        value={text}
        onChange={(e) => {
          const v = e.target.value
          setText(v)
          clearTimeout(timer.current)
          timer.current = setTimeout(() => {
            setAsked(v.trim())
            onSearch(v.trim())
          }, 300)
        }}
      />
    </div>
  )
}
