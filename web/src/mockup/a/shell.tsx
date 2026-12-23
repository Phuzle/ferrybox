// Direction A's frame: one bar across the top with six words, because the
// timetable needs the whole width. On a phone the six are at the thumb.

import * as React from "react"
import { cn } from "cn"
import { ArchiveIcon, CableIcon, ClockIcon, CloudIcon, EllipsisIcon, FlaskConicalIcon, KeyRoundIcon, SearchIcon, ServerIcon, SlidersHorizontalIcon } from "lucide-react"

import { BrandMark } from "@/components/brand-mark"
import { isMac } from "@/components/header-actions"
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuLabel, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu"

import { useOpen } from "../dialogs"
import { proposed } from "../proposed"
import { Go, to, useGo, useRoute } from "../route"
import { areaOf, screenOf } from "../screens"
import { needs, useWorld } from "../world"

const nav = [
  { area: "home", to: to.home, label: "Now", icon: ClockIcon },
  { area: "servers", to: to.servers, label: "Servers", icon: ServerIcon },
  { area: "tunnels", to: to.tunnels, label: "Tunnels", icon: CableIcon },
  { area: "aws", to: to.aws, label: "AWS", icon: CloudIcon },
  { area: "backups", to: to.backups, label: "Backups", icon: ArchiveIcon },
  { area: "keys", to: to.keys, label: "Keys", icon: KeyRoundIcon },
] as const

const barButton = "flex h-9 cursor-pointer items-center gap-2 rounded px-2.5 text-sm font-medium text-hull-muted outline-none hover:text-hull-foreground focus-visible:ring-2 focus-visible:ring-hull-foreground"

export function Shell({ children }: { children: React.ReactNode }) {
  const { path } = useRoute()
  const area = areaOf(screenOf(path)?.id)
  const open = useOpen()
  const count = needs(useWorld()).length
  return (
    <div className="flex min-h-[calc(100svh-2.5rem)] flex-col">
      <header className="sticky top-10 z-30 flex h-14 items-stretch gap-1 bg-hull px-3 text-hull-foreground md:px-5">
        <Go to={to.home} aria-label="ferrybox, now" className="mr-3 flex items-center gap-2 self-center rounded font-semibold outline-none focus-visible:ring-2 focus-visible:ring-hull-foreground">
          <BrandMark className="size-6" />
          <span className="md:hidden lg:inline">ferrybox</span>
        </Go>
        <nav aria-label="Main" className="hidden items-stretch md:flex">
          {nav.map((n) => (
            <Go
              key={n.area}
              to={n.to}
              aria-current={area === n.area ? "page" : undefined}
              className={cn(
                "flex items-center gap-2 border-b-[3px] border-transparent px-3 pt-[3px] text-sm font-medium text-hull-muted outline-none hover:text-hull-foreground focus-visible:ring-2 focus-visible:ring-hull-foreground focus-visible:ring-inset",
                area === n.area && "border-hull-foreground text-hull-foreground"
              )}
            >
              <n.icon className="size-4" aria-hidden />
              {n.label}
              {n.area === "home" && count > 0 && <Count n={count} />}
            </Go>
          ))}
        </nav>
        <span className="flex-1" />
        <button type="button" onClick={() => open({ kind: "find" })} className={cn(barButton, "self-center")}>
          <SearchIcon className="size-4" aria-hidden />
          <span className="md:sr-only xl:not-sr-only">Search</span>
          <kbd className="hidden rounded border border-hull-line px-1.5 text-xs xl:inline">{isMac ? "⌘K" : "Ctrl K"}</kbd>
        </button>
        <More area={area} />
      </header>
      <main id="content" tabIndex={-1} className="flex-1 pb-20 outline-none md:pb-6">
        {children}
      </main>
      <nav aria-label="Main" className="fixed inset-x-0 bottom-0 z-30 grid grid-cols-6 bg-hull pb-[env(safe-area-inset-bottom)] text-hull-foreground md:hidden">
        {nav.map((n) => (
          <Go
            key={n.area}
            to={n.to}
            aria-current={area === n.area ? "page" : undefined}
            className={cn(
              "relative flex h-15 flex-col items-center justify-center gap-1 border-t-[3px] border-transparent text-[11px] font-medium text-hull-muted outline-none focus-visible:ring-2 focus-visible:ring-hull-foreground focus-visible:ring-inset",
              area === n.area && "border-hull-foreground text-hull-foreground"
            )}
          >
            <n.icon className="size-5" aria-hidden />
            {n.label}
            {n.area === "home" && count > 0 && <Count n={count} className="absolute top-1 left-[calc(50%+6px)]" />}
          </Go>
        ))}
      </nav>
    </div>
  )
}

function Count({ n, className }: { n: number; className?: string }) {
  return (
    <span className={cn("grid h-4.5 min-w-4.5 place-items-center rounded-full bg-hull-foreground px-1 text-[11px] font-semibold text-hull tabular-nums", className)}>
      {n}
      <span className="sr-only"> need you</span>
    </span>
  )
}

function More({ area }: { area?: string }) {
  const go = useGo()
  return (
    <DropdownMenu>
      <DropdownMenuTrigger className={cn(barButton, "self-center", (area === "settings" || area === "proposed") && "text-hull-foreground underline underline-offset-4")}>
        <EllipsisIcon className="size-4" aria-hidden />
        More
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="w-64">
        <DropdownMenuItem onSelect={() => go(to.settings)}>
          <SlidersHorizontalIcon />
          Settings
        </DropdownMenuItem>
        {proposed.length > 0 && (
          <>
            <DropdownMenuSeparator />
            <DropdownMenuLabel className="flex items-center gap-1.5">
              <FlaskConicalIcon className="size-3.5" aria-hidden />
              Proposed
            </DropdownMenuLabel>
            {proposed.map((p) => (
              <DropdownMenuItem key={p.id} onSelect={() => go(to.proposed(p.id))}>
                <p.icon />
                {p.title}
              </DropdownMenuItem>
            ))}
          </>
        )}
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
