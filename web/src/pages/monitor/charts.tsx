// The Usage tab's four charts, and the two of one container. All of them
// share the moment that is pointed at.

import * as React from "react"
import { XIcon } from "lucide-react"

import { Panel } from "@/components/band"
import { LineChart, type LineChartProps } from "@/components/line-chart"
import { Button } from "@/components/ui/button"
import { clock } from "@/lib/chart"
import { cpuText, GB, MB, size } from "@/lib/docker"
import { containerPath, type HistoryRange } from "@/lib/docker-api"
import { plural, timeAgo } from "@/lib/format"
import { days, diskFull, diskTone, mainDisk, marksOf, monitorKeys, otherDisks, rate, seriesOf, share, spansOf, type Metric, type MonitorContainer, type MonitorHistory, type MonitorHost, type Moment } from "@/lib/monitor"
import { Link, setSearchParams } from "@/lib/router"
import { visibleText } from "@/lib/untrusted"
import { usePlaces } from "@/lib/use-places"
import { useQuery } from "@/lib/use-query"
import { cn } from "@/lib/utils"
import { Meter } from "@/pages/docker/bits"
import { historyPoll, ranges } from "@/pages/docker/ranges"

export type Shared = { m: MonitorHost; range: HistoryRange; now: number; from: number; moments: Moment[]; cursor?: number; onCursor: (at?: number) => void; old: boolean }

type GraphProps = Shared & {
  title: string
  // The metrics this panel can show; more than one get a switch.
  looks?: { id: Metric; name: string }[]
  metric: Metric
  onMetric?: (m: Metric) => void
  /** Now, in words, and what it is a part of. */
  value: string
  of?: string
  foot: React.ReactNode
  unit?: number
  format: (n: number) => string
  tick: (n: number) => string
  level?: { value: number; label: string }
  names?: [string, string]
  container?: string
  children?: React.ReactNode
}

const nothing = "-"

function Graph({ title, looks, metric, onMetric, value, of, foot, unit = 1, format, tick, level, names, container, children, m, range, now, from, moments, cursor, onCursor, old }: GraphProps) {
  const q = useQuery<MonitorHistory>(monitorKeys.history(m.host, range, container), { pollMs: historyPoll(range) })
  const d = React.useMemo(() => seriesOf(q.data, metric), [q.data, metric])
  const scaled = React.useMemo<Pick<LineChartProps, "values" | "second">>(() => {
    const by = (v: (number | null)[]) => v.map((x) => (x === null ? null : x / unit))
    return { values: by(d.values), second: d.second && by(d.second) }
  }, [d, unit])
  const start = d.values.length ? d.from : from
  const end = d.values.length ? d.to : now
  const pointed = cursor !== undefined && d.values.length && cursor >= start && cursor <= end ? d.values[Math.round(((cursor - start) / (end - start)) * (d.values.length - 1))] : undefined
  const mine = container ? moments.filter((x) => x.on === "all" || x.container === container) : moments
  const spans = spansOf(moments)
  return (
    <Panel label={title}>
      <div className="flex min-h-7 items-center justify-between gap-2">
        <h2 className="section-title">{title}</h2>
        {looks && looks.length > 1 && (
          <div role="group" aria-label={`What to show of ${title.toLowerCase()}`} className="-mr-1.5 flex items-center">
            {looks.map((l) => (
              <button
                key={l.id}
                type="button"
                aria-pressed={l.id === metric}
                onClick={() => onMetric?.(l.id)}
                className={cn("rounded-md px-1.5 py-1 text-xs text-muted-foreground outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring", l.id === metric && "font-medium text-foreground")}
              >
                {l.name}
              </button>
            ))}
          </div>
        )}
      </div>
      <div className="mt-0.5 flex min-w-0 items-baseline gap-2 whitespace-nowrap">
        <span className={cn("text-[1.625rem] leading-8 font-medium tracking-[-0.03em] tabular-nums", old && cursor === undefined && "text-muted-foreground")}>{pointed === undefined ? value : pointed === null ? nothing : format(pointed)}</span>
        <span className="truncate text-muted-foreground tabular-nums">{pointed === undefined ? of : clock(cursor!, now)}</span>
      </div>
      <div className="mt-1.5 mb-3 min-h-5 text-xs leading-5 text-muted-foreground">{foot}</div>
      <LineChart
        grid="rows"
        height={150}
        points={240}
        values={scaled.values}
        second={scaled.second}
        names={names}
        from={start}
        to={end}
        now={now}
        bottom={0}
        format={(x) => format(x * unit)}
        tick={tick}
        level={level && { ...level, value: level.value / unit }}
        marks={marksOf(mine, metric)}
        spans={spans}
        cursor={cursor}
        onCursor={onCursor}
        gap={(at) => {
          const t = start + at * (end - start)
          return spans.find((x) => x.kind === "hole" && t >= x.from && t <= x.to)?.text ?? "Not measured"
        }}
        empty={q.loading ? "Reading" : q.error && !q.data ? "Could not be read. It is tried again." : "Not enough data yet"}
        label={`${title} of ${container ?? m.host}, ${ranges.find((r) => r.id === range)!.words}`}
      />
      {children}
    </Panel>
  )
}

