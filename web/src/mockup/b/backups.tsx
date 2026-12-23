import * as React from "react"
import { cn } from "cn"
import { CalendarClockIcon, FileIcon, FolderIcon, RotateCcwIcon, CornerLeftUpIcon } from "lucide-react"

import { Button } from "@/components/ui/button"
import { plural, sentence } from "@/lib/format"
import { hostName, timingText } from "@/lib/pulls"
import { formatBytes, syncKeys, type FileList } from "@/lib/sync"
import { useQuery } from "@/lib/use-query"
import { setSearchParams } from "@/lib/router"

import { RunButton } from "../actions"
import { useBackups, type Backup } from "../backup-history"
import { Ago, clock, Failed, Nothing, State, toneBg, Waiting } from "../bits"
import { useOpen } from "../dialogs"
import { ProposedLinks } from "../proposed/links"
import { Go, to, useRoute } from "../route"
import { backupApps, servers, span, useWorld, type BackupJob } from "../world"
import { bParts } from "./parts"

const { Page, Section, Row } = bParts

export function Backups() {
  const w = useWorld()
  const apps = backupApps(w)
  const total = apps.reduce((n, a) => n + (a.app?.storedBytes ?? 0), 0)
  const biggest = Math.max(1, ...apps.map((a) => a.app?.storedBytes ?? 0))
  // In the order of the column: this Mac, the servers, then what comes by itself.
  const order = ["", ...servers(w).map((h) => h.name)]
  const place = (h: string | undefined) => (h === undefined ? order.length + 1 : order.includes(h) ? order.indexOf(h) : order.length)
  const places = [...new Set(apps.map((a) => a.host))].sort((a, b) => place(a) - place(b))
  return (
    <Page title="Stored backups" lead={apps.length ? `${formatBytes(total)} on this Mac, by the place it came from.` : "Copies of your apps' files and databases, kept on this Mac."}>
      {w.apps.error && !w.apps.data ? (
        <Failed what="the backups" error={w.apps.error} />
      ) : w.apps.loading || w.schedules.loading ? (
        <Waiting rows={7} what="backups" />
      ) : apps.length === 0 ? (
        <Nothing title="Nothing is stored yet">Pick a server and say which folders and databases to fetch. The first backup is full; later ones only carry what changed.</Nothing>
      ) : (
        places.map((p) => (
          <Section key={p ?? "sent"} title={p === undefined ? "Sent by the app itself" : p === "" ? "From this Mac" : <>From <Go to={to.server(p)} className="underline underline-offset-4">{hostName(p)}</Go></>}>
            {apps
              .filter((a) => a.host === p)
              .map((a) => {
                const good = Math.max(0, ...a.jobs.map((j) => j.lastGood ?? 0))
                return (
                  <Row
                    key={a.name}
                    to={to.backup(a.name)}
                    title={a.name}
                    detail={a.jobs.map((j) => j.job).join(", ")}
                    middle={
                      <span className="flex flex-col gap-1">
                        <span className="text-sm tabular-nums">{formatBytes(a.app?.storedBytes ?? 0)}</span>
                        <span className="h-1.5 rounded-[2px] bg-foreground" style={{ width: `max(2px, ${(100 * (a.app?.storedBytes ?? 0)) / biggest}%)` }} aria-hidden />
                      </span>
                    }
                    state={
                      <span className="flex w-32 flex-col">
                        <State tone={a.tone}>{a.words}</State>
                        {good > 0 && <span className="text-sm text-muted-foreground"><Ago at={good} now={w.now} /></span>}
                      </span>
                    }
                  />
                )
              })}
          </Section>
        ))
      )}
      <ProposedLinks area="backups" />
    </Page>
  )
}

