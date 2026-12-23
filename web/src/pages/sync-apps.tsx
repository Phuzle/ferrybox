import * as React from "react"
import { BoxesIcon, PlusIcon } from "lucide-react"

import { Failed, PageHeader } from "@/components/page"
import { SyncHealthBadge, When } from "@/components/sync-bits"
import { AddAppDialog } from "@/components/sync-dialogs"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty"
import { Skeleton } from "@/components/ui/skeleton"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { Link, rowLink, setSearchParams, useSearchParam } from "@/lib/router"
import { appPath, formatBytes, syncKeys, type SyncApps } from "@/lib/sync"
import { useQuery } from "@/lib/use-query"

// SyncAppsPage lists the apps that send backups (/sync/apps); a row opens
// the app's page. Adding one shows its token once.
export function SyncAppsPage() {
  // The CLI's changes send no event: a slow poll finds them.
  const apps = useQuery<SyncApps>(syncKeys.apps, { pollMs: 30_000 })
  const [adding, setAdding] = React.useState(false)
  // ?new=app opens the dialog (the command box), then leaves the address.
  const asked = useSearchParam("new")
  const [seen, setSeen] = React.useState<string>()
  if (asked !== seen) {
    setSeen(asked)
    if (asked === "app") setAdding(true)
  }
  React.useEffect(() => {
    if (asked) setSearchParams({ new: undefined }, { replace: true })
  }, [asked])

  const add = (
    <Button onClick={() => setAdding(true)}>
      <PlusIcon data-icon="inline-start" />
      Add app
    </Button>
  )
  const list = apps.data?.tenants ?? []
  return (
    <div className="flex flex-col gap-6">
      <PageHeader title="Apps" summary="What backs up to this Mac. Each app has its own token, jobs and retention." actions={add} />
      {apps.error && <Failed title="Could not read the apps" error={apps.error} />}
      {!apps.data ? (
        apps.error ? null : <Skeleton className="h-40" />
      ) : list.length === 0 ? (
        <Empty className="border border-dashed">
          <EmptyHeader>
            <EmptyMedia variant="icon">
              <BoxesIcon />
            </EmptyMedia>
            <EmptyTitle>No apps yet</EmptyTitle>
            <EmptyDescription>Add one to get a token and a snippet for its first backup. Only changed data travels, and every backup is verified.</EmptyDescription>
          </EmptyHeader>
          <EmptyContent>{add}</EmptyContent>
        </Empty>
      ) : (
        <div className="min-w-0">
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>Name</TableHead>
                <TableHead>Health</TableHead>
                <TableHead>Last backup</TableHead>
                <TableHead className="hidden text-right md:table-cell">Jobs</TableHead>
                <TableHead className="hidden text-right md:table-cell">Snapshots</TableHead>
                <TableHead className="hidden text-right sm:table-cell">On disk</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {list.map((a) => (
                <TableRow key={a.name} {...rowLink(appPath(a.name))}>
                  <TableCell className="font-medium">
                    <span className="flex items-center gap-2">
                      <Link href={appPath(a.name)} className="hover:underline">
                        {a.name}
                      </Link>
                      {a.disabled && <Badge variant="secondary">disabled</Badge>}
                    </span>
                  </TableCell>
                  <TableCell>
                    <SyncHealthBadge health={a.health} damaged={a.damagedSnapshots} />
                  </TableCell>
                  <TableCell className="text-muted-foreground">{a.lastBackup ? <When at={a.lastBackup} /> : "Never"}</TableCell>
                  <TableCell className="hidden text-right tabular-nums md:table-cell">{a.jobs}</TableCell>
                  <TableCell className="hidden text-right tabular-nums md:table-cell">{a.snapshots}</TableCell>
                  <TableCell className="hidden text-right tabular-nums sm:table-cell">{formatBytes(a.storedBytes)}</TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </div>
      )}
      {adding && <AddAppDialog onClose={() => setAdding(false)} />}
    </div>
  )
}
