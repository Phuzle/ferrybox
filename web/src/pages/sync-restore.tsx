import * as React from "react"
import { ArchiveRestoreIcon, ChevronLeftIcon, ChevronRightIcon } from "lucide-react"

import { LearnMore } from "@/components/learn"
import { BackupBars } from "@/components/backup-bars"
import { Facts, Failed, Nothing, PageHeader, Reading, Section } from "@/components/page"
import { State } from "@/components/state"
import { NotHere } from "@/components/sync-bits"
import { RestoreDialog } from "@/components/sync-dialogs"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { UntrustedText } from "@/components/untrusted-text"
import { request } from "@/lib/api"
import { dateTime, plural } from "@/lib/format"
import { lastGoodBefore, localInput } from "@/lib/restore"
import { Link, setSearchParams, useSearchParam } from "@/lib/router"
import { appsPath, errorCode, formatBytes, snapshotPath, syncKeys, type FileList, type Snapshot, type SnapshotDetail, type SnapshotList, type SyncAppDetail } from "@/lib/sync"
import { useQuery } from "@/lib/use-query"

// How many backups the bars show at once.
const perPage = 50

const kindWords: Record<string, string> = { folder: "Folder", sqlite: "SQLite", postgres: "PostgreSQL", mysql: "MySQL", mongodb: "MongoDB", redis: "Redis" }