export function BackupApp({ name }: { name: string }) {
  const w = useWorld()
  const open = useOpen()
  const { params } = useRoute()
  const a = backupApps(w).find((x) => x.name === name)
  const up = { to: to.backups, label: "Stored backups" }
  if (!a || w.schedules.loading)
    return (
      <Page title={name} up={up}>
        {w.apps.loading || (a && w.schedules.loading) ? <Waiting what={name} /> : w.apps.error ? <Failed what={name} error={w.apps.error} /> : <Nothing title="ferrybox has no backups of it">The app may have been removed.</Nothing>}
      </Page>
    )
  const j = a.jobs.find((x) => x.job === params.get("job")) ?? a.jobs[0]
  return (
    <Page
      title={name}
      up={up}
      lead={a.host ? <>Comes from <Go to={to.server(a.host)} className="underline underline-offset-4">{a.host}</Go></> : a.host === "" ? "Comes from this Mac" : "Sent by the app itself"}
      actions={
        j && (
          <>
            <Button variant="outline" onClick={() => open({ kind: "schedule", app: j.app, job: j.job, schedule: j.schedule, pushed: j.host === undefined })}>
              <CalendarClockIcon data-icon="inline-start" />
              {j.host === undefined ? "Late alert" : "Schedule"}
            </Button>
            {j.host !== undefined && !j.running && <RunButton app={j.app} job={j.job} />}
          </>
        )
      }
    >
      {!j ? (
        <Nothing title="It has no backup jobs">Say what to fetch from it, and when.</Nothing>
      ) : (
        <>
          {a.jobs.length > 1 && (
            <div role="group" aria-label="What is backed up" className="-mb-4 flex flex-wrap gap-2">
              {a.jobs.map((x) => (
                <button
                  key={x.job}
                  type="button"
                  aria-pressed={x === j}
                  onClick={() => setSearchParams({ job: x.job }, { replace: true })}
                  className={cn("flex h-10 cursor-pointer items-center gap-3 rounded-lg border border-input bg-card px-3.5 text-sm font-medium outline-none hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring", x === j && "border-2 border-foreground")}
                >
                  {x.job}
                  <State tone={x.tone}>{x.words}</State>
                </button>
              ))}
            </div>
          )}
          <History key={j.job} j={j} now={w.now} />
        </>
      )}
      <ProposedLinks area="backups" />
    </Page>
  )
}

// A shelf: the backups on the left, what is in the picked one on the right.
function History({ j, now }: { j: BackupJob; now: number }) {
  const { list, loading, error } = useBackups(j)
  const [picked, setPicked] = React.useState<string>()
  const [many, setMany] = React.useState(12)
  const ref = React.useRef<HTMLUListElement>(null)
  if (error) return <Failed what={`the backups of ${j.job}`} error={error} />
  if (loading) return <Waiting what={`the backups of ${j.job}`} />
  const all = list.filter((b) => !b.running)
  const b = all.find((x) => x.id === picked) ?? all.find((x) => x.tone === "ok") ?? all[0]
  if (!b) return <Nothing title="No backup yet">The first one comes with the schedule, or when you start it.</Nothing>
  const shown = all.slice(0, many)
  const value = (x: Backup) => x.stored ?? x.bytes
  const high = Math.max(1, ...shown.map(value))
  const move = (e: React.KeyboardEvent) => {
    const step = { ArrowDown: 1, ArrowUp: -1 }[e.key]
    const next = step && shown[shown.indexOf(b) + step]
    if (!next) return
    e.preventDefault()
    setPicked(next.id)
    ref.current?.querySelector<HTMLElement>(`[data-id="${next.id}"]`)?.focus()
  }
  return (
    <div className="grid items-start gap-x-6 gap-y-6 md:grid-cols-[18rem_minmax(0,1fr)] lg:grid-cols-[20rem_minmax(0,1fr)]">
      <section aria-labelledby="shelf" className="flex flex-col gap-2 max-md:order-2">
        <div>
          <h2 id="shelf" className="text-lg font-semibold tracking-[-0.01em]">
            {plural(all.length, "backup")}
          </h2>
          <p className="text-sm text-muted-foreground">
            {j.schedule ? timingText(j.schedule) : "No schedule"}
            {j.next && `, next in ${span(j.next - now)}`}. Bars: {j.host === undefined ? "size" : "new data"}.
          </p>
        </div>
        {j.running && <State tone="ok">Backing up now, {formatBytes(j.running.bytes)} so far</State>}
        <ul ref={ref} role="radiogroup" aria-label={`Backups of ${j.job}, newest first`} onKeyDown={move} className="overflow-hidden rounded-lg border border-border bg-card">
          {shown.map((x) => (
            <li key={x.id} role="presentation" className="border-b border-border last:border-b-0">
              <button
                type="button"
                role="radio"
                data-id={x.id}
                aria-checked={x === b}
                tabIndex={x === b ? 0 : -1}
                onClick={() => setPicked(x.id)}
                className={cn("grid h-10 w-full cursor-pointer grid-cols-[8.5rem_minmax(0,1fr)] items-center gap-3 px-3 text-left text-sm outline-none hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset", x === b && "bg-hull text-hull-foreground hover:bg-hull")}
              >
                <span className="font-medium tabular-nums">{clock(x.at, now)}</span>
                {x.tone === "bad" ? (
                  <State tone="bad" className={cn("truncate", x === b && "text-hull-foreground")}>Failed</State>
                ) : (
                  <span className="flex items-center gap-2">
                    <span className={cn("h-2 rounded-[2px]", toneBg[x.tone])} style={{ width: `max(3px, ${(60 * value(x)) / high}%)` }} aria-hidden />
                    <span className={cn("text-xs whitespace-nowrap tabular-nums", x === b ? "text-hull-muted" : "text-muted-foreground")}>{formatBytes(value(x))}</span>
                  </span>
                )}
              </button>
            </li>
          ))}
        </ul>
        {all.length > many && (
          <Button variant="outline" onClick={() => setMany(many + 30)}>
            Show older ones
          </Button>
        )}
      </section>
      <Picked key={b.id} b={b} j={j} now={now} />
    </div>
  )
}

