// The terminals: a dock below the page, beside the side panel, like an
// editor's. It is the last thing in the page's column and sticks to the
// window's bottom, so the page above it still scrolls to its end. On a phone
// it covers the page. lib/terminals has what it shows; a terminal's screen,
// with xterm.js, is loaded when the first one opens.

import * as React from "react"
import { ChevronDownIcon, LockIcon, Maximize2Icon, Minimize2Icon, MonitorOffIcon, PlusIcon, TerminalIcon, XIcon } from "lucide-react"

import { Cli } from "@/components/page"
import { AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent, AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle } from "@/components/ui/alert-dialog"
import { Button } from "@/components/ui/button"
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuLabel, DropdownMenuTrigger } from "@/components/ui/dropdown-menu"
import { Input } from "@/components/ui/input"
import { Spinner } from "@/components/ui/spinner"
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip"
import { useIsMobile } from "@/hooks/use-mobile"
import { errorMessage } from "@/lib/actions"
import type { HostsResponse } from "@/lib/api"
import { sentence } from "@/lib/format"
import { closeGuide, useGuide } from "@/lib/guides"
import { hostsKeys } from "@/lib/hosts"
import { visible } from "@/lib/overview"
import { usePath } from "@/lib/router"
import { passwordProblem } from "@/lib/server-setup"
import { keysText, pressed } from "@/lib/shortcuts"
import { dockHeight, isBoxKey, isDockKey, tabNames, type Terminal, terminals, useTerminals } from "@/lib/terminals"
import { useQuery } from "@/lib/use-query"
import { cn } from "@/lib/utils"

const buttonId = "terminal-button"
const shortcut = keysText("terminals")

// The header stays above a dock that fills the page.
const headerHeight = 56
const most = () => Math.max(dockHeight.least, window.innerHeight - headerHeight - 96)

// useDockCovers says what of the page the dock covers, and so must not take
// the focus: the page, or on a phone the header too.
export function useDockCovers(): "page" | "all" | undefined {
  const { shown, full } = useTerminals()
  const phone = useIsMobile()
  return !shown ? undefined : phone ? "all" : full ? "page" : undefined
}

// useToastPlace keeps the toasts off the terminal: above the dock, or under
// the header when it fills the page.
export function useToastPlace() {
  const { shown, height } = useTerminals()
  const covers = useDockCovers()
  if (covers) return { position: "top-right" as const, offset: { top: 64 }, mobileOffset: { top: 48 } }
  return shown ? { offset: { bottom: Math.min(height, most()) + 16 } } : undefined
}

// keepInDock is a menu's onCloseAutoFocus: the menu does not take the focus
// back from a terminal, or a password field, that it opened.
export function keepInDock(e: Event) {
  if (document.activeElement?.closest("[data-terminal-dock]")) e.preventDefault()
}

