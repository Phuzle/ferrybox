// Docker > Overview: does it work, what is filling up, and who uses it.

import * as React from "react"
import { ChevronRightIcon, PlusIcon } from "lucide-react"

import { LineChart } from "@/components/line-chart"
import { Failed, Nothing, PageHeader, Reading, Section } from "@/components/page"
import { Segments } from "@/components/segments"
import { State, Why } from "@/components/state"
import { Button } from "@/components/ui/button"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { asOf, cpuNow, cpuText, drawn, fullTone, GB, live, looksOf, memNow, percent, runningText, size, whyOf, type DockerView, type Look } from "@/lib/docker"
import { cleanupPath, containerPath, containersPath, runPath, type HistoryRange, type Machine, type Series } from "@/lib/docker-api"
import { alertsPath, withAlerts } from "@/lib/docker-alerts"
import { placeName } from "@/lib/docker-place"
import { plural } from "@/lib/format"
import { Link, rowLink, setSearchParams } from "@/lib/router"
import { useDocker } from "@/lib/use-docker"
import { useAlerts } from "@/lib/use-docker-alerts"
import { usePlace } from "@/lib/use-place"
import { usePlaces } from "@/lib/use-places"
import { useQuery } from "@/lib/use-query"
import { DockerPage, Meter, quietLink } from "@/pages/docker/bits"
import { PlacesTable } from "@/pages/docker/places-table"
import { historyPoll, ranges } from "@/pages/docker/ranges"
import { ServerMenu } from "@/pages/docker/server-actions"

export function DockerOverviewPage() {
  const p = usePlace()
  const v = useDocker()
  const { places } = usePlaces()
  const alerts = useAlerts().data
  const looks = live(v) ? withAlerts(looksOf(v), alerts?.open, p.at) : []
  const n = v.containers.length
  const summary = live(v) && n > 0 ? `${runningText(v.containers)}${v.status?.provider === "colima" ? ", through Colima" : ""}` : undefined
  // With Docker off there is nothing in use.
  const last = v.health !== "stopped" && (live(v) || !v.place || !!v.machine)
  const badges = <Answer v={v} looks={looks.length} />
  const servers = places?.filter((x) => x.at).length ?? 0
  // With servers, this computer's overview begins with all of them.
  const header =
    p.server || servers === 0 ? (
      <PageHeader title="Docker" badges={badges} summary={summary} actions={p.server && <ServerMenu at={p.at} />} />
    ) : (
      <>
        <PageHeader
          title="Docker"
          summary={`On ${placeName("")} and ${plural(servers, "server")}`}
          actions={
            <Button variant="outline" onClick={() => setSearchParams({ new: "server" })}>
              <PlusIcon data-icon="inline-start" />
              Add a server
            </Button>
          }
        />
        <PlacesTable places={places!} />
        <div className="mt-4">
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
            <h2 className="text-lg font-medium tracking-[-0.01em] first-letter:uppercase">{placeName("")}</h2>
            {badges}
          </div>
          {summary && <p className="mt-0.5 text-muted-foreground">{summary}</p>}
        </div>
      </>
    )
  return (
    <DockerPage v={v} what="Docker" header={header}>
      {v.machine && last && <Room m={v.machine} at={live(v) ? undefined : v.status?.at} />}
      {looks.length > 0 && <Looks looks={looks} />}
      {n === 0 && live(v) ? (
        <Nothing>
          No containers yet.{" "}
          <Link href={p.to(runPath)} className={quietLink}>
            Run one
          </Link>
          , or start one with docker or docker compose as usual: it shows up here by itself.
        </Nothing>
      ) : (
        last && (
          <>
            <MemoryChart machine={v.machine} />
            {n > 0 && <Users v={v} />}
          </>
        )
      )}
    </DockerPage>
  )
}

function Answer({ v, looks }: { v: DockerView; looks: number }) {
  if (v.loading || v.health === "absent" || v.health === "stopped") return null
  if (!live(v)) return <State tone="bad">{v.health === "no_permission" ? "No permission" : v.place && v.health === "unreachable" ? "Can't be reached" : "Not answering"}</State>
  return looks > 0 ? <State tone="warn">{looks === 1 ? "1 thing needs a look" : `${looks} things need a look`}</State> : <State tone="ok">All fine</State>
}

// Room: the three things that run out. at is when they were read, while that
// is not now.
function Room({ m, at }: { m: Machine; at?: string }) {
  const place = usePlace()
  const parts: [string, number, string][] = [
    [m.containers_only ? "Memory of the containers" : "Memory", percent(m.memory_used, m.memory), `${size(m.memory_used)} of ${size(m.memory)}`],
    [m.containers_only ? "Processor time of the containers" : "Processor", m.cpu, `${cpuText(m.cpu)} of ${m.cpus} cores`],
  ]
  if (m.disk && m.disk_used !== undefined) parts.push(["Disk", percent(m.disk_used, m.disk), `${size(m.disk_used)} of ${size(m.disk)}`])
  return (
    <dl className="grid grid-cols-1 gap-x-10 gap-y-5 sm:grid-cols-3">
      {parts.map(([label, p, words]) => (
        <div key={label} className="min-w-0">
          <dt className="flex justify-between gap-2 text-muted-foreground">
            {label}
            {at && <span>At {asOf(at)}</span>}
          </dt>
          <dd className="mt-1 mb-2 tabular-nums">{words}</dd>
          <dd>
            <Meter value={p} label={label} tone={at ? "idle" : fullTone(p)} />
          </dd>
          {label === "Disk" && !at && fullTone(p) !== "ok" && (
            <dd className="mt-2">
              <Link href={place.to(cleanupPath)} className={quietLink}>
                See what can be freed
              </Link>
            </dd>
          )}
        </div>
      ))}
    </dl>
  )
}

