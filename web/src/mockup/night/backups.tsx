import * as React from "react"
import { CalendarClockIcon, PlusIcon, RotateCcwIcon } from "lucide-react"

import { AddAppDialog } from "@/components/sync-dialogs"
import { Button } from "@/components/ui/button"
import { timeAgo } from "@/lib/format"

import { RunButton } from "../actions"
import { clock, Failed } from "../bits"
import { useOpen } from "../dialogs"
import { sizeText, storage } from "../metrics"
import { Go, to } from "../route"
import { fromWord, inTime, scheduleWords, took, useBackupView } from "../views"
import { anyLoading, backupJobs, byTone, firstError, jobID, useWorld } from "../world"
import { act, Cell, Facts, Line, List, more, Nothing, Quiet, Reading, RowLink, Section, Segments, toneInk, wide, Word } from "./parts"
import { Page } from "./shell"

export function BackupsScreen() {
  const w = useWorld()
  const [adding, setAdding] = React.useState(false)
  const error = firstError(w.apps, w.pulls, w.runs)
  const waiting = anyLoading(w.apps, w.pulls, w.schedules, w.runs)
  const jobs = backupJobs(w).sort(byTone)
  return (
    <Page title="Apps" lead={!error && !waiting && jobs.length > 0 && `${sizeText(storage(w).total)} stored on this Mac`} actions={<Button className={act} onClick={() => setAdding(true)}><PlusIcon data-icon="inline-start" />Add app</Button>}>
      {error ? <Failed what="backups" error={error} /> : waiting ? <Reading what="backups" /> : jobs.length === 0 ? <Nothing>No backups yet</Nothing> : (
        <List label="Backups" head={[{ name: "State" }, { name: "Backup" }, { name: "Last good", className: "max-sm:hidden" }, { name: "Next", className: "max-md:hidden" }, { name: "From", className: "max-lg:hidden" }, { name: "Size", className: "text-right" }]}>
          {jobs.map((j) => {
            const last = j.runs.find((r) => r.state === "done")
            return (
              <Line key={jobID(j)}>
                <Cell><Word tone={j.tone}>{j.words}</Word></Cell>
                <Cell><RowLink to={`${to.backup(j.app)}?job=${encodeURIComponent(j.job)}`}>{j.app}<span className="font-normal text-muted-foreground">/{j.job}</span></RowLink></Cell>
                <Cell className="max-sm:hidden">{j.lastGood ? timeAgo(new Date(j.lastGood).toISOString(), w.now) : ""}</Cell>
                <Cell className={wide.md}>{j.next && inTime(j.next, w.now)}</Cell>
                <Cell className={wide.lg}>{fromWord(j)}</Cell>
                <Cell className="text-right">{last && sizeText(last.bytes)}</Cell>
              </Line>
            )
          })}
        </List>
      )}
      {adding && <AddAppDialog onClose={() => setAdding(false)} />}
    </Page>
  )
}

export function BackupScreen({ name }: { name: string }) {
  const w = useWorld()
  const open = useOpen()
  const v = useBackupView(w, name, 12)
  const { app, job, lastGood } = v
  const error = firstError(w.apps, w.pulls, w.runs) ?? v.error
  if (error || !app || !job || v.loading)
    return <Page title={name}>{error ? <Failed what="this app" error={error} /> : anyLoading(w.apps, w.pulls, w.runs) || v.loading ? <Reading what={name} /> : <Quiet>{app ? "No backup yet" : `No app ${name}`}</Quiet>}</Page>
  const sent = job.host === undefined
  return (
    <Page
      title={name}
      lead={<Word tone={job.tone}><span className={toneInk[job.tone]}>{job.words}</span></Word>}
      actions={
        <>
          {lastGood?.tag && <Button variant="outline" className={more} onClick={() => open({ kind: "restore", snapshot: { app: name, job: job.job, tag: lastGood.tag! }, committed: new Date(lastGood.at).toISOString() })}><RotateCcwIcon data-icon="inline-start" />Restore</Button>}
          <Button variant="outline" className={more} onClick={() => open({ kind: "schedule", app: name, job: job.job, schedule: job.schedule, pushed: sent })}><CalendarClockIcon data-icon="inline-start" />Schedule</Button>
          {!sent && <RunButton app={name} job={job.job} label="Run now" className={act} disabled={!!job.running} />}
        </>
      }
    >
      <Facts
        items={[
          ["Next", job.next ? clock(job.next, w.now) : scheduleWords(job)],
          ["Last good", lastGood ? clock(lastGood.at, w.now) : "None"],
        ]}
      />
      <Section title="Runs" action={app.jobs.length > 1 && <Segments label="Job" value={job.job} options={app.jobs.map((j) => ({ id: j.job, name: j.job }))} onPick={v.setJob} />}>
        {v.shown.length === 0 ? <Nothing>None yet</Nothing> : (
          <List label="Runs" head={[{ name: "When" }, { name: "Result" }, { name: "Took", className: "text-right max-sm:hidden" }, { name: "Size", className: "text-right" }]}>
            {v.shown.map((b) => (
              <Line key={b.id}>
                <Cell><RowLink to={sent ? to.snapshot(b.id, name, job.job) : to.run(b.id)}>{clock(b.at, w.now)}</RowLink></Cell>
                <Cell className="w-1/2 max-w-0"><div className="truncate"><Word tone={b.tone}>{b.problem ?? "Good"}</Word></div></Cell>
                <Cell className={`text-right ${wide.sm}`}>{b.tookMs && took(b.tookMs)}</Cell>
                <Cell className="text-right">{b.tone !== "bad" && sizeText(b.bytes)}</Cell>
              </Line>
            ))}
          </List>
        )}
        {v.more && <Go to={`${sent ? "/sync/snapshots" : "/sync/runs"}?${new URLSearchParams({ app: name, job: job.job })}`} className="mt-4 self-start rounded text-[13px] text-muted-foreground outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring">All {sent ? "snapshots" : "runs"}</Go>}
      </Section>
    </Page>
  )
}
