import * as React from "react"

import { Spinner } from "@/components/ui/spinner"
import type { HealthState } from "@/lib/api"
import type { Tone } from "@/lib/tone"
import { cn } from "@/lib/utils"

const light: Record<Tone, string> = { ok: "bg-ok", warn: "bg-warn", bad: "bg-bad", idle: "bg-idle" }
export const toneInk: Record<Tone, string> = {
  ok: "text-ok-text",
  warn: "text-warn-text",
  bad: "text-bad-text",
  idle: "text-muted-foreground",
}
const soft: Record<Tone, string> = {
  ok: "bg-ok-soft text-ok-text",
  warn: "bg-warn-soft text-warn-text",
  bad: "bg-bad-soft text-bad-text",
  idle: "bg-secondary text-muted-foreground",
}

export function Light({ tone, className }: { tone: Tone; className?: string }) {
  return <span aria-hidden="true" className={cn("inline-block size-1.75 shrink-0 rounded-full", light[tone], className)} />
}

// State is how a thing is: a light and a word, never a colour alone
// (convention 12). Only trouble colours the word. spin is for what runs now.
export function State({ tone, spin, className, children }: { tone: Tone; spin?: boolean; className?: string; children: React.ReactNode }) {
  return (
    <span data-slot="state" className={cn("inline-flex items-center gap-2 whitespace-nowrap", tone !== "ok" && toneInk[tone], className)}>
      {spin ? <Spinner className="size-3" /> : <Light tone={tone} />}
      {children}
    </span>
  )
}

// Why is the reason of a state, under a row's name: a tooltip is out of reach
// on a phone and with the keyboard. All of it is on the row's page.
export const Why = ({ text }: { text?: string }) => (text ? <span className="mt-0.5 line-clamp-4 max-w-96 sm:line-clamp-2 text-xs font-normal whitespace-normal wrap-anywhere text-muted-foreground">{text}</span> : null)

// Pill is a state that has to stand out: on the Overview.
export function Pill({ tone, className, children }: { tone: Tone; className?: string; children: React.ReactNode }) {
  return (
    <span className={cn("inline-flex h-5.5 items-center gap-1.5 rounded-full px-2 align-middle text-xs font-medium whitespace-nowrap", soft[tone], className)}>
      <Light tone={tone} className="size-1.5" />
      {children}
    </span>
  )
}

export const healthTone: Record<HealthState, Tone> = { up: "ok", slow: "warn", down: "bad", unknown: "idle" }

export const healthLabel: Record<HealthState, string> = {
  up: "Healthy",
  slow: "Slow",
  down: "Down",
  unknown: "Not checked",
}
