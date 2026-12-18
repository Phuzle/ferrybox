import type { HealthState } from "@/lib/api"
import { cn } from "@/lib/utils"

const dot: Record<HealthState, string> = {
  up: "bg-status-up",
  slow: "bg-status-slow",
  down: "bg-status-down",
  unknown: "bg-status-unknown",
}

export const healthLabel: Record<HealthState, string> = {
  up: "Up",
  slow: "Slow",
  down: "Down",
  unknown: "Not checked",
}

export function HealthDot({ state, className }: { state: HealthState; className?: string }) {
  return <span aria-hidden="true" className={cn("inline-block size-2 shrink-0 rounded-full", dot[state], className)} />
}
