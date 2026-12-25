// A container as a row of the list, and its menu.

import { CopyPlusIcon, EllipsisIcon, GaugeIcon, PlayIcon, RotateCwIcon, ScrollTextIcon, SquareIcon, TerminalIcon } from "lucide-react"

import { Why } from "@/components/state"
import { Button } from "@/components/ui/button"
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu"
import { TableCell, TableRow } from "@/components/ui/table"
import { ContainerState, size } from "@/docker/bits"
import { blocked, containerPath, isUp, largeDisk, largeLog, memNow, type ContainerActions } from "@/docker/container-actions"
import type { Container } from "@/docker/data"
import { likePath } from "@/docker/run-draft"
import { live, useDocker } from "@/docker/store"
import { Link, navigate, rowLink } from "@/lib/router"

export const stateWord: Record<Container["state"], string> = { running: "running", stopped: "stopped", restarting: "restarting", unhealthy: "unhealthy" }

export const limitText = (c: Container) => (c.memLimit ? `of ${size(c.memLimit)}` : "no limit")

export function ContainerRow({ c, act }: { c: Container; act: ContainerActions }) {
  const s = useDocker()
  const known = live(s) || s.demo === "stopped"
  const href = containerPath(c.name)
  const why = [
    known ? c.why : `Last known: ${stateWord[c.state]}`,
    largeLog(c) && `Its log is ${size(c.logSize)}${c.logCap ? "" : ", with no size limit"}`,
    largeDisk(c) && `It wrote ${size(c.disk)} inside itself`,
  ].filter(Boolean).join(". ")
  const uses = memNow(c) > 0
  const ink = known ? "" : "text-muted-foreground"
  return (
    <TableRow {...rowLink(href)}>
      <TableCell className="align-top">
        <ContainerState c={c} />
      </TableCell>
      <TableCell className="w-full align-top whitespace-normal">
        <Link href={href} className="font-medium wrap-break-word underline-offset-4 hover:underline">
          {c.name}
        </Link>
        <Why text={why} />
      </TableCell>
      <TableCell className={`hidden text-right align-top sm:table-cell ${ink}`}>{uses && `${c.cpu}%`}</TableCell>
      <TableCell className={`text-right align-top ${ink}`}>
        {uses && size(c.mem)}
        {uses && <span className="block text-xs text-muted-foreground md:hidden">{limitText(c)}</span>}
      </TableCell>
      <TableCell className="hidden align-top text-muted-foreground md:table-cell">{limitText(c)}</TableCell>
      <TableCell className="w-0 py-2 text-right align-top">
        <RowMenu c={c} act={act} />
      </TableCell>
    </TableRow>
  )
}

function RowMenu({ c, act }: { c: Container; act: ContainerActions }) {
  const why = blocked(useDocker())
  const off = !!why
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button variant="ghost" size="icon-sm" aria-label={`Actions for ${c.name}`}>
          <EllipsisIcon />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="w-auto max-w-64 min-w-48">
        {c.state === "stopped" ? (
          <DropdownMenuItem disabled={off} onSelect={() => act.start(c)}>
            <PlayIcon />
            Start
          </DropdownMenuItem>
        ) : (
          <>
            <DropdownMenuItem disabled={off} onSelect={() => act.restart(c)}>
              <RotateCwIcon />
              Restart
            </DropdownMenuItem>
            <DropdownMenuItem disabled={off} onSelect={() => act.stop(c)}>
              <SquareIcon />
              Stop
            </DropdownMenuItem>
          </>
        )}
        <DropdownMenuSeparator />
        <DropdownMenuItem onSelect={() => navigate(containerPath(c.name, "logs"))}>
          <ScrollTextIcon />
          Logs
        </DropdownMenuItem>
        <DropdownMenuItem disabled={off || !isUp(c)} onSelect={() => act.terminal(c)}>
          <TerminalIcon />
          Open a terminal
        </DropdownMenuItem>
        <DropdownMenuItem disabled={off} onSelect={() => act.limits(c)}>
          <GaugeIcon />
          Set limits
        </DropdownMenuItem>
        <DropdownMenuItem disabled={off} onSelect={() => navigate(likePath(c.name))}>
          <CopyPlusIcon />
          Run another like this
        </DropdownMenuItem>
        {why && <p className="px-2 py-1.5 text-xs text-muted-foreground">{why}</p>}
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
