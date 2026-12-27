// One alert: what happened, who was told, and what to do.

import * as React from "react"
import { ArrowRightIcon } from "lucide-react"

import { useNow } from "@/components/aws-bits"
import { LineChart } from "@/components/line-chart"
import { Failed, Nothing, PageHeader, Reading, Section } from "@/components/page"
import { Light, State } from "@/components/state"
import { Button } from "@/components/ui/button"
import { alertPath, alertsKeys, channelName, dockerPart, hereWord, isHere, nowPath, snoozeText, stateOf, whenText, whereOf, wherePath, type Alert, type AlertDetail, type Channel } from "@/lib/alerts"
import { ApiError } from "@/lib/api"
import { clock } from "@/lib/chart"
import { cpuText, GB, MB, size } from "@/lib/docker"
import type { HistoryRange } from "@/lib/docker-api"
import { sentence } from "@/lib/format"
import { mainDisk, marksOf, momentsOf, monitorKeys, seriesOf, timeOf, type Metric, type MonitorEvent, type MonitorHistory, type MonitorHost } from "@/lib/monitor"
import { Link } from "@/lib/router"
import type { Tone } from "@/lib/tone"
import { visibleText } from "@/lib/untrusted"
import { useAlertList, useChannels } from "@/lib/use-alerts"
import { useQuery } from "@/lib/use-query"
import { fixOf, Snooze, wake, wakeWord } from "@/pages/alerts/bits"
import { DockerAlertPage } from "@/pages/docker/alert"
import { DockerArea } from "@/pages/docker/area"
import { quietLink } from "@/pages/docker/bits"

export function AlertPage({ id }: { id: string }) {
  // Docker's own know more, such as what else was running then.
  const docker = dockerPart(id)
  if (docker)
    return (
      <DockerArea at={docker.at}>
        <DockerAlertPage id={docker.id} />
      </DockerArea>
    )
  return <Told id={id} />
}

function Told({ id }: { id: string }) {
  const q = useQuery<AlertDetail>(alertsKeys.one(id), { pollMs: 10_000 })
  const channels = useChannels()
  const list = useAlertList()
  const now = useNow()
  const a = q.data
  if (!a) {
    const none = q.error instanceof ApiError && q.error.status === 404
    return (
      <>
        <PageHeader title="What happened" />
        {none ? (
          <Nothing>
            This alert is not here any more.{" "}
            <Link href={nowPath} className={quietLink}>
              See all alerts
            </Link>
          </Nothing>
        ) : q.error ? (
          <Failed title="Could not read the alert" error={q.error} onRetry={() => void q.refresh()} />
        ) : (
          <Reading what="the alert" />
        )}
      </>
    )
  }
  const s = stateOf(a)
  const fix = fixOf(a)
  const to = wherePath(a)
  const snoozed = snoozeText(a, now)
  const todo = a.ended ? [] : (a.todo ?? [])
  const others = [...(list.data?.open ?? []), ...(list.data?.ended ?? [])].filter((x) => x.id !== a.id && whereOf(x) === whereOf(a)).slice(0, 6)
  return (
    <>
      <PageHeader
        title={visibleText(a.title)}
        badges={<State tone={s.tone}>{s.word}</State>}
        summary={
          <>
            {whenText(a, now)} on{" "}
            {to ? (
              <Link href={to} className={quietLink}>
                {whereOf(a)}
              </Link>
            ) : (
              hereWord
            )}
            . {a.body && sentence(visibleText(a.body))}
            {snoozed && !a.ended && ` ${a.snoozed?.until ? `Snoozed ${snoozed.toLowerCase()}` : snoozed}.`}
          </>
        }
        actions={
          !a.ended && (
            <>
              {a.snoozed ? (
                <Button variant="outline" onClick={() => wake(a)}>
                  {wakeWord(a)}
                </Button>
              ) : (
                <Snooze a={a} />
              )}
              {fix && (
                <Button asChild>
                  <Link href={fix.href}>
                    {fix.label}
                    <ArrowRightIcon data-icon="inline-end" />
                  </Link>
                </Button>
              )}
            </>
          )
        }
      />
      {a.chart && <Chart a={a} chart={a.chart} />}
      <div className="grid gap-x-12 gap-y-6 lg:grid-cols-2">
        <Section title="What happened" plain>
          <ol className="border-t">
            {stepsOf(a, channels.list).map((x) => (
              <li key={x.key} className="flex gap-3 border-b py-2.5">
                <Light tone={x.tone} className="mt-1.75" />
                <span className="min-w-0 flex-1 text-pretty wrap-anywhere">{x.text}</span>
                {x.at !== undefined && <span className="shrink-0 text-muted-foreground tabular-nums">{sentence(clock(x.at, now))}</span>}
              </li>
            ))}
          </ol>
        </Section>
        {todo.length > 0 && (
          <Section title="What you can do" plain>
            <ul className="border-t">
              {todo.map((t) => (
                <li key={t} className="border-b py-2.5 text-pretty wrap-anywhere">
                  {visibleText(t)}
                </li>
              ))}
            </ul>
          </Section>
        )}
        {others.length > 0 && <Also title={`Also on ${isHere(a) ? hereWord : whereOf(a)}`} list={others} now={now} />}
      </div>
    </>
  )
}

