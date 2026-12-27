// What the Docker pages share.

import * as React from "react"
import { PlugZapIcon, WrenchIcon, XIcon } from "lucide-react"

import { Band } from "@/components/band"
import { useNow } from "@/components/aws-bits"
import { EmptyPage } from "@/components/learn"
import { Failed, Nothing, PageHeader, Reading } from "@/components/page"
import { Command } from "@/components/pull-bits"
import { State } from "@/components/state"
import { PlaceSwitcher } from "@/components/docker-place-switcher"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import type { HostsResponse } from "@/lib/api"
import { isFinished, stateTone, statesKnown, troubleOf, wordOf, type DockerView, type Trouble as DockerTrouble } from "@/lib/docker"
import { overviewPath, type Container } from "@/lib/docker-api"
import { going, nameOf, troubleAfter, type ColimaProfile } from "@/lib/docker-colima"
import { lastPlace, placeName, rememberPlace } from "@/lib/docker-place"
import { addPath } from "@/lib/docker-places"
import { putAway, repairConnection, useRepair } from "@/lib/docker-repair"
import { hostsKeys } from "@/lib/hosts"
import { Link } from "@/lib/router"
import { setupPath } from "@/lib/server-setup"
import type { Tone } from "@/lib/tone"
import { useColima } from "@/lib/use-colima"
import type { Docker } from "@/lib/use-docker"
import { usePlaces } from "@/lib/use-places"
import { useQuery } from "@/lib/use-query"
import { cn } from "@/lib/utils"
import { AddServer } from "@/pages/docker/add-server"
import { AfterBand, GoingBand, StartButton, StopButton } from "@/pages/docker/colima-machine"

export const quietLink = "rounded-xs text-foreground underline decoration-muted-foreground/40 underline-offset-4 outline-none hover:decoration-current focus-visible:ring-2 focus-visible:ring-ring"

