import { BellIcon, CalendarClockIcon } from "lucide-react"

import { SyncHealthBadge, When } from "@/components/sync-bits"
import { Button } from "@/components/ui/button"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip"
import { Link, rowLink } from "@/lib/router"
import { appPath, jobPath, retentionText, type SyncJob } from "@/lib/sync"

// SyncJobsTable lists backup jobs; a row opens the job's snapshots. With
// showApp it is every app's (the Snapshots page), else one app's. onAlert,
// when given for a job, sets when its missing backups are an alert.
export function SyncJobsTable({ jobs, showApp, onRetention, onAlert }: { jobs: SyncJob[]; showApp?: boolean; onRetention: (j: SyncJob) => void; onAlert?: (j: SyncJob) => (() => void) | undefined }) {
  return (
    <div className="rounded-lg border">
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead>Job</TableHead>
            {showApp && <TableHead>App</TableHead>}
            <TableHead>Health</TableHead>
            <TableHead>Newest</TableHead>
            <TableHead className="hidden text-right sm:table-cell">Snapshots</TableHead>
            <TableHead className="hidden pl-6 lg:table-cell">Retention</TableHead>
            <TableHead>
              <span className="sr-only">Actions</span>
            </TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {jobs.map((j) => (
            <TableRow key={`${j.tenant}/${j.name}`} {...rowLink(jobPath(j.tenant, j.name))}>
              <TableCell className="font-medium">
                <Link href={jobPath(j.tenant, j.name)} className="hover:underline">
                  {j.name}
                </Link>
              </TableCell>
              {showApp && (
                <TableCell>
                  <Link href={appPath(j.tenant)} className="hover:underline">
                    {j.tenant}
                  </Link>
                </TableCell>
              )}
              <TableCell>
                <SyncHealthBadge health={j.health} damaged={j.damagedSnapshots} />
              </TableCell>
              <TableCell className="text-muted-foreground">{j.newestAt ? <When at={j.newestAt} /> : "Never"}</TableCell>
              <TableCell className="hidden text-right tabular-nums sm:table-cell">{j.snapshots}</TableCell>
              <TableCell className="hidden pl-6 text-muted-foreground lg:table-cell">{retentionText(j)}</TableCell>
              <TableCell className="text-right">
                {onAlert?.(j) && (
                  <Tooltip>
                    <TooltipTrigger asChild>
                      <Button variant="ghost" size="icon-sm" aria-label={`Change the late alert of ${j.tenant}/${j.name}`} onClick={onAlert(j)}>
                        <BellIcon />
                      </Button>
                    </TooltipTrigger>
                    <TooltipContent>Change late alert</TooltipContent>
                  </Tooltip>
                )}
                <Tooltip>
                  <TooltipTrigger asChild>
                    <Button variant="ghost" size="icon-sm" aria-label={`Change the retention of ${j.tenant}/${j.name}`} onClick={() => onRetention(j)}>
                      <CalendarClockIcon />
                    </Button>
                  </TooltipTrigger>
                  <TooltipContent>Change retention</TooltipContent>
                </Tooltip>
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
    </div>
  )
}
