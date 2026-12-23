// The parts: the overview's panels, and the plain lists of every other page.

import * as React from "react"
import { cn } from "cn"

import { Go } from "../route"
import type { Tone } from "../world"

export function Panel({ title, note, tools, className, children }: { title?: string; note?: React.ReactNode; tools?: React.ReactNode; className?: string; children: React.ReactNode }) {
  return (
    <section className={cn("night-panel flex min-w-0 flex-col rounded-xl border border-border p-4", className)}>
      {title && (
        <div className="mb-3 flex min-h-7 items-center gap-2.5">
          <h2 className="text-[12px] font-medium tracking-[0.03em] uppercase">{title}</h2>
          {note}
          {tools && <div className="ml-auto flex items-center gap-2">{tools}</div>}
        </div>
      )}
      {children}
    </section>
  )
}

export const toneInk: Record<Tone, string> = { ok: "text-ok-text", warn: "text-warn-text", bad: "text-bad-text", idle: "text-muted-foreground" }
const soft: Record<Tone, string> = { ok: "bg-ok-soft text-ok-text", warn: "bg-warn-soft text-warn-text", bad: "bg-bad-soft text-bad-text", idle: "bg-secondary text-muted-foreground" }
const solid: Record<Tone, string> = { ok: "bg-ok", warn: "bg-warn", bad: "bg-bad", idle: "bg-idle" }

export function Pill({ tone, dot = true, children, className }: { tone: Tone; dot?: boolean; children: React.ReactNode; className?: string }) {
  return (
    <span className={cn("inline-flex h-5.5 items-center gap-1.5 rounded-full px-2 align-middle text-[12px] font-medium whitespace-nowrap", soft[tone], className)}>
      {dot && <Light tone={tone} className="size-1.5" />}
      {children}
    </span>
  )
}

export const Light = ({ tone, className }: { tone: Tone; className?: string }) => <span aria-hidden className={cn("size-2 shrink-0 rounded-full", solid[tone], className)} />

export function Stat({ label, sub, value, unit, foot, tone, chart, className }: { label: string; sub?: string; value: React.ReactNode; unit?: string; foot?: React.ReactNode; tone?: Tone; chart?: React.ReactNode; className?: string }) {
  return (
    <Panel className={cn("relative justify-between gap-2 overflow-hidden", className)}>
      <div>
        <h2 className="text-[12px] font-medium tracking-[0.03em] uppercase">{label}</h2>
        {sub && <div className="text-[12px] text-muted-foreground">{sub}</div>}
      </div>
      <div className="flex items-end justify-between gap-3">
        <div className="min-w-0">
          <div className={cn("text-[26px] leading-8 font-medium tracking-[-0.03em] whitespace-nowrap tabular-nums", tone && tone !== "ok" && toneInk[tone])}>
            {value}
            {unit && <span className="ml-1 text-[15px] leading-none tracking-normal text-muted-foreground">{unit}</span>}
          </div>
          {foot && <div className="mt-1 h-4.5 truncate text-[12px] leading-4.5 text-muted-foreground">{foot}</div>}
        </div>
        {chart && <div className="shrink-0 pb-1 max-sm:hidden">{chart}</div>}
      </div>
    </Panel>
  )
}

/** Segments picks one of a few, such as the time a chart covers. */
export function Segments<T extends string>({ label, value, options, onPick }: { label: string; value: T; options: { id: T; name: string }[]; onPick: (v: T) => void }) {
  return (
    <div role="group" aria-label={label} className="flex h-9 items-center rounded-[10px] border border-border bg-card p-0.75">
      {options.map((o) => (
        <button key={o.id} type="button" aria-pressed={o.id === value} onClick={() => onPick(o.id)} className={cn("h-full rounded-[7px] px-3 text-[12.5px] font-medium text-muted-foreground outline-none transition-colors hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring", o.id === value && "bg-secondary text-foreground")}>{o.name}</button>
      ))}
    </div>
  )
}

export const btn = "h-7.5 rounded-lg border-border bg-secondary/60 px-2.5 text-[12.5px] shadow-none hover:bg-secondary dark:border-border dark:bg-secondary/60 dark:hover:bg-secondary"
export const linkBtn = "h-7 justify-start gap-1.5 rounded-md border-0 bg-transparent px-1.5 -ml-1.5 text-[12.5px] text-primary shadow-none hover:bg-secondary hover:text-primary dark:bg-transparent dark:hover:bg-secondary"

export function Table({ head, children }: { head: { name: string; className?: string }[]; children: React.ReactNode }) {
  return (
    <div className="overflow-x-auto quiet-scroll">
      <table className="w-full border-separate border-spacing-0 text-[13px]">
        <thead>
          <tr>
            {head.map((h) => (
              <th key={h.name} scope="col" className={cn("h-8.5 border-y border-border bg-muted/70 px-3 text-right text-[12px] font-normal whitespace-nowrap text-muted-foreground first:rounded-l-lg first:border-l first:text-left last:rounded-r-lg last:border-r", h.className)}>{h.name}</th>
            ))}
          </tr>
        </thead>
        <tbody>{children}</tbody>
      </table>
    </div>
  )
}
export const Tr = ({ children, className }: { children: React.ReactNode; className?: string }) => <tr className={cn("group relative transition-colors hover:bg-secondary/40 [&:last-child>td]:border-b-0", className)}>{children}</tr>
export const Td = ({ children, className }: { children?: React.ReactNode; className?: string }) => <td className={cn("h-10.5 border-b border-dashed border-border px-3 text-right whitespace-nowrap tabular-nums first:text-left", className)}>{children}</td>

