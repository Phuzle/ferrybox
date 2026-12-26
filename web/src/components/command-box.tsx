import * as React from "react"
import { CornerDownLeftIcon, SearchIcon } from "lucide-react"

import { Dialog, DialogContent, DialogDescription, DialogTitle } from "@/components/ui/dialog"
import { Kbd } from "@/components/ui/kbd"
import { providedCommands, rankCommands, type CommandItem } from "@/lib/commands"
import { allPages, pageFor, pageKeywords } from "@/lib/nav"
import { queryCache } from "@/lib/query"
import { dockerLink } from "@/lib/docker-place"
import { navigate, plainClick } from "@/lib/router"
import { pressed } from "@/lib/shortcuts"
import { isBoxKey } from "@/lib/terminals"
import { useCacheVersion } from "@/lib/use-query"
import { cn } from "@/lib/utils"

// The pages, first in the box with an empty query. A page's tab is named
// with its parent: "Settings: Notifications".
const pageItems = (): CommandItem[] => allPages.map((p) => {
  const parent = p.parent ? pageFor(p.parent) : undefined
  const keywords = pageKeywords(p)
  return {
    id: `page:${p.path}`,
    group: "Pages",
    label: parent ? `${parent.title}: ${p.title}` : p.title,
    hint: p.section && p.section !== p.title ? p.section : undefined,
    keywords: keywords.length ? keywords : undefined,
    icon: p.icon,
    href: dockerLink(p.path),
  }
})

// useCommandShortcut opens the box on Cmd-K (Ctrl-K off a Mac), from
// anywhere, inputs included.
export function useCommandShortcut(toggle: () => void) {
  const ref = React.useRef(toggle)
  React.useEffect(() => {
    ref.current = toggle
  })
  React.useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      // isBoxKey: out of a terminal, where Ctrl-K is the shell's.
      if (pressed("command", e) || isBoxKey(e)) {
        e.preventDefault()
        ref.current()
      }
    }
    window.addEventListener("keydown", onKey)
    return () => window.removeEventListener("keydown", onKey)
  }, [])
}

// CommandBox is the global command box (convention 6): go to a page, jump
// to any object the cache knows by name (providers in lib/commands), run
// an action. Built on Dialog + an input (no cmdk).
export function CommandBox({
  open,
  onOpenChange,
  actions,
}: {
  open: boolean
  onOpenChange: (open: boolean) => void
  actions: CommandItem[]
}) {
  const focusTaken = React.useRef(false)
  // from is what had the focus: it gets it back.
  const from = React.useRef<Element | null>(null)
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        showCloseButton={false}
        className="top-[12vh] translate-y-0 gap-0 overflow-hidden p-0 sm:max-w-lg"
        aria-describedby="command-box-help"
        onCloseAutoFocus={(e) => {
          e.preventDefault()
          if (!focusTaken.current && from.current instanceof HTMLElement) from.current.focus({ preventScroll: true })
          focusTaken.current = false
          from.current = null
        }}
      >
        <DialogTitle className="sr-only">Search and run commands</DialogTitle>
        <DialogDescription id="command-box-help" className="sr-only">
          Type to filter pages, objects and actions; arrow keys move, Enter opens, Escape closes.
        </DialogDescription>
        {open && (
          <CommandList
            actions={actions}
            from={from}
            onDone={(item) => {
              focusTaken.current = !!item.takesFocus
              onOpenChange(false)
            }}
          />
        )}
      </DialogContent>
    </Dialog>
  )
}

