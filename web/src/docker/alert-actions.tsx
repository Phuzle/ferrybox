// What one can do about an alert: the same on the list and on its page.

import { BellOffIcon } from "lucide-react"
import { toast } from "sonner"

import { Button } from "@/components/ui/button"
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdown-menu"
import { connectionID, snoozed, wake, type Snooze } from "@/docker/alert-store"
import { HOUR, type DockerAlert } from "@/docker/data"
import { dockerState, restartContainer, setDocker } from "@/docker/store"
import { clock } from "@/lib/chart"
import { Link } from "@/lib/router"

export const alertHref = (id: string) => `/docker/alerts/${id}`
export const containerHref = (name: string) => `/docker/containers/${name}`

// The one action that helps most.
const fixes: Partial<Record<DockerAlert["kind"], { label: string; container?: string; restart?: boolean; logs?: boolean }>> = {
  "low-memory": { label: "Set a limit", container: "analytics-clickhouse" },
  "crash-loop": { label: "See the log", logs: true },
  health: { label: "Restart", restart: true },
  logs: { label: "Limit the log", logs: true },
}

function restartFor(a: DockerAlert, name: string) {
  restartContainer(name)
  setDocker({ alerts: dockerState().alerts.map((x) => (x.id === a.id ? { ...x, ended: Date.now() } : x)) })
}

export function Fix({ a, main }: { a: DockerAlert; main?: boolean }) {
  const fix = fixes[a.kind]
  const name = fix?.container ?? a.container
  if (!fix || !name || a.ended) return null
  const look = main ? ({} as const) : ({ variant: "outline", size: "sm" } as const)
  if (fix.restart) {
    return (
      <Button {...look} aria-label={`Restart ${name}`} onClick={() => restartFor(a, name)}>
        {fix.label}
      </Button>
    )
  }
  return (
    <Button {...look} asChild>
      <Link href={`${containerHref(name)}${fix.logs ? "?tab=logs" : a.kind === "low-memory" ? "?limits=1" : ""}`} aria-label={`${fix.label}: ${name}`}>
        {fix.label}
      </Link>
    </Button>
  )
}

function snooze(a: DockerAlert, s: Snooze, said: string) {
  snoozed.set((old) => ({ ...old, [a.id]: s }))
  toast.success(said, { description: a.title, action: { label: "Undo", onClick: () => wake(a.id) } })
}

export function SnoozeMenu({ a, size }: { a: DockerAlert; size?: "sm" }) {
  if (a.ended || a.id === connectionID) return null
  const tomorrow = () => {
    const d = new Date()
    d.setDate(d.getDate() + 1)
    return d.setHours(8, 0, 0, 0)
  }
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button variant={size ? "ghost" : "outline"} size={size} className={size && "text-muted-foreground"} aria-label={`Snooze: ${a.title}`}>
          <BellOffIcon data-icon="inline-start" />
          Snooze
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="w-auto min-w-48">
        <DropdownMenuItem onSelect={() => snooze(a, { until: Date.now() + HOUR }, "Snoozed for 1 hour")}>For 1 hour</DropdownMenuItem>
        <DropdownMenuItem onSelect={() => snooze(a, { until: tomorrow() }, "Snoozed until tomorrow, 08:00")}>Until tomorrow</DropdownMenuItem>
        {a.container && <DropdownMenuItem onSelect={() => snooze(a, { until: "always" }, `Never again for ${a.container}`)}>Always for {a.container}</DropdownMenuItem>}
      </DropdownMenuContent>
    </DropdownMenu>
  )
}

export const snoozeText = (s: Snooze, a: DockerAlert) => (s.until === "always" ? `Always for ${a.container}` : `Until ${clock(s.until, Date.now())}`)
