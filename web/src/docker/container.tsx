// One container (/docker/containers/:name): how it is, what it uses, its log
// and its settings. The tab is in the address (?tab=logs).

import * as React from "react"
import { CopyIcon, CopyPlusIcon, EllipsisIcon, GaugeIcon, PlayIcon, RotateCwIcon, ShieldCheckIcon, ShieldOffIcon, SquareIcon, TerminalIcon, Trash2Icon } from "lucide-react"
import { toast } from "sonner"

import { LineChart } from "@/components/line-chart"
import { Facts, Field, Nothing, PageHeader, Section } from "@/components/page"
import { Segments } from "@/components/segments"
import { Button } from "@/components/ui/button"
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { ContainerState, DockerPage, percent, size } from "@/docker/bits"
import { blocked, containerPath, isUp, memNow, needsLook, useContainerActions, type ContainerActions } from "@/docker/container-actions"
import { networkOf, setupOf } from "@/docker/container-details"
import { historyOf, outage, rangeMs, ranges, type Metric, type Range } from "@/docker/container-history"
import { cores, suggest } from "@/docker/container-limits"
import { ContainerLogs } from "@/docker/container-logs"
import { likePath } from "@/docker/run-draft"
import { stateWord } from "@/docker/container-row"
import { GB, MB, type Container, type Restart } from "@/docker/data"
import { changeContainer, live, useDocker } from "@/docker/store"
import { copyText } from "@/lib/actions"
import { clock } from "@/lib/chart"
import { timeAgo } from "@/lib/format"
import { Link, navigate, setSearchParams, useSearchParam } from "@/lib/router"

const link = "underline-offset-4 outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring"
const quietLink = "rounded-xs text-foreground underline decoration-muted-foreground/40 underline-offset-4 outline-none hover:decoration-current focus-visible:ring-2 focus-visible:ring-ring"

type Tab = "overview" | "logs" | "details"
const tabs: { id: Tab; name: string }[] = [
  { id: "overview", name: "Overview" },
  { id: "logs", name: "Logs" },
  { id: "details", name: "Details" },
]

const restarts: Record<Restart, string> = {
  always: "Always starts again",
  "unless-stopped": "Starts again, unless you stopped it",
  "on-failure": "Starts again only after a failure",
  no: "Does not start again by itself",
}

export function ContainerPage({ name }: { name: string }) {
  const s = useDocker()
  const { act, dialogs } = useContainerActions()
  const asked = useSearchParam("tab")
  const tab = tabs.find((t) => t.id === asked)?.id ?? "overview"
  const c = s.containers.find((x) => x.name === name)
  // "Set a limit" elsewhere leads right to the dialog.
  const wantsLimits = !!useSearchParam("limits")
  const openLimits = React.useEffectEvent(() => {
    if (c) act.limits(c)
    setSearchParams({ limits: undefined }, { replace: true })
  })
  React.useEffect(() => {
    if (wantsLimits) openLimits()
  }, [wantsLimits])

  if (!c || s.demo === "loading")
    return (
      <DockerPage header={<PageHeader title={name} />} what="the container">
        <Nothing>
          There is no container with this name. It may have been removed.{" "}
          <Link href="/docker/containers" className={quietLink}>
            All containers
          </Link>
        </Nothing>
      </DockerPage>
    )

  return (
    <DockerPage what="the container" header={<PageHeader title={c.name} summary={<Summary c={c} />} actions={<Actions c={c} act={act} />} />}>
      <Segments label="What to show" value={tab} options={tabs} onPick={(t) => setSearchParams({ tab: t === "overview" ? undefined : t })} />
      {tab === "logs" ? <ContainerLogs c={c} /> : tab === "details" ? <Setup c={c} /> : <Overview c={c} act={act} />}
      {dialogs}
    </DockerPage>
  )
}

