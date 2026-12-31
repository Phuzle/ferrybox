// Restore with a button (/apps/:app/backups/restore?db=): pick a backup,
// load it into a new, empty database, look at it, then swap or throw it
// away. Visitors see nothing until the swap. After it, the old database is
// kept: go back to it, or remove it. A reload picks the restore up again.

import * as React from "react"
import { ArrowLeftRightIcon, PlayIcon, Trash2Icon, Undo2Icon } from "lucide-react"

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
import { appPath, appsApi, appsKeys, type Database, type FirstAnswer, type Restore } from "@/pages/apps/api"
import { restoreDecide, restoreFinding } from "@/pages/apps/words"
import { Ask, AskAgain, Beta, link, StepBar } from "@/pages/apps/bits"

const stages = ["Pick a backup", "Load into a new database", "Look", "Swap"]

type Step = "load" | "swap" | "back" | "old" | "took" | "didNot"

// open is a restore to pick up again after a reload: one that loads, waits
// to be looked at, or was swapped and can still go back.
const open = (r: Restore) => r.state === "loading" || r.state === "ready" || r.state === "unknown" || (r.state === "swapped" && !!r.can_go_back && !r.old_removed)
const busyWord = (r: Restore) => (typeof r.progress === "string" && r.progress ? r.progress : undefined)

