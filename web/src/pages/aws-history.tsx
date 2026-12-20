import { CircleXIcon, HistoryIcon, RotateCcwIcon } from "lucide-react"

import { RevertDialog } from "@/components/aws-config-history"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty"
import { Skeleton } from "@/components/ui/skeleton"
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table"
import { actionLabel, historyKeys, type AWSHistoryList } from "@/lib/aws-history"
import { sentence, timeAgo } from "@/lib/format"
import { setSearchParams, useSearchParam } from "@/lib/router"
import { useQuery } from "@/lib/use-query"

// AWSHistoryPage lists the changes ferrybox made to ~/.aws/config
// (/aws/history), newest first, each with Revert… (a dialog built from the
// daemon's preview). ?revert=<id> opens that entry's dialog: the delete
// toast's Undo.
export function AWSHistoryPage() {
  const history = useQuery<AWSHistoryList>(historyKeys.list, { pollMs: 30_000 })
  const reverting = useSearchParam("revert")
  const open = (id?: string) => setSearchParams({ revert: id }, { replace: !id })
  const entries = history.data?.entries ?? []

  return (
    <div className="flex flex-col gap-6">
      <div>
        <h1 className="text-3xl font-semibold tracking-tight">Config history</h1>
        <p className="text-muted-foreground">
          Every change ferrybox made to {history.data?.file ?? "~/.aws/config"} and ~/.aws/credentials, with a backup of
          the file from before it. Reverting one writes that backup back, and is itself a change you can revert.
        </p>
      </div>

      {history.error && (
        <Alert variant="destructive">
          <CircleXIcon />
          <AlertTitle>Could not read the history</AlertTitle>
          <AlertDescription>{sentence(history.error.message)}</AlertDescription>
        </Alert>
      )}

      {!history.data ? (
        history.error ? null : <Skeleton className="h-40" />
      ) : entries.length === 0 ? (
        <Empty className="border border-dashed">
          <EmptyHeader>
            <EmptyMedia variant="icon">
              <HistoryIcon />
            </EmptyMedia>
            <EmptyTitle>No changes yet</EmptyTitle>
            <EmptyDescription>
              When ferrybox adds, edits or deletes an SSO session or profiles, the change shows here.
            </EmptyDescription>
          </EmptyHeader>
        </Empty>
      ) : (
        <div className="rounded-lg border">
          <Table>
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
                  <TableCell className="whitespace-nowrap" title={new Date(e.time).toLocaleString()}>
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
                  <TableCell className="hidden lg:table-cell">
                    <Badge variant={e.action === "sso.delete" ? "destructive" : e.action === "revert" ? "secondary" : "outline"}>
                      {actionLabel(e.action)}
                    </Badge>
                  </TableCell>
                  <TableCell className="text-right">
                    <Button size="sm" variant="outline" onClick={() => open(e.id)}>
                      <RotateCcwIcon data-icon="inline-start" />
                      Revert…
                    </Button>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </div>
      )}

      {reverting && <RevertDialog key={reverting} id={reverting} onClose={() => open(undefined)} />}
    </div>
  )
}
