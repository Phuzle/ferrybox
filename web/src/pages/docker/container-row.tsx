// A container as a row of the list, and its menu.

import { CopyPlusIcon, EllipsisIcon, GaugeIcon, PlayIcon, RotateCwIcon, ScrollTextIcon, SquareIcon } from "lucide-react"

import { Why } from "@/components/state"
import { Button } from "@/components/ui/button"
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu"
import { TableCell, TableRow } from "@/components/ui/table"
import { blocked, cpuNow, cpuText, imageParts, isFinished, memNow, size, statesKnown, live, whyOf, wordOf, type DockerView } from "@/lib/docker"
import { atPlace } from "@/lib/docker-place"
import { containerPath, likePath, type Container } from "@/lib/docker-api"
import { Link, navigate, rowLink } from "@/lib/router"
import { usePlace } from "@/lib/use-place"
import { ContainerState } from "@/pages/docker/bits"
import type { ContainerActions } from "@/pages/docker/container-actions"

const limitText = (c: Container) => (c.mem_limit ? `of ${size(c.mem_limit)}` : "no limit")

export function ContainerRow({ v, c, act }: { v: DockerView; c: Container; act: ContainerActions }) {
  const { at } = usePlace()
  const href = containerPath(c.name, at)
  const image = imageParts(c.image)
  // Only a state that is true now has a reason worth a word.
  const why = !statesKnown(v) ? `Last known: ${wordOf(c).toLowerCase()}` : v.health === "stopped" ? "" : whyOf(c)
  const uses = memNow(c) > 0
  const ink = live(v) ? "" : "text-muted-foreground"
  return (
    <TableRow {...rowLink(href)}>
      <TableCell className="align-top">
        <ContainerState v={v} c={c} />
      </TableCell>
      <TableCell className="w-full align-top whitespace-normal">
        <Link href={href} className="font-medium wrap-anywhere underline-offset-4 hover:underline">
          {c.name}
        </Link>
        <span className="mt-0.5 block text-xs wrap-anywhere text-muted-foreground">
          {image.name}
          {image.tag && <span className="text-foreground">:{image.tag}</span>}
        </span>
        <Why text={why} />
      </TableCell>
      <TableCell className={`hidden text-right align-top tabular-nums sm:table-cell ${ink}`}>{uses && cpuText(cpuNow(c))}</TableCell>
      <TableCell className={`text-right align-top tabular-nums ${ink}`}>
        {uses && size(memNow(c))}
        {uses && <span className="block text-xs text-muted-foreground md:hidden">{limitText(c)}</span>}
      </TableCell>
      <TableCell className="hidden align-top text-muted-foreground md:table-cell">{limitText(c)}</TableCell>
      <TableCell className="w-0 py-2 text-right align-top">
        <RowMenu why={blocked(v)} c={c} act={act} />
      </TableCell>
    </TableRow>
  )
}

function RowMenu({ why, c, act }: { why?: string; c: Container; act: ContainerActions }) {
  const { at } = usePlace()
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
            {isFinished(c) ? "Run it again" : "Start"}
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
        <DropdownMenuItem onSelect={() => navigate(containerPath(c.name, at, "logs"))}>
          <ScrollTextIcon />
          Logs
        </DropdownMenuItem>
        <DropdownMenuItem disabled={off} onSelect={() => act.limits(c)}>
          <GaugeIcon />
          Set limits
        </DropdownMenuItem>
        <DropdownMenuItem disabled={off} onSelect={() => navigate(atPlace(at, likePath(c.name)))}>
          <CopyPlusIcon />
          Run another like this
        </DropdownMenuItem>
        {why && <p className="px-2 py-1.5 text-xs text-muted-foreground">{why}</p>}
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
