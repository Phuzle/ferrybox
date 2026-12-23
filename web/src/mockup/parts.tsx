// The plain parts the proposed features are built from, in the colours of
// the look being looked at. The proposed pages are not restyled until a look
// is picked; Page is the look's own.

import * as React from "react"
import { cn } from "cn"

import { useLook } from "./looks"
import { Go } from "./route"

export type PageProps = {
  title: React.ReactNode
  /** One line under the title. */
  lead?: React.ReactNode
  actions?: React.ReactNode
  /** The screen above this one. */
  up?: { to: string; label: string }
  children: React.ReactNode
}
type SectionProps = { title: React.ReactNode; note?: React.ReactNode; action?: React.ReactNode; children: React.ReactNode; className?: string }
type RowProps = { to?: string; title: React.ReactNode; detail?: React.ReactNode; middle?: React.ReactNode; state?: React.ReactNode; actions?: React.ReactNode }

function Section({ title, note, action, children, className }: SectionProps) {
  return (
    <section className={cn("flex min-w-0 flex-col gap-2", className)}>
      <div className="flex min-h-8 flex-wrap items-center gap-x-3 gap-y-1">
        <h2 className="text-[15px] font-semibold">{title}</h2>
        {note && <span className="text-[13px] text-muted-foreground">{note}</span>}
        {action && <div className="ml-auto">{action}</div>}
      </div>
      <div className="divide-y divide-border rounded-lg border border-border bg-card">{children}</div>
    </section>
  )
}

function Row({ to, title, detail, middle, state, actions }: RowProps) {
  return (
    <div className="flex flex-wrap items-center gap-x-4 gap-y-2 px-4 py-2.5 text-[13px]">
      <div className="min-w-0 flex-1 basis-40">
        {to ? <Go to={to} className="font-medium underline-offset-4 outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring">{title}</Go> : <span className="font-medium">{title}</span>}
        {detail && <div className="text-muted-foreground">{detail}</div>}
      </div>
      {middle && <div className="min-w-0 flex-2 basis-48">{middle}</div>}
      {state}
      {actions && <div className="flex items-center gap-2">{actions}</div>}
    </div>
  )
}

function Facts({ items }: { items: [label: string, value: React.ReactNode][] }) {
  return (
    <dl className="divide-y divide-border text-[13px]">
      {items.map(([k, v]) => (
        <div key={k} className="flex flex-wrap gap-x-4 px-4 py-2.5">
          <dt className="w-32 text-muted-foreground">{k}</dt>
          <dd className="min-w-0 flex-1 basis-40">{v}</dd>
        </div>
      ))}
    </dl>
  )
}

export function useParts() {
  return { Page: useLook().Page, Section, Row, Facts }
}
