// Workspace's parts: square edges, hairlines between cells, one blue.

import * as React from "react"
import { cn } from "cn"

import { setSearchParams } from "@/lib/router"

import { Go, useRoute } from "../route"
import type { Tone } from "../world"

export const toneInk: Record<Tone, string> = { ok: "text-ok-text", warn: "text-warn-text", bad: "text-bad-text", idle: "text-muted-foreground" }
const solid: Record<Tone, string> = { ok: "bg-ok", warn: "bg-warn", bad: "bg-bad", idle: "bg-idle" }
const soft: Record<Tone, string> = { ok: "bg-ok-soft text-ok-text", warn: "bg-warn-soft text-warn-text", bad: "bg-bad-soft text-bad-text", idle: "bg-secondary text-muted-foreground" }

export const Mark = ({ tone, className }: { tone: Tone; className?: string }) => <span aria-hidden className={cn("size-2 shrink-0 rounded-[2px]", solid[tone], className)} />
export const Tag = ({ tone, children, className }: { tone: Tone; children: React.ReactNode; className?: string }) => <span className={cn("inline-flex h-5.5 items-center gap-1.5 rounded-[3px] px-2 align-middle text-[12px] font-medium whitespace-nowrap", soft[tone], className)}>{children}</span>

/** Cells is a sheet of cells with one line between any two. rows: how many on a wide window; the last fills what is left. */
export const Cells = ({ rows, children, className }: { rows?: number; children: React.ReactNode; className?: string }) => <div style={{ "--rows": rows ? `${"auto ".repeat(rows - 1)}1fr` : undefined } as React.CSSProperties} className={cn(rows && "xl:flex-1 xl:border-b-0 xl:[grid-template-rows:var(--rows)]", "grid grid-cols-1 gap-px border-b border-border bg-border md:grid-cols-12 [&>*]:min-w-0 [&>*]:bg-card", className)}>{children}</div>

export function Cell({ title, note, tools, className, children }: { title?: string; note?: React.ReactNode; tools?: React.ReactNode; className?: string; children: React.ReactNode }) {
  return (
    <section className={cn("flex flex-col p-5", className)}>
      {title && (
        <div className="mb-3 flex min-h-7 items-center gap-2">
          <h2 className="text-[14px] font-medium">{title}</h2>
          {note !== undefined && <span className="text-[12.5px] text-muted-foreground tabular-nums">{note}</span>}
          {tools && <div className="ml-auto flex items-center gap-2">{tools}</div>}
        </div>
      )}
      {children}
    </section>
  )
}

export function Figure({ label, value, unit, foot, tone, className }: { label: string; value: React.ReactNode; unit?: string; foot?: React.ReactNode; tone?: Tone; className?: string }) {
  return (
    <div className={cn("p-5 md:col-span-6 xl:col-span-3", className)}>
      <div className="text-[12.5px] text-muted-foreground">{label}</div>
      <div className={cn("mt-1 text-[28px] leading-9 font-medium tracking-[-0.035em] whitespace-nowrap tabular-nums", tone && tone !== "ok" && toneInk[tone])}>
        {value}
        {unit && <span className="ml-1 text-[15px] leading-none font-normal tracking-normal text-muted-foreground">{unit}</span>}
      </div>
      <div className="mt-0.5 h-4.5 truncate text-[12.5px] leading-4.5 text-muted-foreground">{foot}</div>
    </div>
  )
}
/** Figures keeps two in a row on a phone. */
export const Figures = ({ children }: { children: React.ReactNode }) => <div className="col-span-full grid grid-cols-2 gap-px !bg-border xl:grid-cols-4 [&>*]:col-span-1 [&>*]:bg-card">{children}</div>

export function Facts({ items }: { items: [string, React.ReactNode][] }) {
  return (
    <dl className="grid grid-cols-[6.5rem_minmax(0,1fr)] gap-y-2.5 text-[13px]">
      {items.map(([k, v]) => <React.Fragment key={k}><dt className="text-muted-foreground">{k}</dt><dd className="truncate font-medium tabular-nums">{v}</dd></React.Fragment>)}
    </dl>
  )
}

export function Segments<T extends string>({ label, value, options, onPick }: { label: string; value: T; options: { id: T; name: string }[]; onPick: (v: T) => void }) {
  return (
    <div role="group" aria-label={label} className="flex h-7.5 items-center rounded-[4px] bg-secondary p-0.5">
      {options.map((o) => (
        <button key={o.id} type="button" aria-pressed={o.id === value} onClick={() => onPick(o.id)} className={cn("h-full rounded-[3px] px-2.5 text-[12.5px] font-medium text-muted-foreground outline-none transition-colors hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring", o.id === value && "bg-card text-foreground shadow-xs")}>{o.name}</button>
      ))}
    </div>
  )
}