// Summary is its state and why, in one line.
function Summary({ c }: { c: Container }) {
  const s = useDocker()
  const why = blocked(s)
  const known = live(s) || s.demo === "stopped"
  return (
    <span className="flex flex-wrap items-baseline gap-x-2">
      <ContainerState c={c} />
      <span className="min-w-0">
        {!known ? `Last known: ${stateWord[c.state]}. ${why}` : why ? `${why} Turn it on to use this container.` : c.why}
        {live(s) && c.state === "restarting" && (
          <>
            {". "}
            <Link href={containerPath(c.name, "logs")} className={quietLink}>
              See its log
            </Link>
          </>
        )}
      </span>
    </span>
  )
}

function Actions({ c, act }: { c: Container; act: ContainerActions }) {
  const why = blocked(useDocker())
  const off = !!why
  const protect = () => {
    changeContainer(c.name, { protected: !c.protected })
    toast.success(c.protected ? `Rules may stop ${c.name} now` : `Rules never stop ${c.name} now`)
  }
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
          <DropdownMenuItem disabled={off} onSelect={() => navigate(likePath(c.name))}>
            <CopyPlusIcon />
            Run another like this
          </DropdownMenuItem>
          <DropdownMenuItem onSelect={protect}>
            {c.protected ? <ShieldOffIcon /> : <ShieldCheckIcon />}
            {c.protected ? "Let rules stop it" : "Protect it from rules"}
          </DropdownMenuItem>
          <DropdownMenuItem onSelect={() => void copyText(c.name, "the name")}>
            <CopyIcon />
            Copy its name
          </DropdownMenuItem>
          <DropdownMenuSeparator />
          <DropdownMenuItem variant="destructive" disabled={off || c.state !== "stopped"} onSelect={() => act.remove(c, () => navigate("/docker/containers"))}>
            <Trash2Icon />
            Remove
          </DropdownMenuItem>
          {(why || c.state !== "stopped") && <p className="px-2 py-1.5 text-xs text-muted-foreground">{why ?? "Stop it first to remove it."}</p>}
        </DropdownMenuContent>
      </DropdownMenu>
      <Button variant="outline" disabled={off || !isUp(c)} title={why ?? (isUp(c) ? undefined : "It has to run for that")} onClick={() => act.terminal(c)}>
        <TerminalIcon data-icon="inline-start" />
        <span className="max-sm:sr-only">Open a terminal</span>
      </Button>
      {c.state === "stopped" ? (
        <Button disabled={off} title={why} onClick={() => act.start(c)}>
          <PlayIcon data-icon="inline-start" />
          Start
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
    </>
  )
}

function Overview({ c, act }: { c: Container; act: ContainerActions }) {
  const s = useDocker()
  const why = blocked(s)
  const facts: [string, React.ReactNode][] = [["Image", <span key="image" className="wrap-anywhere">{c.image}</span>]]
  if (c.ports.length) facts.push([c.ports.length > 1 ? "Ports on this Mac" : "Port on this Mac", `${c.ports.join(", ")}${c.shared ? ", for other computers too" : ""}`])
  if (s.demo !== "stopped") facts.push([c.state === "stopped" ? "Stopped" : "Started", timeAgo(new Date(c.since).toISOString())])
  if (c.project)
    facts.push([
      "Project",
      <Link key="project" href={`/docker/containers?project=${encodeURIComponent(c.project)}`} className={link}>
        {c.project}
      </Link>,
    ])
  facts.push(["If it ends", restarts[c.restart]])
  if (c.protected) facts.push(["Protected", "Rules never stop it"])

  const needs = c.dependsOn ?? []
  const needed = s.containers.filter((o) => o.dependsOn?.includes(c.name)).map((o) => o.name)
  return (
    <>
      <Facts items={facts} />
      <Usage c={c} />
      <Section
        title="Limits"
        actions={
          <Button variant="outline" disabled={!!why} title={why} onClick={() => act.limits(c)}>
            Change limits
          </Button>
        }
      >
        <Field label="Memory">{c.memLimit ? `${size(c.memLimit)}${memNow(c) ? `, ${percent(memNow(c), c.memLimit)}% of it in use` : ""}` : <NoLimit c={c} />}</Field>
        <Field label="CPU">{c.cpuLimit ? `${cores(c.cpuLimit)} of ${s.vm.cpus}` : `No limit, it may use all ${s.vm.cpus} cores`}</Field>
      </Section>
      {(needs.length > 0 || needed.length > 0) && (
        <Section title="Works with">
          {needs.length > 0 && <Field label="Depends on"><Others names={needs} /></Field>}
          {needed.length > 0 && <Field label="Needed by"><Others names={needed} /></Field>}
        </Section>
      )}
      <Section title="Network and disk">
        {isUp(c) && !why && <Field label="Network">{size(c.netIn)} in and {size(c.netOut)} out each second</Field>}
        <Field label="Written inside it">{size(c.disk)}</Field>
        <Field label="Log">
          <Link href={containerPath(c.name, "logs")} className={quietLink}>
            {size(c.logSize)}
          </Link>
          <span className="text-muted-foreground">{c.logCap ? `, kept under ${size(c.logCap)}` : ", no size limit"}</span>
        </Field>
      </Section>
    </>
  )
}

function NoLimit({ c }: { c: Container }) {
  const { vm } = useDocker()
  return (
    <>
      No limit, it may use all {size(vm.memory)}
      {needsLook(c) && isUp(c) && <span className="block text-muted-foreground">Suggested: {size(suggest(c).mem)}</span>}
    </>
  )
}

// Others are containers by name, each a link with its state.
function Others({ names }: { names: string[] }) {
  const { containers } = useDocker()
  return (
    <ul className="flex flex-col gap-1.5">
      {names.map((n) => {
        const o = containers.find((x) => x.name === n)
        return (
          <li key={n} className="flex flex-wrap items-baseline gap-x-4">
            {o ? <Link href={containerPath(n)} className={quietLink}>{n}</Link> : n}
            {o ? <ContainerState c={o} /> : <span className="text-muted-foreground">Removed</span>}
          </li>
        )
      })}
    </ul>
  )
}

// Usage is the page's one chart: its CPU or its memory, with its limit.
function Usage({ c }: { c: Container }) {
  const s = useDocker()
  const [to] = React.useState(() => Date.now())
  const metric: Metric = useSearchParam("show") === "cpu" ? "cpu" : "memory"
  const askedRange = useSearchParam("range")
  const range: Range = ranges.find((r) => r.id === askedRange)?.id ?? "24h"
  const { values, gap } = historyOf(c, metric, range, to, s)
  const cpu = metric === "cpu"
  const limit = cpu ? c.cpuLimit && c.cpuLimit * 100 : c.memLimit
  // Round numbers on the scale: GB from about one on, MB below it.
  const top = Math.max(limit ?? 0, ...values.map((v) => v ?? 0))
  const unit = cpu ? 1 : top >= 0.9 * GB ? GB : MB
  const inUnit = (v: number) => (cpu ? `${v.toFixed(v < 10 ? 1 : 0)}%` : size(v * unit))
  const tick = (v: number) => (cpu ? `${Number(v.toFixed(1))}%` : `${Number(v.toFixed(2))} ${unit === GB ? "GB" : "MB"}`)
  const current = isUp(c) && live(s) ? (cpu ? `${c.cpu}% of one core` : size(c.mem)) : undefined
  const line = limit ? `dotted line: limit ${cpu ? cores(limit / 100) : size(limit)}` : "no limit"
  return (
    <Section
      plain
      title={cpu ? "CPU" : "Memory"}
      note={[current && `${current} now`, line].filter(Boolean).join(", ")}
      actions={
        <>
          <Segments label="What to show in the chart" value={metric} options={[{ id: "cpu", name: "CPU" }, { id: "memory", name: "Memory" }]} onPick={(v) => setSearchParams({ show: v === "cpu" ? v : undefined }, { replace: true })} />
          <Segments label="How far back" value={range} options={ranges} onPick={(v) => setSearchParams({ range: v === "24h" ? undefined : v }, { replace: true })} />
        </>
      }
    >
      <LineChart
        values={values.map((v) => (v === null ? null : v / unit))}
        from={to - rangeMs[range]}
        to={to}
        format={inUnit}
        tick={tick}
        bottom={0}
        height={200}
        gap={gap}
        empty={c.created && to - c.created < rangeMs[range] / 8 ? "Not enough data yet" : "It did not run in this time"}
        level={limit ? { value: limit / unit, label: "Limit" } : undefined}
        label={`${cpu ? "CPU" : "Memory"} of ${c.name}, ${range === "1h" ? "last hour" : range === "24h" ? "last 24 hours" : range === "7d" ? "last 7 days" : "last 30 days"}`}
      />
      {range === "7d" && !c.temporary && (
        <p className="text-xs text-muted-foreground">
          The gap is {clock(to - outage.ago, to)}: Docker could not be reached for {outage.minutes} minutes.{" "}
          <Link href={`/docker/alerts/${outage.id}`} className={quietLink}>
            What happened
          </Link>
        </p>
      )}
    </Section>
  )
}

// Setup is what it was made with.
function Setup({ c }: { c: Container }) {
  const { command, env, mounts, ports = [] } = setupOf(c)
  return (
    <>
      <Section title="Made from">
        <Field label="Image"><span className="wrap-anywhere">{c.image}</span></Field>
        <Field label="Command"><code className="font-mono text-xs wrap-anywhere">{command}</code></Field>
        {ports.length > 0 && <Field label="Ports">{ports.map((p) => `${p.mac} on this Mac to ${p.inside}${p.udp ? "/udp" : ""} in it`).join(", ")}</Field>}
        <Field label="Network">{networkOf(c)}</Field>
        {c.state === "stopped" && c.exit !== undefined && <Field label="Exit code">{c.exit}{c.exit === 0 && ", it ended normally"}</Field>}
      </Section>
      <Section plain title="Environment" note="Secret values are never shown">
        {env.length === 0 ? (
          <Nothing>No values are set</Nothing>
        ) : (
          <Table aria-label="Environment">
            <TableHeader>
              <TableRow>
                <TableHead>Name</TableHead>
                <TableHead>Value</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {env.map((e) => (
                <TableRow key={e.name}>
                  <TableCell className="font-mono text-xs whitespace-normal wrap-anywhere sm:w-1/3">{e.name}</TableCell>
                  <TableCell className="whitespace-normal">{e.value === undefined ? <span className="text-muted-foreground">Hidden</span> : <span className="font-mono text-xs wrap-anywhere">{e.value}</span>}</TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </Section>
      <Section plain title="Storage" note="What stays when the container is removed">
        {mounts.length === 0 ? (
          <Nothing>Nothing: all it writes goes with it</Nothing>
        ) : (
          <Table aria-label="Storage">
            <TableHeader>
              <TableRow>
                <TableHead>From</TableHead>
                <TableHead>In the container</TableHead>
                <TableHead className="hidden sm:table-cell">Access</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {mounts.map((m) => (
                <TableRow key={m.to}>
                  <TableCell className="align-top whitespace-normal">
                    <span className="wrap-anywhere">{m.from}</span>
                    <span className="block text-xs text-muted-foreground">{m.volume ? "Volume" : "On this Mac"}{m.readOnly && <span className="sm:hidden">, read only</span>}</span>
                  </TableCell>
                  <TableCell className="align-top font-mono text-xs whitespace-normal wrap-anywhere">{m.to}</TableCell>
                  <TableCell className="hidden align-top text-muted-foreground sm:table-cell">{m.readOnly ? "Read only" : "Can write"}</TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </Section>
    </>
  )
}
