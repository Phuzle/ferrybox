// Direction A, Timetable: the full width of the window, flat rows on one
// grid (name, line, state, action), so that lines of different things can
// be read against each other.

import { cn } from "cn"
import { ChevronLeftIcon } from "lucide-react"

import type { FactsProps, PageProps, Parts, RowProps, SectionProps } from "../parts"
import { Go } from "../route"

/** The grid every row of this direction sits on. Name, line, state, action. */
export const rowGrid = "grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-4 md:grid-cols-[12rem_minmax(0,1fr)_9.5rem_var(--act,9.5rem)] lg:grid-cols-[15rem_minmax(0,1fr)_11rem_var(--act,9.5rem)]"

/** A lane fills its row's whole height, so that "now" is one line down the page. */
export const laneCell = "md:flex md:items-center md:self-stretch [&>*]:w-full [&>[role=img]]:md:h-auto [&>[role=img]]:md:self-stretch"

function Page({ title, lead, actions, up, children }: PageProps) {
  return (
    <div className="mx-auto flex w-full max-w-[1440px] flex-col gap-8 px-4 py-6 md:px-6">
      <header className="flex flex-wrap items-end justify-between gap-x-6 gap-y-4">
        <div className="min-w-0">
          {up && (
            <Go to={up.to} className="mb-1 -ml-1 inline-flex items-center gap-0.5 rounded text-sm text-muted-foreground outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring">
              <ChevronLeftIcon className="size-4" aria-hidden />
              {up.label}
            </Go>
          )}
          <h1 className="text-[1.75rem] leading-tight font-semibold tracking-[-0.02em] break-words">{title}</h1>
          {lead && <div className="mt-1 max-w-[70ch] text-muted-foreground">{lead}</div>}
        </div>
        {actions && <div className="flex flex-wrap items-center gap-2">{actions}</div>}
      </header>
      {children}
    </div>
  )
}

function Section({ title, note, action, children, className }: SectionProps) {
  return (
    <section className={cn("flex min-w-0 flex-col", className)}>
      <div className="flex min-h-9 flex-wrap items-center justify-between gap-x-4 gap-y-1 border-b-2 border-foreground pb-1.5">
        <h2 className="text-base font-semibold">{title}</h2>
        {note && <span className="text-sm text-muted-foreground">{note}</span>}
        {action}
      </div>
      {children}
    </section>
  )
}

function Row({ to, title, detail, middle, state, actions }: RowProps) {
  return (
    <div className={cn(rowGrid, "min-h-13 border-b border-border py-1.5 hover:bg-card")}>
      <div className="min-w-0">
        {to ? (
          <Go to={to} className="font-medium underline-offset-4 outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring">
            {title}
          </Go>
        ) : (
          <span className="font-medium">{title}</span>
        )}
        {detail && <div className="text-sm text-muted-foreground md:truncate">{detail}</div>}
      </div>
      <div className={cn(laneCell, "order-3 col-span-2 min-w-0 md:order-none md:-my-1.5 md:col-span-1", !middle && "max-md:hidden")}>{middle}</div>
      <div className="justify-self-end md:justify-self-start">{state}</div>
      <div className={cn("order-4 col-span-2 flex justify-end gap-1.5 md:order-none md:col-span-1", !actions && "max-md:hidden")}>{actions}</div>
    </div>
  )
}

function Facts({ items }: FactsProps) {
  return (
    <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-6 text-sm">
      {items.map(([k, v]) => (
        <div key={k} className="col-span-2 grid grid-cols-subgrid border-b border-border py-2.5">
          <dt className="text-muted-foreground">{k}</dt>
          <dd className="min-w-0 break-words">{v}</dd>
        </div>
      ))}
    </dl>
  )
}

export const aParts: Parts = { id: "a", Page, Section, Row, Facts }