export function TerminalDock() {
  const s = useTerminals()
  const phone = useIsMobile()
  const dock = React.useRef<HTMLElement>(null)
  // Not in the page before it is wanted.
  const [used, setUsed] = React.useState(false)
  if (s.shown && !used) setUsed(true)
  const [reader, setReader] = React.useState(terminals.readerMode)
  const readerMode = React.useMemo(
    () => ({
      on: reader,
      set: (on: boolean) => {
        terminals.setReaderMode(on)
        setReader(on)
      },
    }),
    [reader]
  )

  React.useEffect(() => terminals.start(), [])
  React.useEffect(() => {
    const leave = () => terminals.keepSeen()
    window.addEventListener("pagehide", leave)
    return () => window.removeEventListener("pagehide", leave)
  }, [])

  // Before anything on the page sees the key. Not under a dialog.
  React.useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (!isDockKey(e)) return
      e.preventDefault()
      e.stopPropagation()
      if (e.repeat || document.querySelector("[data-slot$=dialog-content][data-state=open]")) return
      terminals.toggle()
    }
    window.addEventListener("keydown", onKey, { capture: true })
    return () => window.removeEventListener("keydown", onKey, { capture: true })
  }, [])

  // What had the focus gets it back when the dock goes.
  const opener = React.useRef<Element | null>(null)
  React.useEffect(() => {
    if (!s.shown) return
    const was = document.activeElement
    if (!was?.closest("[data-terminal-dock]")) opener.current = was
    const el = dock.current
    return () => {
      const at = document.activeElement
      // Hidden by now, what had the focus in the dock may have lost it.
      if (at && at !== document.body && !el?.contains(at)) return
      const from = opener.current
      window.setTimeout(() => {
        const to = from instanceof HTMLElement && from.isConnected && from !== document.body ? from : document.getElementById(buttonId)
        to?.focus({ preventScroll: true })
      }, 0)
    }
  }, [s.shown])

  // --dock-h is for what must end above the dock (index.css, the guide).
  React.useEffect(() => {
    const el = dock.current
    if (!s.shown || phone || !el) return
    const root = document.documentElement
    const o = new ResizeObserver(() => root.style.setProperty("--dock-h", `${el.offsetHeight}px`))
    o.observe(el)
    return () => {
      o.disconnect()
      root.style.removeProperty("--dock-h")
    }
  }, [s.shown, phone])

  // The page under it does not scroll on a phone.
  React.useEffect(() => {
    if (!s.shown || !phone) return
    const was = document.body.style.overflow
    document.body.style.overflow = "hidden"
    return () => {
      document.body.style.overflow = was
    }
  }, [s.shown, phone])

  // Where the guide lies over the page there is room for one of the two when
  // the dock fills it: the one that came last.
  const guide = !!useGuide()
  const hadGuide = React.useRef(false)
  React.useEffect(() => {
    const came = guide && !hadGuide.current
    hadGuide.current = guide
    const fills = s.shown && (phone || (s.full && !window.matchMedia("(min-width: 80rem)").matches))
    if (!guide || !fills) return
    if (!came) closeGuide()
    else if (phone) terminals.hide()
    else terminals.setFull(false)
  }, [guide, phone, s.shown, s.full])

  // Going to another page shows it: what covers it makes way.
  const path = usePath()
  const wasAt = React.useRef(path)
  React.useEffect(() => {
    if (wasAt.current === path) return
    wasAt.current = path
    if (phone) terminals.hide()
    else terminals.setFull(false)
  }, [path, phone])

  if (!used) return null
  return (
    <section
      ref={dock}
      data-terminal-dock
      aria-label="Terminals"
      className={cn(
        "sticky bottom-0 z-20 flex shrink-0 flex-col border-t bg-card max-md:fixed max-md:inset-0 max-md:z-40 max-md:border-t-0",
        !s.shown && "hidden"
      )}
      style={phone ? undefined : { height: s.full ? `calc(100svh - ${headerHeight}px)` : `min(${s.height}px, max(${dockHeight.least}px, calc(100svh - ${headerHeight + 96}px)))` }}
      // The app's own keys (D, Cmd+B) do nothing in here.
      onKeyDown={(e) => {
        if (!pressed("command", e) && !isBoxKey(e)) e.stopPropagation()
      }}
    >
      {!phone && !s.full && <Edge height={s.height} />}
      <ReaderContext value={readerMode}>
        <Bar />
        <Body />
      </ReaderContext>
    </section>
  )
}

