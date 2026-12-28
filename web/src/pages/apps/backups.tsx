// An app's Backups tab: its databases and their backups, which Sync makes
// and keeps. Restore loads one into a new database first.

import { Failed, Nothing, Reading } from "@/components/page"
import { State, Why } from "@/components/state"
import { Button } from "@/components/ui/button"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { timeAgo } from "@/lib/format"
import { buildPath, Link } from "@/lib/router"
import { formatBytes } from "@/lib/sync"
import type { Tone } from "@/lib/tone"
import { useQuery } from "@/lib/use-query"
import { appsKeys, restorePath, type App, type Database, type Environment } from "@/pages/apps/api"

const backupWord: Record<Database["state"], [string, Tone]> = { ok: ["Up to date", "ok"], late: ["Late", "warn"], failed: ["Failed", "bad"], off: ["Not backed up", "idle"] }

export function AppBackups({ a, e }: { a: App; e: Environment }) {
  const q = useQuery<{ databases: Database[] }>(appsKeys.databases(a.name, e.name))
  if (q.error && !q.data) return <Failed title="Could not read the backups" error={q.error} onRetry={() => void q.refresh()} />
  if (q.loading) return <Reading what="the backups" rows={2} />
  const list = q.data!.databases
  if (list.length === 0) return <Nothing>No database in this app, so nothing to back up here.</Nothing>
  return (
    <>
      <p className="-mt-2 text-muted-foreground">Sync makes and keeps these backups, on this Mac or where you keep backups.</p>
      <Table aria-label="Backups">
        <TableHeader>
          <TableRow>
            <TableHead>State</TableHead>
            <TableHead>Database</TableHead>
            <TableHead className="hidden md:table-cell">When</TableHead>
            <TableHead className="hidden sm:table-cell">Last</TableHead>
            <TableHead className="text-right">
              <span className="sr-only">Actions</span>
            </TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {list.map((b) => {
            const [word, tone] = backupWord[b.state]
            return (
              <TableRow key={b.service}>
                <TableCell className="align-top">
                  <State tone={tone}>{word}</State>
                </TableCell>
                <TableCell className="align-top">
                  <span className="font-medium">{b.service}</span> <span className="text-muted-foreground">{b.engine}</span>
                  <Why text={b.why} />
                </TableCell>
                <TableCell className="hidden align-top text-muted-foreground md:table-cell">{b.schedule ?? "Never"}</TableCell>
                <TableCell className="hidden align-top text-muted-foreground sm:table-cell">{b.last ? `${timeAgo(b.last)}${b.size ? `, ${formatBytes(b.size)}` : ""}` : "Never"}</TableCell>
                <TableCell className="text-right align-top">
                  <div className="flex flex-wrap justify-end gap-1">
                    {b.sync_app && (
                      <Button size="sm" variant="outline" asChild>
                        <Link href={buildPath("/sync/apps/:app", { app: b.sync_app })}>Open in Sync</Link>
                      </Button>
                    )}
                    {b.snapshots.length > 0 && (
                      <Button size="sm" asChild>
                        <Link href={restorePath(a.name, e.name, b.service)}>Restore</Link>
                      </Button>
                    )}
                  </div>
                </TableCell>
              </TableRow>
            )
          })}
        </TableBody>
      </Table>
    </>
  )
}
