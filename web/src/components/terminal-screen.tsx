// One terminal's screen: xterm.js, its input and its output. This file and
// xterm.js are a chunk of their own, loaded when the first terminal opens
// (components/terminal-dock).
//
// The output is a stranger's. It goes into xterm.write and nowhere else: a
// title it sets is not listened to, nothing here reads or writes the
// clipboard for it (no OSC 52), and a link opens only on Cmd-click.

import "@xterm/xterm/css/xterm.css"

import * as React from "react"
import { FitAddon } from "@xterm/addon-fit"
import { Terminal as Xterm, type ILink, type ILinkProvider, type ITheme } from "@xterm/xterm"
import { RotateCcwIcon } from "lucide-react"
import { toast } from "sonner"

import { isMac } from "@/components/header-actions"
import { AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent, AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle } from "@/components/ui/alert-dialog"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { errorMessage } from "@/lib/actions"
import { ApiError } from "@/lib/api"
import {
  endedText,
  inputHeld,
  InputQueue,
  isAnswer,
  isBoxKey,
  isDockKey,
  linksIn,
  OutputStream,
  pasteOf,
  type Link,
  type Terminal,
  terminals,
  terminalsApi,
  webLink,
} from "@/lib/terminals"
import { visibleText } from "@/lib/untrusted"
import { cn } from "@/lib/utils"

const colours = ["black", "red", "green", "yellow", "blue", "magenta", "cyan", "white"] as const

// themeNow is the page's theme in xterm's words: the tokens of index.css.
function themeNow(): ITheme {
  const css = getComputedStyle(document.documentElement)
  const token = (name: string) => css.getPropertyValue(`--${name}`).trim()
  const theme: Record<string, string> = {
    background: token("card"),
    foreground: token("foreground"),
    cursor: token("foreground"),
    cursorAccent: token("card"),
    selectionBackground: token("term-selection"),
    scrollbarSliderBackground: `${token("muted-foreground")}40`,
    scrollbarSliderHoverBackground: `${token("muted-foreground")}70`,
    scrollbarSliderActiveBackground: `${token("muted-foreground")}90`,
  }
  for (const c of colours) {
    theme[c] = token(`term-${c}`)
    theme[`bright${c[0].toUpperCase()}${c.slice(1)}`] = token(`term-bright-${c}`)
  }
  return theme
}

const opens = (e: MouseEvent) => (isMac ? e.metaKey : e.ctrlKey)

function openLink(e: MouseEvent, uri: string) {
  const url = webLink(uri)
  if (url && opens(e)) window.open(url, "_blank", "noopener,noreferrer")
}

// addresses finds the web addresses in the output, also over wrapped lines.
function addresses(term: Xterm, onHover: (uri?: string) => void): ILinkProvider {
  return {
    provideLinks(y, found) {
      const buffer = term.buffer.active
      let top = y - 1
      while (top > 0 && y - top < 20 && buffer.getLine(top)?.isWrapped) top--
      let text = ""
      const cells: { x: number; y: number }[] = []
      for (let row = top; row === top || (row - top < 40 && buffer.getLine(row)?.isWrapped); row++) {
        const line = buffer.getLine(row)
        if (!line) break
        for (let x = 0; x < line.length; x++) {
          const cell = line.getCell(x)
          if (!cell || cell.getWidth() === 0) continue
          const chars = cell.getChars() || " "
          for (let i = 0; i < chars.length; i++) cells.push({ x: x + 1, y: row + 1 })
          text += chars
        }
      }
      const links = linksIn(text).map(
        (l): ILink => ({
          text: l.text,
          range: { start: cells[l.start], end: cells[l.start + l.text.length - 1] },
          activate: openLink,
          hover: (_, uri) => onHover(uri),
          leave: () => onHover(),
        })
      )
      found(links.filter((l) => l.range.start.y <= y && l.range.end.y >= y))
    },
  }
}

type Parts = { term: Xterm; fit: () => void; stream: OutputStream; input: InputQueue; sendSize: () => void; setReader: (on: boolean) => void }

const clamp = (n: number) => Math.min(Math.max(n, 1), 1000)

// sizer tells the daemon the terminal's size once it has stopped changing,
// one request at a time, so that the last one wins.
function sizer(id: string, term: Xterm) {
  let timer: number | undefined
  let sending = false
  let again = false
  const send = async () => {
    if (sending) {
      again = true
      return
    }
    sending = true
    // Another refusal needs no word: one that has ended shows that it has.
    await terminalsApi.resize(id, { cols: clamp(term.cols), rows: clamp(term.rows) }).catch((e: unknown) => {
      if (e instanceof ApiError && e.status === 423) terminals.locked()
    })
    sending = false
    if (again) {
      again = false
      void send()
    }
  }
  return {
    soon: () => {
      window.clearTimeout(timer)
      // One that has ended has no size to change.
      if (terminals.get().terminals.find((t) => t.id === id)?.state !== "running") return
      timer = window.setTimeout(() => void send(), 100)
    },
    end: () => window.clearTimeout(timer),
  }
}

