// Small parts the Apps pages share.

import * as React from "react"
import { BoxIcon, CheckIcon, FileCodeIcon, LayoutTemplateIcon } from "lucide-react"

import { State } from "@/components/state"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Spinner } from "@/components/ui/spinner"
import { useQuery } from "@/lib/use-query"
import { cn } from "@/lib/utils"
import { appsKeys, type App, type AppsHost, type SourceRef, type State as DeployState } from "@/pages/apps/api"
import { isRunning, stateTone, stateWord } from "@/pages/apps/words"

export const link = "rounded-xs underline-offset-4 outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring"
export const quiet = "rounded-xs underline decoration-muted-foreground/40 underline-offset-4 outline-none hover:decoration-current focus-visible:ring-2 focus-visible:ring-ring"

// Beta is the mark the whole area carries until safe updates are proven.
export function Beta() {
  return (
    <Badge variant="outline" className="font-normal text-muted-foreground">
      Beta
    </Badge>
  )
}

// DeployState is a deployment's or environment's state as a light and a word.
export function DeployState({ state }: { state: DeployState }) {
  return (
    <State tone={stateTone(state)} spin={isRunning(state)}>
      {stateWord[state]}
    </State>
  )
}

// The Apps data the pages read: the list polls slowly; events ask again.
export const useApps = () => useQuery<{ apps: App[] }>(appsKeys.list, { pollMs: 60_000 })
export const useAppsHosts = () => useQuery<{ hosts: AppsHost[] }>(appsKeys.hosts, { pollMs: 60_000 })

// SourceMark: what an app was made from. Plain icons: no product's mark.
export function SourceMark({ source, className }: { source: Pick<SourceRef, "kind">; className?: string }) {
  const Icon = source.kind === "template" ? LayoutTemplateIcon : source.kind === "compose" ? FileCodeIcon : BoxIcon
  return <Icon className={cn("size-4 shrink-0 text-muted-foreground", className)} aria-hidden />
}

export function sourceText(s: SourceRef): string {
  switch (s.kind) {
    case "template":
      return `Template ${s.template ?? ""}`.trim()
    case "image":
      return s.image ?? "Image"
    case "compose":
      return "Compose file"
    default:
      return s.repo ?? "Code"
  }
}

// StepBar is where a flow of a few steps is.
export function StepBar({ steps, at }: { steps: string[]; at: number }) {
  return (
    <ol className="flex flex-wrap items-center gap-x-6 gap-y-2" aria-label="Steps">
      {steps.map((s, i) => (
        <li key={s} aria-current={i === at ? "step" : undefined} className={cn("flex items-center gap-2", i === at ? "text-foreground" : "text-muted-foreground")}>
          <span className={cn("flex size-5 items-center justify-center rounded-full border text-[0.6875rem] tabular-nums", i < at && "border-primary bg-primary text-primary-foreground", i === at && "border-foreground")}>
            {i < at ? <CheckIcon className="size-3" aria-label="Done" /> : i + 1}
          </span>
          {s}
        </li>
      ))}
    </ol>
  )
}

// Choice is one of a few big options (what to put online, a template).
export function Choice({ on, onPick, children, className }: { on: boolean; onPick: () => void; children: React.ReactNode; className?: string }) {
  return (
    <button
      type="button"
      aria-pressed={on}
      onClick={onPick}
      className={cn("flex min-w-0 items-start gap-3 rounded-lg border p-4 text-left shadow-xs transition-colors outline-none hover:bg-accent/50 focus-visible:ring-2 focus-visible:ring-ring", on && "border-primary ring-1 ring-primary", className)}
    >
      {children}
    </button>
  )
}

// Code is text from a host or a file, in a box that scrolls.
export function CodeBox({ children, className, ...props }: React.ComponentProps<"pre">) {
  return (
    <pre className={cn("max-h-96 overflow-auto rounded-md bg-muted p-3 font-mono text-xs leading-5", className)} {...props}>
      {children}
    </pre>
  )
}

// Ask is a confirm dialog: what will happen, then a yes. busy while the
// yes is being sent.
export function Ask({
  open,
  title,
  body,
  action,
  destructive,
  busy,
  disabled,
  onYes,
  onClose,
  children,
}: {
  open: boolean
  title: string
  body: React.ReactNode
  action: string
  destructive?: boolean
  busy?: boolean
  disabled?: boolean
  onYes: () => void
  onClose: () => void
  children?: React.ReactNode
}) {
  return (
    <Dialog open={open} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{title}</DialogTitle>
          <DialogDescription>{body}</DialogDescription>
        </DialogHeader>
        {children}
        <DialogFooter>
          <Button variant="outline" onClick={onClose}>
            Cancel
          </Button>
          <Button variant={destructive ? "destructive" : "default"} disabled={busy || disabled} onClick={onYes}>
            {busy && <Spinner data-icon="inline-start" />}
            {action}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
