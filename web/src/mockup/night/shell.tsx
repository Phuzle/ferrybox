import * as React from "react"
import { cn } from "cn"
import { ChevronRightIcon, MenuIcon, SearchIcon } from "lucide-react"

import { BrandMark } from "@/components/brand-mark"
import { Sheet, SheetContent, SheetDescription, SheetTitle } from "@/components/ui/sheet"

import { useOpen } from "../dialogs"
import { pct, sizeText, storage } from "../metrics"
import type { PageProps } from "../parts"
import { Go } from "../route"
import { useNav } from "../views"
import { useWorld } from "../world"

function Nav({ onPick }: { onPick?: () => void }) {
  const { groups, current } = useNav(useWorld())
  return (
    <nav aria-label="Main" className="flex min-h-0 flex-1 flex-col overflow-y-auto quiet-scroll">
      {groups.map((g, n) => (
        <div key={g.title} className={cn("px-3 py-3", n > 0 && "border-t border-border")}>
          {n > 0 && <div className="px-2.5 pb-1.5 text-[11.5px] tracking-[0.05em] text-muted-foreground uppercase">{g.title}</div>}
          <ul className="flex flex-col gap-0.5">
            {g.items.map((i) => {
              const on = i.id === current
              return (
                <li key={i.id}>
                  <Go
                    to={i.to}
                    onClick={onPick}
                    aria-current={on ? "page" : undefined}
                    className={cn("flex h-9 items-center gap-3 rounded-lg border border-transparent px-2.5 text-[13.5px] outline-none transition-colors focus-visible:ring-2 focus-visible:ring-ring", on ? "border-border bg-secondary/70 font-medium text-primary" : "text-foreground/80 hover:bg-secondary/50 hover:text-foreground")}
                  >
                    <i.icon className="size-4 shrink-0" strokeWidth={1.6} aria-hidden />
                    <span className="flex-1">{i.label}</span>
                    {i.alert ? (
                      <span className="inline-flex h-5 min-w-5 items-center justify-center rounded-full bg-bad-soft px-1.5 text-[11.5px] font-medium text-bad-text tabular-nums">{i.alert}<span className="sr-only"> need you</span></span>
                    ) : (
                      i.count !== undefined && <span className="min-w-5 text-center text-[12px] text-muted-foreground tabular-nums">{i.count}</span>
                    )}
                  </Go>
                </li>
              )
            })}
          </ul>
        </div>
      ))}
    </nav>
  )
}

function Disk() {
  const s = storage(useWorld())
  const used = s.disk ? (s.disk - (s.free ?? 0)) / s.disk : undefined
  return (
    <div className="m-3 rounded-xl border border-border bg-card p-3.5 text-[12.5px]">
      <div className="flex items-center gap-2 font-medium"><span aria-hidden className="size-2 rounded-full bg-ok ring-3 ring-ok-soft" />This Mac<span className="ml-auto font-normal text-muted-foreground">v0.1</span></div>
      {used !== undefined && (
        <>
          <div className="mt-2.5 flex justify-between"><span className="text-muted-foreground">Disk</span><span className="tabular-nums">{pct(100 * used, 0)}</span></div>
          <div className="mt-1.5 h-1.5 overflow-hidden rounded-full bg-[var(--chart-rest)]"><div className={cn("h-full rounded-full", used > 0.85 ? "bg-warn" : "bg-ok")} style={{ width: `${100 * used}%` }} /></div>
          <div className="mt-1.5 text-muted-foreground">{sizeText(s.free)} free</div>
        </>
      )}
    </div>
  )
}

const Brand = () => (
  <Go to="/" className="flex items-center gap-2.5 rounded-md outline-none focus-visible:ring-2 focus-visible:ring-ring">
    <BrandMark className="size-7.5" />
    <span className="text-[15px] font-medium tracking-[-0.01em]">ferrybox</span>
  </Go>
)

const Menu = React.createContext<() => void>(() => {})

export function Shell({ children }: { children: React.ReactNode }) {
  const [menu, setMenu] = React.useState(false)
  return (
    <Menu.Provider value={() => setMenu(true)}>
      <div className="flex min-h-[calc(100svh-var(--strip))] bg-background">
        <aside className="sticky top-[var(--strip)] hidden h-[calc(100svh-var(--strip))] w-54 shrink-0 flex-col border-r border-border bg-rail lg:flex xl:w-60">
          <div className="flex h-17 shrink-0 items-center border-b border-border px-5"><Brand /></div>
          <Nav />
          <Disk />
        </aside>
        <div className="flex min-w-0 flex-1 flex-col">{children}</div>
      </div>
      <Sheet open={menu} onOpenChange={setMenu}>
        <SheetContent side="left" className="w-72 gap-0 bg-rail p-0">
          <SheetTitle className="flex h-17 items-center border-b border-border px-5"><Brand /></SheetTitle>
          <SheetDescription className="sr-only">All pages</SheetDescription>
          <Nav onPick={() => setMenu(false)} />
          <Disk />
        </SheetContent>
      </Sheet>
    </Menu.Provider>
  )
}

export function Frame({ title, note, line, up, actions, children }: { title: React.ReactNode; note?: string; line?: React.ReactNode; up?: { to: string; label: string }; actions?: React.ReactNode; children: React.ReactNode }) {
  const open = useOpen()
  const menu = React.useContext(Menu)
  return (
    <>
      <header className="sticky top-[var(--strip)] z-20 flex h-17 shrink-0 items-center gap-3 border-b border-border bg-background/90 px-4 backdrop-blur-md lg:px-5">
        <button type="button" onClick={menu} aria-label="Menu" className="-ml-1.5 grid size-9 shrink-0 place-items-center rounded-lg outline-none hover:bg-secondary focus-visible:ring-2 focus-visible:ring-ring lg:hidden"><MenuIcon className="size-4.5" /></button>
        <div className="min-w-0">
          <div className="flex items-center gap-1.5 text-[16px]">
            {up && (
              <span className="flex items-center gap-1.5 text-muted-foreground max-sm:hidden">
                <Go to={up.to} className="rounded outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring">{up.label}</Go>
                <ChevronRightIcon className="size-3.5" aria-hidden />
              </span>
            )}
            <h1 className="truncate font-medium tracking-[-0.01em]">{title}</h1>
            {note && <span className="text-muted-foreground max-md:hidden">{note}</span>}
          </div>
          {line && <div className="truncate text-[12.5px] text-muted-foreground">{line}</div>}
        </div>
        <div className="ml-auto flex shrink-0 items-center gap-2">
          {actions}
          <button type="button" onClick={() => open({ kind: "find" })} aria-label="Search" aria-keyshortcuts="Meta+K" className="flex h-9 items-center gap-2 rounded-[10px] border border-border bg-card px-2.5 text-[12.5px] text-muted-foreground outline-none transition-colors hover:border-input hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring xl:w-48">
            <SearchIcon className="size-4" aria-hidden />
            <span className="hidden flex-1 text-left xl:inline">Search</span>
            <kbd className="hidden font-sans xl:inline">⌘K</kbd>
          </button>
        </div>
      </header>
      <main id="content" tabIndex={-1} className="arrive flex flex-1 flex-col gap-4 p-4 outline-none lg:p-5">{children}</main>
    </>
  )
}

export function Page({ title, lead, actions, up, children }: PageProps) {
  return (
    <Frame title={title} up={up} actions={actions}>
      <div className="flex max-w-6xl flex-col gap-6">
        {lead && <div className="text-[13px] text-muted-foreground">{lead}</div>}
        {children}
      </div>
    </Frame>
  )
}