function stepsOf(a: Alert, channels: Channel[] | undefined): { key: string; at?: number; tone: Tone; text: string }[] {
  const ended = timeOf(a.ended)
  const at = Date.parse(a.at)
  const told = (a.told ?? []).map((t, i) => {
    const name = channelName(channels, t.channel)
    return { key: `told ${i}`, at: timeOf(t.at), tone: (t.error ? "bad" : "idle") as Tone, text: t.error ? `${name} did not take it: ${visibleText(t.error)}` : `Told ${t.channel === "desktop" ? `on ${hereWord}` : `in ${name}`}` }
  })
  const steps: { key: string; at?: number; tone: Tone; text: string }[] = [
    { key: "noticed", at, tone: a.tone, text: a.by === "server" ? `Noticed by the probe on ${whereOf(a)}` : `Noticed by ferrybox on ${hereWord}` },
    ...told,
    ...(!told.length ? [{ key: "none", tone: "idle" as const, text: "Only shown in ferrybox. No channel was told." }] : []),
    ...(ended !== undefined && ended > at ? [{ key: "over", at: ended, tone: "ok" as const, text: "Over" }] : []),
  ]
  return steps.sort((x, y) => (x.at ?? at) - (y.at ?? at))
}

// Also is what else there was on the same machine.
function Also({ title, list, now }: { title: string; list: Alert[]; now: number }) {
  return (
    <Section title={title} plain>
      <ul className="border-t">
        {list.map((x) => (
          <li key={x.id} className="flex gap-3 border-b py-2.5">
            <Link href={alertPath(x.id)} className="min-w-0 flex-1 text-pretty wrap-anywhere underline-offset-4 hover:underline">
              {visibleText(x.title)}
            </Link>
            <span className="shrink-0 text-muted-foreground tabular-nums">{x.ended ? sentence(clock(Date.parse(x.at), now)) : "Now"}</span>
          </li>
        ))}
      </ul>
    </Section>
  )
}

const chartNames: Record<string, { metric: Metric; name: string }> = {
  disk: { metric: "disk", name: "Disk in use" },
  memory: { metric: "memory", name: "Memory in use" },
  cpu: { metric: "cpu", name: "CPU" },
  load: { metric: "load", name: "Load" },
  net: { metric: "net", name: "Network" },
}

function Chart({ a, chart }: { a: Alert; chart: NonNullable<AlertDetail["chart"]> }) {
  const now = Math.floor(useNow() / 60_000) * 60_000
  const about = chartNames[chart.metric]
  // The time around it: what is over and older needs a longer look back.
  const age = now - Date.parse(a.at)
  const range: HistoryRange = chart.metric === "disk" || age > 6 * 86_400_000 ? (age > 28 * 86_400_000 ? "1y" : "30d") : age > 20 * 3_600_000 ? "7d" : "24h"
  const q = useQuery<MonitorHistory>(about ? monitorKeys.history(chart.host, range, chart.container) : null, { pollMs: 60_000 })
  const events = useQuery<{ events: MonitorEvent[] | null }>(about ? monitorKeys.events(chart.host, range) : null, { pollMs: 60_000 })
  const m = useQuery<{ hosts: MonitorHost[] | null }>(about ? monitorKeys.list : null).data?.hosts?.find((h) => h.host === chart.host)
  const moments = React.useMemo(() => momentsOf(events.data?.events, now).filter((x) => !chart.container || x.container === chart.container), [events.data, now, chart.container])
  if (!about || !q.data) return null
  const d = seriesOf(q.data, about.metric)
  if (!d.values.some((v) => v !== null)) return null
  const c = chart.container ? m?.containers?.find((x) => x.name === chart.container) : undefined
  const limit = about.metric === "disk" ? m && mainDisk(m)?.size : about.metric === "memory" ? (chart.container ? c?.limit || undefined : m?.now?.memory_total) : undefined
  const plain = about.metric === "cpu" || about.metric === "load"
  const unit = plain ? 1 : Math.max(limit ?? 0, ...d.values.map((v) => v ?? 0)) < 2 * GB ? MB : GB
  const format = (x: number) => (about.metric === "cpu" ? cpuText(x) : about.metric === "load" ? x.toFixed(2) : size(x * unit))
  const note = [chart.container && visibleText(chart.container), { "24h": "last 24 hours", "7d": "last 7 days", "30d": "last 30 days", "1y": "last year", "1h": "last hour" }[range], limit && `dotted line: ${chart.container ? "its limit" : "all there is"}, ${size(limit)}`].filter(Boolean).join(", ")
  return (
    <Section title={about.name} note={note} plain>
      <LineChart
        grid="rows"
        height={190}
        points={300}
        bottom={0}
        values={d.values.map((v) => (v === null ? null : v / unit))}
        from={d.from}
        to={d.to}
        now={now}
        format={format}
        tick={(x) => (about.metric === "cpu" ? `${x}%` : plain ? String(x) : `${Number(x.toFixed(1))} ${unit === GB ? "GB" : "MB"}`)}
        level={limit ? { value: limit / unit, label: chart.container ? "Limit" : "All there is" } : undefined}
        marks={marksOf(moments, about.metric)}
        gap="Not measured"
        label={`${about.name} on ${visibleText(chart.host)}`}
      />
    </Section>
  )
}
