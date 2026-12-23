// The three columns: the black rail, the list of things, and the open one.

import * as React from "react"
import { cn } from "cn"
import { ArrowLeftIcon, MenuIcon, SearchIcon } from "lucide-react"

import { BrandMark } from "@/components/brand-mark"
import { Sheet, SheetContent, SheetDescription, SheetTitle } from "@/components/ui/sheet"

import { useOpen } from "../dialogs"
import type { PageProps } from "../parts"
import { Go } from "../route"
import { useNav } from "../views"
import { useWorld, type Tone } from "../world"
import { Mark } from "./parts"

const focus = "outline-none focus-visible:ring-2 focus-visible:ring-[#8ea6ff] focus-visible:ring-inset"

/** Nav has names on a wide window and in the menu; between, icons only. */
function Nav({ wide, onPick }: { wide?: boolean; onPick?: () => void }) {
  const { groups, current } = useNav(useWorld())
  const open = useOpen()
  const name = wide ? "" : "max-xl:sr-only"
  return (
    <nav aria-label="Main" className="flex min-h-0 flex-1 flex-col overflow-y-auto quiet-scroll">
      <button type="button" onClick={() => (onPick?.(), open({ kind: "find" }))} aria-label="Search" aria-keyshortcuts="Meta+K" className={cn("mx-3 mb-3 flex h-9 shrink-0 items-center gap-2.5 rounded-[4px] border border-[var(--rail-line)] px-2.5 text-[13px] text-[var(--rail-quiet)] transition-colors hover:border-[var(--rail-quiet)] hover:text-[var(--rail-text)]", focus, !wide && "max-xl:justify-center max-xl:px-0")}>
        <SearchIcon className="size-4" strokeWidth={1.75} aria-hidden />
        <span className={cn("flex-1 text-left", !wide && "max-xl:hidden")}>Search</span>
        <kbd className={cn("font-sans text-[12px]", !wide && "max-xl:hidden")}>⌘K</kbd>
      </button>
      {groups.map((g, n) => (
        <ul key={g.title} aria-label={g.title} className={cn("py-2", n > 0 && "border-t border-[var(--rail-line)]")}>
          {g.items.map((i) => {
            const on = i.id === current
            return (
              <li key={i.id}>
                <Go to={i.to} title={i.label} onClick={onPick} aria-current={on ? "page" : undefined} className={cn("relative flex h-10 items-center gap-3 px-5 text-[13.5px] transition-colors", focus, on ? "bg-[var(--rail-line)] font-medium text-white shadow-[inset_3px_0_0_var(--rail-on)]" : "text-[var(--rail-quiet)] hover:text-[var(--rail-text)]", !wide && "max-xl:justify-center max-xl:px-0")}>
                  <i.icon className="size-4.5 shrink-0" strokeWidth={1.75} aria-hidden />
                  <span className={cn("flex-1", name)}>{i.label}</span>
                  {i.alert ? (
                    <span className={cn("grid h-4.5 min-w-4.5 place-items-center rounded-full bg-[#d92f45] px-1 text-[11px] font-medium text-white tabular-nums", !wide && "max-xl:absolute max-xl:top-1 max-xl:right-2")}>{i.alert}<span className="sr-only"> need you</span></span>
                  ) : (
                    i.count !== undefined && <span className={cn("min-w-4.5 text-center text-[12px] text-[var(--rail-quiet)] tabular-nums", !wide && "max-xl:hidden")}>{i.count}</span>
                  )}
                </Go>
              </li>
            )
          })}
        </ul>
      ))}
    </nav>
  )
}

const Brand = ({ wide }: { wide?: boolean }) => (
  <Go to="/" aria-label="ferrybox, home" className={cn("flex h-16 shrink-0 items-center gap-2.5 px-5 text-white", focus, !wide && "max-xl:justify-center max-xl:px-0")}>
    <BrandMark className="size-7" />
    <span className={cn("text-[15px] font-semibold tracking-[-0.01em]", !wide && "max-xl:hidden")}>ferrybox</span>
  </Go>
)
const Mac = ({ wide }: { wide?: boolean }) => (
  <div className={cn("flex h-14 shrink-0 items-center gap-3 border-t border-[var(--rail-line)] px-5 text-[12.5px] text-[var(--rail-text)]", !wide && "max-xl:justify-center max-xl:px-0")}>
    <span aria-hidden className="mx-1.25 size-2 rounded-full bg-[#38c987]" />
    <span className={cn(!wide && "max-xl:sr-only")}>This Mac <span className="text-[var(--rail-quiet)]">running, v0.1</span></span>
  </div>
)

const Menu = React.createContext<() => void>(() => {})

export function Shell({ children }: { children: React.ReactNode }) {
  const [menu, setMenu] = React.useState(false)
  return (
    <Menu.Provider value={() => setMenu(true)}>
      <div className="flex min-h-[calc(100svh-var(--strip))] bg-card">
        <aside className="sticky top-[var(--strip)] hidden h-[calc(100svh-var(--strip))] w-15 shrink-0 flex-col bg-rail lg:flex xl:w-51">
          <Brand /><Nav /><Mac />
        </aside>
        <div className="flex min-w-0 flex-1">{children}</div>
      </div>
      <Sheet open={menu} onOpenChange={setMenu}>
        <SheetContent side="left" className="w-68 gap-0 border-0 bg-rail p-0 [&>button]:text-white">
          <SheetTitle className="sr-only">Menu</SheetTitle>
          <SheetDescription className="sr-only">All pages</SheetDescription>
          <Brand wide /><Nav wide onPick={() => setMenu(false)} /><Mac wide />
        </SheetContent>
      </Sheet>
    </Menu.Provider>
  )
}

