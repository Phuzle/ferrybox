// Docker > Overview: does it work, what is filling up, and who uses it.

import * as React from "react"
import { isUp } from "@/docker/container-actions"
import { ChevronRightIcon } from "lucide-react"

import { LineChart } from "@/components/line-chart"
import { Nothing, PageHeader, Section } from "@/components/page"
import { Segments } from "@/components/segments"
import { State, Why } from "@/components/state"
import { Button } from "@/components/ui/button"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { DockerPage, fullTone, Meter, percent, size } from "@/docker/bits"
import { DAY, GB, HOUR, now, series, type VM } from "@/docker/data"
import { live, useDocker, type DockerState } from "@/docker/store"
import { timeAgo } from "@/lib/format"
import { Link, rowLink } from "@/lib/router"
import { byTone } from "@/lib/tone"

function answer(s: DockerState): React.ReactNode {
  const open = s.alerts.filter((a) => !a.ended).length
  if (s.demo === "loading") return undefined
  if (!live(s)) return s.demo === "stopped" ? undefined : <State tone="bad">Not answering</State>
  return open > 0 ? <State tone="warn">{open === 1 ? "1 thing needs a look" : `${open} things need a look`}</State> : <State tone="ok">All fine</State>
}

const spans = [
  { id: "1h", name: "1 h", ms: HOUR },
  { id: "24h", name: "24 h", ms: DAY },
  { id: "7d", name: "7 d", ms: 7 * DAY },
  { id: "30d", name: "30 d", ms: 30 * DAY },
] as const
type Span = (typeof spans)[number]["id"]

export function OverviewPage() {
  const s = useDocker()
  const running = s.containers.filter(isUp).length
  return (
    <DockerPage
      what="Docker"
      header={<PageHeader title="Docker" badges={answer(s)} summary={live(s) && s.containers.length > 0 ? `${running} of ${s.containers.length} containers running, through Colima` : undefined} />}
    >
      {s.demo === "fault" || s.demo === "stopped" ? null : <Room vm={s.vm} known={live(s)} />}
      {s.demo === "stopped" ? null : <Look s={s} />}
      {s.containers.length === 0 ? (
        <Nothing>No containers yet. <Link href="/docker/containers?new=run" className="text-foreground underline underline-offset-4">Run one</Link>, or start one with docker or docker compose as usual: it shows up here by itself.</Nothing>
      ) : live(s) || s.demo === "unreachable" ? (
        <>
          <MemoryChart s={s} />
          <Users s={s} />
        </>
      ) : null}
    </DockerPage>
  )
}

// Room: the three things that run out.
function Room({ vm, known }: { vm: VM; known: boolean }) {
  const parts: [string, number, string][] = [
    ["Memory", percent(vm.memoryUsed, vm.memory), `${size(vm.memoryUsed)} of ${size(vm.memory)}`],
    ["Processor", vm.cpu, `${vm.cpu}% of ${vm.cpus} cores`],
    ["Disk", percent(vm.diskUsed, vm.disk), `${size(vm.diskUsed)} of ${size(vm.disk)}`],
  ]
  return (
    <dl className="grid grid-cols-1 gap-x-10 gap-y-5 sm:grid-cols-3">
      {parts.map(([label, p, words]) => (
        <div key={label} className="min-w-0">
          <dt className="flex justify-between gap-2 text-muted-foreground">
            {label}
            {!known && <span>2 min ago</span>}
          </dt>
          <dd className="mt-1 mb-2 tabular-nums">{words}</dd>
          <Meter value={p} label={label} tone={known ? fullTone(p) : "idle"} />
        </div>
      ))}
    </dl>
  )
}

