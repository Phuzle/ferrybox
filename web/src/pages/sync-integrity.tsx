import * as React from "react"
import { CircleCheckIcon, ShieldCheckIcon } from "lucide-react"

import { Field, Section } from "@/components/forward-sections"
import { LoadError, PageTitle, When } from "@/components/sync-bits"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Skeleton } from "@/components/ui/skeleton"
import { Spinner } from "@/components/ui/spinner"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { runAction } from "@/lib/actions"
import { elapsed } from "@/lib/activity"
import { plural } from "@/lib/format"
import { queryCache } from "@/lib/query"
import { Link, rowLink } from "@/lib/router"
import { appPath, formatBytes, jobPath, snapshotPath, syncApi, syncKeys, type Scrub } from "@/lib/sync"
import { useQuery } from "@/lib/use-query"

// SyncIntegrityPage (/sync/integrity) is the scrub: ferrybox reads back
// every stored blob and compares it with its digest. It shows the last
// run, the one running, and the snapshots with damaged data.
export function SyncIntegrityPage() {
  const running = !!queryCache.state<Scrub>(syncKeys.scrub).data?.running
  const q = useQuery<Scrub>(syncKeys.scrub, { pollMs: running ? 2_000 : 60_000 })
  const [starting, setStarting] = React.useState(false)
  const s = q.data
  const start = async () => {
    setStarting(true)
    await runAction(syncApi.scrub, { success: "Checking every stored backup", error: "Could not start the check", invalidate: syncKeys.scrub })
    setStarting(false)
  }
  const busy = starting || !!s?.running
  return (
    <div className="flex max-w-5xl flex-col gap-8">
      <PageTitle
        title="Integrity"
        summary="ferrybox reads back every stored backup and compares it with its digest, so damage shows before you need a restore."
        actions={
          <Button onClick={() => void start()} disabled={busy || !s}>
            {busy ? <Spinner data-icon="inline-start" /> : <ShieldCheckIcon data-icon="inline-start" />}
            {s?.running ? "Verifying" : "Verify now"}
          </Button>
        }
      />
      {q.error && <LoadError title="Could not read the last check" error={q.error} />}
      {!s ? (
        q.error ? null : <Skeleton className="h-40" />
      ) : (
        <>
          {s.running && (
            <Section title="Running now">
              <Field label="Started">
                <When at={s.running.started} />
              </Field>
              <Field label="Read so far">
                <span className="tabular-nums">
                  {plural(s.running.blobs, "blob")}, {formatBytes(s.running.bytes)}
                </span>
              </Field>
              <Field label="Damaged">{s.running.bad}</Field>
            </Section>
          )}
          <Section title="Last check">
            {s.last ? (
              <>
                <Field label="Result">
                  {s.last.error ? (
                    <span className="flex flex-wrap items-center gap-2">
                      <Badge variant="destructive">Did not finish</Badge>
                      {s.last.error}
                    </span>
                  ) : s.last.bad > 0 ? (
                    <Badge variant="destructive">{plural(s.last.bad, "damaged blob")}</Badge>
                  ) : (
                    <Badge variant="outline" className="text-status-up">
                      No damage
                    </Badge>
                  )}
                </Field>
                <Field label="When">
                  <When at={s.last.finished ?? s.last.started} />
                  {s.last.finished && (
                    <span className="text-muted-foreground"> · took {elapsed(Date.parse(s.last.finished) - Date.parse(s.last.started))}</span>
                  )}
                </Field>
                <Field label="Read">
                  {plural(s.last.blobs, "blob")}, {formatBytes(s.last.bytes)}
                </Field>
              </>
            ) : (
              <Field label="Result">
                <span className="text-muted-foreground">Not run yet.</span>
              </Field>
            )}
          </Section>
          <Section title="Damaged snapshots" plain>
            {s.damaged.length === 0 ? (
              <p className="flex items-center gap-2 text-sm text-muted-foreground">
                <CircleCheckIcon className="size-4 text-status-up" />
                No snapshot is known to be damaged.
              </p>
            ) : (
              <div className="rounded-lg border">
                <Table>
                  <TableHeader>
                    <TableRow>
                      <TableHead>Snapshot</TableHead>
                      <TableHead>App</TableHead>
                      <TableHead>Job</TableHead>
                      <TableHead className="text-right">Damaged blobs</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {s.damaged.map((d) => {
                      const href = snapshotPath({ app: d.tenant, job: d.job, tag: d.tag })
                      return (
                        <TableRow key={href} {...rowLink(href)}>
                          <TableCell className="font-mono text-xs">
                            <Link href={href} className="hover:underline">
                              {d.tag}
                            </Link>
                          </TableCell>
                          <TableCell>
                            <Link href={appPath(d.tenant)} className="hover:underline">
                              {d.tenant}
                            </Link>
                          </TableCell>
                          <TableCell>
                            <Link href={jobPath(d.tenant, d.job)} className="hover:underline">
                              {d.job}
                            </Link>
                          </TableCell>
                          <TableCell className="text-right tabular-nums">{d.bad}</TableCell>
                        </TableRow>
                      )
                    })}
                  </TableBody>
                </Table>
              </div>
            )}
          </Section>
          {s.bad.length > 0 && (
            <Section title="Damaged data" plain>
              <p className="text-sm text-muted-foreground">
                The next backup of the app sends these again if it still has them; after that the snapshots that use them are whole.
              </p>
              <div className="rounded-lg border">
                <Table>
                  <TableHeader>
                    <TableRow>
                      <TableHead>Digest</TableHead>
                      <TableHead>App</TableHead>
                      <TableHead>Found</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {s.bad.map((b) => (
                      <TableRow key={b.tenant + b.digest}>
                        <TableCell className="min-w-48 font-mono text-xs break-all whitespace-normal">{b.digest}</TableCell>
                        <TableCell>
                          <Link href={appPath(b.tenant)} className="hover:underline">
                            {b.tenant}
                          </Link>
                        </TableCell>
                        <TableCell className="text-muted-foreground">
                          <When at={b.since} />
                        </TableCell>
                      </TableRow>
                    ))}
                  </TableBody>
                </Table>
              </div>
            </Section>
          )}
        </>
      )}
    </div>
  )
}
