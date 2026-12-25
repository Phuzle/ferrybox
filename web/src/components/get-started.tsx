// "Get started" on Home: the steps from lib/get-started, with a picture. The
// next step stands out, what is done folds into one line.

import * as React from "react"
import { BookOpenIcon, CheckIcon, ChevronRightIcon } from "lucide-react"
import { toast } from "sonner"

import { Illustration } from "@/components/illustrations"
import { Button } from "@/components/ui/button"
import { hideSteps, keepSteps, keptSteps, learnt, nextStep, onKeptSteps, showsSteps, type Step } from "@/lib/get-started"
import { openGuide } from "@/lib/guides"
import { Link } from "@/lib/router"
import { cn } from "@/lib/utils"

export const useKeptSteps = () => React.useSyncExternalStore(onKeptSteps, keptSteps)

// useShowsSteps: whether the panel shows for these steps. It also keeps what
// they prove now.
export function useShowsSteps(steps: Step[], whole: boolean): boolean {
  const kept = useKeptSteps()
  React.useEffect(() => keepSteps(learnt(kept, steps, whole)))
  return showsSteps(kept, steps)
}

function hide() {
  const before = keptSteps()
  hideSteps()
  toast.success("Get started is hidden", { description: "Search has it as “Show Get started”.", action: { label: "Undo", onClick: () => keepSteps(before) } })
}

const Done = () => (
  <span className="grid size-5 shrink-0 place-items-center rounded-full bg-ok-soft text-ok-text">
    <CheckIcon className="size-3" strokeWidth={2.5} aria-hidden />
  </span>
)

export function GetStarted({ steps }: { steps: Step[] }) {
  const id = React.useId()
  const done = steps.filter((s) => s.done)
  const open = steps.filter((s) => !s.done)
  const next = nextStep(steps)
  const needed = open.filter((s) => !s.optional).length
  const [unfolded, setUnfolded] = React.useState(false)
  const showDone = unfolded || !open.length
  return (
    <section aria-labelledby={id} className="panel grid min-w-0 overflow-hidden rounded-xl border lg:grid-cols-[16rem_minmax(0,1fr)] xl:grid-cols-[21rem_minmax(0,1fr)]">
      <div className="flex min-w-0 items-center gap-4 border-b bg-secondary/30 p-4 lg:flex-col lg:items-stretch lg:gap-0 lg:border-r lg:border-b-0 lg:p-5">
        <div className="min-w-0 flex-1 lg:flex-none">
          <div className="flex items-center justify-between gap-2">
            <h2 id={id} className="text-base font-medium tracking-tight">
              Get started
            </h2>
            <Button variant="ghost" size="sm" className="-my-1 -mr-2 text-muted-foreground" onClick={hide} aria-label="Hide Get started">
              Hide
            </Button>
          </div>
          <p className="mt-1 text-muted-foreground">{!open.length ? "Every step is done." : done.length === 0 ? "A few steps, and ferrybox looks after your servers." : needed === 0 ? "Only optional steps are left." : `${done.length} of ${steps.length} done. ferrybox sees by itself when a step is done.`}</p>
        </div>
        <div className="flex shrink-0 justify-center lg:my-auto lg:pt-4">
          <Illustration name="welcome" className={cn("w-28 sm:w-36", open.length > 2 || showDone ? "lg:w-full lg:max-w-66" : "lg:w-32")} />
        </div>
      </div>
      <div className="flex min-w-0 flex-col divide-y">
        {done.length > 0 && (
          <div>
            <button
              type="button"
              aria-expanded={showDone}
              onClick={() => setUnfolded((v) => !v)}
              className="group flex min-h-12 w-full items-center gap-3 px-4 py-2 text-left outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset lg:px-5"
            >
              <Done />
              <span className="shrink-0">{done.length} done</span>
              {!showDone && <span className="min-w-0 truncate text-muted-foreground">{done.map((s) => s.name).join(", ")}</span>}
              <ChevronRightIcon className={cn("ml-auto size-4 shrink-0 text-muted-foreground transition-transform group-hover:text-foreground", showDone && "rotate-90")} aria-hidden />
            </button>
            {showDone && (
              <ul className="flex flex-col gap-1 px-4 pb-3 lg:px-5">
                {done.map((s) => (
                  <li key={s.id} className="flex h-7 items-center gap-3 pl-8 text-muted-foreground">
                    <span className="min-w-0 truncate">{s.name}</span>
                    <Guide step={s} className="ml-auto" />
                  </li>
                ))}
              </ul>
            )}
          </div>
        )}
        {open.length > 0 && (
          <ol className="flex min-w-0 flex-1 flex-col divide-y">
            {open.map((s) => (
              <StepRow key={s.id} step={s} n={steps.indexOf(s) + 1} next={s === next} />
            ))}
          </ol>
        )}
      </div>
    </section>
  )
}

function StepRow({ step: s, n, next }: { step: Step; n: number; next: boolean }) {
  return (
    <li aria-current={next ? "step" : undefined} className={cn("flex flex-1 items-center gap-x-3 px-4 lg:px-5", next ? "bg-secondary/40 py-4" : "py-2.5", "max-sm:flex-wrap")}>
      <div className="flex min-w-0 flex-1 gap-3 max-sm:basis-full">
        <span aria-hidden className={cn("grid size-5 shrink-0 place-items-center rounded-full border text-[0.6875rem] leading-none tabular-nums", next ? "border-foreground bg-foreground text-background" : "border-input text-muted-foreground")}>
          {n}
        </span>
        <div className="min-w-0">
          <div className="flex items-baseline gap-2">
            <span className={cn("font-medium", next && "text-[0.9375rem]")}>{s.name}</span>
            {s.optional && <span className="text-xs text-muted-foreground">Optional</span>}
          </div>
          <p className="text-muted-foreground">{s.why}</p>
        </div>
      </div>
      <div className="flex shrink-0 items-center gap-1 max-sm:w-full max-sm:pt-2 max-sm:pl-8">
        <Guide step={s} words={next} className="max-sm:order-2" />
        {s.href ? (
          <Button variant={next ? "default" : "outline"} size={next ? "default" : "sm"} className="sm:min-w-24" asChild>
            <Link href={s.href}>{s.label}</Link>
          </Button>
        ) : (
          <span className="text-center text-xs text-muted-foreground sm:min-w-24">{s.wait}</span>
        )}
      </div>
    </li>
  )
}

// Guide opens the step's guide beside the page; words only at the next step,
// so that the list stays quiet.
const Guide = ({ step, words, className }: { step: Step; words?: boolean; className?: string }) => (
  <Button variant="ghost" size={words ? "sm" : "icon-sm"} className={cn("text-muted-foreground", className)} onClick={() => openGuide(step.guide.slug, step.guide.anchor)} aria-label={`Guide: ${step.name}`} title={words ? undefined : "Guide"}>
    <BookOpenIcon data-icon={words ? "inline-start" : undefined} />
    {words && "Guide"}
  </Button>
)
