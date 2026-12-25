import * as React from "react"

import { ActivityActions, ActivityStateBadge, useActivityList } from "@/components/activity"
import { AWSSignInDialog } from "@/components/aws-sign-in"
import { useNow } from "@/components/aws-bits"
import { EmptyPage, LearnMore } from "@/components/learn"
import { Failed, PageHeader, Reading } from "@/components/page"
import { Button } from "@/components/ui/button"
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
      <h2 className="section-title">{title}</h2>
      <div className="min-w-0">
        <Table aria-label={title}>
          <TableHeader>
            <TableRow>
              <TableHead className="hidden sm:table-cell">State</TableHead>
              <TableHead>What</TableHead>
              <TableHead className="hidden sm:table-cell">When</TableHead>
              <TableHead className="w-0">
                <span className="sr-only">Actions</span>
              </TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {items.map((i) => (
              <TableRow key={i.id} {...(itemLink(i) ? rowLink(itemLink(i)!) : {})}>
                <TableCell className="hidden align-top sm:table-cell">
                  <ActivityStateBadge state={i.state} />
                </TableCell>
                <TableCell className="font-medium whitespace-normal">
                  <span className="block font-normal sm:hidden">
                    <ActivityStateBadge state={i.state} />
                  </span>
                                      {itemLink(i) ? (
                      <Link href={itemLink(i)!} className="hover:underline">
                        {itemText(i, i.title)}
                      </Link>
                    ) : (
                      itemText(i, i.title)
                    )}
                  {i.detail && (
                    <span className="line-clamp-2 text-xs font-normal wrap-anywhere text-muted-foreground">
                      {sentence(itemText(i, i.detail))}
                    </span>
                  )}
                </TableCell>
                <TableCell className="hidden align-top whitespace-nowrap text-muted-foreground sm:table-cell">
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
    <>
      <PageHeader title="Activity" summary={<>What ferrybox does in the background now, and what ended in the last 10 minutes. <LearnMore slug="dashboard" anchor="activity" what="activity" /></>} />
      {list.error && <Failed title="Could not read the activity" error={list.error} onRetry={() => void list.refresh()} />}
      {!list.data ? (
        list.error ? null : <Reading what="the activity" />
      ) : running.length === 0 && recent.length === 0 ? (
        <EmptyPage
          illustration="runs"
          title="Nothing runs in the background now"
          text="Sign-ins, tunnels, restores, login checks and upgrades show here while they run. You can stop them or try them again."
          action={
            <Button variant="outline" asChild>
              <Link href="/timeline">See what happened before</Link>
            </Button>
          }
          guide={{ slug: "dashboard", anchor: "activity" }}
        />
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
    </>
  )
}