const inWords = (n: number | undefined, f: (n: number) => string) => (n === undefined || n === null ? nothing : f(n))
const short = (x: number) => Number(x.toFixed(1))

export function Charts(p: Shared) {
  return (
    <div className="grid gap-4 lg:grid-cols-2">
      <CPU {...p} />
      <Memory {...p} />
      <Disk {...p} />
      <Network {...p} />
    </div>
  )
}

function CPU(p: Shared) {
  const { m } = p
  const [metric, setMetric] = React.useState<Metric>("cpu")
  const load = metric === "load"
  const n = m.now ?? {}
  const cores = m.cores || undefined
  return (
    <Graph
      {...p}
      title="CPU"
      looks={[{ id: "cpu", name: "Use" }, { id: "load", name: "Load" }]}
      metric={metric}
      onMetric={setMetric}
      value={load ? inWords(n.load, (x) => x.toFixed(2)) : inWords(n.cpu, cpuText)}
      of={load ? "waiting or running" : cores ? `of ${plural(cores, "core")}` : undefined}
      foot={load ? cores && `Fine up to ${cores}, one for each core` : n.load !== undefined && `Load ${n.load.toFixed(2)}${cores ? `, fine up to ${cores}` : ""}`}
      format={(x) => (load ? x.toFixed(2) : cpuText(x))}
      tick={(x) => (load ? String(Number(x.toFixed(2))) : `${short(x)}%`)}
      level={load && cores ? { value: cores, label: "All cores" } : undefined}
    />
  )
}

function Memory(p: Shared) {
  const n = p.m.now ?? {}
  const [asked, setMetric] = React.useState<Metric>("memory")
  const swap = asked === "swap" && !!n.swap_total
  const [used, all] = swap ? [n.swap, n.swap_total] : [n.memory, n.memory_total]
  const part = share(n.memory, n.memory_total)
  const small = (all ?? GB) < GB
  return (
    <Graph
      {...p}
      title="Memory"
      looks={n.swap_total ? [{ id: "memory", name: "Memory" }, { id: "swap", name: "Swap" }] : undefined}
      metric={swap ? "swap" : "memory"}
      onMetric={setMetric}
      value={inWords(used, size)}
      of={all ? `of ${size(all)}` : undefined}
      foot={swap ? "Memory that was moved to the disk" : part !== undefined && `${part}% in use. ${n.swap_total ? `Swap ${size(n.swap ?? 0)} of ${size(n.swap_total)}` : "This server has no swap"}`}
      unit={small ? MB : GB}
      format={size}
      tick={(x) => `${short(x)} ${small ? "MB" : "GB"}`}
      level={all ? { value: all, label: "All there is" } : undefined}
    />
  )
}

function Disk(p: Shared) {
  const n = p.m.now ?? {}
  const [metric, setMetric] = React.useState<Metric>("disk")
  const io = metric === "io"
  const d = mainDisk(p.m)
  const others = otherDisks(p.m)
  const tone = d && p.m.state !== "off" ? diskTone(d) : "ok"
  const soon = d?.full_in_days
  return (
    <Graph
      {...p}
      title="Disk"
      looks={[{ id: "disk", name: "Space" }, { id: "io", name: "Activity" }]}
      metric={metric}
      onMetric={setMetric}
      value={io ? inWords(n.read, rate) : inWords(d?.used, size)}
      of={io ? "read" : d && `of ${size(d.size)}`}
      foot={
        io ? (
          <Two a="Read" b="Written" now={inWords(n.write, rate)} />
        ) : (
          d && (
            <>
              {diskFull(d)}% full
              {tone !== "ok" && soon ? (
                <>
                  , <span className={tone === "bad" ? "text-bad-text" : "text-warn-text"}>full in {days(soon)}</span>
                </>
              ) : (
                !!d.per_day && d.per_day > 0 && `, ${size(d.per_day)} more a day`
              )}
            </>
          )
        )
      }
      unit={io ? MB : GB}
      format={io ? rate : size}
      tick={(x) => `${short(x)} ${io ? "MB" : "GB"}`}
      level={io || !d ? undefined : { value: d.size, label: "All there is" }}
      names={io ? ["Read", "written"] : undefined}
    >
      {!io && others.length > 0 && (
        <ul aria-label="Other disks" className="mt-3 flex flex-col gap-2 border-t pt-3 text-xs">
          {others.map((x) => (
            <li key={x.mount} className="grid grid-cols-[minmax(0,1fr)_4rem_auto] items-center gap-3">
              <span className="font-mono wrap-anywhere">{visibleText(x.mount)}</span>
              <Meter value={diskFull(x)} label={`Disk ${x.mount}`} tone={p.old ? "idle" : diskTone(x)} />
              <span className="text-right text-muted-foreground tabular-nums">
                {size(x.used)} of {size(x.size)}
              </span>
            </li>
          ))}
        </ul>
      )}
    </Graph>
  )
}

