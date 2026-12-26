// The keyboard shortcuts on screen: the list, in a dialog and in Settings,
// and what listens for the ones that are one plain key. lib/shortcuts.ts has
// the table of all of them.

import * as React from "react"
import { SearchIcon } from "lucide-react"

import { useTheme } from "@/components/theme-provider"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Input } from "@/components/ui/input"
import { Kbd, KbdGroup } from "@/components/ui/kbd"
import { runAction } from "@/lib/actions"
import { commandBoxHeld } from "@/lib/commands"
import { queryCache } from "@/lib/query"
import { dockerLink } from "@/lib/docker-place"
import { Link, navigate, plainClick } from "@/lib/router"
import {
  caps,
  closeShortcuts,
  findShortcuts,
  goKey,
  GoTo,
  goWait,
  inWords,
  isSingle,
  mayFire,
  openShortcuts,
  pageSearch,
  pressed,
  shown,
  useShortcutsList,
  useSingleKeys,
  whereIs,
  type Press,
  type Shortcut,
} from "@/lib/shortcuts"
import { cn } from "@/lib/utils"

function Caps({ press }: { press: Press }) {
  return (
    <KbdGroup>
      {caps(press).map((k) => (
        <Kbd key={k} className="border px-1.5">
          {k}
        </Kbd>
      ))}
    </KbdGroup>
  )
}

// Keys are a shortcut's keys, and the same in words for a screen reader.
function Keys({ shortcut }: { shortcut: Shortcut }) {
  return (
    <>
      <span className="sr-only">{inWords(shortcut)}</span>
      <span aria-hidden className="flex items-center gap-1.5">
        {shortcut.to && (
          <>
            <Caps press={goKey} />
            <span className="text-xs text-muted-foreground">then</span>
          </>
        )}
        {shown(shortcut).map((p) => (
          <Caps key={p.key} press={p} />
        ))}
      </span>
    </>
  )
}

// ShortcutList is every shortcut in its group, or those that query finds.
export function ShortcutList({ query, className }: { query?: string; className?: string }) {
  const [singleKeys] = useSingleKeys()
  const found = findShortcuts(query)
  if (found.length === 0) return <p className="py-6 text-center text-muted-foreground">Nothing matches “{query}”.</p>
  return (
    <div className={className}>
      {found.map(({ group, items }) => (
        <section key={group} aria-label={group} className="mb-7 break-inside-avoid">
          <h2 className="section-title mb-2">{group}</h2>
          <dl>
            {items.map((s) => {
              const off = !singleKeys && isSingle(s)
              return (
                <div key={s.id} className="flex min-h-10 items-center justify-between gap-4 border-t py-1.5">
                  <dt className="min-w-0">
                    {s.does}
                    {s.where && <span className="block text-xs text-muted-foreground">{s.where}</span>}
                  </dt>
                  <dd className="flex shrink-0 items-center gap-2.5">
                    {off && <span className="text-xs text-muted-foreground">Off</span>}
                    <span className={cn(off && "opacity-50")}>
                      <Keys shortcut={s} />
                    </span>
                  </dd>
                </div>
              )
            })}
          </dl>
        </section>
      ))}
    </div>
  )
}

function ShortcutsDialog() {
  const open = useShortcutsList()
  // Kept while the dialog fades out, when open is gone already.
  const from = React.useRef<Element | null>(null)
  return (
    <Dialog open={!!open} onOpenChange={(o) => !o && closeShortcuts()}>
      <DialogContent
        className="flex max-h-[min(44rem,calc(100svh-2rem))] flex-col sm:max-w-lg"
        onOpenAutoFocus={() => (from.current = open?.from ?? null)}
        onCloseAutoFocus={(e) => {
          e.preventDefault()
          const back = from.current
          if (!back || back === document.body) return
          const to = back.isConnected ? back : document.querySelector("[data-slot=sidebar-trigger]")
          if (to instanceof HTMLElement) to.focus({ preventScroll: true })
        }}
      >
        <DialogBody />
      </DialogContent>
    </Dialog>
  )
}

