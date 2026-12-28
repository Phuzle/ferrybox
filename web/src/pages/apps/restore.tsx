// Restore with a button (/apps/:app/backups/restore?db=): pick a backup,
// load it into a new, empty database, look at it, then swap or throw it
// away. Visitors see nothing until the swap.

import * as React from "react"
import { ArrowLeftRightIcon } from "lucide-react"

import { Failed, PageHeader, Reading, Section } from "@/components/page"
import { State } from "@/components/state"
import { Button } from "@/components/ui/button"
import { Progress } from "@/components/ui/progress"
import { Spinner } from "@/components/ui/spinner"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { runAction } from "@/lib/actions"
import { dateTime, timeAgo } from "@/lib/format"
import { Link, navigate, useSearchParam } from "@/lib/router"
import { formatBytes } from "@/lib/sync"
import { useQuery } from "@/lib/use-query"
import { appPath, appsApi, appsKeys, type Database, type Restore } from "@/pages/apps/api"
import { Ask, Beta, link, StepBar } from "@/pages/apps/bits"

const stages = ["Pick a backup", "Load into a new database", "Look", "Swap"]

export function RestorePage({ app }: { app: string }) {
  const env = useSearchParam("env") ?? "production"
  const db = useSearchParam("db")
  const q = useQuery<{ databases: Database[] }>(appsKeys.databases(app, env))
  const [pick, setPick] = React.useState<string>()
  const [job, setJob] = React.useState<Restore>()
  const [busy, setBusy] = React.useState(false)
  const [asking, setAsking] = React.useState<{ what: "load" | "swap"; confirm: string }>()
  const b = q.data?.databases.find((x) => x.service === db) ?? q.data?.databases[0]

  // While it loads, ask how far it is.
  React.useEffect(() => {
    if (!job || job.state !== "loading" || !b) return
    const t = window.setInterval(() => {
      appsApi.restoreState(app, env, b.service, job.id).then(setJob, () => {})
    }, 1_500)
    return () => window.clearInterval(t)
  }, [job, app, env, b])

  const back = appPath(app, "backups", env)
  const header = (
    <PageHeader
      title={b ? `Restore ${b.service}` : "Restore"}
      badges={<Beta />}
      summary={
        <>
          <Link href={appPath(app, undefined, env)} className={link}>
            {app}
          </Link>
          {env !== "production" && ` ${env}`}
          {b && `, ${b.engine}`}. Visitors see nothing until the swap.
        </>
      }
    />
  )
  if (q.error && !q.data)
    return (
      <>
        {header}
        <Failed title="Could not read the backups" error={q.error} onRetry={() => void q.refresh()} />
      </>
    )
  if (!q.data)
    return (
      <>
        {header}
        <Reading what="the backups" />
      </>
    )
  if (!b || b.snapshots.length === 0)
    return (
      <>
        {header}
        <p className="text-muted-foreground">There is no backup to restore yet.</p>
      </>
    )

  const now = !job ? 0 : job.state === "loading" ? 1 : job.state === "swapped" ? 3 : 2
  const snap = b.snapshots.find((s) => s.tag === (job?.snapshot ?? pick))

  const askFor = async (what: "load" | "swap") => {
    setBusy(true)
    const r = await runAction(() => (what === "load" ? appsApi.restore(app, env, b.service, pick!) : appsApi.swap(app, env, b.service, job!.id)) as Promise<{ confirm: string }>, { error: what === "load" ? "Could not load the backup" : "Could not swap" })
    setBusy(false)
    if (r.ok && r.value.confirm) setAsking({ what, confirm: r.value.confirm })
  }
  const yes = async () => {
    if (!asking) return
    setBusy(true)
    const r =
      asking.what === "load"
        ? await runAction(() => appsApi.restore(app, env, b.service, pick!, asking.confirm) as Promise<Restore>, { success: `Loading into a new database beside ${b.service}`, error: "Could not load the backup" })
        : await runAction(() => appsApi.swap(app, env, b.service, job!.id, asking.confirm) as Promise<Restore>, { success: `${b.service} now has the backup from ${snap ? timeAgo(snap.made) : "before"}`, error: "Could not swap", invalidate: ["/v1/apps"] })
    setBusy(false)
    setAsking(undefined)
    if (r.ok) setJob(r.value)
  }
  const throwAway = async () => {
    const r = await runAction(() => appsApi.throwAway(app, env, b.service, job!.id), { success: "Threw the loaded copy away. Nothing changed.", error: "Could not throw it away" })
    if (r.ok) navigate(back)
  }

  return (
    <>
      {header}
      <StepBar steps={stages} at={now} />
      {!job && (
        <>
          <Table aria-label="Backups">
            <TableHeader>
              <TableRow>
                <TableHead className="w-10">
                  <span className="sr-only">Pick</span>
                </TableHead>
                <TableHead>Made</TableHead>
                <TableHead className="text-right">Size</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {b.snapshots.map((s) => (
                <TableRow key={s.tag} className="cursor-pointer" onClick={() => setPick(s.tag)} aria-selected={pick === s.tag}>
                  <TableCell>
                    <input type="radio" name="snap" checked={pick === s.tag} onChange={() => setPick(s.tag)} aria-label={`Backup from ${dateTime(s.made)}`} className="size-4 accent-primary outline-none dark:scheme-dark" />
                  </TableCell>
                  <TableCell>
                    {dateTime(s.made)} <span className="text-muted-foreground">({timeAgo(s.made)})</span>
                  </TableCell>
                  <TableCell className="text-right tabular-nums">{formatBytes(s.size)}</TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
          <div className="flex flex-wrap gap-2">
            <Button variant="outline" asChild>
              <Link href={back}>Cancel</Link>
            </Button>
            <Button disabled={!pick || busy} onClick={() => void askFor("load")}>
              {busy && <Spinner data-icon="inline-start" />}
              Load into a new database
            </Button>
          </div>
        </>
      )}
      {job?.state === "loading" && (
        <Section title="Loading into a new database" plain>
          <Progress value={job.progress ?? 0} aria-label="Loaded" />
          <p className="text-muted-foreground">A new, empty database beside the real one. The real one keeps working.</p>
        </Section>
      )}
      {job?.state === "failed" && <Failed title="The backup could not be loaded" error={new Error(job.error ?? "It stopped.")} />}
      {(job?.state === "ready" || job?.state === "swapped") && (
        <>
          <Section title="Look before you swap" note={snap ? `Backup from ${timeAgo(snap.made)} against now` : undefined} plain>
            <Table aria-label="Tables">
              <TableHeader>
                <TableRow>
                  <TableHead>Table</TableHead>
                  <TableHead className="text-right">Rows in the backup</TableHead>
                  <TableHead className="text-right">Rows now</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {(job.tables ?? []).map((t) => (
                  <TableRow key={t.name}>
                    <TableCell className="font-mono text-xs">{t.name}</TableCell>
                    <TableCell className="text-right tabular-nums">{t.backup.toLocaleString("en-US")}</TableCell>
                    <TableCell className="text-right tabular-nums">{t.now.toLocaleString("en-US")}</TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
            <p className="text-muted-foreground">Rows written since the backup are lost after the swap. ferrybox keeps the database of now beside it, stopped, so nothing is deleted.</p>
          </Section>
          {job.state === "ready" ? (
            <div className="flex flex-wrap gap-2">
              <Button variant="outline" onClick={() => void throwAway()}>
                Throw away
              </Button>
              <Button disabled={busy} onClick={() => void askFor("swap")}>
                {busy ? <Spinner data-icon="inline-start" /> : <ArrowLeftRightIcon data-icon="inline-start" />}
                Swap
              </Button>
            </div>
          ) : (
            <div className="flex flex-col items-start gap-3">
              <State tone="ok">Swapped. The database from before is kept beside it.</State>
              <Button variant="outline" asChild>
                <Link href={appPath(app, undefined, env)}>Back to {app}</Link>
              </Button>
            </div>
          )}
        </>
      )}
      <Ask
        open={!!asking}
        title={asking?.what === "swap" ? `Swap ${b.service}?` : "Load this backup?"}
        body={asking?.what === "swap" ? "The app stops for a few seconds while the databases swap. Rows written since the backup are lost." : `It goes into a new, empty database beside ${b.service}. Nothing changes for visitors.`}
        action={asking?.what === "swap" ? "Swap" : "Load"}
        destructive={asking?.what === "swap"}
        busy={busy}
        onYes={() => void yes()}
        onClose={() => setAsking(undefined)}
      />
    </>
  )
}
