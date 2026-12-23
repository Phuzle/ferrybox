// Ledger's parts: panels in one ruled grid, large mono figures, ink. The
// grid's lines are its gaps, so two panels always share one hairline.

import * as React from "react"
import { cn } from "cn"
import { ChevronDownIcon, CircleAlertIcon, CircleCheckIcon, CircleDashedIcon, OctagonAlertIcon, type LucideIcon } from "lucide-react"

import { Go } from "../route"
import type { Tone } from "../world"

/** rows is how many the grid has on a wide window: the last one fills what is left of it. */
export function Grid({ rows, className, children }: { rows?: number; className?: string; children: React.ReactNode }) {
  return <div style={{ "--rows": rows ? `${"auto ".repeat(rows - 1)}1fr` : undefined } as React.CSSProperties} className={cn("grid grid-cols-1 gap-px border-b border-border bg-border lg:grid-cols-12 [&>*]:min-w-0 [&>*]:bg-card", rows && "xl:flex-1 xl:border-b-0 xl:[grid-template-rows:var(--rows)]", className)}>{children}</div>
}

export function Panel({ title, icon: Icon, tools, className, children }: { title?: string; icon?: LucideIcon; tools?: React.ReactNode; className?: string; children: React.ReactNode }) {
  return (
    <section className={cn("flex flex-col px-5 py-4.5 xl:px-6", className)}>
      {title && (
        <div className="mb-3 flex min-h-6 items-center gap-2">
          {Icon && <Icon className="size-4 shrink-0" strokeWidth={1.75} aria-hidden />}
          <h2 className="truncate text-[14px] font-semibold tracking-[-0.01em]">{title}</h2>
          {tools && <div className="ml-auto flex shrink-0 items-center gap-1.5">{tools}</div>}
        </div>
      )}
      {children}
    </section>
  )
}

const toneInk: Record<Tone, string> = { ok: "text-ok-text", warn: "text-warn-text", bad: "text-bad-text", idle: "text-muted-foreground" }

export function Figure({ label, value, unit, sub, tone, subTone, className }: { label: string; value: React.ReactNode; unit?: string; sub?: React.ReactNode; tone?: Tone; subTone?: Tone; className?: string }) {
  return (
    <div className={cn("min-w-0", className)}>
      <div className="truncate text-[13.5px] leading-6 font-medium">{label}</div>
      <div className={cn("flex h-9 items-baseline font-mono text-[29px] leading-9 tracking-[-0.055em] whitespace-nowrap tabular-nums", tone && tone !== "ok" && toneInk[tone])}>
        {value}
        {unit && <span className="ml-1 text-[15px] tracking-[-0.02em] text-muted-foreground">{unit}</span>}
      </div>
      {sub && <div className={cn("truncate text-[12px]", subTone ? toneInk[subTone] : "text-muted-foreground")}>{sub}</div>}
    </div>
  )
}

const stateIcon: Record<Tone, LucideIcon> = { ok: CircleCheckIcon, warn: CircleAlertIcon, bad: OctagonAlertIcon, idle: CircleDashedIcon }
export function Status({ tone, children, className }: { tone: Tone; children: React.ReactNode; className?: string }) {
  const Icon = stateIcon[tone]
  return (
    <span className={cn("inline-flex items-center gap-1.5 align-middle text-[12.5px] font-medium whitespace-nowrap", tone === "ok" ? "text-foreground" : toneInk[tone], className)}>
      <Icon className={cn("size-3.5 shrink-0", tone === "ok" && "text-ok-text")} strokeWidth={2} aria-hidden />
      {children}
    </span>
  )
}

const dot: Record<Tone, string> = { ok: "bg-foreground", warn: "bg-warn", bad: "bg-bad", idle: "bg-idle" }
export const Dot = ({ tone }: { tone: Tone }) => <span aria-hidden className={cn("size-1.5 shrink-0 rounded-full ring-3 ring-muted", dot[tone])} />

export const Chip = ({ children, className }: { children: React.ReactNode; className?: string }) => <span className={cn("inline-flex h-5 items-center rounded-[4px] border border-border bg-background px-1.5 font-mono text-[11px] whitespace-nowrap text-muted-foreground", className)}>{children}</span>

const soft: Record<Tone, string> = { ok: "border-ok/25 bg-ok-soft text-ok-text", warn: "border-warn/30 bg-warn-soft text-warn-text", bad: "border-bad/25 bg-bad-soft text-bad-text", idle: "border-border bg-muted text-muted-foreground" }
export const Tag = ({ tone, children }: { tone: Tone; children: React.ReactNode }) => <span className={cn("inline-flex h-4.5 items-center rounded-[4px] border px-1.5 text-[11px] font-medium whitespace-nowrap", soft[tone])}>{children}</span>
export const softTone = soft