const MenuButton = () => {
  const menu = React.useContext(Menu)
  return <button type="button" onClick={menu} aria-label="Menu" className="-ml-2 grid size-9 shrink-0 place-items-center rounded-[4px] outline-none hover:bg-secondary focus-visible:ring-2 focus-visible:ring-ring lg:hidden"><MenuIcon className="size-4.5" /></button>
}

/** List is the middle column. On a phone it is the page until one thing is picked. */
export function List({ title, count, away, foot, children }: { title: string; count?: number; away?: boolean; foot?: React.ReactNode; children: React.ReactNode }) {
  return (
    <section
      aria-label={title}
      className={cn("sticky top-[var(--strip)] flex h-[calc(100svh-var(--strip))] w-full shrink-0 flex-col border-r border-border bg-background lg:w-64 xl:w-72", away && "max-lg:hidden")}
      onKeyDown={(e) => {
        const step = { ArrowDown: 1, ArrowUp: -1 }[e.key]
        const all = [...e.currentTarget.querySelectorAll<HTMLElement>("[data-item]")]
        const at = all.indexOf(document.activeElement as HTMLElement)
        if (!step || at < 0) return
        e.preventDefault()
        all[Math.min(all.length - 1, Math.max(0, at + step))].focus()
      }}
    >
      <div className="flex h-16 shrink-0 items-center gap-2 px-5">
        <MenuButton />
        <h2 className="text-[17px] font-semibold tracking-[-0.01em]">{title}</h2>
        {count !== undefined && <span className="text-[17px] text-muted-foreground tabular-nums">{count}</span>}
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto pb-4 quiet-scroll">{children}</div>
      {foot && <div className="shrink-0 p-4 [&>button]:w-full">{foot}</div>}
    </section>
  )
}

export function Group({ title, count, children }: { title: string; count?: number; children: React.ReactNode }) {
  return (
    <div className="[&:not(:first-child)]:mt-5">
      <h3 className="flex gap-1.5 px-5 pb-1.5 text-[12.5px] text-muted-foreground">{title}{count !== undefined && <span className="tabular-nums">{count}</span>}</h3>
      <ul>{children}</ul>
    </div>
  )
}

export function Item({ to, on, tone, name, line, chart, side }: { chart?: React.ReactNode; to: string; on?: boolean; tone: Tone; name: string; line: React.ReactNode; side?: React.ReactNode }) {
  return (
    <li>
      <Go to={to} data-item aria-current={on ? "true" : undefined} className={cn("flex h-15 items-center gap-2.5 px-5 text-[13.5px] outline-none transition-colors focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset", on ? "lg:bg-primary lg:text-primary-foreground lg:focus-visible:ring-white" : "hover:bg-secondary")}>
        <Mark tone={tone} className={cn(on && "lg:ring-2 lg:ring-white")} />
        <span className="min-w-0 flex-1 leading-tight">
          <span className="block truncate font-medium">{name}</span>
          <span className={cn("mt-1 block truncate text-[12.5px] text-muted-foreground tabular-nums", on && "lg:text-white")}>{line}</span>
        </span>
        {chart && <span className={cn("shrink-0 lg:max-xl:hidden", on && "lg:[--idle:white] lg:[--spark:white]")}>{chart}</span>}
        {side && <span className={cn(chart && "min-w-10.5 text-right", "shrink-0 text-[12.5px] text-muted-foreground tabular-nums", on && "lg:text-white")}>{side}</span>}
      </Go>
    </li>
  )
}

/** Open is the right column: the picked thing, its state and what can be done. */
export function Open({ title, state, line, back, away, actions, tabs, children }: { title: React.ReactNode; state?: React.ReactNode; line?: React.ReactNode; back?: { to: string; label: string }; away?: boolean; actions?: React.ReactNode; tabs?: React.ReactNode; children: React.ReactNode }) {
  return (
    <main id="content" tabIndex={-1} className={cn("flex min-w-0 flex-1 flex-col bg-card outline-none", away && "max-lg:hidden")}>
      <header className="sticky top-[var(--strip)] z-20 bg-card">
        <div className={cn("flex h-16 items-center gap-3 px-4 sm:px-5", !tabs && "border-b border-border")}>
          {back ? <Go to={back.to} aria-label={`All ${back.label}`} className="-ml-2 grid size-9 shrink-0 place-items-center rounded-[4px] outline-none hover:bg-secondary focus-visible:ring-2 focus-visible:ring-ring lg:hidden"><ArrowLeftIcon className="size-4.5" /></Go> : <MenuButton />}
          <div className="min-w-0">
            <div className="flex items-center gap-2.5"><h1 className="truncate text-[17px] font-semibold tracking-[-0.01em]">{title}</h1>{state}</div>
            {line && <div className="truncate text-[12.5px] text-muted-foreground max-sm:hidden">{line}</div>}
          </div>
          {actions && <div className="ml-auto flex shrink-0 items-center gap-2">{actions}</div>}
        </div>
        {tabs}
      </header>
      {children}
    </main>
  )
}

export function Page({ title, lead, actions, up, children }: PageProps) {
  return (
    <Open title={title} back={up} actions={actions}>
      <div className="flex max-w-6xl flex-col gap-6 p-5">
        {lead && <div className="text-[13px] text-muted-foreground">{lead}</div>}
        {children}
      </div>
    </Open>
  )
}