// Edge is the dock's top edge: drag it, or move it with the arrow keys.
function Edge({ height }: { height: number }) {
  const drag = React.useRef<{ y: number; height: number }>(undefined)
  const fit = (h: number) => Math.round(Math.min(Math.max(h, dockHeight.least), most()))
  const now = fit(height)
  return (
    <div
      role="separator"
      aria-orientation="horizontal"
      aria-label="Height of the terminals"
      aria-valuenow={now}
      aria-valuemin={dockHeight.least}
      aria-valuemax={most()}
      tabIndex={0}
      className="absolute inset-x-0 -top-1 z-10 h-2 cursor-row-resize touch-none outline-none after:absolute after:inset-x-0 after:top-[3px] after:h-0.5 after:bg-ring after:opacity-0 after:transition-opacity hover:after:opacity-60 focus-visible:after:opacity-100 active:after:opacity-100"
      onPointerDown={(e) => {
        if (e.button !== 0) return
        e.preventDefault()
        e.currentTarget.setPointerCapture(e.pointerId)
        drag.current = { y: e.clientY, height: now }
      }}
      onPointerMove={(e) => drag.current && terminals.setHeight(fit(drag.current.height + drag.current.y - e.clientY), false)}
      onLostPointerCapture={() => {
        if (drag.current) terminals.setHeight(now)
        drag.current = undefined
      }}
      onDoubleClick={() => terminals.setHeight(dockHeight.usual)}
      onKeyDown={(e) => {
        const by = { ArrowUp: 24, ArrowDown: -24, PageUp: 120, PageDown: -120 }[e.key]
        if (by === undefined || !pressed("terminal.height", e)) return
        e.preventDefault()
        terminals.setHeight(fit(now + by))
      }}
    />
  )
}

// Bar is the tabs and the dock's buttons.
function Bar() {
  const s = useTerminals()
  const phone = useIsMobile()
  const names = tabNames(s.terminals)
  const tabs = React.useRef<HTMLDivElement>(null)
  const [closing, setClosing] = React.useState<Terminal>()

  const { current } = s
  React.useEffect(() => {
    const row = tabs.current
    if (!current || !row) return
    const see = () => document.getElementById(`terminal-tab-${current}`)?.scrollIntoView({ block: "nearest", inline: "nearest" })
    see()
    // Also when there is less room for them than before.
    const resized = new ResizeObserver(see)
    resized.observe(row)
    return () => resized.disconnect()
  }, [current])

  // One that runs is asked about: what runs there ends with it.
  const close = (t: Terminal) => (t.state === "running" ? setClosing(t) : void terminals.close(t.id))

  const onTabKey = (e: React.KeyboardEvent, i: number) => {
    const n = s.terminals.length
    const to = { ArrowRight: (i + 1) % n, ArrowLeft: (i - 1 + n) % n, Home: 0, End: n - 1 }[e.key]
    if (to !== undefined && pressed("terminal.tab", e)) {
      e.preventDefault()
      terminals.select(s.terminals[to].id, false)
      tabs.current?.querySelectorAll<HTMLElement>("[role=tab]")[to]?.focus()
    } else if (pressed("terminal.close", e)) {
      e.preventDefault()
      close(s.terminals[i])
    }
  }

  return (
    <div className="flex h-9 shrink-0 items-stretch border-b bg-sidebar">
      {s.terminals.length > 0 ? (
        <div ref={tabs} role="tablist" aria-label="Terminals" className="flex min-w-0 [scrollbar-width:none] overflow-x-auto overflow-y-hidden">
          {s.terminals.map((t, i) => {
            const on = t.id === s.current
            const name = names.get(t.id)!
            return (
              <div key={t.id} role="presentation" className={cn("group/tab relative flex shrink-0 items-center border-r", on ? "bg-card" : "text-muted-foreground hover:text-foreground")}>
                <button
                  type="button"
                  role="tab"
                  id={`terminal-tab-${t.id}`}
                  aria-selected={on}
                  aria-controls="terminal-panel"
                  aria-keyshortcuts="Delete"
                  tabIndex={on ? 0 : -1}
                  className="flex h-full max-w-52 min-w-0 items-center gap-2 pr-8 pl-3.5 outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset"
                  onClick={() => terminals.select(t.id)}
                  // The middle button closes, as in a browser.
                  onAuxClick={(e) => e.button === 1 && close(t)}
                  onKeyDown={(e) => onTabKey(e, i)}
                >
                  {t.state === "running" && <span className="size-1.5 shrink-0 rounded-full bg-ok" aria-hidden />}
                  <span className="truncate">{name}</span>
                  <span className="sr-only">{t.state === "running" ? ", running" : ", closed"}</span>
                </button>
                {/* For the mouse; the keyboard has Delete on the tab. */}
                <button
                  type="button"
                  aria-hidden
                  tabIndex={-1}
                  title={`Close ${name}`}
                  className={cn("absolute right-1.5 flex size-5 items-center justify-center rounded-sm text-muted-foreground hover:bg-accent hover:text-foreground", !on && "opacity-0 group-hover/tab:opacity-100 pointer-coarse:opacity-100")}
                  onClick={() => close(t)}
                >
                  <XIcon className="size-3.5" />
                </button>
                {on && <span className="absolute inset-x-0 -bottom-px h-px bg-card" aria-hidden />}
              </div>
            )
          })}
        </div>
      ) : (
        <span className="flex items-center gap-2 px-3.5 text-muted-foreground">
          <TerminalIcon className="size-4" aria-hidden />
          Terminals
        </span>
      )}
      <div className="flex shrink-0 items-center gap-1 px-1.5">
        {s.available && s.read && <NewTerminal />}
        {s.opening && (
          <span role="status" className="flex items-center gap-2 text-muted-foreground">
            <Spinner className="size-3.5" />
            <span className="max-sm:sr-only">Opening {s.opening}</span>
          </span>
        )}
      </div>
      <div className="ml-auto flex shrink-0 items-center gap-0.5 px-1.5">
        <ReaderSwitch />
        {!s.locked && (
          <BarButton label="Lock the terminals" onClick={() => void terminals.lock()}>
            <LockIcon />
          </BarButton>
        )}
        {!phone && (
          <BarButton label={s.full ? "Make smaller" : "Fill the page"} pressed={s.full} onClick={() => {
              terminals.setFull(!s.full)
              terminals.ask()
            }}>
            {s.full ? <Minimize2Icon /> : <Maximize2Icon />}
          </BarButton>
        )}
        <BarButton label="Hide the terminals" hint={shortcut} onClick={terminals.hide}>
          <ChevronDownIcon />
        </BarButton>
      </div>

      <AlertDialog open={!!closing} onOpenChange={(open) => !open && setClosing(undefined)}>
        <AlertDialogContent
          onCloseAutoFocus={(e) => {
            e.preventDefault()
            terminals.ask()
          }}
        >
          <AlertDialogHeader>
            <AlertDialogTitle>Close {closing && names.get(closing.id)}?</AlertDialogTitle>
            <AlertDialogDescription>This logs you out of {closing?.host}. What runs in this terminal stops.</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Keep it</AlertDialogCancel>
            <AlertDialogAction onClick={() => closing && void terminals.close(closing.id)}>Close</AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  )
}

