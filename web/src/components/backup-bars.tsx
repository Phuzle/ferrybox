import * as React from "react"

import { pressed } from "@/lib/shortcuts"
import type { Tone } from "@/lib/tone"
import { cn } from "@/lib/utils"

export type BackupBar = { id: string; tone: Tone; value: number; title: string }

const fill: Record<Tone, string> = { ok: "bg-ok", warn: "bg-warn", bad: "bg-bad", idle: "bg-idle" }

// BackupBars picks one of a job's backups, oldest first: a bar's height is
// its size, a damaged one is full height and red. A radio group: the arrow
// keys move, Home and End go to the ends.
export function BackupBars({ bars, picked, onPick, label }: { bars: BackupBar[]; picked?: string; onPick: (id: string) => void; label: string }) {
  const ref = React.useRef<HTMLDivElement>(null)
  const high = Math.max(1, ...bars.map((b) => b.value))
  const at = Math.max(0, bars.findIndex((b) => b.id === picked))
  const move = (i: number) => {
    const next = bars[Math.min(bars.length - 1, Math.max(0, i))]
    if (!next) return
    onPick(next.id)
    ref.current?.querySelectorAll<HTMLElement>("[role=radio]")[bars.indexOf(next)]?.focus()
  }
  return (
    <div
      ref={ref}
      role="radiogroup"
      aria-label={label}
      className="flex h-20 items-stretch gap-px"
      onKeyDown={(e) => {
        const to = { ArrowLeft: at - 1, ArrowDown: at - 1, ArrowRight: at + 1, ArrowUp: at + 1, Home: 0, End: bars.length - 1 }[e.key]
        if (to === undefined || !pressed("backups", e)) return
        e.preventDefault()
        move(to)
      }}
    >
      {bars.map((b, i) => (
        <button
          key={b.id}
          type="button"
          role="radio"
          aria-checked={b.id === picked}
          aria-label={b.title}
          title={b.title}
          tabIndex={i === at ? 0 : -1}
          onClick={() => onPick(b.id)}
          className={cn(
            "relative flex max-w-5 min-w-0 flex-1 cursor-pointer items-end rounded-xs px-px pb-1.5 outline-none hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring",
            b.id === picked && "bg-accent"
          )}
        >
          <span className={cn("w-full rounded-xs", fill[b.tone])} style={{ height: b.tone === "bad" ? "100%" : `max(3px, ${(100 * b.value) / high}%)` }} />
          {b.id === picked && <span className="absolute inset-x-0 bottom-0 h-1 bg-foreground" />}
        </button>
      ))}
    </div>
  )
}
