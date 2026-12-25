// What the Docker mockup's pages share.

import * as React from "react"
import { WrenchIcon } from "lucide-react"

import { Reading } from "@/components/page"
import { State } from "@/components/state"
import { Button } from "@/components/ui/button"
import { GB, MB, type Container } from "@/docker/data"
import { demos, live, setDocker, showDemo, useDocker, type DockerState } from "@/docker/store"
import type { Tone } from "@/lib/tone"
import { cn } from "@/lib/utils"

export function size(bytes: number): string {
  if (bytes >= GB) return `${(bytes / GB).toFixed(1).replace(/\.0$/, "")} GB`
  if (bytes >= MB) return `${Math.round(bytes / MB)} MB`
  return bytes === 0 ? "0" : `${Math.max(1, Math.round(bytes / 1024))} KB`
}
export const percent = (part: number, whole: number) => (whole ? Math.round((part / whole) * 100) : 0)

const words: Record<Container["state"], [Tone, string]> = {
  running: ["ok", "Running"],
  stopped: ["idle", "Stopped"],
  restarting: ["bad", "Restarting"],
  unhealthy: ["warn", "Unhealthy"],
}
export const containerTone = (c: Container): Tone => words[c.state][0]
// ContainerState: while Docker does not answer, nobody knows, so it says so.
export function ContainerState({ c }: { c: Container }) {
  const s = useDocker()
  if (!live(s) && s.demo !== "stopped") return <State tone="idle">Not known</State>
  return <State tone={words[c.state][0]}>{words[c.state][1]}</State>
}

// Meter is how full something is: the figure stands beside it in words.
export function Meter({ value, label, tone = "ok", className }: { value: number; label: string; tone?: Tone; className?: string }) {
  const fill: Record<Tone, string> = { ok: "bg-ok", warn: "bg-warn", bad: "bg-bad", idle: "bg-idle" }
  return (
    <div role="meter" aria-label={label} aria-valuenow={Math.round(value)} aria-valuemin={0} aria-valuemax={100} className={cn("h-1.5 w-full overflow-hidden rounded-full bg-secondary", className)}>
      <div className={cn("h-full rounded-full", fill[tone])} style={{ width: `${Math.min(100, Math.max(1, value))}%` }} />
    </div>
  )
}
export const fullTone = (p: number): Tone => (p >= 90 ? "bad" : p >= 75 ? "warn" : "ok")

const troubles: Partial<Record<DockerState["demo"], { tone: Tone; title: string; body: string; action: string }>> = {
  unreachable: { tone: "bad", title: "Docker can't be reached", body: "Its containers are still running. Only the connection from this Mac to Docker broke, 2 minutes ago. What you see here is from before that.", action: "Repair" },
  fault: { tone: "bad", title: "Docker has stopped working", body: "Its virtual machine runs, but Docker inside it does not answer. Nobody can tell which containers still run.", action: "Look at the repair" },
  stopped: { tone: "idle", title: "Docker is turned off", body: "Turn it on to use your containers.", action: "Turn on" },
}

// Trouble is the one line at the top of every Docker page while Docker does
// not answer. Everything about a single container waits until it does.
export function Trouble() {
  const s = useDocker()
  const t = troubles[s.demo]
  if (!t) return null
  return (
    <div role="alert" className={cn("flex flex-wrap items-center gap-x-4 gap-y-3 border-l-3 px-4 py-3", t.tone === "bad" ? "border-bad bg-bad-soft" : "border-idle bg-secondary")}>
      <div className="min-w-0 flex-1 basis-64">
        <div className="font-medium">{t.title}</div>
        <div className="text-muted-foreground">{t.body}</div>
      </div>
      <Button onClick={() => (s.demo === "stopped" ? showDemo("calm") : setDocker({ repairOpen: true }))}>
        {s.demo !== "stopped" && <WrenchIcon data-icon="inline-start" />}
        {t.action}
      </Button>
    </div>
  )
}

// DockerPage: the trouble line first, then the page, or what it shows while
// it is still being read.
export function DockerPage({ header, what, children }: { header: React.ReactNode; what: string; children: React.ReactNode }) {
  const s = useDocker()
  return (
    <>
      {header}
      <Trouble />
      {s.demo === "loading" ? <Reading what={what} /> : children}
    </>
  )
}

// DemoStates picks which state the mockup shows. Not part of the design.
export function DemoStates() {
  const s = useDocker()
  return (
    <div className="mt-auto flex flex-wrap items-center gap-2 border-t border-dashed pt-4 text-xs text-muted-foreground">
      <span>Mockup: show it as</span>
      {demos.map((d) => (
        <button key={d.id} type="button" aria-pressed={s.demo === d.id} onClick={() => showDemo(d.id)} className={cn("h-7 rounded-full border px-2.5 outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring", s.demo === d.id && "border-primary text-foreground")}>
          {d.name}
        </button>
      ))}
    </div>
  )
}
