import * as React from "react"
import type { LucideIcon } from "lucide-react"

import { isActivePath } from "@/lib/nav"
import { Link } from "@/lib/router"
import { cn } from "@/lib/utils"

export type NavTab = {
  label: string
  href: string
  icon?: LucideIcon
}

// NavTabs is a page's tab group made of links (Settings' General,
// Notifications...): each tab is its own address, so a middle click or
// "open in new tab" works and Back goes to the tab before. It looks like
// shadcn's Tabs; the current tab has aria-current="page". Tab moves
// between the links as usual, and the arrow keys, Home and End move along
// the group. On a narrow screen the group scrolls sideways.
export function NavTabs({
  tabs,
  path,
  label,
  className,
}: {
  tabs: NavTab[]
  // path is the address shown; the tab whose href it is (or is under) is
  // current.
  path: string
  // label names the group for screen readers ("Settings").
  label: string
  className?: string
}) {
  const listRef = React.useRef<HTMLDivElement>(null)

  // The current tab scrolls into view on a narrow screen.
  React.useEffect(() => {
    listRef.current?.querySelector<HTMLElement>('[aria-current="page"]')?.scrollIntoView?.({ block: "nearest", inline: "nearest" })
  }, [path])

  const onKeyDown = (e: React.KeyboardEvent) => {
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
    <nav aria-label={label} className={cn("-mx-1 max-w-full overflow-x-auto px-1 py-1 [scrollbar-width:none] [&::-webkit-scrollbar]:hidden", className)}>
      <div
        ref={listRef}
        onKeyDown={onKeyDown}
        className="inline-flex h-9 w-fit min-w-max items-center justify-center rounded-lg bg-muted p-[3px] text-muted-foreground"
      >
        {tabs.map((t) => {
          // A tab's href may keep a filter (?profile=): its path decides.
          const active = isActivePath(t.href.split("?")[0], path)
          const Icon = t.icon
          return (
            <Link
              key={t.href}
              href={t.href}
              aria-current={active ? "page" : undefined}
              className={cn(
                "inline-flex h-[calc(100%-1px)] flex-1 items-center justify-center gap-1.5 rounded-md border border-transparent px-3 py-1 text-sm font-medium whitespace-nowrap text-foreground transition-[color,box-shadow] outline-none focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50 dark:text-muted-foreground [&_svg]:pointer-events-none [&_svg]:shrink-0 [&_svg:not([class*='size-'])]:size-4",
                "aria-[current=page]:bg-background aria-[current=page]:shadow-sm dark:aria-[current=page]:border-input dark:aria-[current=page]:bg-input/30 dark:aria-[current=page]:text-foreground",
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
