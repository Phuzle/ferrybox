// What the Docker pages share.

import * as React from "react"
import { WrenchIcon, XIcon } from "lucide-react"

import { useNow } from "@/components/aws-bits"
import { EmptyPage } from "@/components/learn"
import { Failed, Reading } from "@/components/page"
import { State } from "@/components/state"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { stateTone, statesKnown, stateWord, troubleOf, type DockerView } from "@/lib/docker"
import type { Container } from "@/lib/docker-api"
import { putAway, repairConnection, useRepair } from "@/lib/docker-repair"
import { thisComputer } from "@/lib/platform"
import type { Tone } from "@/lib/tone"
import type { Docker } from "@/lib/use-docker"
import { cn } from "@/lib/utils"

export const quietLink = "rounded-xs text-foreground underline decoration-muted-foreground/40 underline-offset-4 outline-none hover:decoration-current focus-visible:ring-2 focus-visible:ring-ring"

// ContainerState: while Docker does not answer, nobody knows, so it says so.
export function ContainerState({ v, c }: { v: DockerView; c: Container }) {
  if (!statesKnown(v)) return <State tone="idle">Not known</State>
  return <State tone={stateTone[c.state]}>{stateWord[c.state]}</State>
}

// Meter is how full something is: the figure stands beside it in words.
export function Meter({ value, label, tone = "ok" }: { value: number; label: string; tone?: Tone }) {
  const fill: Record<Tone, string> = { ok: "bg-ok", warn: "bg-warn", bad: "bg-bad", idle: "bg-idle" }
  return (
    <div role="meter" aria-label={label} aria-valuenow={Math.round(value)} aria-valuemin={0} aria-valuemax={100} className="h-1.5 w-full overflow-hidden rounded-full bg-secondary">
      <div className={cn("h-full rounded-full", fill[tone])} style={{ width: `${Math.min(100, Math.max(1, value))}%` }} />
    </div>
  )
}

function Band({ tone, title, children, action }: { tone: Tone; title: string; children: React.ReactNode; action?: React.ReactNode }) {
  const look: Record<Tone, string> = { bad: "border-bad bg-bad-soft", warn: "border-warn bg-warn-soft", ok: "border-ok bg-ok-soft", idle: "border-idle bg-secondary" }
  return (
    <div role="alert" className={cn("flex flex-wrap items-center gap-x-4 gap-y-3 border-l-3 px-4 py-3", look[tone])}>
      <div className="min-w-0 flex-1 basis-64">
        <div className="font-medium">{title}</div>
        <div className="wrap-anywhere text-muted-foreground">{children}</div>
      </div>
      {action}
    </div>
  )
}

// Trouble is the one line at the top of every Docker page while Docker does
// not answer, with the repair when that can help. Everything about a single
// container waits until it does.
function Trouble({ v }: { v: DockerView }) {
  const now = useNow()
  const repair = useRepair()
  const t = troubleOf(v, now)
  if (!t)
    return repair.lost && v.health === "healthy" ? (
      <Band tone="warn" title={repair.lost.length === 1 ? "One port did not come back" : `${repair.lost.length} ports did not come back`} action={<Button variant="ghost" size="icon-sm" aria-label="Put this away" onClick={putAway}><XIcon /></Button>}>
        <p>Docker works again, and no container was restarted. Once the reason is gone, restart the container of that port.</p>
        <ul className="mt-1 flex flex-col gap-0.5">
          {repair.lost.map((l) => (
            <li key={l.port + l.why}>
              {l.port && <span className="text-foreground">Port {l.port}: </span>}
              {l.why}
            </li>
          ))}
        </ul>
      </Band>
    ) : null
  const can = v.health === "unreachable" && v.status?.provider === "colima"
  // Not why an earlier repair failed.
  const failed = repair.failed && v.status && repair.failed.at >= Date.parse(v.status.since) ? repair.failed.why : undefined
  return (
    <Band
      tone={t.tone}
      title={t.title}
      action={
        can && (
          <Button disabled={repair.busy} onClick={() => void repairConnection()}>
            {repair.busy ? <Spinner data-icon="inline-start" /> : <WrenchIcon data-icon="inline-start" />}
            {repair.busy ? "Connecting again" : "Repair the connection"}
          </Button>
        )
      }
    >
      <p>{t.body}</p>
      {can && repair.busy && <p className="mt-1 text-foreground">ferrybox makes a new connection to Docker. Nothing stops.</p>}
      {can && failed && <p className="mt-1 text-bad-text">{failed}</p>}
    </Band>
  )
}

// DockerPage: the trouble line first, then the page, or what it shows while
// it is still being read or there is no Docker.
export function DockerPage({ v, header, what, children }: { v: Docker; header: React.ReactNode; what: string; children: React.ReactNode }) {
  return (
    <>
      {header}
      {v.error ? (
        <Failed title="Could not read Docker" error={v.error} onRetry={v.refresh} />
      ) : v.loading ? (
        <Reading what={what} />
      ) : v.health === "absent" ? (
        <EmptyPage illustration="apps" title={`ferrybox found no Docker on ${thisComputer}`} text="Docker runs programs in containers, such as a database for a project. Once there is one here, for example with Colima, this page shows it by itself." guide="docker-dashboard" />
      ) : (
        <>
          <Trouble v={v} />
          {children}
        </>
      )}
    </>
  )
}
