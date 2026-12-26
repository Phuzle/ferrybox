// Alerts, Now and Earlier.

import * as React from "react"
import { CheckIcon } from "lucide-react"
import { flushSync } from "react-dom"

import { useNow } from "@/components/aws-bits"
import { Panel } from "@/components/band"
import { Nothing, Section } from "@/components/page"
import { State } from "@/components/state"
import { Button } from "@/components/ui/button"
import { Select, SelectContent, SelectGroup, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { Spinner } from "@/components/ui/spinner"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { runAction } from "@/lib/actions"
import { alertPath, alertsKeys, lasted, loud, snoozeText, stateOf, whereOf, type Alert, type AlertList, type Channel, type Rule } from "@/lib/alerts"
import { request } from "@/lib/api"
import { clock } from "@/lib/chart"
import { plural, sentence, timeAgo } from "@/lib/format"
import { monitored, monitorKeys, type MonitorList } from "@/lib/monitor"
import { Link, rowLink } from "@/lib/router"
import { visibleText } from "@/lib/untrusted"
import { useQuery } from "@/lib/use-query"
import { listId, Snooze, Told, toList, wake, wakeWord, Where } from "@/pages/alerts/bits"

function useWhere(list: Alert[]) {
  const [where, setWhere] = React.useState("all")
  const names = [...new Set(list.map(whereOf))].sort()
  const picked = names.includes(where) ? where : "all"
  const pick = names.length > 1 && (
    <Select value={picked} onValueChange={setWhere}>
      <SelectTrigger size="sm" aria-label="Where">
        <SelectValue />
      </SelectTrigger>
      <SelectContent align="end" position="popper">
        <SelectGroup>
          <SelectItem value="all">Everywhere</SelectItem>
          {names.map((n) => (
            <SelectItem key={n} value={n}>
              {n}
            </SelectItem>
          ))}
        </SelectGroup>
      </SelectContent>
    </Select>
  )
  return { shown: list.filter((a) => picked === "all" || whereOf(a) === picked), pick }
}

const Title = ({ a }: { a: Alert }) => (
  <Link href={alertPath(a.id)} className="font-medium underline-offset-4 wrap-anywhere hover:underline">
    {visibleText(a.title)}
  </Link>
)

function Calm({ list, rules }: { list: AlertList; rules?: Rule[] }) {
  const now = useNow()
  const monitor = useQuery<MonitorList>(monitorKeys.list, { pollMs: 60_000 })
  const n = monitor.data?.hosts?.filter(monitored).length ?? 0
  const on = rules?.filter((r) => r.on).length ?? 0
  const last = list.ended?.[0]
  return (
    <Panel label="Now" className="items-center px-6 py-14 text-center">
      <span className="flex size-10 items-center justify-center rounded-full bg-ok-soft text-ok-text">
        <CheckIcon className="size-5" aria-hidden />
      </span>
      <h2 className="mt-4 text-base font-medium tracking-tight">Nothing needs a look</h2>
      <p className="mt-1 max-w-sm text-pretty text-muted-foreground">
        {on > 0 && `${plural(on, "rule")} ${on === 1 ? "watches" : "watch"} over ${n ? `${plural(n, "server")}, your other hosts` : "your hosts"} and Docker. `}
        {last ? `The last alert was ${timeAgo(last.at, now)}.` : "There was no alert yet."}
      </p>
    </Panel>
  )
}

export function Now({ list, channels, rules }: { list: AlertList; channels?: Channel[]; rules?: Rule[] }) {
  const now = useNow()
  const open = loud(list)
  const quiet = (list.open ?? []).filter((a) => a.snoozed)
  const { shown, pick } = useWhere(open)
  if (!open.length && !quiet.length) return <Calm list={list} rules={rules} />
  return (
    <div id={listId} tabIndex={-1} role="group" aria-label="Alerts" className="flex min-w-0 flex-col gap-8 outline-none">
      <Section title="Needs a look" plain actions={pick}>
        {open.length === 0 ? (
          <Nothing>Nothing else needs a look.</Nothing>
        ) : (
          <Table aria-label="Alerts now">
            <TableHeader className="max-sm:sr-only">
              <TableRow>
                <TableHead className="hidden w-30 sm:table-cell">State</TableHead>
                <TableHead>What</TableHead>
                <TableHead className="hidden sm:table-cell">Where</TableHead>
                <TableHead className="hidden lg:table-cell">Told</TableHead>
                <TableHead className="hidden md:table-cell">Since</TableHead>
                <TableHead className="hidden w-0 sm:table-cell">
                  <span className="sr-only">Actions</span>
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {shown.map((a) => {
                const s = stateOf(a)
                const state = <State tone={s.tone}>{s.word}</State>
                return (
                  <TableRow key={a.id} {...rowLink(alertPath(a.id))}>
                    <TableCell className="hidden align-top sm:table-cell">{state}</TableCell>
                    <TableCell className="align-top whitespace-normal max-sm:px-0">
                      <span className="mb-0.5 flex items-center justify-between gap-3 sm:hidden">
                        {state}
                        <span className="text-xs text-muted-foreground">{timeAgo(a.at, now)}</span>
                      </span>
                      <Title a={a} />
                      {a.body && <span className="mt-0.5 block max-w-lg text-xs text-pretty wrap-anywhere text-muted-foreground">{visibleText(a.body)}</span>}
                      <span className="mt-1.5 flex items-center justify-between gap-x-3 text-xs sm:hidden">
                        <span className="flex min-w-0 flex-wrap gap-x-3">
                          <Where a={a} />
                          <Told a={a} channels={channels} />
                        </span>
                        <Snooze a={a} small />
                      </span>
                      <span className="mt-1.5 hidden text-xs sm:block lg:hidden">
                        <Told a={a} channels={channels} />
                      </span>
                    </TableCell>
                    <TableCell className="hidden align-top whitespace-normal sm:table-cell">
                      <Where a={a} />
                    </TableCell>
                    <TableCell className="hidden align-top whitespace-normal lg:table-cell">
                      <Told a={a} channels={channels} />
                    </TableCell>
                    <TableCell className="hidden align-top text-muted-foreground md:table-cell">{timeAgo(a.at, now)}</TableCell>
                    <TableCell className="hidden py-1.5 align-top sm:table-cell">
                      <Snooze a={a} small />
                    </TableCell>
                  </TableRow>
                )
              })}
            </TableBody>
          </Table>
        )}
      </Section>
      {quiet.length > 0 && (
        <Section title="Snoozed" plain>
          <Table aria-label="Snoozed alerts" className="border-t">
            <TableBody>
              {quiet.map((a) => (
                <TableRow key={a.id} {...rowLink(alertPath(a.id))}>
                  <TableCell className="whitespace-normal">
                    <Title a={a} />
                    <span className="block text-xs wrap-anywhere text-muted-foreground">
                      {whereOf(a)}. {snoozeText(a, now)}.
                    </span>
                  </TableCell>
                  <TableCell className="w-0">
                    <Button variant="outline" size="sm" aria-label={`${wakeWord(a)}: ${visibleText(a.title)}`} onClick={() => (toList(), wake(a))}>
                      {wakeWord(a)}
                    </Button>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </Section>
      )}
    </div>
  )
}

export function Earlier({ list, channels }: { list: AlertList; channels?: Channel[] }) {
  const now = useNow()
  // Older ones, asked for one page after the other.
  const [older, setOlder] = React.useState<Alert[]>([])
  const [busy, setBusy] = React.useState(false)
  const [done, setDone] = React.useState(false)
  const rows = React.useRef<HTMLTableSectionElement>(null)
  const ended = React.useMemo(() => {
    const all = new Map([...older, ...(list.ended ?? [])].map((a) => [a.id, a]))
    return [...all.values()].sort((a, b) => Date.parse(b.ended ?? b.at) - Date.parse(a.ended ?? a.at))
  }, [older, list.ended])
  const { shown, pick } = useWhere(ended)
  if (!ended.length) return <Nothing>Alerts that are over stay here for a year.</Nothing>
  const rest = (list.ended_total ?? 0) - ended.length
  const more = async () => {
    setBusy(true)
    const r = await runAction(() => request<AlertList>("GET", alertsKeys.more(ended.at(-1)!.ended ?? ended.at(-1)!.at)), { error: "Could not read the older ones" })
    setBusy(false)
    if (!r.ok) return
    const got = r.value.ended ?? []
    if (!got.some((a) => !ended.some((x) => x.id === a.id))) setDone(true)
    // The first of those that came has the focus: the button may be gone.
    flushSync(() => setOlder((o) => [...o, ...got]))
    rows.current?.querySelectorAll<HTMLElement>("tr")[shown.length]?.querySelector("a")?.focus()
  }
  return (
    <Section title="Over" note="kept for a year" plain actions={pick}>
      <Table aria-label="Earlier alerts">
        <TableHeader>
          <TableRow>
            <TableHead>What</TableHead>
            <TableHead className="hidden sm:table-cell">Where</TableHead>
            <TableHead className="hidden lg:table-cell">Told</TableHead>
            <TableHead className="hidden sm:table-cell">When</TableHead>
            <TableHead className="text-right">Lasted</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody ref={rows}>
          {shown.map((a) => (
            <TableRow key={a.id} {...rowLink(alertPath(a.id))}>
              <TableCell className="align-top whitespace-normal">
                <Title a={a} />
                {a.body && <span className="block text-xs text-pretty wrap-anywhere text-muted-foreground">{visibleText(a.body)}</span>}
                <span className="block text-xs text-muted-foreground sm:hidden">
                  {whereOf(a)}, {clock(Date.parse(a.at), now)}
                </span>
              </TableCell>
              <TableCell className="hidden align-top whitespace-normal sm:table-cell">
                <Where a={a} />
              </TableCell>
              <TableCell className="hidden align-top whitespace-normal lg:table-cell">
                <Told a={a} channels={channels} />
              </TableCell>
              <TableCell className="hidden align-top text-muted-foreground sm:table-cell">{sentence(clock(Date.parse(a.at), now))}</TableCell>
              <TableCell className="text-right align-top text-muted-foreground">{lasted(a)}</TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
      {rest > 0 && !done && (
        <Button variant="ghost" className="self-start text-muted-foreground" disabled={busy} onClick={() => void more()}>
          {busy && <Spinner data-icon="inline-start" />}
          Show older ones, {rest} more
        </Button>
      )}
    </Section>
  )
}
