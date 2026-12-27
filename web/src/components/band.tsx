import type { Tone } from "@/lib/tone"
import { cn } from "@/lib/utils"

const look: Record<Tone, string> = { bad: "border-bad bg-bad-soft", warn: "border-warn bg-warn-soft", ok: "border-ok bg-ok-soft", idle: "border-idle bg-secondary" }

// Band is the one line above a page when something keeps it from being true,
// with what helps.
export function Band({ tone, title, children, action, role = "alert" }: { tone: Tone; title: string; children?: React.ReactNode; action?: React.ReactNode; role?: "alert" | "status" }) {
  return (
    <div role={role} className={cn("flex flex-wrap items-center gap-x-4 gap-y-3 border-l-3 px-4 py-3", look[tone])}>
      <div className="min-w-0 flex-1 basis-64">
        <div className="font-medium wrap-anywhere">{title}</div>
        <div className="max-w-3xl text-pretty wrap-anywhere text-muted-foreground">{children}</div>
      </div>
      {action && <div className="flex flex-wrap items-center gap-2">{action}</div>}
    </div>
  )
}

// Panel is a card for what stands on its own: a chart, a channel.
export function Panel({ label, className, children }: { label: string; className?: string; children: React.ReactNode }) {
  return (
    <section aria-label={label} className={cn("panel flex min-w-0 flex-col rounded-xl border p-4", className)}>
      {children}
    </section>
  )
}
