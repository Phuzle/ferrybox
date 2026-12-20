import {
  BellIcon,
  CheckCheckIcon,
  CheckIcon,
  CircleAlertIcon,
  CircleCheckIcon,
  CircleXIcon,
  InfoIcon,
  TriangleAlertIcon,
  XIcon,
  type LucideIcon,
} from "lucide-react"

import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import {
  Empty,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "@/components/ui/empty"
import {
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemMedia,
  ItemTitle,
} from "@/components/ui/item"
import { ScrollArea } from "@/components/ui/scroll-area"
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
  SheetTrigger,
} from "@/components/ui/sheet"
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip"
import type { Notification, Severity } from "@/lib/api"
import { sentence, timeAgo } from "@/lib/format"
import { notificationPage } from "@/lib/links"
import { useNotifications } from "@/lib/notifications"
import { Link, navigate, plainClick } from "@/lib/router"
import { cn } from "@/lib/utils"

export const severityIcon: Record<
  Severity,
  { icon: LucideIcon; className: string }
> = {
  error: { icon: CircleXIcon, className: "text-destructive" },
  warning: { icon: TriangleAlertIcon, className: "text-status-slow" },
  success: { icon: CircleCheckIcon, className: "text-status-up" },
  info: { icon: InfoIcon, className: "text-muted-foreground" },
}

// title drops the "ferrybox: " the desktop alerts start with: in the
// dashboard it is clear whose notification it is. Titles often start with a
// host or profile name, so the case is left alone.
export function notificationTitle(n: Notification) {
  return n.title.replace(/^ferrybox:\s*/, "")
}

// Row is one notification; the whole row opens its page (notificationPage,
// the same as the desktop alert's), the title is a real link for a new tab.
function Row({ n, onOpen }: { n: Notification; onOpen: () => void }) {
  const { read, dismiss } = useNotifications()
  const { icon: Icon, className } =
    severityIcon[n.severity] ?? severityIcon.info
  const href = notificationPage(n)
  const opened = () => {
    if (!n.read) read(n.id)
  }
  return (
    <Item
      variant={n.read ? "default" : "muted"}
      size="sm"
      className="cursor-pointer"
      onClick={(e) => {
        if (!plainClick(e)) return
        opened()
        navigate(href)
        onOpen()
      }}
    >
      <ItemMedia variant="icon">
        <Icon className={className} />
      </ItemMedia>
      <ItemContent>
        <ItemTitle className={cn(!n.read && "font-semibold")}>
          <Link
            href={href}
            className="hover:underline"
            onClick={(e) => {
              e.stopPropagation()
              opened()
              if (plainClick(e)) onOpen()
            }}
          >
            {notificationTitle(n)}
          </Link>
          {n.count > 1 && <Badge variant="secondary">{n.count}×</Badge>}
        </ItemTitle>
        {n.body && <ItemDescription>{n.body}</ItemDescription>}
        <span className="text-xs text-muted-foreground">
          {timeAgo(n.updatedAt)}
        </span>
      </ItemContent>
      <ItemActions onClick={(e) => e.stopPropagation()}>
        {!n.read && (
          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                variant="ghost"
                size="icon-sm"
                aria-label="Mark read"
                onClick={() => read(n.id, true)}
              >
                <CheckIcon />
              </Button>
            </TooltipTrigger>
            <TooltipContent>Mark read</TooltipContent>
          </Tooltip>
        )}
        <Tooltip>
          <TooltipTrigger asChild>
            <Button
              variant="ghost"
              size="icon-sm"
              aria-label="Dismiss"
              onClick={() => dismiss(n.id)}
            >
              <XIcon />
            </Button>
          </TooltipTrigger>
          <TooltipContent>Dismiss</TooltipContent>
        </Tooltip>
      </ItemActions>
    </Item>
  )
}

// NotificationBell is the header's bell: the unread count, and a sheet with
// the open notifications.
export function NotificationBell({
  open,
  onOpenChange,
}: {
  open: boolean
  onOpenChange: (open: boolean) => void
}) {
  const { list, error, readAll, dismissAll } = useNotifications()
  const unread = list?.unread ?? 0
  const items = list?.notifications ?? []
  return (
    <Sheet open={open} onOpenChange={onOpenChange}>
      <SheetTrigger asChild>
        <Button
          variant="ghost"
          size="icon"
          className="relative"
          aria-label={`Notifications, ${unread} unread`}
        >
          <BellIcon />
          {unread > 0 && (
            <Badge className="absolute -top-1 -right-1 h-5 min-w-5 rounded-full px-1 tabular-nums">
              {unread > 99 ? "99+" : unread}
            </Badge>
          )}
        </Button>
      </SheetTrigger>
      <SheetContent className="flex flex-col gap-0" onOpenAutoFocus={(e) => e.preventDefault()}>
        <SheetHeader>
          <SheetTitle>Notifications</SheetTitle>
          <SheetDescription>
            {unread === 0 ? "Nothing unread." : `${unread} unread.`} Which kinds
            also show as desktop alerts is in{" "}
            <Link href="/settings/notifications" className="underline underline-offset-4" onClick={(e) => plainClick(e) && onOpenChange(false)}>
              Settings
            </Link>
            .
          </SheetDescription>
        </SheetHeader>
        <ScrollArea className="min-h-0 flex-1 px-4">
          {error && !list ? (
            <Empty>
              <EmptyHeader>
                <EmptyMedia variant="icon">
                  <CircleAlertIcon />
                </EmptyMedia>
                <EmptyTitle>Notifications did not load</EmptyTitle>
                <EmptyDescription>{sentence(error.message)}</EmptyDescription>
              </EmptyHeader>
            </Empty>
          ) : items.length === 0 ? (
            <Empty>
              <EmptyHeader>
                <EmptyMedia variant="icon">
                  <BellIcon />
                </EmptyMedia>
                <EmptyTitle>No notifications</EmptyTitle>
                <EmptyDescription>
                  Hosts going down, AWS sign-ins running out and prompts waiting
                  show here.
                </EmptyDescription>
              </EmptyHeader>
            </Empty>
          ) : (
            <ItemGroup className="gap-1 pb-4">
              {items.map((n) => (
                <Row key={n.id} n={n} onOpen={() => onOpenChange(false)} />
              ))}
            </ItemGroup>
          )}
        </ScrollArea>
        {items.length > 0 && (
          <SheetFooter className="flex-row">
            <Button
              variant="outline"
              className="flex-1"
              disabled={unread === 0}
              onClick={readAll}
            >
              <CheckCheckIcon data-icon="inline-start" />
              Mark all read
            </Button>
            <Button variant="outline" className="flex-1" onClick={dismissAll}>
              <XIcon data-icon="inline-start" />
              Dismiss all
            </Button>
          </SheetFooter>
        )}
      </SheetContent>
    </Sheet>
  )
}
