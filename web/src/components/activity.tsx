import * as React from "react"
import {
  ActivityIcon,
  ExternalLinkIcon,
  LogInIcon,
  RotateCwIcon,
  SquareIcon,
  XIcon,
  type LucideIcon,
} from "lucide-react"

import { AWSSignInDialog } from "@/components/aws-sign-in"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty"
import {
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemMedia,
  ItemTitle,
} from "@/components/ui/item"
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover"
import { Spinner } from "@/components/ui/spinner"
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip"
import { runAction } from "@/lib/actions"
import {
  actionLabel,
  actionToast,
  activityApi,
  activityInvalidations,
  activityKeys,
  activityPath,
  activityPollMs,
  busyCount,
  canOpenSignIn,
  groupActivity,
  itemLink,
  itemText,
  itemTime,
  kindInfo,
  stateLabel,
  stateTone,
  type ActivityAction,
  type ActivityItem,
  type ActivityList,
  type ActivityState,
} from "@/lib/activity"
import { sentence } from "@/lib/format"
import { queryCache } from "@/lib/query"
import { Link, plainClick } from "@/lib/router"
import { useQuery } from "@/lib/use-query"

// useActivityList reads GET /v1/activity: every 2 s while open (the panel
// or the page shows it) or anything runs, else every 15 s.
export function useActivityList(open: boolean) {
  // The poll follows the last answer (useQuery re-renders when it changes).
  const busy = busyCount(queryCache.state<ActivityList>(activityKeys.list).data)
  const list = useQuery<ActivityList>(activityKeys.list, { pollMs: activityPollMs(open, busy) })
  return { ...list, busy: busyCount(list.data) }
}

// useTick re-renders every second while on, for the elapsed times.
function useTick(on: boolean) {
  const [now, setNow] = React.useState(() => Date.now())
  React.useEffect(() => {
    if (!on) return
    const id = window.setInterval(() => setNow(Date.now()), 1000)
    return () => window.clearInterval(id)
  }, [on])
  return now
}

export function ActivityStateBadge({ state }: { state: ActivityState }) {
  const tone = stateTone(state)
  return (
    <Badge variant={tone.variant} className={tone.className}>
      {state === "running" && <Spinner className="size-3" />}
      {stateLabel[state] ?? state}
    </Badge>
  )
}

// KindIcon is a job's kind as an icon, named for screen readers and in a
// tooltip (lib/activity kindInfo).
export function KindIcon({ kind, className }: { kind: string; className?: string }) {
  const { label, icon: Icon } = kindInfo(kind)
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <span className={`inline-flex shrink-0 text-muted-foreground ${className ?? ""}`} role="img" aria-label={label} data-row-ignore>
          <Icon className="size-4" aria-hidden />
        </span>
      </TooltipTrigger>
      <TooltipContent>{label}</TooltipContent>
    </Tooltip>
  )
}

const actionIcons: Record<ActivityAction, LucideIcon> = {
  cancel: XIcon,
  stop: SquareIcon,
  retry: RotateCwIcon,
  dismiss: XIcon,
}

// runActivityAction runs action on item through runAction: a toast, and
// the list and the item's own pages asked for again.
export function runActivityAction(item: ActivityItem, action: ActivityAction) {
  return runAction(
    async () => {
      const list = await activityApi.act(item.id, action)
      queryCache.set(activityKeys.list, list)
      return list
    },
    {
      success: actionToast(item, action),
      error: `Could not ${action} "${itemText(item, item.title)}"`,
      invalidate: activityInvalidations(item),
    }
  )
}

// ActivityActions are an item's buttons: Open sign-in for an SSO sign-in
// that waits on the browser, then the actions the daemon offers.
export function ActivityActions({
  item,
  onOpenSignIn,
  compact = false,
}: {
  item: ActivityItem
  onOpenSignIn: (session: string) => void
  compact?: boolean
}) {
  const [busy, setBusy] = React.useState<ActivityAction>()
  const act = (action: ActivityAction) => {
    setBusy(action)
    void runActivityAction(item, action).finally(() => setBusy(undefined))
  }
  return (
    <div className="flex items-center justify-end gap-1">
      {canOpenSignIn(item) && (
        <Button size="sm" variant="outline" onClick={() => onOpenSignIn(item.ref)}>
          <LogInIcon data-icon="inline-start" />
          Open sign-in
        </Button>
      )}
      {item.actions.map((action) => {
        const Icon = actionIcons[action] ?? XIcon
        const label = actionLabel[action] ?? action
        if (compact || action === "dismiss") {
          return (
            <Tooltip key={action}>
              <TooltipTrigger asChild>
                <Button
                  size="icon-sm"
                  variant="ghost"
                  aria-label={`${label}: ${itemText(item, item.title)}`}
                  disabled={busy !== undefined}
                  onClick={() => act(action)}
                >
                  {busy === action ? <Spinner /> : <Icon />}
                </Button>
              </TooltipTrigger>
              <TooltipContent>{label}</TooltipContent>
            </Tooltip>
          )
        }
        return (
          <Button key={action} size="sm" variant="ghost" disabled={busy !== undefined} onClick={() => act(action)}>
            {busy === action ? <Spinner data-icon="inline-start" /> : <Icon data-icon="inline-start" />}
            {label}
          </Button>
        )
      })}
    </div>
  )
}

