// One container (/docker/containers/:name): how it is, what it uses, its log
// and its settings. The tab is in the address (?tab=logs).

import * as React from "react"
import { CopyIcon, CopyPlusIcon, EllipsisIcon, GaugeIcon, PlayIcon, RotateCwIcon, SquareIcon, Trash2Icon } from "lucide-react"

import { LineChart } from "@/components/line-chart"
import { Facts, Failed, Field, Nothing, PageHeader, Reading, Section } from "@/components/page"
import { Segments } from "@/components/segments"
import { Button } from "@/components/ui/button"
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu"
import { copyText } from "@/lib/actions"
import { blocked, cores, cpuNow, cpuText, drawn, gapOf, GB, isUp, live, MB, memNow, percent, published, size, statesKnown, suggestMemory, whyOf, wordOf, isFinished, type DockerView, type Metric } from "@/lib/docker"
import { containerPath, containersPath, likePath, type Container, type ContainerDetail, type RestartRule, type Series } from "@/lib/docker-api"
import { pageAt, placeName } from "@/lib/docker-place"
import { timeAgo } from "@/lib/format"
import { Link, navigate, setSearchParams, useSearchParam } from "@/lib/router"
import { useDocker } from "@/lib/use-docker"
import { usePlace } from "@/lib/use-place"
import { useQuery } from "@/lib/use-query"
import { ContainerState, DockerPage, quietLink } from "@/pages/docker/bits"
import { useContainerActions, useRemove, type ContainerActions } from "@/pages/docker/container-actions"
import { ContainerLogs } from "@/pages/docker/container-logs"
import { ContainerSetupView } from "@/pages/docker/container-setup"
import { historyPoll, ranges } from "@/pages/docker/ranges"
import { RulesAbout } from "@/pages/docker/rules-about"
import { useAppOf } from "@/components/host-apps"
import { appPath } from "@/pages/apps/bits"

type Tab = "overview" | "logs" | "details"
const tabs: { id: Tab; name: string }[] = [
  { id: "overview", name: "Overview" },
  { id: "logs", name: "Logs" },
  { id: "details", name: "Details" },
]

const restarts: Record<RestartRule, string> = {
  always: "Always starts again",
  "unless-stopped": "Starts again, unless you stopped it",
  "on-failure": "Starts again only after a failure",
  no: "Does not start again by itself",
}

export function ContainerPage({ name }: { name: string }) {
  const p = usePlace()
  const v = useDocker()
  const detail = useQuery<ContainerDetail>(p.keys.container(name), { pollMs: 5_000 })
  const { act, dialogs } = useContainerActions(v.containers)
  const asked = useSearchParam("tab")
  const tab = tabs.find((t) => t.id === asked)?.id ?? "overview"
  // The list is what every page shows; its own answer is there first for one
  // that was only just made.
  const c = v.containers.find((x) => x.name === name) ?? (detail.error ? undefined : detail.data)

  if (!c)
    return (
      <DockerPage v={v} header={<PageHeader title={name} />} what="the container">
        {detail.loading ? (
          <Reading what="the container" />
        ) : (
          <Nothing>
            There is no container with this name. It may have been removed.{" "}
            <Link href={p.to(containersPath)} className={quietLink}>
              All containers
            </Link>
          </Nothing>
        )}
      </DockerPage>
    )

  return (
    <DockerPage v={v} what="the container" header={<PageHeader title={c.name} summary={!v.loading && <Summary v={v} c={c} />} actions={<Actions v={v} c={c} act={act} />} />}>
      <Segments label="What to show" value={tab} options={tabs} onPick={(t) => setSearchParams({ tab: t === "overview" ? undefined : t })} />
      {tab === "logs" ? (
        <ContainerLogs key={c.name} v={v} c={c} />
      ) : tab === "details" ? (
        <ContainerSetupView c={c} setup={detail.data?.setup} error={detail.data ? undefined : detail.error} onRetry={() => void detail.refresh()} />
      ) : (
        <Overview v={v} c={c} act={act} />
      )}
      {dialogs}
    </DockerPage>
  )
}

// Summary is its state and why, in one line.
function Summary({ v, c }: { v: DockerView; c: Container }) {
  const why = blocked(v)
  return (
    <span className="flex flex-wrap items-baseline gap-x-2">
      <ContainerState v={v} c={c} />
      <span className="min-w-0">
        {!statesKnown(v) ? `Last known: ${wordOf(c).toLowerCase()}. ${why}` : why ? (v.health === "stopped" ? `${why} Start it to use this container.` : why) : whyOf(c)}
        {live(v) && c.state === "restarting" && (
          <>
            {". "}
            <Link href={containerPath(c.name, v.place, "logs")} className={quietLink}>
              See its log
            </Link>
          </>
        )}
      </span>
    </span>
  )
}

