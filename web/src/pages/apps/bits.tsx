// MOCKUP (T-109): small parts the Apps pages share.

import * as React from "react"
import { FlaskConicalIcon } from "lucide-react"

import { State } from "@/components/state"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { buildPath, withSearch } from "@/lib/router"
import type { Tone } from "@/lib/tone"
import {
  scenarios,
  startSeedRuns,
  steps,
  store,
  useApps,
  type DeployState,
  type Domain,
  type Environment,
  type Kind,
  type ServiceState,
} from "@/pages/apps/data"

export const stateWord: Record<DeployState, string> = {
  waiting: "Waiting",
  checking: "Checking",
  fetching: "Fetching images",
  backing_up: "Backing up",
  rehearsing: "Rehearsing",
  migrating: "Running the job",
  switching: "Switching",
  verifying: "Checking the domain",
  live: "Live",
  went_back: "Went back",
  stopped: "Stopped",
  unknown: "Not known",
}

export const running = (s: DeployState) => steps.some((x) => x.state === s)

export function stateTone(s: DeployState): Tone {
  if (s === "live") return "ok"
  if (s === "went_back") return "warn"
  if (s === "unknown") return "warn"
  if (s === "stopped") return "idle"
  return "ok"
}

// EnvState is an environment's state as a light and a word.
export function EnvState({ e }: { e: Pick<Environment, "state"> }) {
  return (
    <State tone={stateTone(e.state)} spin={running(e.state)}>
      {stateWord[e.state]}
    </State>
  )
}

export const serviceWord: Record<ServiceState, [string, Tone]> = {
  running: ["Running", "ok"],
  starting: ["Starting", "ok"],
  restarting: ["Restarting", "bad"],
  stopped: ["Stopped", "idle"],
  done: ["Done", "idle"],
  failed: ["Failed", "bad"],
}

export const kindWord: Record<Kind, string> = {
  web: "Web",
  worker: "Worker",
  job: "Job",
  data: "Data",
}
export const kindWhat: Record<Kind, string> = {
  web: "Gets visitors. A new one starts beside the old one.",
  worker: "Works in the background. Stops, then starts again.",
  job: "Runs once before the switch, such as migrations.",
  data: "A database. A deployment never touches it.",
}

// Paths.
export const appsPath = "/apps"
export const appPath = (app: string, tab?: string, env?: string) =>
  withSearch(
    tab
      ? buildPath("/apps/:app/:tab", { app, tab })
      : buildPath("/apps/:app", { app }),
    { env: env && env !== "production" ? env : undefined }
  )
export const deploymentPath = (app: string, id: string) =>
  buildPath("/apps/:app/deployments/:id", { app, id })
export const hostForAppsPath = (name: string) =>
  buildPath("/apps/hosts/:name", { name })
export const sshHostPath = (name: string) =>
  buildPath("/ssh/hosts/:name", { name })
export const containerLink = (name: string, host: string) =>
  withSearch(buildPath("/docker/containers/:name", { name }), { at: host })

// Beta is the word the whole area carries until safe updates are proven.
export function Beta() {
  return (
    <Badge variant="outline" className="font-normal text-muted-foreground">
      Beta
    </Badge>
  )
}

// ago is a short time from a number.
export function ago(t: number, now = Date.now()) {
  const s = Math.round((now - t) / 1000)
  if (s < 0) {
    const d = Math.round(-s / 86400)
    return d >= 1 ? `in ${d} days` : "soon"
  }
  if (s < 45) return "just now"
  if (s < 3600) return `${Math.round(s / 60)} min ago`
  if (s < 86400) return `${Math.round(s / 3600)} h ago`
  return `${Math.round(s / 86400)} days ago`
}

export const days = (t: number, now = Date.now()) =>
  Math.round((t - now) / 86_400_000)

// MockupBar is the scenario switch at the foot of every Apps page. It is not
// part of the design: only of the mockup.
export function MockupBar() {
  const d = useApps()
  React.useEffect(startSeedRuns, [])
  const now = scenarios.find((s) => s.id === d.scenario)!
  return (
    <>
      {/* Room under the page, so the switch covers nothing. */}
      <div aria-hidden className="h-8" />
      <div className="pointer-events-none fixed right-4 bottom-4 z-30 flex justify-end">
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button
              variant="outline"
              size="sm"
              className="pointer-events-auto shadow-md"
            >
              <FlaskConicalIcon data-icon="inline-start" />
              Mockup: {now.name}
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" className="w-72">
            <DropdownMenuLabel>Show the Apps area with</DropdownMenuLabel>
            <DropdownMenuSeparator />
            <DropdownMenuRadioGroup
              value={d.scenario}
              onValueChange={(v) => store.pick(v as typeof d.scenario)}
            >
              {scenarios.map((s) => (
                <DropdownMenuRadioItem
                  key={s.id}
                  value={s.id}
                  className="flex-col items-start gap-0"
                >
                  <span>{s.name}</span>
                  <span className="text-xs text-muted-foreground">
                    {s.what}
                  </span>
                </DropdownMenuRadioItem>
              ))}
            </DropdownMenuRadioGroup>
            <DropdownMenuSeparator />
            <p className="px-2 py-1.5 text-xs text-muted-foreground">
              Made-up data. Nothing runs on a host. A reload starts over.
            </p>
          </DropdownMenuContent>
        </DropdownMenu>
      </div>
    </>
  )
}

// useReading is true in the "Reading" scenario: pages show their skeletons.
export const useReading = () => useApps().scenario === "reading"

// domainUrl: http only for domains marked so; https for the rest.
export const domainUrl = (x: Domain) =>
  `${x.http ? "http" : "https"}://${x.name}`