// How many show at first, the worst of them.
const fewLooks = 6

function Looks({ looks }: { looks: Look[] }) {
  const p = usePlace()
  const [all, setAll] = React.useState(false)
  const shown = all || looks.length <= fewLooks + 2 ? looks : looks.slice(0, fewLooks)
  return (
    <Section
      title="Needs a look"
      plain
      actions={
        <Button asChild variant="ghost" className="text-muted-foreground">
          <Link href={p.to(alertsPath)}>All alerts</Link>
        </Button>
      }
    >
      <ul className="flex flex-col border-t">
        {shown.map((l) => (
          <li key={l.id} className="border-b">
            <Link href={l.href} className="group flex min-h-12 items-center gap-4 py-2 outline-none focus-visible:ring-2 focus-visible:ring-ring">
              <span className="min-w-0 flex-1">
                <State tone={l.tone} className="font-medium wrap-anywhere whitespace-normal">
                  {l.title}
                </State>
                <span className="mt-0.5 block pl-4 text-xs text-muted-foreground">{l.body}</span>
              </span>
              <ChevronRightIcon className="size-4 shrink-0 text-muted-foreground" aria-hidden />
            </Link>
          </li>
        ))}
      </ul>
      {looks.length > shown.length && (
        <Button variant="ghost" className="self-start text-muted-foreground" onClick={() => setAll(true)}>
          Show {looks.length - shown.length} more
        </Button>
      )}
    </Section>
  )
}

function MemoryChart({ machine }: { machine?: Machine }) {
  const [range, setRange] = React.useState<HistoryRange>("24h")
  const { keys, at } = usePlace()
  const history = useQuery<Series>(keys.history(range), { pollMs: historyPoll(range) })
  const d = history.data && drawn(history.data, "memory")
  return (
    <Section title={machine?.containers_only ? "Memory of the containers" : "Memory in use"} plain actions={<Segments label="Time" value={range} options={ranges} onPick={setRange} />}>
      {d ? (
        // In GB, so that the scale has round steps.
        <LineChart
          values={d.values.map((x) => (x === null ? null : x / GB))}
          from={d.from}
          to={d.to}
          bottom={0}
          height={200}
          points={400}
          format={(x) => size(x * GB)}
          tick={(x) => `${Number(x.toFixed(2))} GB`}
          label={at ? `Memory of the containers on ${at}` : "Memory in use on the machine Docker runs on"}
          level={machine && { value: machine.memory / GB, label: "All there is" }}
          gap="Not measured"
        />
      ) : history.error ? (
        <Failed title="Could not read the history" error={history.error} onRetry={() => void history.refresh()} />
      ) : (
        <Reading what="the history" rows={4} />
      )}
    </Section>
  )
}

function Users({ v }: { v: DockerView }) {
  const p = usePlace()
  const [by, setBy] = React.useState<"mem" | "cpu">("mem")
  const uses = by === "mem" ? memNow : cpuNow
  const top = v.containers.filter((c) => c.usage).sort((a, b) => uses(b) - uses(a) || a.name.localeCompare(b.name)).slice(0, 5)
  const known = live(v)
  return (
    <Section title="Biggest users" plain actions={<Segments label="Order by" value={by} options={[{ id: "mem", name: "Memory" }, { id: "cpu", name: "Processor" }]} onPick={setBy} />}>
      {top.length === 0 ? (
        <Nothing>None of them runs</Nothing>
      ) : (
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
              <TableRow key={c.id} {...rowLink(containerPath(c.name, v.place))}>
                <TableCell className="whitespace-normal">
                  <Link href={containerPath(c.name, v.place)} className="font-medium wrap-anywhere underline-offset-4 hover:underline">
                    {c.name}
                  </Link>
                  {known && <Why text={whyOf(c)} />}
                </TableCell>
                <TableCell className="hidden text-muted-foreground sm:table-cell">{c.project ?? "None"}</TableCell>
                <TableCell className={`text-right tabular-nums ${known ? "" : "text-muted-foreground"}`}>{cpuText(cpuNow(c))}</TableCell>
                <TableCell className={`text-right tabular-nums ${known ? "" : "text-muted-foreground"}`}>{size(memNow(c))}</TableCell>
                <TableCell className="hidden text-right text-muted-foreground tabular-nums md:table-cell">{c.mem_limit ? size(c.mem_limit) : "No limit"}</TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}
      <Button asChild variant="ghost" className="self-start text-muted-foreground">
        <Link href={p.to(containersPath)}>{v.containers.length === 1 ? "All containers" : `All ${v.containers.length} containers`}</Link>
      </Button>
    </Section>
  )
}
