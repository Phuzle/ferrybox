import * as React from "react"
import { cn } from "cn"
import { MenuIcon, SearchIcon, type LucideIcon } from "lucide-react"

import { BrandMark } from "@/components/brand-mark"
import { Sheet, SheetContent, SheetDescription, SheetTitle } from "@/components/ui/sheet"

import { timeAgo } from "@/lib/format"

import { useOpen } from "../dialogs"
import type { PageProps } from "../parts"
import { Go } from "../route"
import { useNav } from "../views"
import { ms, servers, useWorld } from "../world"

function Nav({ onPick }: { onPick?: () => void }) {
  const { groups, current } = useNav(useWorld())
  return (
    <nav aria-label="Main" className="flex min-h-0 flex-1 flex-col gap-5 overflow-y-auto px-3 py-3 quiet-scroll">
      {groups.map((g) => (
        <div key={g.title}>
          <div className="px-2.5 pb-1.5 text-[12px] text-muted-foreground">{g.title}</div>
          <ul className="flex flex-col gap-0.5">
            {g.items.map((i) => (
              <li key={i.id}>
                <Go
                  to={i.to}
                  onClick={onPick}
                  aria-current={i.id === current ? "page" : undefined}
                  className={cn("flex h-8.5 items-center gap-2.5 rounded-[6px] border border-transparent px-2.5 text-[13px] font-medium outline-none transition-colors focus-visible:ring-2 focus-visible:ring-ring", i.id === current ? "border-border bg-secondary" : "hover:bg-secondary/60")}
                >
                  <i.icon className="size-4 shrink-0" strokeWidth={1.6} aria-hidden />
                  <span className="flex-1">{i.label}</span>
                  {i.alert ? (
                    <span className="inline-flex h-4.5 min-w-5 items-center justify-center rounded-[5px] bg-bad-soft px-1 font-mono text-[11px] font-medium text-bad-text">
                      {i.alert}
                      <span className="sr-only"> need you</span>
                    </span>
                  ) : (
                    i.count !== undefined && <span className="min-w-5 text-center font-mono text-[11px] text-muted-foreground">{i.count}</span>
                  )}
                </Go>
              </li>
            ))}
          </ul>
        </div>
      ))}
    </nav>
  )
}

function Brand() {
  return (
    <Go to="/" className="flex items-center gap-2.5 rounded-[6px] outline-none focus-visible:ring-2 focus-visible:ring-ring">
      <BrandMark className="size-6.5" />
      <span className="text-[15px] font-semibold tracking-[-0.02em]">ferrybox</span>
    </Go>
  )
}

const Foot = () => (
  <div className="flex h-14 shrink-0 items-center gap-2.5 border-t border-border bg-secondary/50 px-5">
    <span aria-hidden className="size-2 rounded-full bg-ok ring-3 ring-ok-soft" />
    <div className="leading-tight">
      <div className="text-[12.5px] font-medium">This Mac</div>
      <div className="font-mono text-[11px] text-muted-foreground">running, v0.1</div>
    </div>
  </div>
)

const Menu = React.createContext<() => void>(() => {})

export function Shell({ children }: { children: React.ReactNode }) {
  const [menu, setMenu] = React.useState(false)
  return (
    <Menu.Provider value={() => setMenu(true)}>
      <div className="flex min-h-[calc(100svh-var(--strip))] bg-card">
        <aside className="sticky top-[var(--strip)] hidden h-[calc(100svh-var(--strip))] w-52 shrink-0 flex-col border-r border-border bg-rail lg:flex xl:w-56">
          <div className="flex h-15 shrink-0 items-center px-5">
            <Brand />
          </div>
          <Nav />
          <Foot />
        </aside>
        <div className="flex min-w-0 flex-1 flex-col">{children}</div>
      </div>
      <Sheet open={menu} onOpenChange={setMenu}>
        <SheetContent side="left" className="w-72 gap-0 bg-rail p-0">
          <SheetTitle className="flex h-15 items-center px-5"><Brand /></SheetTitle>
          <SheetDescription className="sr-only">All pages</SheetDescription>
          <Nav onPick={() => setMenu(false)} />
          <Foot />
        </SheetContent>
      </Sheet>
    </Menu.Provider>
  )
}

function Checked() {
  const w = useWorld()
  const at = Math.max(0, ...servers(w).map((h) => ms(h.health.checked_at) ?? 0))
  if (!at) return null
  return (
    <span className="mr-2 hidden items-center gap-2 font-mono text-[11px] text-muted-foreground xl:flex">
      <span aria-hidden className="size-1.5 rounded-full bg-ok" />
      checked {timeAgo(new Date(at).toISOString(), w.now)}
    </span>
  )
}

/** Sheet of the page: its bar with the title and the search, then the grid. */
export function Frame({ title, icon: Icon, up, state, actions, children }: { title: React.ReactNode; icon?: LucideIcon; up?: { to: string; label: string }; state?: React.ReactNode; actions?: React.ReactNode; children: React.ReactNode }) {
  const open = useOpen()
  const menu = React.useContext(Menu)
  return (
    <>
      <header className="sticky top-[var(--strip)] z-20 flex h-15 shrink-0 items-center gap-2.5 border-b border-border bg-background px-4 lg:px-5 xl:px-6">
        <button type="button" onClick={menu} aria-label="Menu" className="-ml-1 grid size-9 place-items-center rounded-[6px] outline-none hover:bg-secondary focus-visible:ring-2 focus-visible:ring-ring lg:hidden">
          <MenuIcon className="size-4.5" />
        </button>
        {Icon && <Icon className="hidden size-4.5 shrink-0 lg:block" strokeWidth={1.75} aria-hidden />}
        {up && (
          <>
            <Go to={up.to} className="rounded-[4px] text-[15px] text-muted-foreground outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring max-sm:hidden">{up.label}</Go>
            <span aria-hidden className="text-muted-foreground max-sm:hidden">/</span>
          </>
        )}
        <h1 className="truncate text-[16px] font-semibold tracking-[-0.015em]">{title}</h1>
        {state}
        <div className="ml-auto flex shrink-0 items-center gap-2">
          <Checked />
          {actions}
          <button type="button" onClick={() => open({ kind: "find" })} aria-label="Search" aria-keyshortcuts="Meta+K" className="flex h-8 items-center gap-2 rounded-[6px] border border-input bg-card px-2.5 text-[12.5px] text-muted-foreground outline-none transition-colors hover:border-ring focus-visible:ring-2 focus-visible:ring-ring xl:w-56">
            <SearchIcon className="size-3.5 xl:hidden" aria-hidden />
            <span className="hidden flex-1 text-left xl:inline">Search</span>
            <kbd className="hidden rounded-[4px] border border-border px-1 font-mono text-[11px] xl:inline">⌘ K</kbd>
          </button>
        </div>
      </header>
      <main id="content" tabIndex={-1} className="arrive flex flex-1 flex-col outline-none">{children}</main>
    </>
  )
}

export function Page({ title, lead, actions, up, children }: PageProps) {
  return (
    <Frame title={title} up={up} actions={actions}>
      <div className="flex max-w-6xl flex-col gap-6 px-4 py-5 lg:px-6">
        {lead && <div className="text-[13px] text-muted-foreground">{lead}</div>}
        {children}
      </div>
    </Frame>
  )
}
