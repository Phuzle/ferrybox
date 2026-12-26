import { CheckIcon, CircleIcon, XIcon } from "lucide-react"

import { Spinner } from "@/components/ui/spinner"
import type { JobStep } from "@/lib/monitor"
import { visibleText } from "@/lib/untrusted"
import { cn } from "@/lib/utils"

const words: Record<JobStep["state"], string> = { done: "Done", running: "Running", waiting: "Waiting", failed: "Failed" }

// Steps is something that takes a while, step by step.
export function Steps({ list }: { list: JobStep[] }) {
  return (
    <ol aria-live="polite" className="flex flex-col gap-3 py-2">
      {list.map((s) => (
        <li key={s.id} className={cn("flex items-start gap-3", s.state === "waiting" && "text-muted-foreground")}>
          <span className="flex size-4 h-lh shrink-0 items-center justify-center">
            {s.state === "done" ? <CheckIcon className="size-4 text-ok-text" aria-hidden /> : s.state === "running" ? <Spinner className="size-3.5" /> : s.state === "failed" ? <XIcon className="size-4 text-bad-text" aria-hidden /> : <CircleIcon className="size-2 text-muted-foreground" aria-hidden />}
          </span>
          <span className="min-w-0 wrap-anywhere">
            {visibleText(s.text)}
            <span className="sr-only">: {words[s.state] ?? ""}</span>
          </span>
        </li>
      ))}
    </ol>
  )
}