function Actions({ v, c, act }: { v: DockerView; c: Container; act: ContainerActions }) {
  const why = blocked(v)
  const off = !!why
  const p = usePlace()
  // Not when one has gone to another page meanwhile.
  const own = containerPath(c.name, p.at).split("?")[0]
  const remove = useRemove(c.name, () => window.location.pathname === own && pageAt() === p.at && navigate(p.to(containersPath)))
  return (
    <>
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button variant="ghost" size="icon" aria-label={`More for ${c.name}`}>
            <EllipsisIcon />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end" className="w-auto max-w-[min(20rem,calc(100vw-2rem))] min-w-52">
          <DropdownMenuItem disabled={off} onSelect={() => act.limits(c)}>
            <GaugeIcon />
            Change limits
          </DropdownMenuItem>
          <DropdownMenuItem disabled={off} onSelect={() => navigate(p.to(likePath(c.name)))}>
            <CopyPlusIcon />
            Run another like this
          </DropdownMenuItem>
          <DropdownMenuItem onSelect={() => void copyText(c.name, "the name")}>
            <CopyIcon />
            Copy its name
          </DropdownMenuItem>
          <DropdownMenuSeparator />
          <DropdownMenuItem variant="destructive" disabled={off || c.state !== "stopped" || remove.busy} onSelect={remove.open}>
            <Trash2Icon />
            Remove
          </DropdownMenuItem>
          {(why || c.state !== "stopped") && <p className="px-2 py-1.5 text-xs text-muted-foreground">{why ?? "Stop it first to remove it."}</p>}
        </DropdownMenuContent>
      </DropdownMenu>
      {c.state === "stopped" ? (
        <Button disabled={off} title={why} onClick={() => act.start(c)}>
          <PlayIcon data-icon="inline-start" />
          {isFinished(c) ? "Run it again" : "Start"}
        </Button>
      ) : (
        <>
          <Button variant="outline" disabled={off} title={why} onClick={() => act.stop(c)}>
            <SquareIcon data-icon="inline-start" />
            Stop
          </Button>
          <Button disabled={off} title={why} onClick={() => act.restart(c)}>
            <RotateCwIcon data-icon="inline-start" />
            Restart
          </Button>
        </>
      )}
      {remove.dialog}
    </>
  )
}

function Overview({ v, c, act }: { v: DockerView; c: Container; act: ContainerActions }) {
  const p = usePlace()
  const where = placeName(p.at)
  const why = blocked(v)
  const ports = published(c)
  // MOCKUP (T-109): the app it belongs to, by its label.
  const app = useAppOf(c.name)
  const facts: [string, React.ReactNode][] = [["Image", <span key="image" className="wrap-anywhere">{c.image}</span>]]
  if (app)
    facts.unshift([
      "App",
      <Link key="app" href={appPath(app.app, undefined, app.env)} className={quietLink}>
        {app.app}, {app.service}{app.version ? `, version ${app.version}` : ""}
      </Link>,
    ])
  if (ports.length) facts.push([ports.length > 1 ? `Ports on ${where}` : `Port on ${where}`, `${ports.join(", ")}${c.ports.some((p) => p.host && p.open) ? ", for other computers too" : ""}`])
  if (statesKnown(v) && v.health !== "stopped" && Date.parse(c.since) > 0) facts.push([isFinished(c) ? "Finished" : c.state === "stopped" ? "Stopped" : "Started", timeAgo(c.since)])
  if (c.project)
    facts.push([
      "Project",
      <Link key="project" href={p.to(`${containersPath}?project=${encodeURIComponent(c.project)}`)} className={quietLink}>
        {c.project}
      </Link>,
    ])
  facts.push(["If it ends", restarts[c.restart] ?? c.restart])

  const needed = v.containers.filter((o) => o.depends_on.includes(c.name)).map((o) => o.name)
  const suggested = suggestMemory(c, v.machine)
  return (
    <>
      <Facts items={facts} />
      <UsageChart v={v} c={c} />
      <Section
        title="Limits"
        actions={
          <Button variant="outline" disabled={!!why} title={why} onClick={() => act.limits(c)}>
            Change limits
          </Button>
        }
      >
        <Field label="Memory">
          {c.mem_limit ? `${size(c.mem_limit)}${memNow(c) ? `, ${percent(memNow(c), c.mem_limit)}% of it in use` : ""}` : v.machine ? `No limit, it may use all ${size(v.machine.memory)}` : "No limit"}
          {!c.mem_limit && suggested && <span className="block text-muted-foreground">Suggested: {size(suggested)}</span>}
        </Field>
        <Field label="CPU">{c.cpu_limit ? `${cores(c.cpu_limit)}${v.machine ? ` of ${v.machine.cpus}` : ""}` : v.machine ? `No limit, it may use all ${v.machine.cpus} cores` : "No limit"}</Field>
      </Section>
      {(c.depends_on.length > 0 || needed.length > 0) && (
        <Section title="Works with">
          {c.depends_on.length > 0 && <Field label="Depends on"><Others v={v} names={c.depends_on} /></Field>}
          {needed.length > 0 && <Field label="Needed by"><Others v={v} names={needed} /></Field>}
        </Section>
      )}
      <RulesAbout c={c} />
      <Section title="Network and disk">
        {isUp(c) && !why && c.usage && <Field label="Network">{size(c.usage.net_in)} in and {size(c.usage.net_out)} out each second</Field>}
        <Field label="Written inside it">{size(c.written)}</Field>
        {c.log_size !== undefined && (
          <Field label="Log">
            <Link href={containerPath(c.name, p.at, "logs")} className={quietLink}>
              {size(c.log_size)}
            </Link>
            <span className="text-muted-foreground">{c.log_cap ? `, kept under ${size(c.log_cap)}` : ", no size limit"}</span>
          </Field>
        )}
      </Section>
    </>
  )
}