// SyncRestorePage (/sync/apps/:app/restore) gets an app's data back,
// starting from a moment instead of a list of snapshots.
export function SyncRestorePage({ app }: { app: string }) {
  const q = useQuery<SyncAppDetail>(syncKeys.app(app))
  const asked = useSearchParam("job")
  if (errorCode(q.error) === "tenant_unknown" || errorCode(q.error) === "name_invalid")
    return (
      <NotHere title={`No app ${app}`} back="All apps" href={appsPath}>
        ferrybox has no app with that name. It may have been removed.
      </NotHere>
    )
  const jobs = (q.data?.jobs ?? []).filter((j) => j.snapshots > 0).sort((a, b) => (b.newestAt ?? "").localeCompare(a.newestAt ?? ""))
  const job = jobs.find((j) => j.name === asked) ?? jobs[0]
  return (
    <>
      <PageHeader
        title={`Restore ${app}`}
        summary={<>Into a new folder on this Mac. The app itself is not touched. <LearnMore slug="sync/restore" what="restoring" /></>}
        actions={
          jobs.length > 1 && (
            <Select value={job.name} onValueChange={(v) => setSearchParams({ job: v }, { replace: true })}>
              <SelectTrigger aria-label="Job">
                <SelectValue />
              </SelectTrigger>
              <SelectContent align="end">
                {jobs.map((j) => (
                  <SelectItem key={j.name} value={j.name}>
                    {j.name}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          )
        }
      />
      {!q.data ? (
        q.error ? (
          <Failed title={`Could not read ${app}`} error={q.error} onRetry={() => void q.refresh()} />
        ) : (
          <Reading what="its backups" />
        )
      ) : job ? (
        <PickBackup key={job.name} app={app} job={job.name} />
      ) : (
        <Nothing>No backup to go back to yet</Nothing>
      )}
    </>
  )
}

// A disabled button would lose the focus.
const offButton = "aria-disabled:cursor-default aria-disabled:opacity-50"

function PickBackup({ app, job }: { app: string; job: string }) {
  // The tags the pages of older backups start after: the last is shown.
  const [afters, setAfters] = React.useState<string[]>([])
  const list = useQuery<SnapshotList>(syncKeys.snapshots(app, job, afters.at(-1), perPage))
  const [tag, setTag] = React.useState<string>()
  const [before, setBefore] = React.useState("")
  const [hint, setHint] = React.useState("")
  const search = React.useRef(0)
  const id = React.useId()
  // Now, once: the field's limit does not move while someone picks.
  const [now] = React.useState(() => Date.now())

  // While another page loads the one before stays, so that the button that
  // was pressed keeps the focus.
  const [shown, setShown] = React.useState<SnapshotList>()
  if (list.data && list.data !== shown) setShown(list.data)
  const turning = !list.data
  const rows = (list.data ?? shown)?.snapshots
  if (!rows) return list.error ? <Failed title="Could not read the backups" error={list.error} onRetry={() => void list.refresh()} /> : <Reading what="its backups" />
  // Without a choice: the newest that is not damaged.
  const picked = rows.find((s) => s.tag === tag) ?? rows.find((s) => !s.damaged) ?? rows[0]
  if (!picked) return <Nothing>No backup to go back to yet</Nothing>
  const at = rows.indexOf(picked)

  const pick = (t: string) => {
    search.current++
    setTag(t)
    setBefore("")
    setHint("")
  }
  // Goes through the pages, newest first, until one holds a good backup
  // that is old enough.
  const find = async (value: string) => {
    const mine = ++search.current
    setBefore(value)
    const moment = Date.parse(value)
    if (Number.isNaN(moment)) return setHint("")
    setHint("Looking…")
    try {
      const pages: string[] = []
      for (;;) {
        const page = await request<SnapshotList>("GET", syncKeys.snapshots(app, job, pages.at(-1), perPage))
        if (mine !== search.current) return
        const hit = lastGoodBefore(page.snapshots, moment)
        if (hit) {
          setAfters(pages)
          setTag(hit.tag)
          return setHint("The last good backup before that is picked.")
        }
        if (!page.next) return setHint("No good backup is that old.")
        pages.push(page.next)
      }
    } catch {
      if (mine === search.current) setHint("Could not look for it. Pick a backup below.")
    }
  }
  const older = () => {
    const next = list.data?.next
    if (!next) return
    pick("")
    setAfters([...afters, next])
  }
  const newer = () => {
    if (!afters.length) return
    pick("")
    setAfters(afters.slice(0, -1))
  }
  const words = (s: Snapshot) => `${dateTime(s.committed)}, ${formatBytes(s.bytes)}${s.damaged ? ", damaged" : ""}`

  return (
    <>
      <Section title="Go back to" plain>
        {list.error && !list.data && <Failed title="Could not read these backups" error={list.error} onRetry={() => void list.refresh()} />}
        <div className="flex flex-col gap-4" aria-busy={turning}>
          <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
            <Label htmlFor={`${id}at`}>It still worked at</Label>
            <Input id={`${id}at`} type="datetime-local" className="w-56 dark:scheme-dark" max={localInput(now)} value={before} onChange={(e) => void find(e.target.value)} aria-describedby={`${id}hint`} />
            <span id={`${id}hint`} aria-live="polite" className="text-muted-foreground">
              {hint || "Or pick a backup below."}
            </span>
          </div>
          <BackupBars
            label={`Backups of ${app}/${job}, oldest first`}
            picked={picked.tag}
            onPick={pick}
            bars={[...rows].reverse().map((s) => ({ id: s.tag, tone: s.damaged ? "bad" : "ok", value: s.bytes, title: words(s) }))}
          />
          {((list.data ?? shown)?.next || afters.length > 0) && (
            <div className="flex justify-between">
              <Button variant="ghost" size="sm" className={offButton} aria-disabled={!list.data?.next} onClick={older}>
                <ChevronLeftIcon data-icon="inline-start" />
                Older backups
              </Button>
              <Button variant="ghost" size="sm" className={offButton} aria-disabled={afters.length === 0} onClick={newer}>
                Newer backups
                <ChevronRightIcon data-icon="inline-end" />
              </Button>
            </div>
          )}
          <Facts
            items={[
              [
                "Picked",
                <span key="p" className="-my-1 inline-flex items-center gap-1">
                  <Link href={snapshotPath({ app, job, tag: picked.tag })} className="underline underline-offset-4">
                    {dateTime(picked.committed)}
                  </Link>
                  <Button variant="ghost" size="icon-sm" aria-label="One backup older" title="One backup older" className={offButton} aria-disabled={at === rows.length - 1} onClick={() => rows[at + 1] && pick(rows[at + 1].tag)}>
                    <ChevronLeftIcon />
                  </Button>
                  <Button variant="ghost" size="icon-sm" aria-label="One backup newer" title="One backup newer" className={offButton} aria-disabled={at === 0} onClick={() => rows[at - 1] && pick(rows[at - 1].tag)}>
                    <ChevronRightIcon />
                  </Button>
                </span>,
              ],
              [
                "State",
                <State key="s" tone={picked.damaged ? "bad" : "ok"}>
                  {picked.damaged ? "Damaged" : "Good"}
                </State>,
              ],
              ["Holds", `${plural(picked.files, "file")}, ${formatBytes(picked.bytes)}`],
            ]}
          />
          {picked.damaged && <p className="text-muted-foreground">Some of its data is damaged. A restore brings back what is intact and lists the rest.</p>}
        </div>
      </Section>
      {turning ? !list.error && <Reading what="these backups" /> : <TakeOut key={picked.tag} app={app} job={job} snapshot={picked} />}
    </>
  )
}

// TakeOut picks everything, or one of what the job backs up.
function TakeOut({ app, job, snapshot }: { app: string; job: string; snapshot: Snapshot }) {
  const r = { app, job, tag: snapshot.tag }
  const top = useQuery<FileList>(syncKeys.files(r, ""))
  const sources = useQuery<SnapshotDetail>(syncKeys.snapshot(r)).data?.sources
  const [path, setPath] = React.useState("")
  const [open, setOpen] = React.useState(false)
  const name = React.useId()
  if (top.error && !top.data) return <Failed title="Could not read what is in it" error={top.error} onRetry={() => void top.refresh()} />
  if (!top.data) return <Reading what="what is in it" />
  const parts = top.data.entries.map((e) => ({ path: e.path, bytes: e.bytes ?? e.size ?? 0, kind: sources?.find((s) => s.name === e.path)?.kind }))
  const bytes = path ? (parts.find((p) => p.path === path)?.bytes ?? 0) : snapshot.bytes
  const row = (p: string, label: React.ReactNode, what: string, size: number) => (
    <label key={p} className="flex cursor-pointer items-center gap-3 border-b py-2.5 has-focus-visible:ring-2 has-focus-visible:ring-ring">
      <input type="radio" name={name} className="size-4 accent-primary outline-none dark:scheme-dark" checked={path === p} onChange={() => setPath(p)} />
      <span className="min-w-0 flex-1">
        <span className="font-medium wrap-anywhere">{label}</span>
        {what && <span className="ml-3 text-muted-foreground">{what}</span>}
      </span>
      <span className="text-muted-foreground tabular-nums">{formatBytes(size)}</span>
    </label>
  )
  return (
    <Section title="Take out" plain>
      <fieldset className="border-t">
        <legend className="sr-only">What to restore</legend>
        {row("", "Everything", "", snapshot.bytes)}
        {parts.length > 1 && parts.map((p) => row(p.path, <UntrustedText text={p.path} />, p.kind ? (kindWords[p.kind] ?? p.kind) : "", p.bytes))}
      </fieldset>
      <Button className="mt-4 w-fit" onClick={() => setOpen(true)}>
        <ArchiveRestoreIcon data-icon="inline-start" />
        Restore {formatBytes(bytes)}
      </Button>
      {open && <RestoreDialog snapshot={r} committed={snapshot.committed} path={path} onClose={() => setOpen(false)} />}
    </Section>
  )
}