function BarButton({ label, hint, pressed, onClick, children }: { label: string; hint?: string; pressed?: boolean; onClick: () => void; children: React.ReactNode }) {
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <Button variant="ghost" size="icon-sm" className="text-muted-foreground" aria-label={label} aria-pressed={pressed} onClick={onClick}>
          {children}
        </Button>
      </TooltipTrigger>
      <TooltipContent>
        {label}
        {hint && <span className="opacity-70"> {hint}</span>}
      </TooltipContent>
    </Tooltip>
  )
}

// ReaderSwitch turns xterm's screen reader mode on. It is there for who
// comes by with the keyboard, and shows only then.
const ReaderContext = React.createContext<{ on: boolean; set: (on: boolean) => void }>({ on: false, set: () => {} })

function ReaderSwitch() {
  const reader = React.useContext(ReaderContext)
  return (
    <Button variant="ghost" size="sm" aria-pressed={reader.on} className="sr-only focus-visible:not-sr-only focus-visible:h-7 focus-visible:px-2.5" onClick={() => reader.set(!reader.on)}>
      Screen reader mode
    </Button>
  )
}

function HostItems() {
  const hosts = useQuery<HostsResponse>(hostsKeys.list)
  const list = hosts.data ? visible(hosts.data) : []
  if (list.length === 0) return <p className="px-2 py-1.5 text-muted-foreground">{hosts.data ? "No hosts yet." : "Reading your hosts…"}</p>
  return [...list]
    .sort((a, b) => a.name.localeCompare(b.name))
    .map((h) => (
      <DropdownMenuItem key={h.name} onSelect={() => void terminals.openHere(h.name)}>
        <span className="truncate">{h.name}</span>
      </DropdownMenuItem>
    ))
}

