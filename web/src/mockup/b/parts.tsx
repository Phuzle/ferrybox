// Direction B, Places: a page is one place, read top to bottom in a column
// no wider than a page of text and its margin. Sections are what the place
// gives you; there is no table.

import { cn } from "cn"
import { ChevronLeftIcon } from "lucide-react"

import type { FactsProps, PageProps, Parts, RowProps, SectionProps } from "../parts"
import { Go } from "../route"

function Page({ title, lead, actions, up, children }: PageProps) {
  return (
    <div className="mx-auto flex w-full max-w-[60rem] flex-col gap-9 px-4 py-6 md:px-8 md:py-8">
      <header className="flex flex-col gap-4">
        <div className="flex flex-wrap items-start justify-between gap-x-6 gap-y-3">
          <div className="min-w-0">
            {up && (
              <Go to={up.to} className="mb-1 -ml-1 inline-flex items-center gap-0.5 rounded text-sm text-muted-foreground outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring">
                <ChevronLeftIcon className="size-4" aria-hidden />
                {up.label}
              </Go>
            )}
            <h1 className="text-[2rem] leading-tight font-semibold tracking-[-0.025em] break-words">{title}</h1>
            {lead && <div className="mt-1 max-w-[64ch] text-muted-foreground">{lead}</div>}
          </div>
          {actions && <div className="flex flex-wrap items-center gap-2">{actions}</div>}
        </div>
      </header>
      {children}
    </div>
  )
}

function Section({ title, note, action, children, className }: SectionProps) {
  return (
    <section className={cn("flex min-w-0 flex-col gap-3", className)}>
      <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
        <h2 className="text-lg font-semibold tracking-[-0.01em]">{title}</h2>
        {note && <span className="text-sm text-muted-foreground">{note}</span>}
        {action}
      </div>
      <div className="overflow-hidden rounded-lg border border-border bg-card">{children}</div>
    </section>
  )
}

function Row({ to, title, detail, middle, state, actions }: RowProps) {
  return (
    <div className="flex flex-wrap items-center gap-x-5 gap-y-2 border-b border-border px-4 py-3 last:border-b-0">
      <div className="min-w-0 flex-1 basis-48">
        {to ? (
          <Go to={to} className="font-medium underline-offset-4 outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring">
            {title}
          </Go>
        ) : (
          <span className="font-medium">{title}</span>
        )}
        {detail && <div className="text-sm text-muted-foreground">{detail}</div>}
      </div>
      {middle && <div className={cn("order-last w-full min-w-0 sm:order-none sm:w-52")}>{middle}</div>}
      {state && <div>{state}</div>}
      {actions && <div className="flex gap-1.5">{actions}</div>}
    </div>
  )
}

function Facts({ items }: FactsProps) {
  return (
    <dl className="text-sm">
      {items.map(([k, v]) => (
        <div key={k} className="grid gap-x-6 border-b border-border px-4 py-2.5 last:border-b-0 sm:grid-cols-[9rem_minmax(0,1fr)]">
          <dt className="text-muted-foreground">{k}</dt>
          <dd className="min-w-0 break-words">{v}</dd>
        </div>
      ))}
    </dl>
  )
}

export const bParts: Parts = { id: "b", Page, Section, Row, Facts }
