import * as React from "react"
import { ShieldCheckIcon } from "lucide-react"

import { Learn, LearnMore } from "@/components/learn"
import { Facts, Failed, Nothing, PageHeader, Reading, Section } from "@/components/page"
import { State } from "@/components/state"
import { When } from "@/components/sync-bits"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { runAction } from "@/lib/actions"
import { elapsed } from "@/lib/activity"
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
    <>
      <PageHeader
        title="Integrity"
        summary={<>ferrybox reads every stored backup again and compares it with its checksum, so damage shows before you need a restore. <LearnMore slug="sync/checks" anchor="integrity" what="integrity" /></>}
        badges={
          s?.running ? (
            <State tone="ok" spin>
              Verifying
            </State>
          ) : s?.last?.error ? (
            <State tone="bad">Did not finish</State>
          ) : s && (s.damaged.length > 0 || !!s.last?.bad) ? (
            <State tone="bad">Damage found</State>
          ) : s?.last ? (
            <State tone="ok">No damage</State>
          ) : (
            s && <State tone="idle">Not verified yet</State>
          )
        }
        actions={
          <Button onClick={() => void start()} disabled={busy || !s}>
            {busy ? <Spinner data-icon="inline-start" /> : <ShieldCheckIcon data-icon="inline-start" />}
            {s?.running ? "Verifying" : "Verify now"}
          </Button>
        }
      />
      {q.error && <Failed title="Could not read the last check" error={q.error} />}
      {!s ? (
        q.error ? null : <Reading what="the list" />
      ) : (
        <>
          {s.last?.error && <Failed title="The last check did not finish" error={new Error(s.last.error)} />}
          <Facts
            items={
              s.running
                ? [
                    ["Started", <When key="w" at={s.running.started} />],
                    ["Read so far", formatBytes(s.running.bytes)],
                    ["Damaged", String(s.running.bad)],
                  ]
                : s.last
                  ? [
                      ["Last check", <When key="w" at={s.last.finished ?? s.last.started} />],
                      ["Read", formatBytes(s.last.bytes)],
                      ["Took", s.last.finished ? elapsed(Date.parse(s.last.finished) - Date.parse(s.last.started)) : "Not known"],
                    ]
                  : []
            }
          />
          <Section title="Damaged snapshots" plain>
            {s.damaged.length === 0 ? (
              <Nothing>None. Every snapshot is as it was stored.</Nothing>
            ) : (
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>Snapshot</TableHead>
                    <TableHead>App</TableHead>
                    <TableHead>Job</TableHead>
                    <TableHead className="text-right">Damaged parts</TableHead>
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
            )}
          </Section>
          {s.bad.length > 0 && (
            <Section title="Damaged data" plain>
              <p className="text-sm text-muted-foreground">
                The next backup of the app sends these again if it still has them; after that the snapshots that use them are whole.
              </p>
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
            </Section>
          )}
          <Learn page="integrity" count={Math.max(1, s.damaged.length + s.bad.length)} />
        </>
      )}
    </>
  )
}