// NewTerminal is the menu of hosts. In the bar it is a plus; with nothing
// open, the button in the middle.
function NewTerminal({ big }: { big?: boolean }) {
  return (
    <DropdownMenu>
      {big ? (
        <DropdownMenuTrigger asChild>
          <Button variant="outline">
            <PlusIcon data-icon="inline-start" />
            Open a terminal
          </Button>
        </DropdownMenuTrigger>
      ) : (
        <Tooltip>
          <TooltipTrigger asChild>
            <DropdownMenuTrigger asChild>
              <Button variant="ghost" size="icon-sm" className="text-muted-foreground" aria-label="Open another terminal">
                <PlusIcon />
              </Button>
            </DropdownMenuTrigger>
          </TooltipTrigger>
          <TooltipContent>Open another terminal</TooltipContent>
        </Tooltip>
      )}
      <DropdownMenuContent align="start" className="max-h-[min(20rem,var(--radix-dropdown-menu-content-available-height))] w-auto max-w-72 min-w-44" onCloseAutoFocus={keepInDock}>
        <DropdownMenuLabel>Open a terminal on</DropdownMenuLabel>
        <HostItems />
      </DropdownMenuContent>
    </DropdownMenu>
  )
}

type ScreenType = typeof import("@/components/terminal-screen").default

// useScreen loads xterm.js, once a terminal is to be shown.
function useScreen(wanted: boolean) {
  const [screen, setScreen] = React.useState<{ Screen?: ScreenType; failed?: boolean }>({})
  const { Screen, failed } = screen
  React.useEffect(() => {
    if (!wanted || Screen || failed) return
    let here = true
    import("@/components/terminal-screen").then(
      (m) => here && setScreen({ Screen: m.default }),
      () => here && setScreen({ failed: true })
    )
    return () => {
      here = false
    }
  }, [wanted, Screen, failed])
  return { Screen, failed }
}

function Body() {
  const s = useTerminals()
  const names = tabNames(s.terminals)
  const open = s.read && s.available && !s.locked
  const showing = s.shown && open ? s.current : undefined
  // A terminal has a screen from when it is first looked at.
  const [seen, setSeen] = React.useState<string[]>([])
  if (showing && !seen.includes(showing)) setSeen([...seen, showing])
  const { Screen, failed } = useScreen(!!showing)
  const { on: reader } = React.useContext(ReaderContext)

  return (
    <div
      id="terminal-panel"
      role={s.terminals.length > 0 ? "tabpanel" : undefined}
      aria-labelledby={s.current ? `terminal-tab-${s.current}` : undefined}
      className="relative flex min-h-0 flex-1 flex-col"
    >
      {s.terminals.map(
        (t) =>
          Screen && seen.includes(t.id) && <Screen key={t.id} terminal={t} name={names.get(t.id)!} shown={showing === t.id} locked={s.locked} focus={s.focus} reader={reader} />
      )}
      {!s.read ? (
        s.error ? (
          <Say title="The terminals could not be read" text={sentence(s.error)}>
            <Button variant="outline" onClick={terminals.show}>
              Try again
            </Button>
          </Say>
        ) : (
          <Spinner className="m-auto size-5 text-muted-foreground" />
        )
      ) : !s.available ? (
        <Say icon={<MonitorOffIcon />} title="No terminals here" text={s.reason} />
      ) : s.locked ? (
        <Unlock />
      ) : s.terminals.length === 0 ? (
        s.opening ? (
          <Spinner className="m-auto size-5 text-muted-foreground" />
        ) : (
          <Say title="No terminal is open" text="It logs in to one of your hosts, here in the page.">
            <NewTerminal big />
          </Say>
        )
      ) : failed ? (
        <Say title="The terminal could not be loaded" text="Reload the page to try again. Your terminals keep running." />
      ) : (
        !Screen && <Spinner className="m-auto size-5 text-muted-foreground" />
      )}
    </div>
  )
}

