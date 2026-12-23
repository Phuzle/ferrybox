// The way from this Mac to a place: what direction B is drawn with. A stop
// is a machine, a sign-in or a port; the line between two says how that part
// of the way is. A broken line is broken, so it is seen without its colour.

import { cn } from "cn"
import { XIcon, type LucideIcon } from "lucide-react"

import { toneText } from "../bits"
import { Go } from "../route"
import type { Tone } from "../world"

export type Stop = { icon: LucideIcon; name: React.ReactNode; note?: React.ReactNode; to?: string; /** The part of the way that leads here. */ leg?: { tone: Tone; label?: string } }

export const legText: Record<Tone, string> = { ok: "works", warn: "slow or ending", bad: "broken", idle: "not in use" }

/** Line is one part of a way; it lies down, or stands on a phone. */
export function Line({ tone, upright, className }: { tone: Tone; upright?: boolean; className?: string }) {
  const colour = { ok: "border-ok", warn: "border-warn", bad: "border-bad", idle: "border-muted-foreground" }[tone]
  const side = upright ? "border-l-[3px]" : "border-t-[3px]"
  if (tone !== "bad") return <span aria-hidden className={cn("block", side, colour, tone === "idle" && "border-dashed opacity-70", className)} />
  return (
    <span aria-hidden className={cn("flex items-center justify-center gap-0.5", upright ? "flex-col" : "", className)}>
      <span className={cn("flex-1", side, colour)} />
      <XIcon className={cn("size-3.5 shrink-0", toneText.bad)} strokeWidth={3} />
      <span className={cn("flex-1", side, colour)} />
    </span>
  )
}

export function RouteLine({ stops, label, small }: { stops: Stop[]; label: string; small?: boolean }) {
  return (
    <ol aria-label={label} className="flex min-w-0 flex-col sm:flex-row sm:items-center">
      {stops.map((s, i) => (
        <li key={i} className={cn("flex min-w-0 flex-col sm:flex-row sm:items-center", i > 0 && "sm:flex-1")}>
          {s.leg && (
            <span className={cn("flex min-w-0 items-center gap-3 sm:min-w-8 sm:flex-1 sm:flex-col sm:gap-0.5 sm:px-2", small ? "h-5 pl-[12.5px] sm:h-auto sm:pl-2" : "h-9 pl-[18.5px] sm:h-auto sm:pl-2")}>
              {s.leg.label && <span className="order-2 max-w-full truncate text-xs text-muted-foreground sm:order-none">{s.leg.label}</span>}
              <Line tone={s.leg.tone} upright className="h-full sm:hidden" />
              <Line tone={s.leg.tone} className="hidden w-full sm:flex" />
              {s.leg.label && <span className="hidden h-4 sm:block" aria-hidden />}
              <span className="sr-only">{legText[s.leg.tone]}</span>
            </span>
          )}
          <span className={cn("flex min-w-0 items-center gap-2.5", stops.length > 1 && (small ? (i === 0 ? "sm:w-42" : "sm:w-36") : i > 0 && "sm:min-w-36"), "sm:shrink-0")}>
            <span className={cn("grid shrink-0 place-items-center rounded-full border-2 border-foreground bg-card", small ? "size-7" : "size-10")}>
              <s.icon className={small ? "size-3.5" : "size-5"} aria-hidden />
            </span>
            <span className="min-w-0">
              {s.to ? (
                <Go to={s.to} className="block truncate font-medium underline-offset-4 outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring">
                  {s.name}
                </Go>
              ) : (
                <span className="block truncate font-medium">{s.name}</span>
              )}
              {s.note && <span className="block truncate text-sm text-muted-foreground tabular-nums">{s.note}</span>}
            </span>
          </span>
        </li>
      ))}
    </ol>
  )
}
