import * as React from "react"
import { ActivityIcon, CircleXIcon } from "lucide-react"

import { ActivityActions, ActivityStateBadge, KindIcon, useActivityList } from "@/components/activity"
import { AWSSignInDialog } from "@/components/aws-sign-in"
import { useNow } from "@/components/aws-bits"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty"
import { Skeleton } from "@/components/ui/skeleton"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { activityKeys, groupActivity, itemLink, itemText, itemTime, type ActivityItem } from "@/lib/activity"
import { sentence } from "@/lib/format"
import { queryCache } from "@/lib/query"
import { Link, rowLink } from "@/lib/router"

function ActivityTable({
  title,
  items,
  now,
  onOpenSignIn,
}: {
  title: string
  items: ActivityItem[]
  now: number
  onOpenSignIn: (session: string) => void
}) {
  return (
    <section className="flex flex-col gap-2">
      <h2 className="text-lg font-semibold">{title}</h2>
      <div className="rounded-lg border">
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>What</TableHead>
              <TableHead>State</TableHead>
              <TableHead className="hidden md:table-cell">Detail</TableHead>
              <TableHead className="hidden sm:table-cell">When</TableHead>
              <TableHead className="text-right">
                <span className="sr-only">Actions</span>
              </TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {items.map((i) => (
              <TableRow key={i.id} {...(itemLink(i) ? rowLink(itemLink(i)!) : {})}>
                <TableCell className="max-w-64 min-w-40 font-medium whitespace-normal">
                  <span className="flex items-start gap-2">
                    <KindIcon kind={i.kind} className="mt-0.5" />
                    {itemLink(i) ? (
                      <Link href={itemLink(i)!} className="hover:underline">
                        {itemText(i, i.title)}
                      </Link>
                    ) : (
                      itemText(i, i.title)
                    )}
                  </span>
                  {i.detail && (
                    <span className="block truncate text-xs font-normal text-muted-foreground md:hidden">
                      {sentence(itemText(i, i.detail))}
                    </span>
                  )}
                </TableCell>
                <TableCell>
                  <ActivityStateBadge state={i.state} />
                </TableCell>
                <TableCell className="hidden max-w-md text-muted-foreground md:table-cell">
                  <span className="line-clamp-2 whitespace-normal break-words" title={i.detail && itemText(i, i.detail)}>
                    {i.detail ? sentence(itemText(i, i.detail)) : "-"}
                  </span>
                </TableCell>
                <TableCell className="hidden whitespace-nowrap text-muted-foreground sm:table-cell">
                  {itemTime(i, now)}
                </TableCell>
                <TableCell>
                  <ActivityActions item={i} onOpenSignIn={onOpenSignIn} compact />
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      </div>
    </section>
  )
}

// ActivityPage (/activity) is everything the daemon runs in the
// background, as the header's Activity panel shows it, in tables: what
// runs now, and what ended in the last 10 minutes.
export function ActivityPage() {
  const list = useActivityList(true)
  const now = useNow()
  const [signIn, setSignIn] = React.useState<string>()
  const { running, recent } = groupActivity(list.data?.items ?? [])
  return (
    <div className="flex flex-col gap-6">
      <div>
        <h1 className="text-3xl font-semibold tracking-tight">Activity</h1>
        <p className="text-muted-foreground">
          What ferrybox is doing in the background: AWS sign-ins, tunnels and forwards, login checks, AWS profile
          checks, restores and backup checks. What ended stays here for 10 minutes. Also with fbx activity.
        </p>
      </div>
      {list.error && (
        <Alert variant="destructive">
          <CircleXIcon />
          <AlertTitle>Could not read the activity</AlertTitle>
          <AlertDescription>{sentence(list.error.message)}</AlertDescription>
        </Alert>
      )}
      {!list.data ? (
        list.error ? null : <Skeleton className="h-40" />
      ) : running.length === 0 && recent.length === 0 ? (
        <Empty className="border border-dashed">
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
            <ActivityTable title="Running" items={running} now={now} onOpenSignIn={setSignIn} />
          )}
          {recent.length > 0 && <ActivityTable title="Recent" items={recent} now={now} onOpenSignIn={setSignIn} />}
        </>
      )}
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
    </div>
  )
}
