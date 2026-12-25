import { RotateCcwIcon } from "lucide-react"

import { RevertDialog } from "@/components/aws-config-history"
import { EmptyPage, Learn, LearnMore } from "@/components/learn"
import { Failed, PageHeader, Reading } from "@/components/page"
import { Button } from "@/components/ui/button"
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table"
import { actionLabel, historyKeys, type AWSHistoryList } from "@/lib/aws-history"
import { dateTime, timeAgo } from "@/lib/format"
import { setSearchParams, useSearchParam } from "@/lib/router"
import { useQuery } from "@/lib/use-query"

// AWSHistoryPage lists the changes ferrybox made to ~/.aws/config
// (/aws/history), newest first, each with Revert (a dialog built from the
// daemon's preview). ?revert=<id> opens that entry's dialog: the delete
// toast's Undo.
export function AWSHistoryPage() {
  const history = useQuery<AWSHistoryList>(historyKeys.list, { pollMs: 30_000 })
  const reverting = useSearchParam("revert")
  const open = (id?: string) => setSearchParams({ revert: id }, { replace: !id })
  const entries = history.data?.entries ?? []

  return (
    <>
      <PageHeader title="Config history" summary={<>What ferrybox changed in your AWS config. Revert puts back the file from before a change. <LearnMore slug="undo" what="undoing changes" /></>} />

      {history.error && (
        <Failed title="Could not read the history" error={history.error} onRetry={() => void history.refresh()} />
      )}

      {!history.data ? (
        history.error ? null : <Reading what="the list" />
      ) : entries.length === 0 ? (
        <EmptyPage
          illustration="timeline"
          title="ferrybox has not changed your AWS config"
          text="When it adds a sign-in or a profile to ~/.aws/config, the change is listed here, with the copy it kept and a way back."
          guide="undo"
        />
      ) : (
        <Table aria-label="Changes">
          <TableHeader>
            <TableRow>
              <TableHead>When</TableHead>
              <TableHead>Change</TableHead>
              <TableHead className="hidden lg:table-cell">Action</TableHead>
              <TableHead className="text-right">
                <span className="sr-only">Revert</span>
              </TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {entries.map((e) => (
              <TableRow key={e.id}>
                <TableCell className="whitespace-nowrap" title={dateTime(e.time)}>
                  {timeAgo(e.time)}
                </TableCell>
                <TableCell className="w-full max-w-0">
                  <span className="block whitespace-normal">{e.summary}</span>
                  {e.backup && (
                    <span className="block truncate text-xs text-muted-foreground" title={e.backup}>
                      Backup: {e.backup}
                    </span>
                  )}
                </TableCell>
                <TableCell className="hidden text-muted-foreground lg:table-cell">
                  {actionLabel(e.action)}
                </TableCell>
                <TableCell className="text-right">
                  <Button size="sm" variant="ghost" onClick={() => open(e.id)}>
                    <RotateCcwIcon data-icon="inline-start" />
                    Revert…
                  </Button>
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}

      <Learn page="history" count={entries.length} />
      {reverting && <RevertDialog key={reverting} id={reverting} onClose={() => open(undefined)} />}
    </>
  )
}
