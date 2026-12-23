// What the proposed pages share, on top of the mockup's own parts.

import * as React from "react"
import { cn } from "cn"
import { CopyIcon } from "lucide-react"
import { toast } from "sonner"

import { Button } from "@/components/ui/button"
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group"
import { useParts } from "@/mockup/parts"
import { useRoute } from "@/mockup/route"

/** Pad is free content in a Section: Places draws a card around it, Timetable does not. */
export function Pad({ className, children }: { className?: string; children: React.ReactNode }) {
  const { id } = useParts()
  return <div className={cn("flex flex-col gap-4 py-4", id === "b" && "px-4", className)}>{children}</div>
}

/** Choice picks one of a few: arrow keys move, and one is always picked. */
export function Choice<T extends string>({ label, value, options, onPick }: { label: string; value: T; options: readonly { id: T; name: string }[]; onPick: (id: T) => void }) {
  return (
    <ToggleGroup type="single" variant="outline" spacing={1} aria-label={label} value={value} onValueChange={(v) => v && onPick(v as T)} className="max-w-full flex-wrap">
      {options.map((o) => (
        <ToggleGroupItem key={o.id} value={o.id} className="data-[state=on]:border-foreground">
          {o.name}
        </ToggleGroupItem>
      ))}
    </ToggleGroup>
  )
}

export function Command({ children, label }: { children: string; label: string }) {
  const copy = () => navigator.clipboard.writeText(children).then(() => toast.success("Copied"), () => toast.error("Could not copy. Select the text instead."))
  return (
    <div className="flex items-center gap-2 rounded-md border border-border bg-muted py-1 pr-1 pl-3">
      <code className="min-w-0 flex-1 py-1 font-mono text-sm break-words">{children}</code>
      <Button variant="ghost" size="icon" aria-label={`Copy ${label}`} onClick={() => void copy()}>
        <CopyIcon />
      </Button>
    </div>
  )
}

/** Example data for "Nothing yet", so that a new user's screen can be seen too. */
export const useNothing = () => useRoute().params.get("fixture") === "empty"

/** useArrive moves the focus to what replaced the part someone just used, and starts it at the top. */
export function useArrive<T extends HTMLElement>(when: unknown) {
  const ref = React.useRef<T>(null)
  const first = React.useRef(true)
  React.useEffect(() => {
    if (first.current) first.current = false
    else {
      ref.current?.focus({ preventScroll: true })
      window.scrollTo(0, 0)
    }
  }, [when])
  return ref
}
