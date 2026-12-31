import * as React from "react"
import type { LucideIcon } from "lucide-react"

import { isActivePath } from "@/lib/nav"
import { Link } from "@/lib/router"
import { pressed } from "@/lib/shortcuts"
import { cn } from "@/lib/utils"

export type NavTab = {
  label: string
  href: string
  icon?: LucideIcon
  // end: current only on its own address, not under it (an Overview tab
  // whose href is the parent of the other tabs).
  end?: boolean
}

// NavTabs is a page's tab group made of links (Settings' General,
// Notifications...): each tab is its own address, so a middle click or
// "open in new tab" works and Back goes to the tab before. The current tab has aria-current="page". Tab moves
// between the links as usual, and the arrow keys, Home and End move along
// the group. On a narrow screen the group scrolls sideways.
export function NavTabs({
  tabs,
  path,
  label,
  listed,
  className,
}: {
  tabs: NavTab[]
  // path is the address shown; the tab whose href it is (or is under) is
  // current.
  path: string
  // label names the group for screen readers ("Settings").
  label: string
  // listed tabs are pages in the side panel, too: while it shows them, the
  // group does not.
  listed?: boolean
  className?: string
}) {
  const listRef = React.useRef<HTMLDivElement>(null)

  // The current tab scrolls into view on a narrow screen.
  React.useEffect(() => {
    listRef.current?.querySelector<HTMLElement>('[aria-current="page"]')?.scrollIntoView?.({ block: "nearest", inline: "nearest" })
  }, [path])

  const onKeyDown = (e: React.KeyboardEvent) => {
    if (!pressed("tabs", e)) return
    const links = Array.from(listRef.current?.querySelectorAll<HTMLAnchorElement>("a") ?? [])
    const at = links.indexOf(document.activeElement as HTMLAnchorElement)
    if (at < 0 || links.length === 0) return
    const next =
      e.key === "ArrowRight" ? (at + 1) % links.length
      : e.key === "ArrowLeft" ? (at - 1 + links.length) % links.length
      : e.key === "Home" ? 0
      : e.key === "End" ? links.length - 1
      : -1
    if (next < 0) return
    e.preventDefault()
    links[next].focus()
  }

  return (
    <nav aria-label={label} className={cn("-mx-1 max-w-full overflow-x-auto px-1 py-1 [scrollbar-width:none] [&::-webkit-scrollbar]:hidden", listed && "[[data-nav-panel]_&]:hidden", className)}>
      <div
        ref={listRef}
        onKeyDown={onKeyDown}
        className="inline-flex h-8.5 w-fit min-w-max items-center rounded-lg border p-0.5 text-muted-foreground"
      >
        {tabs.map((t) => {
          // A tab's href may keep a filter (?profile=): its path decides.
          const href = t.href.split("?")[0]
          const active = t.end ? href === path : isActivePath(href, path)
          const Icon = t.icon
          return (
            <Link
              key={t.href}
              href={t.href}
              aria-current={active ? "page" : undefined}
              className={cn(
                "inline-flex h-full items-center justify-center gap-1.5 rounded-md px-3 text-sm font-medium whitespace-nowrap transition-colors outline-none focus-visible:ring-2 focus-visible:ring-ring [&_svg]:pointer-events-none [&_svg]:shrink-0 [&_svg:not([class*='size-'])]:size-4",
                "aria-[current=page]:bg-secondary aria-[current=page]:text-foreground",
                !active && "hover:text-foreground"
              )}
            >
              {Icon && <Icon aria-hidden="true" />}
              {t.label}
            </Link>
          )
        })}
      </div>
    </nav>
  )
}