/** Pick is a small menu, the browser's own. */
export function Pick({ label, value, options, onPick }: { label: string; value: string; options: { id: string; name: string }[]; onPick: (id: string) => void }) {
  return (
    <span className="relative inline-flex">
      <select aria-label={label} value={value} onChange={(e) => onPick(e.target.value)} className="h-6.5 cursor-pointer appearance-none [field-sizing:content] rounded-[5px] border border-input bg-card pr-6 pl-2 text-[12px] font-medium outline-none hover:bg-muted focus-visible:ring-2 focus-visible:ring-ring">
        {options.map((o) => <option key={o.id} value={o.id}>{o.name}</option>)}
      </select>
      <ChevronDownIcon aria-hidden className="pointer-events-none absolute top-1/2 right-1.5 size-3 -translate-y-1/2 text-muted-foreground" />
    </span>
  )
}

export const btn = "h-6.5 rounded-[5px] border-input bg-card px-2 text-[12px] shadow-none dark:bg-card dark:hover:bg-muted"

/** Table: the first cell links to the row's page, and the whole row is the link. */
export function Table({ head, children, className }: { head: { name: string; className?: string }[]; children: React.ReactNode; className?: string }) {
  return (
    <div className={cn("-mx-5 overflow-x-auto quiet-scroll xl:-mx-6", className)}>
      <table className="w-full border-separate border-spacing-0 text-[12.5px]">
        <thead>
          <tr>
            {head.map((h) => (
              <th key={h.name} scope="col" className={cn("h-8 border-b border-border px-2 text-left text-[12px] font-medium whitespace-nowrap text-muted-foreground first:pl-5 last:pr-5 xl:first:pl-6 xl:last:pr-6", h.className)}>{h.name}</th>
            ))}
          </tr>
        </thead>
        <tbody>{children}</tbody>
      </table>
    </div>
  )
}
export const Tr = ({ children, className }: { children: React.ReactNode; className?: string }) => <tr className={cn("group relative transition-colors hover:bg-muted/60 [&:last-child>td]:border-b-0", className)}>{children}</tr>
export const Td = ({ children, className }: { children?: React.ReactNode; className?: string }) => <td className={cn("h-11 border-b border-[var(--chart-grid)] px-2 whitespace-nowrap first:pl-5 last:pr-5 xl:first:pl-6 xl:last:pr-6", className)}>{children}</td>
export const mono = "font-mono text-[12px] tabular-nums tracking-[-0.02em]"

export function RowLink({ to, tone, children }: { to: string; tone?: Tone; children: React.ReactNode }) {
  return (
    <span className="flex items-center gap-2.5">
      {tone && <Dot tone={tone} />}
      <Go to={to} className={cn(mono, "font-medium outline-none after:absolute after:inset-0 focus-visible:after:ring-2 focus-visible:after:ring-ring focus-visible:after:ring-inset")}>{children}</Go>
    </span>
  )
}

export const Skel = ({ className }: { className?: string }) => <span aria-hidden className={cn("block animate-pulse rounded-[4px] bg-secondary", className)} />

/** Loading has the shape of a page: figures, two panels, a table. */
export function Loading({ what }: { what: string }) {
  return (
    <div role="status">
      <span className="sr-only">Reading {what}</span>
      <Grid>
        <div className="flex gap-10 px-6 py-5 lg:col-span-12">
          {[0, 1, 2, 3].map((i) => (
            <div key={i} className={cn("flex w-32 flex-col gap-2.5", i > 1 && "max-sm:hidden")}>
              <Skel className="h-3 w-16" />
              <Skel className="h-7 w-24" />
              <Skel className="h-3 w-20" />
            </div>
          ))}
        </div>
        {[7, 5].map((n) => (
          <div key={n} className={cn("flex flex-col gap-4 px-6 py-5", n === 7 ? "lg:col-span-7" : "lg:col-span-5")}>
            <Skel className="h-4 w-28" />
            <Skel className="h-40 w-full" />
          </div>
        ))}
        <div className="flex flex-col gap-5 px-6 py-5 lg:col-span-12">
          {[0, 1, 2, 3, 4].map((i) => <Skel key={i} className="h-4 w-full" />)}
        </div>
      </Grid>
    </div>
  )
}
