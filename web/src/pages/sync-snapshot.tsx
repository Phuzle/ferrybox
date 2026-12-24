import * as React from "react"
import { ArchiveRestoreIcon, EllipsisIcon, FileIcon, FileSymlinkIcon, FlaskConicalIcon, FolderIcon, GitCompareIcon, ShieldCheckIcon, Trash2Icon, TriangleAlertIcon } from "lucide-react"

import { Details, Failed, Field, Nothing, PageHeader, Reading, Section } from "@/components/page"
import { State } from "@/components/state"
import { DownloadButton, NotHere, Pager, TaskTable, tooMany, useConfirm, useTasks, When } from "@/components/sync-bits"
import { RestoreDialog } from "@/components/sync-dialogs"
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu"
import { UntrustedText } from "@/components/untrusted-text"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { Select, SelectContent, SelectGroup, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group"
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip"
import { errorMessage, runAction } from "@/lib/actions"
import { dateTime, plural } from "@/lib/format"
import { buildPath, withSearch } from "@/lib/paths"
import { Link, navigate, rowLink, useSearchParam } from "@/lib/router"
import { startTest } from "@/lib/start-test"
import { appPath, errorCode, formatBytes, jobPath, modeText, offsetParam, pathCrumbs, snapshotPath, snapshotsPath, syncApi, syncData, syncKeys, taskOf, tasksPath, type DiffChange, type FileEntry, type FileList, type RemoveSnapshotAsk, type SnapshotDetail, type SnapshotDiff, type SnapshotList, type SnapshotRef } from "@/lib/sync"
import type { Tone } from "@/lib/tone"
import { visibleText } from "@/lib/untrusted"
import { useQuery } from "@/lib/use-query"

// SyncSnapshotPage is one snapshot (/sync/snapshots/:tag?app=&job=): its
// files (?path=), what changed since another (?view=changes&from=), and
// check, download, restore and remove. What came out of the backup (names,
// targets, labels) is shown through UntrustedText only.
export function SyncSnapshotPage({ tag }: { tag: string }) {
  const app = useSearchParam("app")
  const job = useSearchParam("job")
  if (!app || !job)
    return (
      <NotHere title="Which backup job?" back="All backup jobs" href={snapshotsPath}>
        The address names a snapshot but not its app and job.
      </NotHere>
    )
  return <SnapshotView key={`${app}/${job}/${tag}`} r={{ app, job, tag }} />
}

function SnapshotView({ r }: { r: SnapshotRef }) {
  const q = useQuery<SnapshotDetail>(syncKeys.snapshot(r))
  const tasks = useTasks()
  const view = useSearchParam("view") === "changes" ? "changes" : "files"
  const [restoring, setRestoring] = React.useState<{ path: string }>()
  const [checking, setChecking] = React.useState(false)
  const list = jobPath(r.app, r.job)
  const remove = useConfirm<RemoveSnapshotAsk>({
    ask: () => syncApi.askRemoveSnapshot(r),
    run: (token) => syncApi.removeSnapshot(r, token),
    title: "Remove this snapshot?",
    body: (a) => (
      <>
        <p>
          The snapshot of {dateTime(a.snapshot.committed)} ({plural(a.snapshot.files, "file")}, {formatBytes(a.snapshot.bytes)}) can no longer be
          browsed or restored. There is no undo.
        </p>
        {a.only ? (
          <p className="font-medium text-destructive">
            It is the only snapshot of {r.app}/{r.job}: nothing is left to restore from.
          </p>
        ) : (
          a.newest && <p className="font-medium text-destructive">It is the newest snapshot of this job.</p>
        )}
        <p>Its disk space is freed later: data no other snapshot uses goes at a daily sweep, 7 days or more after it was last sent.</p>
      </>
    ),
    action: "Remove snapshot",
    success: `Removed the snapshot ${r.tag}`,
    error: "The snapshot was not removed",
    invalidate: syncData,
    onDone: () => navigate(list),
  })

  // "latest" is an address only: actions need the real tag. The open
  // folder and view stay.
  const real = q.data?.tag
  React.useEffect(() => {
    if (real && real !== r.tag) navigate(buildPath("/sync/snapshots/:tag", { tag: real }) + window.location.search, { replace: true })
  }, [real, r.tag])

  const code = errorCode(q.error)
  if (code && ["snapshot_unknown", "job_unknown", "tenant_unknown", "name_invalid"].includes(code))
    return (
      <NotHere title={`No snapshot ${r.tag}`} back={`Snapshots of ${r.app}/${r.job}`} href={list}>
        {r.app}/{r.job} has no such snapshot. It may have been removed, or pruned by the job's retention.
      </NotHere>
    )
  const removeButton = (
    <Button variant="outline" className="text-destructive" onClick={remove.open} disabled={remove.busy}>
      <Trash2Icon data-icon="inline-start" />
      Remove
    </Button>
  )
  if (code === "snapshot_damaged")
    return (
      <>
        <PageHeader title={r.tag} summary={
            <span>
              <State tone="bad" className="mr-3">
                Damaged
              </State>
              <SnapshotOf r={r} />
            </span>
          }
          actions={removeButton}
        />
        <Alert variant="destructive">
          <TriangleAlertIcon />
          <AlertTitle>This snapshot cannot be read</AlertTitle>
          <AlertDescription>
            {visibleText(errorMessage(q.error))}. Its files cannot be listed or restored. <Link href={list}>Use another snapshot</Link>
          </AlertDescription>
        </Alert>
        {remove.dialog}
      </>
    )
  if (!q.data)
    return q.error ? (
      <Failed title="Could not read the snapshot" error={q.error} />
    ) : <Reading what="it" />

  const s = q.data
  const labels = Object.entries(s.labels ?? {})
  const mine = (tasks.data?.tasks ?? []).filter((t) => taskOf(t, r))
  const verifying = mine.some((t) => t.kind === "verify" && t.state === "running")
  const verify = async () => {
    setChecking(true)
    const res = await runAction(
      async () => {
        try {
          await syncApi.verify(r)
          return true
        } catch (e) {
          if (tooMany(e, () => navigate(tasksPath))) return false
          throw e
        }
      },
      {
        success: (ok) => (ok ? { title: "Checking the snapshot", description: "All of it is read back and compared with its checksum." } : undefined),
        error: "Could not check the snapshot",
        invalidate: [syncKeys.tasks, "/v1/activity"],
      }
    )
    setChecking(false)
    return res
  }

  return (
    <>
      <PageHeader
        title={dateTime(s.committed)}
        summary={
          <span>
            {s.damaged && (
              <State tone="bad" className="mr-3">
                Damaged
              </State>
            )}
            <SnapshotOf r={r} />
            {s.newest && ", the newest"}
          </span>
        }
        actions={
          <>
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button variant="ghost" size="icon" aria-label="More">
                  <EllipsisIcon />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end" className="w-auto min-w-44">
                <DropdownMenuItem disabled={checking || verifying} onSelect={() => void verify()}>
                  <ShieldCheckIcon />
                  {verifying ? "Checking" : "Check"}
                </DropdownMenuItem>
                <DropdownMenuItem onSelect={() => void startTest(r.app, r.job, r.tag)}>
                  <FlaskConicalIcon />
                  Test restore
                </DropdownMenuItem>
                <DropdownMenuSeparator />
                <DropdownMenuItem variant="destructive" disabled={remove.busy} onSelect={() => remove.open()}>
                  <Trash2Icon />
                  Remove
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
            <DownloadButton snapshot={r} name={`${r.app}-${r.job}-${r.tag}.tar`}>
              Download
            </DownloadButton>
            <Button onClick={() => setRestoring({ path: "" })}>
              <ArchiveRestoreIcon data-icon="inline-start" />
              Restore
            </Button>
          </>
        }
      />
      {q.error && <Failed title="This may be out of date" error={q.error} />}
      {s.damaged && (
        <Alert variant="destructive">
          <TriangleAlertIcon />
          <AlertTitle>Some of its data is damaged</AlertTitle>
          <AlertDescription>
            A restore brings back what is intact and lists the rest. The next backup sends the damaged data again if the app still has it.
          </AlertDescription>
        </Alert>
      )}

      {mine.length > 0 && (
        <Section title="Restores and checks" plain>
          <TaskTable tasks={mine} />
        </Section>
      )}

      <Section
        title={view === "files" ? "Files" : "Changes"}
        plain
        actions={
          <ToggleGroup
            type="single"
            variant="outline"
            size="sm"
            spacing={0}
            value={view}
            aria-label="Show"
            onValueChange={(v) => v && navigate(snapshotPath(r, { view: v === "changes" ? v : undefined }))}
          >
            <ToggleGroupItem value="files">
              <FolderIcon data-icon="inline-start" />
              Files
            </ToggleGroupItem>
            <ToggleGroupItem value="changes">
              <GitCompareIcon data-icon="inline-start" />
              Changes
            </ToggleGroupItem>
          </ToggleGroup>
        }
      >
        {view === "files" ? <Files r={r} onRestore={(path) => setRestoring({ path })} /> : <Changes r={r} previous={s.previous} />}
      </Section>

      <Details>
        <Section title="Snapshot">
          <Field label="Name">
            <span className="font-mono text-xs break-all">{s.tag}</span>
          </Field>
          <Field label="Contents">
            {plural(s.files, "file")}, {plural(s.dirs, "folder")}, {plural(s.symlinks, "symlink")} · {formatBytes(s.bytes)}
          </Field>
          <Field label="Sources">
            <span className="flex flex-wrap gap-x-3 gap-y-1">
              {s.sources.map((x, i) => (
                <span key={i}>
                  <UntrustedText text={x.name} /> <span className="text-muted-foreground">({visibleText(x.kind)})</span>
                </span>
              ))}
            </span>
          </Field>
          <Field label="Sent by">
            <UntrustedText text={`${s.client.name} ${s.client.version}`} />
          </Field>
          {labels.length > 0 && (
            <Field label="Labels">
              <span className="flex flex-col gap-1">
                {labels.map(([k, v]) => (
                  <span key={k} className="break-words">
                    <UntrustedText text={k} className="text-muted-foreground" />: <UntrustedText text={v} />
                  </span>
                ))}
              </span>
            </Field>
          )}
          <Field label="Manifest">
            <span className="font-mono text-xs break-all">{s.manifest}</span>
          </Field>
        </Section>
      </Details>

      {restoring && <RestoreDialog snapshot={r} committed={s.committed} path={restoring.path} onClose={() => setRestoring(undefined)} />}
      {remove.dialog}
    </>
  )
}

function SnapshotOf({ r }: { r: SnapshotRef }) {
  return (
    <>
      From{" "}
      <Link href={appPath(r.app)} className="underline underline-offset-4">
        {r.app}
      </Link>
      /
      <Link href={jobPath(r.app, r.job)} className="underline underline-offset-4">
        {r.job}
      </Link>
    </>
  )
}

const entryIcons = { dir: FolderIcon, file: FileIcon, symlink: FileSymlinkIcon }

// Files is one folder of the snapshot; each folder is its own address.
function Files({ r, onRestore }: { r: SnapshotRef; onRestore: (path: string) => void }) {
  const path = useSearchParam("path") ?? ""
  const offset = offsetParam(useSearchParam("offset"))
  const q = useQuery<FileList>(syncKeys.files(r, path, offset))
  const at = (p: string) => snapshotPath(r, { path: p })
  const crumbs = pathCrumbs(path)
  return (
    <div className="flex flex-col gap-3">
      <nav aria-label="Folder" className="flex min-w-0 flex-wrap items-center gap-1 text-sm">
        {crumbs.length === 0 ? (
          <span className="font-medium">All sources</span>
        ) : (
          <Link href={at("")} className="text-muted-foreground underline-offset-4 hover:underline">
            All sources
          </Link>
        )}
        {crumbs.map((c, i) => (
          <React.Fragment key={c.path}>
            <span className="text-muted-foreground">/</span>
            {i === crumbs.length - 1 ? (
              <UntrustedText text={c.name} className="font-medium break-all" />
            ) : (
              <Link href={at(c.path)} className="text-muted-foreground underline-offset-4 hover:underline">
                <UntrustedText text={c.name} />
              </Link>
            )}
          </React.Fragment>
        ))}
      </nav>
      {q.error && (
        <Failed title="Could not open the folder" error={q.error} />
      )}
      {!q.data ? (
        q.error ? null : <Reading what="the list" />
      ) : q.data.entries.length === 0 ? (
        <Nothing>This folder is empty</Nothing>
      ) : (
        <>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>Name</TableHead>
                <TableHead className="text-right">Size</TableHead>
                <TableHead className="hidden pl-6 md:table-cell">Modified</TableHead>
                <TableHead className="hidden lg:table-cell">Mode</TableHead>
                <TableHead>
                  <span className="sr-only">Actions</span>
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {q.data.entries.map((e) => (
                <Entry key={e.path} e={e} r={r} href={e.type === "dir" ? at(e.path) : undefined} onRestore={() => onRestore(e.path)} />
              ))}
            </TableBody>
          </Table>
          <Pager
            offset={offset}
            shown={q.data.entries.length}
            total={q.data.total}
            href={(o) => withSearch(at(path).split("?")[0], { app: r.app, job: r.job, path, offset: o ? String(o) : undefined })}
          />
        </>
      )}
    </div>
  )
}

function Entry({ e, r, href, onRestore }: { e: FileEntry; r: SnapshotRef; href?: string; onRestore: () => void }) {
  const Icon = entryIcons[e.type] ?? FileIcon
  const name = visibleText(e.name)
  return (
    <TableRow {...(href ? rowLink(href) : {})}>
      <TableCell className="min-w-48 whitespace-normal">
        <span className="flex items-start gap-2">
          <Icon className="mt-0.5 size-4 shrink-0 text-muted-foreground" aria-label={e.type === "dir" ? "Folder" : e.type === "symlink" ? "Symlink" : "File"} />
          <span className="min-w-0 break-all">
            {href ? (
              <Link href={href} className="font-medium hover:underline">
                <UntrustedText text={e.name} />
              </Link>
            ) : (
              <UntrustedText text={e.name} />
            )}
            {e.type === "symlink" && (
              <span className="text-muted-foreground">
                {" → "}
                <UntrustedText text={e.target ?? ""} />
              </span>
            )}
          </span>
        </span>
      </TableCell>
      <TableCell className="text-right tabular-nums">
        {e.type === "file" && formatBytes(e.size ?? 0)}
        {e.type === "dir" && (
          <>
            {formatBytes(e.bytes ?? 0)}
            <span className="block text-xs text-muted-foreground">{plural(e.files ?? 0, "file")}</span>
          </>
        )}
      </TableCell>
      <TableCell className="hidden pl-6 text-muted-foreground md:table-cell">{e.mtime ? <When at={e.mtime} /> : ""}</TableCell>
      <TableCell className="hidden font-mono text-xs text-muted-foreground lg:table-cell">{e.mode === undefined ? "" : modeText(e.mode)}</TableCell>
      <TableCell>
        <div className="flex justify-end gap-1">
          {e.type !== "symlink" && <DownloadButton snapshot={r} path={e.path} name={e.name} />}
          <Tooltip>
            <TooltipTrigger asChild>
              <Button variant="ghost" size="icon-sm" aria-label={`Restore ${name}`} onClick={onRestore}>
                <ArchiveRestoreIcon />
              </Button>
            </TooltipTrigger>
            <TooltipContent>Restore only this</TooltipContent>
          </Tooltip>
        </div>
      </TableCell>
    </TableRow>
  )
}

const ops: Record<DiffChange["op"], { label: string; tone: Tone }> = {
  "+": { label: "Added", tone: "ok" },
  "-": { label: "Removed", tone: "bad" },
  "~": { label: "Changed", tone: "warn" },
}

// Changes is what differs from another snapshot of the job to this one: by
// default the one before.
function Changes({ r, previous }: { r: SnapshotRef; previous?: string }) {
  const from = useSearchParam("from") ?? previous
  const offset = offsetParam(useSearchParam("offset"))
  const list = useQuery<SnapshotList>(syncKeys.snapshots(r.app, r.job))
  const q = useQuery<SnapshotDiff>(from ? syncKeys.diff(r, from, offset) : null)
  const others = (list.data?.snapshots ?? []).filter((s) => s.tag !== r.tag).map((s) => ({ tag: s.tag, label: `${dateTime(s.committed)}${s.tag === previous ? " (the one before)" : ""}` }))
  // One further back than the first page of the list still shows by its tag.
  if (from && !others.some((o) => o.tag === from)) others.push({ tag: from, label: from })
  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center gap-2 text-sm">
        <span id="diff-from">Compared with</span>
        <Select value={from ?? ""} onValueChange={(tag) => navigate(snapshotPath(r, { view: "changes", from: tag }))} disabled={others.length === 0}>
          <SelectTrigger size="sm" aria-labelledby="diff-from">
            <SelectValue placeholder="Pick a snapshot" />
          </SelectTrigger>
          <SelectContent>
            <SelectGroup>
              {others.map((o) => (
                <SelectItem key={o.tag} value={o.tag}>
                  {o.label}
                </SelectItem>
              ))}
            </SelectGroup>
          </SelectContent>
        </Select>
        {q.data && (
          <span className="text-muted-foreground tabular-nums">
            {q.data.added} added, {q.data.changed} changed, {q.data.removed} removed
          </span>
        )}
      </div>
      {!from ? (
        <p className="text-sm text-muted-foreground">
          {others.length ? "There is no snapshot before this one. Pick a later one to compare with." : "This is the job's only snapshot: there is nothing to compare it with yet."}
        </p>
      ) : (
        <>
          {q.error && (
            <Failed
              title={
                errorCode(q.error) === "snapshot_unknown"
                  ? "That snapshot is gone"
                  : errorCode(q.error) === "snapshot_damaged"
                    ? "One of the two cannot be read"
                    : "Could not compare the snapshots"
              }
              error={q.error}
            />
          )}
          {!q.data ? (
            q.error ? null : <Reading what="the list" />
          ) : q.data.total === 0 ? (
            <Nothing>Nothing changed between them</Nothing>
          ) : (
            <>
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>Change</TableHead>
                    <TableHead>Path</TableHead>
                    <TableHead className="hidden sm:table-cell">Detail</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {q.data.changes.map((c) => {
                    const op = ops[c.op] ?? { label: c.op, tone: "idle" as const }
                    // Its folder, in the snapshot that has it.
                    const folder = c.type === "dir" ? c.path : c.path.split("/").slice(0, -1).join("/")
                    return (
                      <TableRow key={c.op + c.path}>
                        <TableCell className="align-top">
                          <State tone={op.tone}>{op.label}</State>
                        </TableCell>
                        <TableCell className="min-w-48 break-all whitespace-normal">
                          <Link href={snapshotPath(c.op === "-" ? { ...r, tag: q.data!.from } : r, { path: folder })} className="hover:underline">
                            <UntrustedText text={c.path} />
                          </Link>
                        </TableCell>
                        <TableCell className="hidden text-muted-foreground sm:table-cell">{c.detail ? <UntrustedText text={c.detail} /> : ""}</TableCell>
                      </TableRow>
                    )
                  })}
                </TableBody>
              </Table>
              <Pager
                offset={offset}
                shown={q.data.changes.length}
                total={q.data.total}
                href={(o) => withSearch(snapshotPath(r).split("?")[0], { app: r.app, job: r.job, view: "changes", from, offset: o ? String(o) : undefined })}
              />
            </>
          )}
        </>
      )}
    </div>
  )
}