export default function TerminalScreen({
  terminal,
  name,
  shown,
  locked,
  focus,
  reader,
}: {
  terminal: Terminal
  name: string
  // shown: it is on screen, and unlocked.
  shown: boolean
  locked: boolean
  // focus changes when the user asks for this terminal.
  focus: number
  reader: boolean
}) {
  const { id, host } = terminal
  const ended = terminal.state === "ended"
  const box = React.useRef<HTMLDivElement>(null)
  const parts = React.useRef<Parts>(undefined)
  const [link, setLink] = React.useState<Link>("connecting")
  const [empty, setEmpty] = React.useState(true)
  const [over, setOver] = React.useState<string>()
  const [paste, setPaste] = React.useState<{ text: string; lines: number }>()

  React.useEffect(() => {
    const el = box.current!
    const term = new Xterm({
      fontFamily: getComputedStyle(el).fontFamily,
      fontSize: 13,
      lineHeight: 1.1,
      scrollback: 5_000,
      theme: themeNow(),
      // The 256 colours are made for a black ground: those that do not read
      // on this one are moved until they do.
      minimumContrastRatio: 4.5,
      // xterm would say on the console what it could not read.
      logLevel: "off",
      linkHandler: { activate: openLink, hover: (_, uri) => setOver(uri), leave: () => setOver(undefined) },
    })
    const fitter = new FitAddon()
    term.loadAddon(fitter)
    term.open(el)
    const links = term.registerLinkProvider(addresses(term, setOver))
    const size = sizer(id, term)

    const input = new InputQueue((bytes) => terminalsApi.input(id, bytes), {
      stopped: (e) => {
        if (e instanceof ApiError && e.status === 423) terminals.locked()
        else void terminals.refresh()
      },
      held: (e) => {
        const t = inputHeld(host, e)
        toast.warning(t.title, { id: `terminal-input-${id}`, description: t.description })
      },
      refused: (e) => toast.error(`${host} did not get what you typed`, { id: `terminal-input-${id}`, description: errorMessage(e) }),
    })
    // What an earlier page showed is drawn again without answering it.
    let again = 0
    term.onData((data) => {
      if (again > 0 && isAnswer(data)) return
      input.push(data)
    })
    term.onBinary((data) => input.push(Uint8Array.from(data, (c) => c.charCodeAt(0))))

    const stream = new OutputStream({
      id,
      screen: {
        write: (bytes, seen, done) => {
          if (seen) term.write("", () => void again++)
          term.write(bytes, () => {
            if (seen) again--
            done()
          })
        },
        // Cancel what was half read, then a full reset.
        clear: () => term.write("\x18\x1bc"),
      },
      connect: (from, signal) => terminalsApi.stream(id, from, signal),
      seenBefore: terminals.seenBefore(id),
      onEnd: (code) => {
        // Nothing listens any more: no cursor, and the mouse selects text.
        term.write("\x1b[?25l\x1b[?1000l\x1b[?1002l\x1b[?1003l")
        term.options.disableStdin = true
        setEmpty(false)
        terminals.ended(id, code)
      },
      onLocked: terminals.locked,
      onRefused: () => void terminals.refresh(),
      onLink: setLink,
      onSeen: (n) => {
        setEmpty(false)
        terminals.saw(id, n)
      },
    })

    const fit = () => {
      if (el.clientWidth === 0 || el.clientHeight === 0) return
      fitter.fit()
      terminals.size = { cols: clamp(term.cols), rows: clamp(term.rows) }
    }
    term.onResize(size.soon)
    let frame = 0
    const resized = new ResizeObserver(() => {
      cancelAnimationFrame(frame)
      frame = requestAnimationFrame(fit)
    })
    resized.observe(el)
    const themed = new MutationObserver(() => (term.options.theme = themeNow()))
    themed.observe(document.documentElement, { attributes: true, attributeFilter: ["class"] })

    // Every key is the terminal's, but the two that are the app's. Once it
    // has ended, Tab leaves it.
    const isApps = (e: KeyboardEvent) => isDockKey(e) || isBoxKey(e)
    term.attachCustomKeyEventHandler((e) => !isApps(e) && !(e.key === "Tab" && stream.over))
    const onKey = (e: KeyboardEvent) => {
      if (!isApps(e)) e.stopPropagation()
    }
    const onPaste = (e: ClipboardEvent) => {
      e.preventDefault()
      e.stopPropagation()
      if (stream.over) return
      const p = pasteOf(e.clipboardData?.getData("text/plain") ?? "", term.modes.bracketedPasteMode)
      if (p.ask) setPaste({ text: p.text, lines: p.lines })
      else if (p.text) term.paste(p.text)
    }
    // The page under the terminal stays where it is.
    const onWheel = (e: WheelEvent) => e.preventDefault()
    el.addEventListener("keydown", onKey)
    el.addEventListener("paste", onPaste, { capture: true })
    el.addEventListener("wheel", onWheel, { passive: false })

    parts.current = { term, fit, stream, input, sendSize: size.soon, setReader: (on) => (term.options.screenReaderMode = on) }
    return () => {
      parts.current = undefined
      stream.stop()
      input.stop()
      size.end()
      cancelAnimationFrame(frame)
      resized.disconnect()
      themed.disconnect()
      el.removeEventListener("keydown", onKey)
      el.removeEventListener("paste", onPaste, { capture: true })
      el.removeEventListener("wheel", onWheel)
      links.dispose()
      term.dispose()
    }
  }, [id, host])

  React.useEffect(() => {
    parts.current?.term.textarea?.setAttribute("aria-label", `Terminal on ${name}. Control and backquote leaves it.`)
  }, [name])

  React.useEffect(() => {
    parts.current?.setReader(reader)
  }, [reader, id])

  // Only the terminal on screen has a stream.
  React.useEffect(() => {
    const p = parts.current
    if (!p || !shown) return
    p.fit()
    p.stream.start()
    p.sendSize()
    return () => p.stream.stop()
  }, [shown, id])

  // A lock drops the keys that wait. Those of a terminal in the background
  // still go out.
  React.useEffect(() => {
    if (locked) parts.current?.input.stop()
    else parts.current?.input.resume()
  }, [locked, id])

  // Locked while one types: the focus goes on to the password's field. Before
  // the browser takes it from what is hidden now.
  React.useLayoutEffect(() => {
    if (locked && box.current?.contains(document.activeElement)) terminals.ask()
  }, [locked])

  // After what a menu or a dialog that closes does with the focus.
  React.useEffect(() => {
    if (!shown) return
    const t = window.setTimeout(() => terminals.takeFocus() && parts.current?.term.focus(), 0)
    return () => window.clearTimeout(t)
  }, [shown, focus])

  const url = over && webLink(over)
  return (
    <div className={cn("relative flex min-h-0 flex-1 flex-col", !shown && "hidden")}>
      <div ref={box} className="terminal-screen min-h-0 flex-1 overflow-hidden font-mono" />
      {empty && !ended && (
        <p role="status" className="pointer-events-none absolute top-2.5 left-7 flex items-center gap-2 text-muted-foreground">
          <Spinner className="size-3.5" />
          Connecting to {host}…
        </p>
      )}
      {link === "away" && !ended && (
        <p role="status" className="absolute top-2 right-4 flex items-center gap-2 rounded-md border bg-popover px-2.5 py-1 text-xs text-muted-foreground">
          <Spinner className="size-3" />
          The ferrybox daemon is not answering. Trying again.
        </p>
      )}
      {url && (
        <p className="pointer-events-none absolute bottom-0 left-0 max-w-full truncate rounded-tr-md border-t border-r bg-popover px-2.5 py-1 text-xs text-muted-foreground" aria-hidden>
          {isMac ? "Cmd" : "Ctrl"}-click opens <span className="text-foreground">{visibleText(url)}</span>
        </p>
      )}
      {ended && (
        <div className="flex min-h-11 shrink-0 flex-wrap items-center justify-between gap-x-4 gap-y-1 border-t px-3.5 py-1.5">
          <p role="status" className="text-muted-foreground">
            {endedText(terminal.exit_code)}
          </p>
          <Button variant="outline" size="sm" onClick={() => void terminals.again(id)}>
            <RotateCcwIcon data-icon="inline-start" />
            Connect again
          </Button>
        </div>
      )}

      <AlertDialog open={!!paste && shown} onOpenChange={(open) => !open && setPaste(undefined)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>
              Paste {paste?.lines} lines into {name}?
            </AlertDialogTitle>
            <AlertDialogDescription>A shell runs each line as soon as it arrives.</AlertDialogDescription>
          </AlertDialogHeader>
          <pre tabIndex={0} aria-label="What you paste" className="max-h-48 min-w-0 overflow-auto rounded-lg bg-muted p-3 font-mono text-xs leading-relaxed outline-none focus-visible:ring-2 focus-visible:ring-ring">
            {paste?.text.trimEnd().slice(0, 20_000).split("\n").map((l) => visibleText(l)).join("\n")}
          </pre>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction onClick={() => paste && parts.current?.term.paste(paste.text)}>Paste</AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  )
}
