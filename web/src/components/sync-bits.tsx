import * as React from "react"
import { ArrowLeftIcon, CheckIcon, ChevronLeftIcon, ChevronRightIcon, CircleXIcon, CopyIcon, DownloadIcon, type LucideIcon } from "lucide-react"
import { toast } from "sonner"

import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty"
import { Progress } from "@/components/ui/progress"
import { Spinner } from "@/components/ui/spinner"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip"
import { errorMessage, runAction } from "@/lib/actions"
import { ApiError, head } from "@/lib/api"
import { timeAgo } from "@/lib/format"
import { queryCache, type KeyMatch } from "@/lib/query"
import { Link, rowLink } from "@/lib/router"
import {
  downloadProblem,
  downloadURL,
  errorCode,
  formatBytes,
  pageRange,
  pageSize,
  syncKeys,
  taskPath,
  taskPercent,
  taskTitle,
  type SnapshotRef,
  type SyncHealth,
  type SyncTask,
  type TaskState,
} from "@/lib/sync"
import { visibleText } from "@/lib/untrusted"
import { useQuery } from "@/lib/use-query"

// ---- small parts

export function SyncHealthBadge({ health, damaged }: { health: SyncHealth; damaged?: number }) {
  if (health === "damaged") return <Badge variant="destructive">{damaged ? `${damaged} damaged` : "Damaged"}</Badge>
  if (health === "ok")
    return (
      <Badge variant="outline" className="text-status-up">
        Healthy
      </Badge>
    )
  if (health === "late")
    return (
      <Badge variant="outline" className="border-status-slow text-status-slow">
        Late
      </Badge>
    )
  return (
    <Badge variant="outline" className="text-muted-foreground">
      {health === "empty" ? "No backup yet" : health}
    </Badge>
  )
}

const taskStates: Record<TaskState, { label: string; variant: "secondary" | "destructive" | "outline"; className?: string }> = {
  running: { label: "Running", variant: "secondary" },
  done: { label: "Done", variant: "outline", className: "text-status-up" },
  failed: { label: "Failed", variant: "destructive" },
  cancelled: { label: "Cancelled", variant: "outline", className: "text-muted-foreground" },
}

export function TaskStateBadge({ state }: { state: TaskState }) {
  const s = taskStates[state] ?? { label: state, variant: "outline" as const }
  return (
    <Badge variant={s.variant} className={s.className}>
      {state === "running" && <Spinner className="size-3" />}
      {s.label}
    </Badge>
  )
}

// When is a time as "5 h ago", with the full date in a tooltip.
export function When({ at }: { at: string }) {
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <time dateTime={at} className="cursor-default whitespace-nowrap">
          {timeAgo(at)}
        </time>
      </TooltipTrigger>
      <TooltipContent>{new Date(at).toLocaleString()}</TooltipContent>
    </Tooltip>
  )
}

export function PageTitle({ title, badges, summary, actions }: { title: React.ReactNode; badges?: React.ReactNode; summary: React.ReactNode; actions?: React.ReactNode }) {
  return (
    <header className="flex flex-wrap items-start justify-between gap-4">
      <div className="flex min-w-0 flex-col gap-1">
        <div className="flex flex-wrap items-center gap-2">
          <h1 className="min-w-0 text-3xl font-semibold tracking-tight break-words">{title}</h1>
          {badges}
        </div>
        <div className="text-muted-foreground">{summary}</div>
      </div>
      {actions && <div className="flex flex-wrap gap-2">{actions}</div>}
    </header>
  )
}

export function LoadError({ title, error }: { title: string; error: unknown }) {
  return (
    <Alert variant="destructive">
      <CircleXIcon />
      <AlertTitle>{title}</AlertTitle>
      <AlertDescription>{visibleText(errorMessage(error))}</AlertDescription>
    </Alert>
  )
}

export function NotHere({ icon: Icon, title, children, back, href }: { icon: LucideIcon; title: string; children: React.ReactNode; back: string; href: string }) {
  return (
    <Empty className="flex-1">
      <EmptyHeader>
        <EmptyMedia variant="icon">
          <Icon />
        </EmptyMedia>
        <EmptyTitle>{title}</EmptyTitle>
        <EmptyDescription>{children}</EmptyDescription>
      </EmptyHeader>
      <EmptyContent>
        <Button variant="outline" asChild>
          <Link href={href}>
            <ArrowLeftIcon data-icon="inline-start" />
            {back}
          </Link>
        </Button>
      </EmptyContent>
    </Empty>
  )
}