function CommandList({ actions, from, onDone }: { actions: CommandItem[]; from: React.RefObject<Element | null>; onDone: (item: CommandItem) => void }) {
  const [query, setQuery] = React.useState("")
  const [active, setActive] = React.useState(0)
  const version = useCacheVersion()
  const listRef = React.useRef<HTMLDivElement>(null)

  const groups = React.useMemo(
    () => rankCommands([...pageItems(), ...actions, ...providedCommands(queryCache)], query),
    // version: the cache changed, so the providers' items may have, and the
    // commands the pages are found by.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [actions, query, version]
  )
  const flat = React.useMemo(() => groups.flatMap((g) => g.items), [groups])
  const current = Math.min(active, Math.max(0, flat.length - 1))

  React.useEffect(() => {
    listRef.current?.querySelector(`[data-index="${current}"]`)?.scrollIntoView({ block: "nearest" })
  }, [current])

  const run = (item: CommandItem) => {
    onDone(item)
    if (item.href) navigate(item.href)
    else item.run?.(from.current)
  }

  const onKeyDown = (e: React.KeyboardEvent) => {
    const n = flat.length
    if (!pressed("command.move", e) && !pressed("command.open", e)) return
    if (e.key === "ArrowDown" || e.key === "n") {
      e.preventDefault()
      if (n) setActive((current + 1) % n)
    } else if (e.key === "ArrowUp" || e.key === "p") {
      e.preventDefault()
      if (n) setActive((current - 1 + n) % n)
    } else if (e.key === "Home") {
      e.preventDefault()
      setActive(0)
    } else if (e.key === "End") {
      e.preventDefault()
      setActive(Math.max(0, n - 1))
    } else {
      e.preventDefault()
      const item = flat[current]
      if (item) run(item)
    }
  }

  const optionId = (i: number) => `command-option-${i}`
  const indexOf = new Map(flat.map((item, i) => [item.id, i]))
  return (
    <>
      <div className="flex items-center gap-2 border-b px-3">
        <SearchIcon className="size-4 shrink-0 text-muted-foreground" />
        <input
          autoFocus
          role="combobox"
          aria-expanded="true"
          aria-controls="command-list"
          aria-activedescendant={flat.length ? optionId(current) : undefined}
          aria-label="Search pages, objects and actions"
          placeholder="Search pages, databases, actions…"
          className="h-11 w-full bg-transparent text-sm outline-none placeholder:text-muted-foreground"
          value={query}
          onChange={(e) => {
            setQuery(e.target.value)
            setActive(0)
          }}
          onFocus={(e) => (from.current ??= e.relatedTarget)}
          onKeyDown={onKeyDown}
        />
      </div>
      <div ref={listRef} id="command-list" role="listbox" aria-label="Results" className="max-h-[min(24rem,60vh)] overflow-y-auto p-1">
        {flat.length === 0 && <p className="px-3 py-6 text-center text-sm text-muted-foreground">Nothing matches “{query}”.</p>}
        {groups.map((g) => (
          <div key={g.group} role="group" aria-labelledby={`command-group-${g.group}`} className="pb-1">
            <div id={`command-group-${g.group}`} className="px-2 py-1.5 text-xs font-medium text-muted-foreground">
              {g.group}
            </div>
            {g.items.map((item) => {
              const i = indexOf.get(item.id) ?? -1
              const Icon = item.icon
              const selected = i === current
              const body = (
                <>
                  {Icon ? <Icon className="size-4 shrink-0 text-muted-foreground" /> : <span className="size-4 shrink-0" />}
                  <span className="truncate">{item.label}</span>
                  {item.hint && <span className="ml-auto truncate pl-2 text-xs text-muted-foreground">{item.hint}</span>}
                  {selected && <CornerDownLeftIcon className={cn("size-3.5 shrink-0 text-muted-foreground", !item.hint && "ml-auto")} />}
                </>
              )
              const common = {
                id: optionId(i),
                role: "option",
                "aria-selected": selected,
                "data-index": i,
                onMouseMove: () => current !== i && setActive(i),
                className: cn(
                  "flex w-full cursor-pointer items-center gap-2 rounded-md px-2 py-1.5 text-left text-sm outline-none",
                  selected && "bg-accent text-accent-foreground"
                ),
              } as const
              // A page or object is a real link: middle-click opens a tab.
              return item.href ? (
                <a
                  key={item.id}
                  href={item.href}
                  tabIndex={-1}
                  {...common}
                  onClick={(e) => {
                    if (!plainClick(e)) return
                    e.preventDefault()
                    run(item)
                  }}
                >
                  {body}
                </a>
              ) : (
                <button key={item.id} type="button" tabIndex={-1} {...common} onClick={() => run(item)}>
                  {body}
                </button>
              )
            })}
          </div>
        ))}
      </div>
      <div className="flex items-center gap-3 border-t bg-muted/50 px-3 py-2 text-xs text-muted-foreground">
        <span className="flex items-center gap-1">
          <Kbd>↑</Kbd>
          <Kbd>↓</Kbd> move
        </span>
        <span className="flex items-center gap-1">
          <Kbd>↵</Kbd> open
        </span>
        <span className="flex items-center gap-1">
          <Kbd>esc</Kbd> close
        </span>
      </div>
    </>
  )
}
