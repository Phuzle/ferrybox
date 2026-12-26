// The Hosts list's three quiet columns: how full a monitored host is.

import { toneInk } from "@/components/state"
import { TableCell, TableHead } from "@/components/ui/table"
import { timeAgo } from "@/lib/format"
import { fresh, monitored, usesOf, type MonitorHost } from "@/lib/monitor"
import { cn } from "@/lib/utils"
import { Meter } from "@/pages/docker/bits"

export const UseHeads = () =>
  ["CPU", "Memory", "Disk"].map((x) => (
    <TableHead key={x} className="hidden w-20 md:table-cell">
      {x}
    </TableHead>
  ))

export function UseCells({ m }: { m?: MonitorHost }) {
  if (!monitored(m) || !m.now) return <TableCell colSpan={3} className="hidden md:table-cell" />
  const old = !fresh(m)
  return usesOf(m).map(({ name, value, tone }) => (
    <TableCell key={name} className="hidden md:table-cell" title={old && m.heard ? `From ${timeAgo(m.heard)}` : undefined}>
      {value === undefined ? (
        <span className="text-xs text-muted-foreground">-</span>
      ) : (
        <span className="block w-14">
          <span className={cn("block text-xs leading-4 tabular-nums", tone === "ok" ? "text-muted-foreground" : toneInk[tone])}>{value}%</span>
          <span className="mt-1 block [&>div]:h-1">
            <Meter value={value} label={`${name} of ${m.host}`} tone={old ? "idle" : tone} />
          </span>
        </span>
      )}
    </TableCell>
  ))
}

// UseLine is the same in a line, where there is no room for columns.
export function UseLine({ m }: { m?: MonitorHost }) {
  if (!monitored(m) || !m.now) return null
  const known = usesOf(m).filter((u) => u.value !== undefined)
  if (!known.length) return null
  return (
    <span className="mt-0.5 block text-xs font-normal text-muted-foreground md:hidden">
      {known.map(({ name, value, tone }, i) => (
        <span key={name}>
          {i > 0 && ", "}
          <span className={tone === "ok" ? undefined : toneInk[tone]}>
            {i ? name.toLowerCase() : name} {value}%
          </span>
        </span>
      ))}
    </span>
  )
}