// Row is one job in the panel: title (a link to its page), state, detail
// and time, and its actions.
function Row({
  item,
  now,
  onNavigate,
  onOpenSignIn,
}: {
  item: ActivityItem
  now: number
  onNavigate: () => void
  onOpenSignIn: (session: string) => void
}) {
  return (
    <Item size="sm" variant="outline" className="flex-nowrap items-start">
      <ItemMedia variant="icon">
        <KindIcon kind={item.kind} />
      </ItemMedia>
      <ItemContent className="min-w-0">
        <ItemTitle className="w-full">
          {itemLink(item) ? (
            <Link
              href={itemLink(item)!}
              className="truncate hover:underline"
              onClick={(e) => {
                if (plainClick(e)) onNavigate()
              }}
            >
              {itemText(item, item.title)}
            </Link>
          ) : (
            <span className="truncate">{itemText(item, item.title)}</span>
          )}
          <ActivityStateBadge state={item.state} />
        </ItemTitle>
        {item.detail && <ItemDescription className="break-words">{sentence(itemText(item, item.detail))}</ItemDescription>}
        <span className="text-xs text-muted-foreground">{itemTime(item, now)}</span>
      </ItemContent>
      {(item.actions.length > 0 || canOpenSignIn(item)) && (
        <ItemActions className="shrink-0">
          <ActivityActions item={item} onOpenSignIn={onOpenSignIn} compact />
        </ItemActions>
      )}
    </Item>
  )
}

function Section({ title, children }: { title: string; children: React.ReactNode }) {
  return (
    <div className="flex flex-col gap-2">
      <h3 className="text-xs font-medium text-muted-foreground uppercase">{title}</h3>
      <ItemGroup className="gap-2">{children}</ItemGroup>
    </div>
  )
}

// ActivityButton is the header's Activity button, beside Refresh: the
// number of jobs in flight, a spinner while any runs, and a panel with
// what runs now and what ended in the last minutes. An SSO sign-in that
// waits on the browser opens its sign-in dialog again from here.
export function ActivityButton({ open, onOpenChange }: { open: boolean; onOpenChange: (open: boolean) => void }) {
  const list = useActivityList(open)
  const now = useTick(open)
  const [signIn, setSignIn] = React.useState<string>()
  const { running, recent } = groupActivity(list.data?.items ?? [])
  const busy = list.busy
  const openSignIn = (session: string) => {
    onOpenChange(false)
    setSignIn(session)
  }
  return (
    <>
      <Popover open={open} onOpenChange={onOpenChange}>
        <Tooltip>
          <TooltipTrigger asChild>
            <PopoverTrigger asChild>
              <Button
                variant="ghost"
                size="icon"
                className="relative"
                aria-label={busy > 0 ? `Activity, ${busy} running` : "Activity"}
              >
                {busy > 0 ? <Spinner /> : <ActivityIcon />}
                {busy > 0 && (
                  <Badge className="absolute -top-1 -right-1 h-5 min-w-5 rounded-full px-1 tabular-nums">
                    {busy > 99 ? "99+" : busy}
                  </Badge>
                )}
              </Button>
            </PopoverTrigger>
          </TooltipTrigger>
          <TooltipContent>What runs in the background</TooltipContent>
        </Tooltip>
        <PopoverContent
          align="end"
          className="flex w-[min(28rem,calc(100vw-2rem))] flex-col gap-0 p-0"
          onOpenAutoFocus={(e) => e.preventDefault()}
        >
          <div className="flex items-center justify-between gap-2 border-b px-4 py-3">
            <div>
              <div className="font-medium">Activity</div>
              <div className="text-xs text-muted-foreground">
                {busy > 0 ? `${busy} running` : "Nothing running"}
                {recent.length > 0 ? `, ${recent.length} ended recently` : ""}
              </div>
            </div>
            <Button asChild variant="outline" size="sm">
              <Link
                href={activityPath}
                onClick={(e) => {
                  if (plainClick(e)) onOpenChange(false)
                }}
              >
                <ExternalLinkIcon data-icon="inline-start" />
                Open all
              </Link>
            </Button>
          </div>
          <div className="max-h-[min(32rem,70vh)] overflow-y-auto overscroll-contain">
            <div className="flex flex-col gap-4 p-4">
              {list.error && !list.data ? (
                <Empty>
                  <EmptyHeader>
                    <EmptyTitle>Activity did not load</EmptyTitle>
                    <EmptyDescription>{sentence(list.error.message)}</EmptyDescription>
                  </EmptyHeader>
                </Empty>
              ) : running.length === 0 && recent.length === 0 ? (
                <Empty>
                  <EmptyHeader>
                    <EmptyMedia variant="icon">
                      <ActivityIcon />
                    </EmptyMedia>
                    <EmptyTitle>Nothing in the background</EmptyTitle>
                    <EmptyDescription>
                      AWS sign-ins, tunnels starting or retrying, login checks and restores show here while they run.
                    </EmptyDescription>
                  </EmptyHeader>
                </Empty>
              ) : (
                <>
                  {running.length > 0 && (
                    <Section title="Running">
                      {running.map((i) => (
                        <Row key={i.id} item={i} now={now} onNavigate={() => onOpenChange(false)} onOpenSignIn={openSignIn} />
                      ))}
                    </Section>
                  )}
                  {recent.length > 0 && (
                    <Section title="Recent">
                      {recent.map((i) => (
                        <Row key={i.id} item={i} now={now} onNavigate={() => onOpenChange(false)} onOpenSignIn={openSignIn} />
                      ))}
                    </Section>
                  )}
                </>
              )}
            </div>
          </div>
        </PopoverContent>
      </Popover>
      {signIn && (
        <AWSSignInDialog
          session={signIn}
          onClose={() => setSignIn(undefined)}
          onDone={() => {
            setSignIn(undefined)
            queryCache.invalidate(activityKeys.list)
          }}
        />
      )}
    </>
  )
}
