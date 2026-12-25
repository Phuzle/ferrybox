// The parts every page is made of (conventions 10 and 13): a title, one main
// action, facts and plain sections. No boxes.

import * as React from "react"
import { ChevronDownIcon, ChevronRightIcon, RefreshCwIcon } from "lucide-react"

import { Button } from "@/components/ui/button"
import { Skeleton } from "@/components/ui/skeleton"
import { errorMessage } from "@/lib/actions"
import { sentence } from "@/lib/format"
import { programLine } from "@/lib/program"
import { visibleText } from "@/lib/untrusted"
import { cn } from "@/lib/utils"

// Cli is a ferrybox command in a sentence. The program can be a long path:
// it wraps where it must.
export function Cli({ args }: { args: string }) {
  return <code className="font-mono wrap-anywhere text-foreground">{programLine(args)}</code>
}

// PageHeader: the title, what stands beside it, at most one line under it,
// and the page's actions, the main one last.
export function PageHeader({ title, badges, summary, actions }: { title: React.ReactNode; badges?: React.ReactNode; summary?: React.ReactNode; actions?: React.ReactNode }) {
  return (
    <header className="flex flex-wrap items-start justify-between gap-x-6 gap-y-4">
      {/* A long line under the title wraps before it pushes the buttons down. */}
      <div className="min-w-0 flex-1 basis-64">
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
          <h1 className="page-title min-w-0 break-words">{title}</h1>
          {badges}
        </div>
        {summary && <div className="mt-0.5 max-w-3xl text-muted-foreground">{summary}</div>}
      </div>
      {actions && <div className="flex flex-wrap items-center gap-2">{actions}</div>}
    </header>
  )
}

// Section is a heading with its action, then a definition list of Fields;
// plain, the children as they are (a table, a log).
export function Section({ title, note, actions, plain, children }: { title: string; note?: React.ReactNode; actions?: React.ReactNode; plain?: boolean; children: React.ReactNode }) {
  return (
    <section className="flex min-w-0 flex-col gap-2" aria-label={title}>
      <div className="flex min-h-8 flex-wrap items-center justify-between gap-2">
        <h2 className="section-title">
          {title}
          {note && <span className="ml-2 font-normal text-muted-foreground">{note}</span>}
        </h2>
        {actions && <div className="flex flex-wrap items-center gap-2">{actions}</div>}
      </div>
      {plain ? children : <dl className="grid grid-cols-1 gap-x-8 gap-y-1 border-t pt-3 sm:grid-cols-[10rem_minmax(0,1fr)] sm:gap-y-3">{children}</dl>}
    </section>
  )
}

export function Field({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <>
      <dt className="text-muted-foreground">{label}</dt>
      <dd className="min-w-0 max-sm:mb-2">{children}</dd>
    </>
  )
}

// Facts is one thing's few properties, in a row under its title.
export function Facts({ items }: { items: [label: string, value: React.ReactNode][] }) {
  return (
    <dl className="flex flex-wrap gap-x-10 gap-y-4">
      {items.map(([label, value]) => (
        <div key={label} className="min-w-0">
          <dt className="text-muted-foreground">{label}</dt>
          <dd className="mt-0.5 min-w-0 tabular-nums">{value}</dd>
        </div>
      ))}
    </dl>
  )
}

// Nothing is a list without anything in it: what would be there, in one line.
export function Nothing({ children, className }: { children: React.ReactNode; className?: string }) {
  return <p className={cn("border-t pt-4 text-muted-foreground", className)}>{children}</p>
}

// Reading is a list that is still being read.
export function Reading({ what, rows = 5 }: { what: string; rows?: number }) {
  return (
    <div role="status" className="flex flex-col">
      <span className="sr-only">Reading {what}</span>
      {Array.from({ length: rows }, (_, i) => (
        <div key={i} className="flex h-11 items-center gap-10 border-b">
          <Skeleton className="h-3 w-16" />
          <Skeleton className="h-3 w-40" />
          <Skeleton className="ml-auto h-3 w-24" />
        </div>
      ))}
    </div>
  )
}

// Failed is something that could not be read: what, why, and again.
export function Failed({ title, error, onRetry }: { title: string; error: unknown; onRetry?: () => void }) {
  return (
    <div role="alert" className="flex flex-wrap items-center gap-x-4 gap-y-2 border-l-3 border-bad bg-bad-soft px-4 py-3">
      <div className="min-w-0 flex-1 basis-64">
        <div className="font-medium">{title}</div>
        <div className="wrap-anywhere text-muted-foreground">{sentence(visibleText(errorMessage(error)))}</div>
      </div>
      {onRetry && (
        <Button variant="outline" onClick={onRetry}>
          <RefreshCwIcon data-icon="inline-start" />
          Try again
        </Button>
      )}
    </div>
  )
}

// ShowRest ends a folded list: how many more there are, all of them fine.
export function ShowRest({ rest, what, onShow }: { rest: number; what: string; onShow: () => void }) {
  if (rest <= 0) return null
  return (
    <Button variant="ghost" className="-mt-3 self-start text-muted-foreground" onClick={onShow}>
      <ChevronDownIcon data-icon="inline-start" />
      Show {rest} more {what}
    </Button>
  )
}

// Details is what a page has but few need: closed until asked for.
export function Details({ title = "Details", children }: { title?: string; children: React.ReactNode }) {
  return (
    <details className="group border-t">
      <summary className="section-title flex h-11 list-none items-center gap-2 rounded outline-none focus-visible:ring-2 focus-visible:ring-ring [&::-webkit-details-marker]:hidden">
        <ChevronRightIcon className="size-4 text-muted-foreground transition-transform group-open:rotate-90" aria-hidden />
        {title}
      </summary>
      <div className="flex flex-col gap-8 pt-2 pb-4">{children}</div>
    </details>
  )
}