// Others are containers by name, each a link with its state.
function Others({ v, names }: { v: DockerView; names: string[] }) {
  return (
    <ul className="flex flex-col gap-1.5">
      {names.map((n) => {
        const o = v.containers.find((x) => x.name === n)
        return (
          <li key={n} className="flex flex-wrap items-baseline gap-x-4">
            {o ? <Link href={containerPath(n, v.place)} className={quietLink}>{n}</Link> : n}
            {o ? <ContainerState v={v} c={o} /> : <span className="text-muted-foreground">Removed</span>}
          </li>
        )
      })}
    </ul>
  )
}

// UsageChart is the page's one chart: its CPU or its memory, with its limit.
function UsageChart({ v, c }: { v: DockerView; c: Container }) {
  const { keys } = usePlace()
  const metric: Metric = useSearchParam("show") === "cpu" ? "cpu" : "memory"
  const askedRange = useSearchParam("range")
  const range = ranges.find((r) => r.id === askedRange) ?? ranges[1]
  const pollMs = historyPoll(range.id)
  const history = useQuery<Series>(keys.history(range.id, c.name), { pollMs })
  // The machine's, to tell a container that did not run from nobody measuring.
  const machine = useQuery<Series>(keys.history(range.id), { pollMs })
  const cpu = metric === "cpu"
  const limit = cpu ? c.cpu_limit && c.cpu_limit * 100 : c.mem_limit
  const d = history.data && drawn(history.data, metric)
  // Round numbers on the scale: GB from about one on, MB below it.
  const top = Math.max(limit ?? 0, ...(d?.values ?? []).map((x) => x ?? 0))
  const unit = cpu ? 1 : top >= 0.9 * GB ? GB : MB
  const current = isUp(c) && live(v) && c.usage ? (cpu ? `${cpuText(cpuNow(c))} of one core now` : `${size(memNow(c))} now`) : undefined
  return (
    <Section
      plain
      title={cpu ? "CPU" : "Memory"}
      note={[current, limit ? `dotted line: limit ${cpu ? cores(limit / 100) : size(limit)}` : "no limit"].filter(Boolean).join(", ")}
      actions={
        <>
          <Segments label="What to show in the chart" value={metric} options={[{ id: "cpu", name: "CPU" }, { id: "memory", name: "Memory" }]} onPick={(m) => setSearchParams({ show: m === "cpu" ? m : undefined }, { replace: true })} />
          <Segments label="How far back" value={range.id} options={ranges} onPick={(r) => setSearchParams({ range: r === "24h" ? undefined : r }, { replace: true })} />
        </>
      }
    >
      {d ? (
        <LineChart
          values={d.values.map((x) => (x === null ? null : x / unit))}
          from={d.from}
          to={d.to}
          format={(x) => (cpu ? cpuText(x) : size(x * unit))}
          tick={(x) => (cpu ? `${Number(x.toFixed(1))}%` : `${Number(x.toFixed(2))} ${unit === GB ? "GB" : "MB"}`)}
          bottom={0}
          height={200}
          points={400}
          gap={(at) => gapOf(d.from + at * (d.to - d.from), machine.data)}
          empty={d.values.some((x) => x !== null) || v.containers.every((o) => o.name !== c.name) ? "Not enough data yet" : "It did not run in this time"}
          level={limit ? { value: limit / unit, label: "Limit" } : undefined}
          label={`${cpu ? "CPU" : "Memory"} of ${c.name}, ${range.words}`}
        />
      ) : history.error ? (
        <Failed title="Could not read the history" error={history.error} onRetry={() => void history.refresh()} />
      ) : (
        <Reading what="the history" rows={4} />
      )}
    </Section>
  )
}