export type TabItem = { id: string; name: string; count?: number; alert?: boolean }
/** useTab keeps the open tab in the address, so it can be sent and stays when you pick another thing. */
export function useTab(tabs: TabItem[]) {
  const { params } = useRoute()
  return tabs.find((t) => t.id === params.get("tab"))?.id ?? tabs[0].id
}
export function Tabs({ tabs, value }: { tabs: TabItem[]; value: string }) {
  const ref = React.useRef<HTMLDivElement>(null)
  const pick = (id: string) => setSearchParams({ tab: id === tabs[0].id ? undefined : id }, { replace: true })
  return (
    <div
      ref={ref}
      role="tablist"
      aria-label="Parts of this page"
      className="flex h-11 shrink-0 items-stretch overflow-x-auto border-b border-border bg-card px-5 quiet-scroll max-sm:px-4"
      onKeyDown={(e) => {
        const at = tabs.findIndex((t) => t.id === value)
        const next = { ArrowRight: at + 1, ArrowLeft: at - 1, Home: 0, End: tabs.length - 1 }[e.key]
        if (next === undefined) return
        e.preventDefault()
        const i = (next + tabs.length) % tabs.length
        pick(tabs[i].id)
        ref.current?.querySelectorAll<HTMLElement>("[role=tab]")[i]?.focus()
      }}
    >
      {tabs.map((t) => (
        <button key={t.id} type="button" role="tab" id={`tab-${t.id}`} aria-controls="tab-panel" aria-selected={t.id === value} tabIndex={t.id === value ? 0 : -1} onClick={() => pick(t.id)} className={cn("relative mr-6 flex items-center gap-1.5 text-[13.5px] whitespace-nowrap text-muted-foreground outline-none transition-colors after:absolute after:inset-x-0 after:bottom-0 after:h-0.5 hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset", t.id === value && "font-medium text-foreground after:bg-primary")}>
          {t.name}
          {t.count !== undefined && <span className={cn("text-[12.5px] font-normal tabular-nums", t.alert ? "text-bad-text" : "text-muted-foreground")}>{t.count}</span>}
        </button>
      ))}
    </div>
  )
}
export const TabPanel = ({ id, children }: { id: string; children: React.ReactNode }) => <div key={id} role="tabpanel" id="tab-panel" aria-labelledby={`tab-${id}`} className="arrive flex flex-1 flex-col">{children}</div>

export const btn = "h-7.5 rounded-[4px] border-border bg-card px-2.5 text-[12.5px] shadow-none dark:border-border dark:bg-card"
export const second = "h-8.5 rounded-[4px] border-input bg-card px-3 text-[13px] shadow-none dark:border-input dark:bg-card"
export const first = "h-8.5 rounded-[4px] px-3 text-[13px]"

export function Table({ head, children }: { head: { name: string; className?: string }[]; children: React.ReactNode }) {
  return (
    <div className="-mx-5 -mb-5 overflow-x-auto quiet-scroll">
      <table className="w-full text-[13px]">
        <thead><tr>{head.map((h) => <th key={h.name} scope="col" className={cn("h-8 border-y border-border bg-muted px-3 text-left text-[12px] font-normal whitespace-nowrap text-muted-foreground first:pl-5 last:pr-5", h.className)}>{h.name}</th>)}</tr></thead>
        <tbody>{children}</tbody>
      </table>
    </div>
  )
}
export const Tr = ({ children, className }: { children: React.ReactNode; className?: string }) => <tr className={cn("group relative transition-colors hover:bg-muted [&:last-child>td]:border-b-0", className)}>{children}</tr>
export const Td = ({ children, className }: { children?: React.ReactNode; className?: string }) => <td className={cn("h-10 border-b border-border px-3 whitespace-nowrap tabular-nums first:pl-5 last:pr-5", className)}>{children}</td>
export const RowLink = ({ to, children }: { to: string; children: React.ReactNode }) => <Go to={to} className="font-medium outline-none after:absolute after:inset-0 focus-visible:after:ring-2 focus-visible:after:ring-ring focus-visible:after:ring-inset">{children}</Go>

export const Quiet = ({ children }: { children: React.ReactNode }) => <div className="grid flex-1 place-items-center py-8 text-[13px] text-muted-foreground">{children}</div>
const Skel = ({ className }: { className?: string }) => <span aria-hidden className={cn("block animate-pulse rounded-[3px] bg-secondary", className)} />
export function Loading({ what }: { what: string }) {
  return (
    <div role="status">
      <span className="sr-only">Reading {what}</span>
      <Cells>
        <Figures>{[0, 1, 2, 3].map((i) => <div key={i} className="flex flex-col gap-3 p-5"><Skel className="h-3 w-16" /><Skel className="h-7 w-24" /><Skel className="h-3 w-20" /></div>)}</Figures>
        <Cell className="gap-4 md:col-span-8"><Skel className="h-3 w-28" /><Skel className="h-52" /></Cell>
        <Cell className="gap-5 md:col-span-4"><Skel className="h-3 w-20" />{[0, 1, 2, 3, 4].map((i) => <Skel key={i} className="h-4" />)}</Cell>
      </Cells>
    </div>
  )
}
export const ListLoading = () => <div aria-hidden className="flex flex-col gap-6 p-5">{[0, 1, 2, 3, 4, 5].map((i) => <div key={i} className="flex flex-col gap-2"><Skel className="h-3.5 w-28" /><Skel className="h-3 w-36" /></div>)}</div>
