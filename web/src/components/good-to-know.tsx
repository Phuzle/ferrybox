// "Good to know" on Home: one tip at a time (lib/good-to-know), a card
// beside other cards or one line under a full page.

import * as React from "react"
import { LightbulbIcon } from "lucide-react"

import { Illustration } from "@/components/illustrations"
import { Button } from "@/components/ui/button"
import { tipAfter, tipToday, tipsFor, type Tip, type TipAt, type TipSources } from "@/lib/good-to-know"
import { Link } from "@/lib/router"
import { useTips } from "@/lib/tips"
import { cn } from "@/lib/utils"

const item = "ferrybox-tip"

function readAt(): TipAt | undefined {
  try {
    const v = JSON.parse(localStorage.getItem(item) ?? "null") as TipAt | null
    return v && typeof v.id === "string" && typeof v.day === "string" ? v : undefined
  } catch {
    return undefined
  }
}

// useTip is the tip to show now, and next to go on; none when Settings has
// the tips off.
export function useTip(s: TipSources, now: number): { tip: Tip; more: boolean; next: () => void } | undefined {
  const [on] = useTips()
  const [at, setAt] = React.useState(readAt)
  const list = tipsFor(s)
  const day = new Date(now).toDateString()
  const tip = tipToday(list, at, day)
  const id = tip?.id
  React.useEffect(() => {
    if (!on || !id) return
    try {
      localStorage.setItem(item, JSON.stringify({ id, day }))
    } catch {
      // storage off: it starts from the first next time
    }
  }, [on, id, day])
  if (!on || !tip) return undefined
  return { tip, more: list.length > 1, next: () => setAt({ id: tipAfter(list, tip.id)!.id, day }) }
}

export function GoodToKnow({ tip, more, next, sources, line, className }: NonNullable<ReturnType<typeof useTip>> & { sources: TipSources; line?: boolean; className?: string }) {
  const id = React.useId()
  return (
    <section aria-labelledby={id} className={cn("panel flex min-w-0 rounded-xl border p-4", line ? "flex-wrap items-center gap-x-4 gap-y-1 py-2.5" : "flex-col", className)}>
      <h2 id={id} className="flex shrink-0 items-center gap-2 text-xs font-medium text-muted-foreground">
        <LightbulbIcon className="size-3.5" strokeWidth={1.7} aria-hidden />
        Good to know
      </h2>
      <p aria-live="polite" className={cn("min-w-0", line ? "flex-1 basis-72" : "mt-2 text-pretty")}>
        {tip.text}
      </p>
      {/* Beside a long column the card is tall: a picture has the room. */}
      {!line && (
        <div className="min-h-0 flex-1 [container-type:size]">
          <div className="hidden h-full items-center justify-center py-2 [@container(min-height:5rem)]:flex">
            <Illustration name={tip.picture} className="h-full max-h-40 w-auto" />
          </div>
        </div>
      )}
      <div className={cn("flex items-center gap-1", line ? "ml-auto max-sm:-ml-2.5" : "-mb-1 pt-2")}>
        <Button variant="ghost" size="sm" className={cn("text-primary hover:text-primary", !line && "-ml-2.5")} asChild>
          <Link href={typeof tip.href === "string" ? tip.href : tip.href(sources)}>{tip.label}</Link>
        </Button>
        {more && (
          <Button variant="ghost" size="sm" className={cn("text-muted-foreground", !line && "-mr-2 ml-auto")} onClick={next}>
            Next tip
          </Button>
        )}
      </div>
    </section>
  )
}