// ContainerState: while Docker does not answer, nobody knows, so it says so.
export function ContainerState({ v, c }: { v: DockerView; c: Container }) {
  if (!statesKnown(v)) return <State tone="idle">Not known</State>
  return <State tone={isFinished(c) ? "idle" : stateTone[c.state]}>{wordOf(c)}</State>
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

// Trouble is the one line at the top of every Docker page while Docker does
// not answer, with the repair when that can help. Everything about a single
// container waits until it does.
// steps: the page itself shows what ferrybox does with Colima now.
function Trouble({ v, steps }: { v: DockerView; steps?: boolean }) {
  const now = useNow()
  const { place } = v
  const repair = useRepair(place)
  const { profile: colima } = useColima(v)
  const hosts = useQuery<HostsResponse>(place ? hostsKeys.list : null)
  const t = troubleOf(v, now, hosts.data?.hosts.find((h) => h.name === place)?.user)
  const job = going(colima)
  if (job) return steps ? null : <GoingBand job={job} />
  const after = colima && troubleAfter(colima)
  if (after)
    return (
      <>
        <AfterBand p={colima} after={after} />
        {t && v.health !== "stopped" && <Broken v={v} t={t} colima={colima} />}
      </>
    )
  if (!t)
    return repair.lost && v.health === "healthy" ? (
      <Band tone="warn" title={repair.lost.length === 1 ? "One port did not come back" : `${repair.lost.length} ports did not come back`} action={<Button variant="ghost" size="icon-sm" aria-label="Put this away" onClick={() => putAway(place)}><XIcon /></Button>}>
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
  return <Broken v={v} t={t} colima={colima} />
}

// Broken: Docker does not answer, and what helps. The gentle repair is first;
// a restart of Colima, which stops the containers, is there once that failed
// or can't help.
function Broken({ v, t, colima }: { v: DockerView; t: DockerTrouble; colima?: ColimaProfile }) {
  const { place } = v
  const repair = useRepair(place)
  // On a server a new connection is also how one says that it is fixed.
  const can = place ? true : v.health === "unreachable" && v.status?.provider === "colima"
  // Not why an earlier repair failed.
  const failed = repair.failed && v.status && repair.failed.at >= Date.parse(v.status.since) ? repair.failed.why : undefined
  const off = v.health === "stopped" && colima && !colima.running
  const restart = !repair.busy && colima?.running && (v.health === "fault" || (v.health === "unreachable" && !!failed))
  return (
    <Band
      tone={t.tone}
      title={t.title}
      action={
        <>
          {off && <StartButton profile={colima.name}>Start {nameOf(colima.name)}</StartButton>}
          {can && (
            <Button disabled={repair.busy} onClick={() => void repairConnection(place)}>
              {repair.busy ? <Spinner data-icon="inline-start" /> : place ? <PlugZapIcon data-icon="inline-start" /> : <WrenchIcon data-icon="inline-start" />}
              {repair.busy ? "Connecting again" : place ? "Connect again" : "Repair the connection"}
            </Button>
          )}
          {restart && <StopButton profile={colima.name} action="restart" variant={can ? "outline" : "default"} />}
        </>
      }
    >
      <p>{t.body}</p>
      {t.command && (
        <div className="mt-2 max-w-xl text-foreground">
          <Command text={t.command} />
        </div>
      )}
      {can && repair.busy && <p className="mt-1 text-foreground">ferrybox makes a new connection to Docker{place && ` on ${place}`}. Nothing stops.</p>}
      {can && failed && <p className="mt-1 text-bad-text">{failed}</p>}
      {restart && <p className="mt-1">A restart of Colima can help. It stops every container for a moment, and shows you which ones first.</p>}
    </Band>
  )
}

// NoDocker: there is none at this place.
function NoDocker({ v }: { v: Docker }) {
  const { places } = usePlaces()
  const repair = useRepair(v.place)
  if (v.place)
    return (
      <EmptyPage
        illustration="apps"
        title={`There is no Docker on ${v.place} any more`}
        text="It was there when the server was added. Server setup can install it again."
        action={
          <>
            <Button asChild>
              <Link href={setupPath(v.place)}>Open server setup</Link>
            </Button>
            <Button variant="outline" disabled={repair.busy} onClick={() => void repairConnection(v.place)}>
              {repair.busy && <Spinner data-icon="inline-start" />}
              Look again
            </Button>
          </>
        }
      />
    )
  // Who has it on servers may well want none here.
  if (places?.some((p) => p.at)) return <Nothing>ferrybox found no Docker on {placeName("")}. Once there is one, for example with Colima, it shows up here by itself.</Nothing>
  return (
    <EmptyPage
      illustration="apps"
      title={`ferrybox found no Docker on ${placeName("")}`}
      text="Docker runs programs in containers, such as a database for a project. Once there is one here, for example with Colima, this page shows it by itself. ferrybox can also look after the Docker of your servers."
      guide="docker-dashboard"
      action={
        places && (
          <Button asChild variant="outline">
            <Link href={addPath()}>Add a server</Link>
          </Button>
        )
      }
    />
  )
}

// Unknown: the server of the address is none of those here. It was removed,
// or the link is from another ferrybox.
function Unknown({ at }: { at: string }) {
  React.useEffect(() => {
    if (lastPlace() === at) rememberPlace("")
  }, [at])
  return (
    <div className="flex flex-col items-start gap-4 border-t pt-4">
      <p className="wrap-anywhere text-muted-foreground">ferrybox does not look after Docker on {at}. It may have been removed here.</p>
      <div className="flex flex-wrap gap-2">
        <Button asChild>
          <Link href={overviewPath}>Docker on {placeName("")}</Link>
        </Button>
        <Button asChild variant="outline">
          <Link href={addPath(at)}>Add this server</Link>
        </Button>
      </div>
    </div>
  )
}

// DockerPage: which Docker, then the trouble line, then the page, or what it
// shows while it is still being read or there is no Docker.
export function DockerPage({ v, header, what, steps, children }: { v: Docker; header: React.ReactNode; what: string; steps?: boolean; children: React.ReactNode }) {
  return (
    <>
      {/* The side panel has it, where it shows. */}
      <PlaceSwitcher className="-mb-3 -ml-2.5 [[data-nav-panel]_&]:hidden" />
      {v.unknown ? <PageHeader title="Docker" /> : header}
      {v.unknown ? (
        <Unknown at={v.place} />
      ) : v.error ? (
        <Failed title="Could not read Docker" error={v.error} onRetry={v.refresh} />
      ) : v.loading ? (
        <Reading what={what} />
      ) : v.health === "absent" ? (
        <NoDocker v={v} />
      ) : (
        <>
          <Trouble v={v} steps={steps} />
          {children}
        </>
      )}
      <AddServer />
    </>
  )
}