function Look({ s }: { s: DockerState }) {
  // A container's own trouble is not known while Docker does not answer.
  const open = live(s) ? s.alerts.filter((a) => !a.ended) : []
  if (open.length === 0) return null
  return (
    <Section title="Needs a look" plain actions={<Button asChild variant="ghost" size="sm"><Link href="/docker/alerts">All alerts</Link></Button>}>
      <ul className="flex flex-col border-t">
        {[...open].sort((a, b) => byTone(a.tone, b.tone)).map((a) => (
          <li key={a.id} className="border-b">
            <Link href={`/docker/alerts/${a.id}`} className="group flex min-h-12 items-center gap-4 py-2 outline-none focus-visible:ring-2 focus-visible:ring-ring">
              <span className="min-w-0 flex-1">
                <State tone={a.tone} className="font-medium whitespace-normal">{a.title}</State>
                <span className="mt-0.5 block pl-4 text-xs text-muted-foreground">{a.body}</span>
              </span>
              <span className="shrink-0 text-xs text-muted-foreground">{timeAgo(new Date(a.at).toISOString())}</span>
              <ChevronRightIcon className="size-4 shrink-0 text-muted-foreground" aria-hidden />
            </Link>
          </li>
        ))}
      </ul>
    </Section>
  )
}

function MemoryChart({ s }: { s: DockerState }) {
  const [span, setSpan] = React.useState<Span>("24h")
  const ms = spans.find((x) => x.id === span)!.ms
  const calm = s.demo === "calm"
  const values = React.useMemo(() => {
    // The connection was lost two days ago for 18 minutes: a hole in 7 d.
    const gap = span === "7d" ? ([0.706, 0.716] as [number, number]) : undefined
    const line = series(`vm${span}`, s.vm.memoryUsed, { grow: calm || span === "1h" ? 0.05 : 0.4, noise: 0.05, gap })
    // In GB, so that the scale has round steps.
    return line.map((v, i) => (v === null || (s.demo === "unreachable" && span === "1h" && i > 277) ? null : v / GB))
  }, [span, calm, s.vm.memoryUsed, s.demo])
  return (
    <Section title="Memory in use" plain actions={<Segments label="Time" value={span} options={[...spans]} onPick={setSpan} />}>
      <LineChart values={values} from={now - ms} to={now} bottom={0} height={200} format={(v) => size(v * GB)} tick={(v) => `${v} GB`} label="Memory all containers use together" level={{ value: s.vm.memory / GB, label: "All there is" }} gap="Docker could not be reached" />
    </Section>
  )
}

function Users({ s }: { s: DockerState }) {
  const [by, setBy] = React.useState<"mem" | "cpu">("mem")
  const top = s.containers.filter((c) => c.state !== "stopped").sort((a, b) => b[by] - a[by]).slice(0, 5)
  const known = live(s)
  return (
    <Section title="Biggest users" plain actions={<Segments label="Order by" value={by} options={[{ id: "mem", name: "Memory" }, { id: "cpu", name: "Processor" }]} onPick={setBy} />}>
      <Table aria-label="Biggest users">
        <TableHeader>
          <TableRow>
            <TableHead>Container</TableHead>
            <TableHead className="hidden sm:table-cell">Project</TableHead>
            <TableHead className="text-right">Processor</TableHead>
            <TableHead className="text-right">Memory</TableHead>
            <TableHead className="hidden text-right md:table-cell">Limit</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {top.map((c) => (
            <TableRow key={c.name} {...rowLink(`/docker/containers/${c.name}`)} className={known ? undefined : "text-muted-foreground"}>
              <TableCell>
                <Link href={`/docker/containers/${c.name}`} className="font-medium">{c.name}</Link>
                {known && c.mem > 4 * GB && <Why text={c.why} />}
              </TableCell>
              <TableCell className="hidden text-muted-foreground sm:table-cell">{c.project ?? "None"}</TableCell>
              <TableCell className="text-right tabular-nums">{c.cpu}%</TableCell>
              <TableCell className="text-right tabular-nums">{size(c.mem)}</TableCell>
              <TableCell className="hidden text-right text-muted-foreground tabular-nums md:table-cell">{c.memLimit ? size(c.memLimit) : "No limit"}</TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
      <Button asChild variant="ghost" className="self-start text-muted-foreground">
        <Link href="/docker/containers">All {s.containers.length} containers</Link>
      </Button>
    </Section>
  )
}