// Pager goes through a list that is paged by offset; each page is its own
// address.
export function Pager({ offset, shown, total, href }: { offset: number; shown: number; total: number; href: (offset: number) => string }) {
  if (total <= pageSize && offset === 0) return null
  return (
    <div className="flex items-center justify-between gap-2 text-sm text-muted-foreground">
      <span className="tabular-nums">{pageRange(offset, shown, total)}</span>
      <div className="flex gap-2">
        <PageButton href={offset > 0 ? href(Math.max(0, offset - pageSize)) : undefined}>
          <ChevronLeftIcon data-icon="inline-start" />
          Previous
        </PageButton>
        <PageButton href={offset + shown < total ? href(offset + pageSize) : undefined}>
          Next
          <ChevronRightIcon data-icon="inline-end" />
        </PageButton>
      </div>
    </div>
  )
}

export function PageButton({ href, children }: { href?: string; children: React.ReactNode }) {
  return href ? (
    <Button variant="outline" size="sm" asChild>
      <Link href={href}>{children}</Link>
    </Button>
  ) : (
    <Button variant="outline" size="sm" disabled>
      {children}
    </Button>
  )
}

// CopySecret copies something that holds a token: unlike copyText, its
// toast never shows what was copied.
export function CopySecret({ text, what, children }: { text: string; what: string; children?: React.ReactNode }) {
  const [copied, setCopied] = React.useState(false)
  return (
    <Button
      type="button"
      variant="outline"
      size="sm"
      onClick={async () => {
        const r = await runAction(() => navigator.clipboard.writeText(text), { success: `Copied ${what}`, error: `Could not copy ${what}` })
        if (!r.ok) return
        setCopied(true)
        window.setTimeout(() => setCopied(false), 1500)
      }}
    >
      {copied ? <CheckIcon data-icon="inline-start" /> : <CopyIcon data-icon="inline-start" />}
      {children ?? "Copy"}
    </Button>
  )
}

// ---- downloads

// useDownload saves a file or folder out of a snapshot. The daemon is asked
// for the headers first, so what is wrong shows here and not as a broken
// file; the download itself is a plain link, which goes to disk.
function useDownload(r: SnapshotRef, path: string, name: string) {
  const [busy, setBusy] = React.useState(false)
  const url = downloadURL(r, path)
  const start = async (e: React.MouseEvent) => {
    e.preventDefault()
    if (busy) return
    setBusy(true)
    await runAction(
      async () => {
        try {
          await head(url)
        } catch (err) {
          throw err instanceof ApiError ? new Error(downloadProblem(err.status)) : err
        }
        const a = document.createElement("a")
        a.href = url
        a.download = ""
        document.body.append(a)
        a.click()
        a.remove()
      },
      { success: `Downloading ${visibleText(name)}`, error: `Could not download ${visibleText(name)}` }
    )
    setBusy(false)
  }
  return { url, busy, start }
}

export function DownloadButton({ snapshot, path = "", name, children }: { snapshot: SnapshotRef; path?: string; name: string; children?: React.ReactNode }) {
  const { url, busy, start } = useDownload(snapshot, path, name)
  const icon = busy ? <Spinner data-icon={children ? "inline-start" : undefined} /> : <DownloadIcon data-icon={children ? "inline-start" : undefined} />
  if (children)
    return (
      <Button variant="outline" asChild>
        <a href={url} download onClick={start}>
          {icon}
          {children}
        </a>
      </Button>
    )
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <Button variant="ghost" size="icon-sm" asChild>
          <a href={url} download onClick={start} aria-label={`Download ${visibleText(name)}`}>
            {icon}
          </a>
        </Button>
      </TooltipTrigger>
      <TooltipContent>Download</TooltipContent>
    </Tooltip>
  )
}

// ---- confirming

export type ConfirmOptions<T> = {
  // ask is the first call: it changes nothing, and says what would happen.
  ask: () => Promise<T>
  run: (token: string) => Promise<unknown>
  title: string
  body: (asked: T) => React.ReactNode
  action: string
  success: string
  error: string
  invalidate: KeyMatch
  onDone?: () => void
}

