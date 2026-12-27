// What the Alerts pages share: a channel's mark, who was told, where it is,
// and the snooze.

import * as React from "react"
import { ClockIcon, HashIcon, LaptopIcon, MailIcon, MegaphoneIcon, MessageCircleIcon, SmartphoneIcon, WebhookIcon, type LucideIcon } from "lucide-react"

import { Button } from "@/components/ui/button"
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdown-menu"
import { runAction } from "@/lib/actions"
import { alertsAll, alertsApi, channelName, untilMorning, whereOf, wherePath, type Alert, type Channel, type ChannelKind } from "@/lib/alerts"
import { clock } from "@/lib/chart"
import { linkPage } from "@/lib/links"
import { timeOf } from "@/lib/monitor"
import { Link } from "@/lib/router"
import { visibleText } from "@/lib/untrusted"
import { cn } from "@/lib/utils"

const icons: Record<ChannelKind, LucideIcon> = { relay: SmartphoneIcon, slack: HashIcon, discord: MessageCircleIcon, ntfy: MegaphoneIcon, email: MailIcon, webhook: WebhookIcon, desktop: LaptopIcon }
// iconOf: a kind that a newer daemon has is a webhook's.
export const iconOf = (kind: ChannelKind): LucideIcon => icons[kind] ?? WebhookIcon

export function ChannelMark({ kind, className }: { kind: ChannelKind; className?: string }) {
  return (
    <span className={cn("flex size-8 shrink-0 items-center justify-center rounded-lg border bg-card text-muted-foreground", className)}>
      {React.createElement(iconOf(kind), { className: "size-4", "aria-hidden": true })}
    </span>
  )
}

// ChannelNames are channels in a row, by their icons and names.
export function ChannelNames({ list }: { list: { id: string; kind: ChannelKind; name: string; bad?: string }[] }) {
  return (
    <span className="inline-flex flex-wrap items-center gap-x-2.5 gap-y-0.5">
      {list.map((c) => {
        const Icon = iconOf(c.kind)
        return (
          <span key={c.id} className={cn("inline-flex min-w-0 items-center gap-1", c.bad ? "text-bad-text" : "text-muted-foreground")}>
            <Icon className="size-3.5 shrink-0" aria-hidden />
            <span className="wrap-anywhere">
              {c.name}
              {c.bad && ` ${c.bad}`}
            </span>
          </span>
        )
      })}
    </span>
  )
}

export function Told({ a, channels }: { a: Alert; channels?: Channel[] }) {
  if (!a.told?.length) return <span className="text-muted-foreground">Only in ferrybox</span>
  return <ChannelNames list={a.told.map((t) => ({ id: t.channel, kind: channels?.find((c) => c.id === t.channel)?.kind ?? (t.channel === "desktop" ? "desktop" : "webhook"), name: channelName(channels, t.channel), bad: t.error ? "failed" : undefined }))} />
}

export function Where({ a }: { a: Alert }) {
  const to = wherePath(a)
  if (!to) return <span className="whitespace-nowrap text-muted-foreground">{whereOf(a)}</span>
  return (
    <Link href={to} className="wrap-anywhere text-muted-foreground underline-offset-4 hover:text-foreground hover:underline">
      {whereOf(a)}
    </Link>
  )
}

// fixOf is the page that helps. Its address comes with the alert, so only a
// page of this dashboard counts.
export function fixOf(a: Alert): { label: string; href: string } | undefined {
  const href = linkPage(a.fix?.href)
  return a.fix && href ? { label: visibleText(a.fix.label), href } : undefined
}

export const wake = (a: Alert) => void runAction(() => alertsApi.wake(a.id), { success: { title: "No longer snoozed", description: visibleText(a.title) }, error: "Could not end the snooze", invalidate: alertsAll })
export const wakeWord = (a: Alert) => (a.snoozed?.always ? "Tell again" : "End the snooze")

function snooze(a: Alert, how: { hours: number } | { always: true }) {
  void runAction(() => alertsApi.snooze(a.id, how), {
    success: (s) => {
      const until = timeOf(s?.snoozed?.until)
      return {
        title: "always" in how ? "You are not told about this again" : how.hours === 1 ? "Snoozed for 1 hour" : `Snoozed until ${until ? clock(until, Date.now()) : "tomorrow morning"}`,
        description: visibleText(a.title),
        undo: { undo: () => wake(a) },
      }
    },
    error: "Could not snooze the alert",
    invalidate: alertsAll,
  })
}

// toList puts the focus on a list, before the row that had it goes elsewhere.
export const listId = "alerts-list"
export const toList = () => document.getElementById(listId)?.focus()

export function Snooze({ a, small }: { a: Alert; small?: boolean }) {
  const chose = React.useRef(false)
  const pick = (how: { hours: number } | { always: true }) => {
    chose.current = true
    snooze(a, how)
  }
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button variant={small ? "ghost" : "outline"} size={small ? "sm" : "default"} className={small ? "text-muted-foreground" : undefined} aria-label={`Snooze: ${visibleText(a.title)}`}>
          <ClockIcon data-icon="inline-start" />
          Snooze
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent
        align="end"
        className="w-auto min-w-44"
        onCloseAutoFocus={(e) => {
          if (!small || !chose.current) return
          chose.current = false
          e.preventDefault()
          toList()
        }}
      >
        <DropdownMenuItem onSelect={() => pick({ hours: 1 })}>For 1 hour</DropdownMenuItem>
        <DropdownMenuItem onSelect={() => pick({ hours: untilMorning() })}>Until tomorrow morning</DropdownMenuItem>
        <DropdownMenuItem onSelect={() => pick({ always: true })}>Never tell me about this</DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
