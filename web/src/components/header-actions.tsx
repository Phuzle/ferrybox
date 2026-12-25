import * as React from "react"
import { SearchIcon } from "lucide-react"

import { Button } from "@/components/ui/button"
import { Kbd, KbdGroup } from "@/components/ui/kbd"
import { Spinner } from "@/components/ui/spinner"
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip"
import { useInFlight } from "@/lib/use-query"

export const isMac = typeof navigator !== "undefined" && /Mac|iPhone|iPad/.test(navigator.platform || navigator.userAgent)

// InFlight is the header's spinner (convention 3): shown while a fetch or
// an action runs, after a short delay so quick polls do not blink.
export function InFlight({ delayMs = 250 }: { delayMs?: number }) {
  const busy = useInFlight() > 0
  const [shown, setShown] = React.useState(false)
  React.useEffect(() => {
    if (!busy) {
      const id = window.setTimeout(() => setShown(false), 0)
      return () => window.clearTimeout(id)
    }
    const id = window.setTimeout(() => setShown(true), delayMs)
    return () => window.clearTimeout(id)
  }, [busy, delayMs])
  return (
    // The slot keeps its width, so the buttons beside it do not move.
    <span className="flex size-8 items-center justify-center">
      {shown && <Spinner className="text-muted-foreground" />}
    </span>
  )
}

// CommandHint opens the command box and says its shortcut (convention 6).
export function CommandHint({ onOpen }: { onOpen: () => void }) {
  return (
    <>
      <Button
        variant="outline"
        className="hidden w-56 justify-start text-muted-foreground md:flex lg:w-64"
        onClick={onOpen}
        aria-label="Search and run commands"
      >
        <SearchIcon data-icon="inline-start" />
        <span className="flex-1 text-left">Search…</span>
        <KbdGroup>
          <Kbd>{isMac ? "⌘" : "Ctrl"}</Kbd>
          <Kbd>K</Kbd>
        </KbdGroup>
      </Button>
      <Tooltip>
        <TooltipTrigger asChild>
          <Button variant="ghost" size="icon" className="md:hidden" aria-label="Search and run commands" onClick={onOpen}>
            <SearchIcon />
          </Button>
        </TooltipTrigger>
        <TooltipContent>Search and run commands</TooltipContent>
      </Tooltip>
    </>
  )
}