// useConfirm is a removal the daemon wants confirmed (409 confirm_needed):
// open asks it what would go, the dialog shows that, and its button sends
// the token back. A token that ran out, or is for something that changed
// meanwhile (confirm_stale), asks once more.
export function useConfirm<T extends { confirm: string }>(o: ConfirmOptions<T>) {
  const [asked, setAsked] = React.useState<{ value: T; again: boolean }>()
  const [shown, setShown] = React.useState(false)
  const [busy, setBusy] = React.useState(false)
  const open = async (again = false) => {
    setBusy(true)
    const r = await runAction(o.ask, { error: o.error })
    setBusy(false)
    if (r.ok) setAsked({ value: r.value, again })
    setShown(r.ok)
  }
  const go = async () => {
    if (!asked) return
    setBusy(true)
    const r = await runAction(
      async () => {
        try {
          await o.run(asked.value.confirm)
          return "done"
        } catch (e) {
          if (errorCode(e) === "confirm_stale") return "stale"
          throw e
        }
      },
      { success: (v) => (v === "done" ? o.success : undefined), error: o.error }
    )
    setBusy(false)
    if (r.ok && r.value === "stale") return open(true)
    setShown(false)
    if (r.ok) o.onDone?.()
    queryCache.invalidate(o.invalidate)
  }
  const dialog = (
    <AlertDialog open={shown} onOpenChange={(x) => !x && !busy && setShown(false)}>
      <AlertDialogContent className="data-[size=default]:sm:max-w-lg">
        <AlertDialogHeader>
          <AlertDialogTitle>{o.title}</AlertDialogTitle>
          <AlertDialogDescription asChild>
            <div className="flex flex-col gap-2">
              {asked?.again && <p>It changed since you were asked, or the question ran out: confirm once more.</p>}
              {asked && o.body(asked.value)}
            </div>
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel disabled={busy}>Cancel</AlertDialogCancel>
          <AlertDialogAction
            variant="destructive"
            disabled={busy}
            onClick={(e) => {
              e.preventDefault()
              void go()
            }}
          >
            {busy && <Spinner data-icon="inline-start" />}
            {o.action}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
  return { open: () => void open(), busy, dialog }
}

// ---- tasks

export type TaskList = { tasks: SyncTask[] }

// useTasks are the restores and checks of the last hour: asked for often
// while one runs (the daemon's change events come once a second too).
export function useTasks() {
  const some = queryCache.state<TaskList>(syncKeys.tasks).data?.tasks.some((t) => t.state === "running")
  return useQuery<TaskList>(syncKeys.tasks, { pollMs: some ? 3_000 : 30_000 })
}

export function TaskProgress({ task }: { task: SyncTask }) {
  const p = taskPercent(task)
  return (
    <div className="flex min-w-32 flex-col gap-1">
      <Progress value={p} aria-label={`${taskTitle(task)}: ${p}%`} />
      <span className="text-xs text-muted-foreground tabular-nums">
        {p}% · {formatBytes(task.doneBytes)} of {formatBytes(task.totalBytes)}
      </span>
    </div>
  )
}

export function TaskTable({ tasks }: { tasks: SyncTask[] }) {
  return (
    <div className="rounded-lg border">
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead>What</TableHead>
            <TableHead>State</TableHead>
            <TableHead>Progress</TableHead>
            <TableHead className="hidden md:table-cell">Snapshot</TableHead>
            <TableHead className="hidden sm:table-cell">Started</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {tasks.map((t) => (
            <TableRow key={t.id} {...rowLink(taskPath(t.id))}>
              <TableCell className="font-medium">
                <Link href={taskPath(t.id)} className="hover:underline">
                  {taskTitle(t)}
                </Link>
                {t.to && (
                  <span className="block max-w-72 truncate font-mono text-xs font-normal text-muted-foreground" title={visibleText(t.to)}>
                    {visibleText(t.to)}
                  </span>
                )}
              </TableCell>
              <TableCell>
                <TaskStateBadge state={t.state} />
              </TableCell>
              <TableCell className="text-muted-foreground">
                {t.state === "running" ? (
                  <TaskProgress task={t} />
                ) : t.problemCount > 0 ? (
                  `${t.problemCount} ${t.problemCount === 1 ? "problem" : "problems"}`
                ) : (
                  formatBytes(t.doneBytes)
                )}
              </TableCell>
              <TableCell className="hidden font-mono text-xs md:table-cell">{t.tag}</TableCell>
              <TableCell className="hidden text-muted-foreground sm:table-cell">
                <When at={t.started} />
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
    </div>
  )
}

// tooMany is the toast when 4 tasks already run, with the way to them.
export function tooMany(e: unknown, go: () => void): boolean {
  if (errorCode(e) !== "too_many_tasks") return false
  toast.error("4 restores and checks already run", {
    description: "Wait for one to end, or cancel it.",
    action: { label: "Show them", onClick: go },
  })
  return true
}