function DialogBody() {
  const [query, setQuery] = React.useState("")
  return (
    <>
      <DialogHeader>
        <DialogTitle>Keyboard shortcuts</DialogTitle>
        <DialogDescription className="sr-only">Type to find one.</DialogDescription>
      </DialogHeader>
      <div className="relative">
        <SearchIcon aria-hidden className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" />
        <Input value={query} onChange={(e) => setQuery(e.target.value)} placeholder="Search" aria-label="Search the shortcuts" className="pl-8" />
      </div>
      {/* It scrolls with the keyboard, too. */}
      <div tabIndex={0} role="region" aria-label="Shortcuts" className="-mx-4 min-h-0 flex-1 overflow-y-auto px-4 outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset">
        <ShortcutList query={query} />
      </div>
      <Button variant="link" className="h-auto self-start p-0 text-muted-foreground" asChild>
        <Link href="/settings/shortcuts" onClick={(e) => plainClick(e) && closeShortcuts()}>
          Shortcut settings
        </Link>
      </Button>
    </>
  )
}

// readAgain is R: the page's Check again if it has one (AWS has to be asked),
// else everything on screen is read from the daemon again.
function readAgain() {
  const button = document.querySelector<HTMLButtonElement>("[data-page] [data-check-again]")
  if (button && !button.disabled) return button.click()
  void runAction(() => Promise.all(queryCache.activeKeys().map((k) => queryCache.fetch(k, { force: true }))), {
    success: "This page is up to date",
    error: "Could not read all of this page again",
  })
}

type Said = { is: "wait" } | { is: "went"; does: string }

// Shortcuts listens for the plain keys of a signed-in dashboard, and shows
// the list. onSearch opens the command box.
export function Shortcuts({ onSearch }: { onSearch: () => void }) {
  const { setTheme } = useTheme()
  const [singleKeys] = useSingleKeys()
  const [said, setSaid] = React.useState<Said>()

  const act = (e: KeyboardEvent, goTo: GoTo) => {
    const may = mayFire(e, whereIs(e.target, document), singleKeys)
    const step = goTo.press(e, performance.now(), may)
    if (step.is === "wait") setSaid({ is: "wait" })
    else if (step.is === "drop" || (step.is === "other" && may)) setSaid(undefined)
    if (step.is === "drop") {
      // Escape ends the wait, and closes nothing.
      if (e.key === "Escape") e.preventDefault()
      return
    }
    if (step.is === "go") {
      e.preventDefault()
      // What is shown once would be lost with the page.
      if (commandBoxHeld()) return setSaid(undefined)
      setSaid({ is: "went", does: step.does })
      return navigate(dockerLink(step.to))
    }
    if (step.is === "wait" || !may) return
    if (pressed("help", e)) openShortcuts(document.activeElement)
    else if (pressed("theme", e)) setTheme(document.documentElement.classList.contains("dark") ? "light" : "dark")
    else if (pressed("refresh", e)) readAgain()
    else if (pressed("search", e)) {
      const field = pageSearch(document)
      field?.focus()
      field?.select()
      if (!field) onSearch()
    } else return
    e.preventDefault()
  }

  const latest = React.useRef(act)
  React.useEffect(() => {
    latest.current = act
  })
  React.useEffect(() => {
    const goTo = new GoTo()
    const onKey = (e: KeyboardEvent) => latest.current(e, goTo)
    window.addEventListener("keydown", onKey)
    return () => window.removeEventListener("keydown", onKey)
  }, [])

  React.useEffect(() => {
    if (!said) return
    const id = window.setTimeout(() => setSaid(undefined), goWait)
    return () => window.clearTimeout(id)
  }, [said])

  return (
    <>
      <ShortcutsDialog />
      <div role="status" className="pointer-events-none fixed inset-x-0 bottom-[calc(var(--dock-h,0px)+1.5rem)] z-40 flex justify-center">
        {said?.is === "went" && <span className="sr-only">{said.does}</span>}
        {said?.is === "wait" && (
          <span className="flex items-center gap-2 rounded-full border bg-popover px-3.5 py-1.5 text-popover-foreground shadow-md motion-safe:animate-in motion-safe:duration-100 motion-safe:fade-in">
            <Caps press={goKey} />
            <span>
              then a page&apos;s letter<span className="text-muted-foreground"> · ? shows them</span>
            </span>
          </span>
        )}
      </div>
    </>
  )
}
