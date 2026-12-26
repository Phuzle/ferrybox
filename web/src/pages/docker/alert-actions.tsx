// What one can do about an alert: the same on the list and on its page.

import { BellOffIcon } from "lucide-react"

import { Button } from "@/components/ui/button"
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdown-menu"
import { runAction } from "@/lib/actions"
import { alertApi, alertsChanged, fixLink, type AlertFix, type DockerAlert } from "@/lib/docker-alerts"
import { blocked } from "@/lib/docker"
import { clock } from "@/lib/chart"
import { onPlace } from "@/lib/docker-place"
import { Link } from "@/lib/router"
import type { Docker } from "@/lib/use-docker"
import { usePlace } from "@/lib/use-place"
import type { ContainerActions } from "@/pages/docker/container-actions"

// Fix is the button of what helps: a dialog here, an action, or a link.
export function Fix({ v, act, fix, main }: { v: Docker; act: ContainerActions; fix: AlertFix | null; main?: boolean }) {
  // The line at the top of the page has the repair already.
  if (!fix || (fix.do === "repair" && v.health === "unreachable")) return null
  const look = main ? ({} as const) : ({ variant: "outline", size: "sm" } as const)
  const link = fixLink(fix, v.place)
  if (link)
    return (
      <Button {...look} asChild>
        <Link href={link.href} aria-label={fix.container ? `${link.label}: ${fix.container}` : undefined}>
          {link.label}
        </Link>
      </Button>
    )
  const c = v.containers.find((x) => x.name === fix.container)
  if (!c || (fix.do !== "limits" && fix.do !== "restart")) return null
  const label = fix.do === "restart" ? "Restart" : c.mem_limit || c.cpu_limit ? "Change its limits" : "Set a limit"
  return (
    <Button {...look} disabled={!!blocked(v)} aria-label={`${label}: ${c.name}`} onClick={() => act[fix.do as "limits" | "restart"](c)}>
      {label}
    </Button>
  )
}

export const wake = (at: string, a: DockerAlert) =>
  void runAction(() => alertApi(at).wake(a.id), { success: { title: "No longer snoozed", description: a.title }, error: "Could not end the snooze", invalidate: alertsChanged })

function snooze(at: string, a: DockerAlert, how: "1h" | "tomorrow" | "always") {
  void runAction(() => alertApi(at).snooze(a.id, how), {
    success: (s) => ({
      title: how === "always" ? `Never told again for ${a.container}${onPlace(at)}` : how === "1h" ? "Snoozed for 1 hour" : `Snoozed until ${clock(Date.parse(s.snoozed?.until ?? ""), Date.now())}`,
      description: a.title,
      undo: { undo: () => wake(at, a) },
    }),
    error: "Could not snooze the alert",
    invalidate: alertsChanged,
  })
}

export function SnoozeMenu({ a, small }: { a: DockerAlert; small?: boolean }) {
  const { at } = usePlace()
  // Without Docker nothing else matters.
  if (a.ended || a.snoozed || a.kind === "connection") return null
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button variant={small ? "ghost" : "outline"} size={small ? "sm" : undefined} className={small ? "text-muted-foreground" : undefined} aria-label={`Snooze: ${a.title}`}>
          <BellOffIcon data-icon="inline-start" />
          Snooze
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="w-auto max-w-72 min-w-48">
        <DropdownMenuItem onSelect={() => snooze(at, a, "1h")}>For 1 hour</DropdownMenuItem>
        <DropdownMenuItem onSelect={() => snooze(at, a, "tomorrow")}>Until tomorrow</DropdownMenuItem>
        {a.container && (
          <DropdownMenuItem onSelect={() => snooze(at, a, "always")}>
            <span className="wrap-anywhere">Always for {a.container}</span>
          </DropdownMenuItem>
        )}
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