function Say({ icon, title, text, children }: { icon?: React.ReactNode; title: string; text: string; children?: React.ReactNode }) {
  return (
    <div className="flex min-h-0 flex-1 overflow-y-auto">
      <div className="m-auto flex max-w-md flex-col items-center gap-1 px-6 py-4 text-center [&>svg]:mb-1 [&>svg]:size-5 [&>svg]:text-muted-foreground">
        {icon}
        <p className="font-medium">{title}</p>
        <p className="text-balance wrap-anywhere text-muted-foreground">{text}</p>
        {children && <div className="mt-3">{children}</div>}
      </div>
    </div>
  )
}

// Unlock is the one password field. The password is here while it is typed;
// sending it empties the field.
function Unlock() {
  const { focus, shown, want } = useTerminals()
  const [password, setPassword] = React.useState("")
  const [busy, setBusy] = React.useState(false)
  const [wrong, setWrong] = React.useState<{ text: string; command?: string }>()
  const field = React.useRef<HTMLInputElement>(null)
  React.useEffect(() => {
    if (!shown) return
    const t = window.setTimeout(() => terminals.takeFocus() && field.current?.focus({ preventScroll: true }), 0)
    return () => window.clearTimeout(t)
  }, [focus, shown])
  // Hidden half typed: it does not wait there.
  if (!shown && password) setPassword("")

  const send = async () => {
    if (busy || !password) return // an empty one counts as a wrong try
    setPassword("")
    setBusy(true)
    try {
      await terminals.unlock(password)
      setWrong(undefined)
    } catch (e) {
      setWrong(passwordProblem(e) ?? { text: errorMessage(e) })
      field.current?.focus()
    }
    setBusy(false)
  }

  return (
    <div className="flex min-h-0 flex-1 overflow-y-auto">
      <form
        className="m-auto flex w-full max-w-sm flex-col gap-2 px-5 py-3"
        onSubmit={(e) => {
          e.preventDefault()
          void send()
        }}
      >
        <label htmlFor="terminal-password" className="flex items-center gap-2 font-medium">
          <LockIcon className="size-4 text-muted-foreground" aria-hidden />
          Dashboard password
        </label>
        <div className="flex gap-2">
          <Input
            ref={field}
            id="terminal-password"
            type="password"
            autoComplete="current-password"
            readOnly={busy}
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            aria-invalid={wrong ? true : undefined}
            aria-describedby="terminal-password-why"
          />
          <Button type="submit" disabled={busy || !password}>
            {busy && <Spinner data-icon="inline-start" />}
            Unlock
          </Button>
        </div>
        {wrong ? (
          <p id="terminal-password-why" role="alert" className="text-destructive">
            {wrong.text}
            {wrong.command && (
              <>
                {" "}
                <Cli args={wrong.command} />, then type it here.
              </>
            )}
          </p>
        ) : (
          <p id="terminal-password-why" className="text-muted-foreground">
            Type your dashboard password to open {want ?? "terminals"}. {want ? "Terminals" : "They"} lock 15 minutes after the last key.
          </p>
        )}
      </form>
    </div>
  )
}

// TerminalButton is the header's, always there: how to open a first terminal
// from any page, and how to get back to those there are.
export function TerminalButton() {
  const { shown, terminals: list } = useTerminals()
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <Button id={buttonId} variant="ghost" size="icon" aria-label={list.length === 0 ? "Terminals" : list.length === 1 ? "1 terminal" : `${list.length} terminals`} aria-expanded={shown} onClick={terminals.toggle}>
          <TerminalIcon />
        </Button>
      </TooltipTrigger>
      <TooltipContent>
        {shown ? "Hide the terminals" : list.length === 0 ? "Open a terminal" : "Show the terminals"} <span className="opacity-70">{shortcut}</span>
      </TooltipContent>
    </Tooltip>
  )
}