export function RowLink({ to, tone, children }: { to: string; tone?: Tone; children: React.ReactNode }) {
  return (
    <span className="flex items-center gap-2.5">
      {tone && <Light tone={tone} className="size-1.5" />}
      <Go to={to} className="font-medium outline-none after:absolute after:inset-0 focus-visible:after:rounded-lg focus-visible:after:ring-2 focus-visible:after:ring-ring focus-visible:after:ring-inset">{children}</Go>
    </span>
  )
}

export const Quiet = ({ children }: { children: React.ReactNode }) => <div className="py-6 text-[13px] text-muted-foreground">{children}</div>
export const Skel = ({ className }: { className?: string }) => <span aria-hidden className={cn("block animate-pulse rounded-md bg-secondary", className)} />

export function Loading({ what }: { what: string }) {
  return (
    <div role="status" className="flex flex-col gap-4">
      <span className="sr-only">Reading {what}</span>
      <div className="grid grid-cols-2 gap-4 xl:grid-cols-4">
        {[0, 1, 2, 3].map((i) => (
          <Panel key={i} className="gap-3"><Skel className="h-3 w-20" /><Skel className="h-7 w-24" /><Skel className="h-3 w-28" /></Panel>
        ))}
      </div>
      <Panel className="gap-4"><Skel className="h-3 w-32" /><Skel className="h-44" /></Panel>
      <Panel className="gap-5"><Skel className="h-3 w-24" />{[0, 1, 2, 3].map((i) => <Skel key={i} className="h-4" />)}</Panel>
    </div>
  )
}

// ---- the plain pages

/** act is the page's one main action; more is any other. */
export const act = "h-8 rounded-lg px-3 text-[13px]"
export const more = cn(act, "border-border bg-transparent shadow-none hover:bg-secondary dark:border-border dark:bg-transparent dark:hover:bg-secondary")

/** Word is a state in a list: a light and a word. Only trouble has a colour. */
export function Word({ tone, children }: { tone: Tone; children: React.ReactNode }) {
  return (
    <span className={cn("inline-flex items-center gap-2.5 whitespace-nowrap", tone !== "ok" && toneInk[tone])}>
      <Light tone={tone} className="size-1.75" />
      {children}
    </span>
  )
}

export function Section({ title, action, children }: { title: string; action?: React.ReactNode; children: React.ReactNode }) {
  return (
    <section className="flex min-w-0 flex-col">
      <div className="flex h-9 items-center justify-between gap-3">
        <h2 className="text-[13.5px] font-medium">{title}</h2>
        {action}
      </div>
      {children}
    </section>
  )
}

/** Facts is one thing's properties, in a short row. */
export function Facts({ items }: { items: [label: string, value: React.ReactNode][] }) {
  return (
    <dl className="flex flex-wrap gap-x-10 gap-y-4 text-[13px]">
      {items.map(([k, v]) => (
        <div key={k} className="min-w-0">
          <dt className="text-muted-foreground">{k}</dt>
          <dd className="mt-0.5 tabular-nums">{v}</dd>
        </div>
      ))}
    </dl>
  )
}

type Column = { name: string; className?: string; hidden?: boolean }
/** List is a table without a box. A column's class is on its cells too (cell). */
export function List({ label, head, children }: { label: string; head?: Column[]; children: React.ReactNode }) {
  return (
    <div className="-mx-2 overflow-x-auto quiet-scroll sm:-mx-3">
      <table aria-label={label} className="w-full border-separate border-spacing-0 text-[13px]">
        {head && (
          <thead>
            <tr>
              {head.map((h) => (
                <th key={h.name} scope="col" className={cn("h-8 border-b border-border px-2 text-left text-[12px] font-normal whitespace-nowrap text-muted-foreground sm:px-3", h.className)}>{h.hidden ? <span className="sr-only">{h.name}</span> : h.name}</th>
              ))}
            </tr>
          </thead>
        )}
        <tbody className={cn(!head && "[&>tr:first-child>td]:border-t")}>{children}</tbody>
      </table>
    </div>
  )
}
export const Line = ({ children }: { children: React.ReactNode }) => <tr className="relative transition-colors hover:bg-secondary/40">{children}</tr>
export const Cell = ({ children, className }: { children?: React.ReactNode; className?: string }) => <td className={cn("h-11 border-b border-border px-2 whitespace-nowrap tabular-nums sm:px-3", className)}>{children}</td>
/** quiet, and gone on small screens. */
export const wide = { sm: "text-muted-foreground max-sm:hidden", md: "text-muted-foreground max-md:hidden", lg: "text-muted-foreground max-lg:hidden" }

export function Reading({ what }: { what: string }) {
  return (
    <div role="status" className="flex flex-col">
      <span className="sr-only">Reading {what}</span>
      {[0, 1, 2, 3, 4].map((i) => (
        <div key={i} className="flex h-11 items-center gap-10 border-b border-border"><Skel className="h-3 w-16" /><Skel className="h-3 w-40" /><Skel className="ml-auto h-3 w-24" /></div>
      ))}
    </div>
  )
}

/** Nothing is a page without anything in it yet: what goes there, in one line. */
export const Nothing = ({ children }: { children: React.ReactNode }) => <p className="-mx-2 border-t border-border px-2 pt-4 text-[13px] text-muted-foreground sm:-mx-3 sm:px-3">{children}</p>