export function RestorePage({ app }: { app: string }) {
  const env = useSearchParam("env") ?? "production"
  const db = useSearchParam("db")
  const q = useQuery<{ databases: Database[] }>(appsKeys.databases(app, env))
  const [pick, setPick] = React.useState<string>()
  const [job, setJob] = React.useState<Restore>()
  const [busy, setBusy] = React.useState(false)
  const [throwing, setThrowing] = React.useState<FirstAnswer>()
  const [asking, setAsking] = React.useState<{ what: Step; confirm: string; said?: FirstAnswer }>()
  const b = q.data?.databases.find((x) => x.service === db) ?? q.data?.databases[0]
  const service = b?.service

  // A restore of this database that is still open (after a reload).
  React.useEffect(() => {
    if (!service) return
    appsApi.restores(app, env, service).then(
      (r) => {
        // Go gives the newest first: after a reload, the newest open one.
        const last = r.restores.find(open)
        if (last) setJob((j) => j ?? last)
      },
      () => {}
    )
  }, [app, env, service])

  // While it loads, swaps or goes back, ask how far it is.
  React.useEffect(() => {
    if (!job || (job.state !== "loading" && job.state !== "unknown" && !busyWord(job)) || !b) return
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

  // call is one step: without a token it asks (and gets one), with it it goes.
  const decide = restoreDecide(job ?? {}, b.service)
  const call = (what: Step, token?: string) => {
    if (what === "load") return appsApi.restore(app, env, b.service, pick!, token)
    const f = { swap: appsApi.swap, back: appsApi.goBack, old: appsApi.removeOld, took: appsApi.tookPlace, didNot: appsApi.didNotTakePlace }[what]
    return f(app, env, b.service, job!.id, token)
  }
  const words: Record<Step, { error: string; success: string }> = {
    load: { error: "Could not load the backup", success: `Loading into a new database beside ${b.service}` },
    swap: { error: "Could not swap", success: `${b.service} now has the backup from ${snap ? timeAgo(snap.made) : "before"}` },
    back: { error: "Could not go back", success: `${b.service} has its data from before the swap again` },
    old: { error: "Could not remove the old database", success: "Removed the old database. There is no way back now." },
    took: { error: "Could not say so", success: decide.took.success },
    didNot: { error: "Could not say so", success: decide.didNot.success },
  }
  const askFor = async (what: Step) => {
    setBusy(true)
    const r = await runAction(() => call(what) as Promise<{ confirm: string }>, { error: words[what].error })
    setBusy(false)
    if (r.ok && r.value.confirm) setAsking({ what, confirm: r.value.confirm, said: r.value as FirstAnswer })
  }
  const yes = async () => {
    if (!asking) return
    setBusy(true)
    const w = words[asking.what]
    // An answer that is still unknown shows so on the screen, not in a toast.
    const r = await runAction(() => call(asking.what, asking.confirm) as Promise<Restore>, { success: (v: Restore) => (v.state === "unknown" ? undefined : w.success), error: w.error, invalidate: asking.what === "load" ? undefined : ["/v1/apps"] })
    setBusy(false)
    setAsking(undefined)
    if (r.ok) setJob(r.value)
  }
  const ask: Record<Step, { title: string; body: string; action: string }> = {
    load: { title: "Load this backup?", body: `It goes into a new, empty database beside ${b.service}. Nothing changes for visitors.`, action: "Load" },
    swap: { title: `Swap ${b.service}?`, body: "The app stops for a few seconds while the databases swap. Rows written since the backup are lost.", action: "Swap" },
    back: { title: "Go back to before the swap?", body: `The app stops for a few seconds, and ${b.service} gets the database it had before. The loaded backup stays beside it.`, action: "Go back" },
    old: { title: "Remove the old database?", body: "The database from before the swap is deleted. After this there is no way back.", action: "Remove" },
    // The words follow what was asked: the swap, or the way back after it.
    took: decide.took,
    didNot: decide.didNot,
  }
  // After a swap whose host restarted, the app may be stopped.
  const startApp = () => runAction(() => appsApi.start(app, env), { success: `Starting ${app}`, error: `Could not start ${app}`, invalidate: ["/v1/apps"] })
  // Throw away: after a way back Go asks first; its words show before the yes.
  const throwAway = async (token?: string) => {
    setBusy(true)
    const r = await runAction(() => appsApi.throwAway(app, env, b.service, job!.id, token), { success: (v: { done?: Restore }) => (v.done ? "Threw the loaded copy away. Nothing changed." : undefined), error: "Could not throw it away" })
    setBusy(false)
    if (!r.ok) return
    if (r.value.asked) return setThrowing(r.value.asked)
    setThrowing(undefined)
    navigate(back)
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
          {typeof job.progress === "number" ? <Progress value={job.progress} aria-label="Loaded" /> : <State tone="ok" spin>{job.progress || "Loading"}</State>}
          <p className="text-muted-foreground">A new, empty database beside the real one. The real one keeps working.</p>
        </Section>
      )}
      {job && restoreFinding(job) && (
        <Section title={restoreFinding(job)!.title} plain>
          <State tone="warn" spin>
            Still finding out
          </State>
          <p className="text-muted-foreground">{restoreFinding(job)!.body}</p>
          {/* For a host that does not answer any more: the user says how it ended. */}
          <div className="flex flex-wrap gap-2">
            <Button variant="outline" disabled={busy} onClick={() => void askFor("took")}>
              {decide.took.action}
            </Button>
            <Button variant="outline" disabled={busy} onClick={() => void askFor("didNot")}>
              It did not
            </Button>
          </div>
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
                    <TableCell className="text-right tabular-nums">{t.backup < 0 ? <span className="text-muted-foreground">Not known</span> : t.backup.toLocaleString("en-US")}</TableCell>
                    <TableCell className="text-right tabular-nums">{t.now_unknown ? <span className="text-muted-foreground">Not known</span> : t.now < 0 ? <span className="text-muted-foreground">No such table</span> : `${t.now_about ? "about " : ""}${t.now.toLocaleString("en-US")}`}</TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
            <p className="text-muted-foreground">Rows written since the backup are lost after the swap. ferrybox keeps the database of now beside it, stopped, so nothing is deleted.</p>
            {job.not_copied && <p className="text-warn-text">{job.not_copied}</p>}
          </Section>
          {/* Why the last step did not take place, in Go's words (T-122 third). */}
          {job.error && !busyWord(job) && <p className="text-warn-text">{job.error}</p>}
          {job.warning && (
            <div className="flex flex-col items-start gap-2">
              <p className="text-warn-text">{job.warning.charAt(0).toUpperCase() + job.warning.slice(1)}.</p>
              {/start it$/.test(job.warning) && (
                <Button variant="outline" disabled={busy} onClick={() => void startApp()}>
                  <PlayIcon data-icon="inline-start" />
                  Start {app}
                </Button>
              )}
            </div>
          )}
          {busyWord(job) ? (
            <State tone="ok" spin>
              {busyWord(job)}
            </State>
          ) : job.state === "ready" ? (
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
              <State tone="ok">{job.can_go_back && !job.old_removed ? "Swapped. The database from before is kept beside it." : "Swapped. The database from before is removed."}</State>
              {job.error && <p className="text-bad-text">{job.error}</p>}
              <div className="flex flex-wrap gap-2">
                <Button variant="outline" asChild>
                  <Link href={appPath(app, undefined, env)}>Back to {app}</Link>
                </Button>
                {job.can_go_back && !job.old_removed && (
                  <>
                    <Button variant="outline" disabled={busy} onClick={() => void askFor("back")}>
                      <Undo2Icon data-icon="inline-start" />
                      Go back to before
                    </Button>
                    <Button variant="outline" disabled={busy} onClick={() => void askFor("old")}>
                      <Trash2Icon data-icon="inline-start" />
                      Remove the old database
                    </Button>
                  </>
                )}
              </div>
            </div>
          )}
        </>
      )}
      <AskAgain asked={throwing} title="Throw away the loaded copy?" action="Throw away" busy={busy} onYes={() => void throwAway(throwing?.confirm)} onClose={() => setThrowing(undefined)} />
      <Ask
        open={!!asking}
        title={asking ? ask[asking.what].title : ""}
        body={asking ? ask[asking.what].body : ""}
        action={asking ? ask[asking.what].action : ""}
        destructive={asking?.what === "swap" || asking?.what === "old"}
        busy={busy}
        onYes={() => void yes()}
        onClose={() => setAsking(undefined)}
      >
        {/* What the daemon says before this yes: its sentence and warnings. */}
        {asking?.said && [asking.said.error, asking.said.warning, ...(asking.said.warnings ?? []), ...(asking.said.stays ?? [])].filter((x): x is string => !!x).map((x) => (
          <p key={x} className="text-sm text-muted-foreground">
            {x}
          </p>
        ))}
      </Ask>
    </>
  )
}
