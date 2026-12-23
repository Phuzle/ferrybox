import { healthTone, Light } from "@/components/state"
import type { HealthState } from "@/lib/api"

export { healthLabel } from "@/components/state"

export function HealthDot({ state, className }: { state: HealthState; className?: string }) {
  return <Light tone={healthTone[state]} className={className} />
}