function Two({ a, b, now }: { a: string; b: string; now: string }) {
  return (
    <span className="flex h-5 items-center gap-x-3">
      <span className="inline-flex items-center gap-1.5">
        <span className="h-0.5 w-3 rounded bg-[var(--chart-line)]" aria-hidden />
        {a}
      </span>
      <span className="inline-flex items-center gap-1.5">
        <span className="h-0.5 w-3 rounded bg-muted-foreground" aria-hidden />
        {b}, {now}
      </span>
    </span>
  )
}

function Network(p: Shared) {
  const n = p.m.now ?? {}
  const q = useQuery<MonitorHistory>(monitorKeys.history(p.m.host, p.range), { pollMs: historyPoll(p.range) })
  // The scale is in what gives round steps for the highest.
  const big = React.useMemo(() => Math.max(0, ...(q.data?.net_in ?? []).map((x) => x ?? 0), ...(q.data?.net_out ?? []).map((x) => x ?? 0)) > 0.7 * MB, [q.data])
  return (
    <Graph
      {...p}
      title="Network"
      metric="net"
      value={inWords(n.net_in, rate)}
      of="in"
      foot={<Two a="In" b="Out" now={inWords(n.net_out, rate)} />}
      unit={big ? MB : 1024}
      format={rate}
      tick={(x) => `${short(x)} ${big ? "MB" : "KB"}`}
      names={["In", "out"]}
    />
  )
}

// OneContainer is the charts of one of the containers, with its limit.
export function OneContainer({ c, ...p }: Shared & { c: MonitorContainer }) {
  const { places } = usePlaces()
  const heading = React.useRef<HTMLHeadingElement>(null)
  // Whoever picked it with the keyboard is taken along.
  React.useEffect(() => heading.current?.focus({ preventScroll: true }), [])
  const name = visibleText(c.name)
  const last = p.moments.find((x) => x.container === c.name && x.on !== "all" && x.on.includes("memory"))
  const part = share(c.memory, c.limit || undefined)
  return (
    <section aria-label={name} className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 ref={heading} tabIndex={-1} className="flex min-w-0 flex-wrap items-baseline gap-x-2 text-base font-medium tracking-tight outline-none">
          <span className="wrap-anywhere">{name}</span>
          <span className="text-sm font-normal text-muted-foreground">on {p.m.host}</span>
        </h2>
        <div className="flex items-center gap-2">
          {places?.some((x) => x.at === p.m.host) && (
            <Button asChild variant="outline" size="sm">
              <Link href={containerPath(c.name, p.m.host)}>Open in Docker</Link>
            </Button>
          )}
          <Button variant="ghost" size="sm" onClick={() => {
              // Back to its line in the list.
              document.querySelector<HTMLElement>("[data-picked=true]")?.focus({ preventScroll: true })
              setSearchParams({ container: undefined })
            }}
          >
            <XIcon data-icon="inline-start" />
            Whole server
          </Button>
        </div>
      </div>
      <div className="grid gap-4 lg:grid-cols-2">
        <Graph {...p} container={c.name} title="CPU" metric="cpu" value={inWords(c.cpu, cpuText)} of={p.m.cores ? `of the server's ${plural(p.m.cores, "core")}` : "of the server"} foot={c.running === false ? "It does not run now" : undefined} format={cpuText} tick={(x) => `${short(x)}%`} />
        <Graph
          {...p}
          container={c.name}
          title="Memory"
          metric="memory"
          value={inWords(c.memory, size)}
          of={c.limit ? `of ${size(c.limit)}` : ""}
          foot={
            c.kills ? (
              <span className="text-bad-text">
                Ended {c.kills === 1 ? "once" : `${c.kills} times`} for lack of memory{last && `, last ${timeAgo(new Date(last.at).toISOString(), p.now)}`}
              </span>
            ) : part !== undefined ? (
              `${part}% of its limit`
            ) : (
              "No limit"
            )
          }
          unit={MB}
          format={size}
          tick={(x) => `${Math.round(x)} MB`}
          level={c.limit ? { value: c.limit, label: "Limit" } : undefined}
        />
      </div>
    </section>
  )
}