function Picked({ b, j, now }: { b: Backup; j: BackupJob; now: number }) {
  const open = useOpen()
  const [path, setPath] = React.useState("")
  const snapshot = b.tag && b.tone === "ok" ? { app: j.app, job: j.job, tag: b.tag } : undefined
  const files = useQuery<FileList>(snapshot ? syncKeys.files(snapshot, path) : null)
  const restore = (p?: string) => snapshot && open({ kind: "restore", snapshot, committed: new Date(b.at).toISOString(), path: p })
  return (
    <section aria-labelledby="picked" className="flex min-w-0 flex-col gap-3 md:sticky md:top-14">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0">
          <h2 id="picked" className="text-lg font-semibold tracking-[-0.01em] tabular-nums">
            {clock(b.at, now)}
          </h2>
          <p className="text-sm text-muted-foreground tabular-nums">
            {b.problem ? (
              <State tone="bad">{b.problem}</State>
            ) : (
              `${b.files.toLocaleString("en-US")} files, ${formatBytes(b.bytes)}`
            )}
          </p>
        </div>
        {snapshot && (
          <Button variant="outline" onClick={() => restore()}>
            <RotateCcwIcon data-icon="inline-start" />
            Restore all of it
          </Button>
        )}
      </div>
      {b.problem ? (
        <p className="rounded-lg border border-border bg-card px-4 py-3 text-sm break-words">{b.error ? `${sentence(b.error)}.` : "It said nothing more."} Nothing was stored that time; the backup before it is whole.</p>
      ) : files.error && !files.data ? (
        <Failed what="its files" error={files.error} />
      ) : files.loading ? (
        <Waiting rows={5} what="its files" />
      ) : (
        <ul aria-label={path ? `Files in ${path}` : "Files"} className="overflow-hidden rounded-lg border border-border bg-card">
          {path && (
            <li className="border-b border-border">
              <button type="button" onClick={() => setPath(path.split("/").slice(0, -1).join("/"))} className="flex h-11 w-full cursor-pointer items-center gap-3 px-4 text-sm font-medium outline-none hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset">
                <CornerLeftUpIcon className="size-4 text-muted-foreground" aria-hidden />
                Out of {path}
              </button>
            </li>
          )}
          {files.data?.entries.map((e) => {
            const folder = e.type === "dir"
            const Icon = folder ? FolderIcon : FileIcon
            return (
              <li key={e.path} className="flex min-h-11 items-center gap-3 border-b border-border py-1 pr-2 pl-4 text-sm last:border-b-0">
                <Icon className="size-4 shrink-0 text-muted-foreground" aria-hidden />
                {folder ? (
                  <button type="button" onClick={() => setPath(e.path)} className="min-w-0 cursor-pointer truncate font-medium underline-offset-4 outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring">
                    {e.name}
                  </button>
                ) : (
                  <span className="min-w-0 truncate">{e.name}</span>
                )}
                <span className="ml-auto shrink-0 text-muted-foreground tabular-nums">{formatBytes(e.bytes ?? e.size ?? 0)}</span>
                <Button variant="ghost" size="icon" aria-label={`Restore ${e.name}`} title={`Restore ${e.name}`} onClick={() => restore(e.path)}>
                  <RotateCcwIcon />
                </Button>
              </li>
            )
          })}
          {files.data?.entries.length === 0 && <li className="px-4 py-3 text-sm text-muted-foreground">Nothing in here.</li>}
        </ul>
      )}
    </section>
  )
}
