// What one can do with a container, the same on the list and on its page:
// each action, its toast, and the question before it when others need it.

import * as React from "react"
import { toast } from "sonner"

import { AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent, AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle } from "@/components/ui/alert-dialog"
import { LimitsDialog } from "@/docker/container-limits"
import { MB, type Container, type DockerAlert } from "@/docker/data"
import { changeContainer, dockerState, live, restartContainer, setDocker, startContainer, stopContainer, type DockerState } from "@/docker/store"
import { plural } from "@/lib/format"
import { buildPath, withSearch } from "@/lib/router"

export const containerPath = (name: string, tab?: string) => withSearch(buildPath("/docker/containers/:name", { name }), { tab })

// isUp: it runs, well or not. One that keeps restarting does not count.
export const isUp = (c: Container) => c.state === "running" || c.state === "unhealthy"

// memNow: one that is stopped uses none, whatever was read last.
export const memNow = (c: Container) => (c.state === "stopped" ? 0 : c.mem)

// A log or its own files are worth a word from here on.
const bigLog = 500 * MB
const bigDisk = 1024 * MB
export const largeLog = (c: Container) => c.logSize >= bigLog
export const largeDisk = (c: Container) => c.disk >= bigDisk

// needsLook is trouble, or something that will become it.
export const needsLook = (c: Container) => c.state === "restarting" || c.state === "unhealthy" || !!c.why || largeLog(c)

// blocked is why nothing can be done to a container now.
export function blocked(s: DockerState): string | undefined {
  if (live(s)) return undefined
  if (s.demo === "loading") return "Docker is still being read."
  return s.demo === "stopped" ? "Docker is turned off." : "Actions wait until Docker answers again."
}

// neededBy is who depends on it and runs, or tries to.
export const neededBy = (all: Container[], names: string[]) => all.filter((c) => c.state !== "stopped" && !names.includes(c.name) && c.dependsOn?.some((d) => names.includes(d)))

export function nameList(names: string[]): string {
  if (names.length < 2) return names.join("")
  return `${names.slice(0, -1).join(", ")} and ${names[names.length - 1]}`
}

// A fresh start uses less memory than a long run.
const fresh = (c: Container): Partial<Container> => ({ mem: Math.round(c.memPeak * 0.3), cpu: Math.max(1, Math.min(c.cpu, 6)) })

// settle ends the open alerts about containers that were just dealt with.
export function settle(names: string[], kinds?: DockerAlert["kind"][]) {
  setDocker({ alerts: dockerState().alerts.map((a) => (!a.ended && a.container && names.includes(a.container) && (!kinds || kinds.includes(a.kind)) ? { ...a, ended: Date.now() } : a)) })
}
const runKinds: DockerAlert["kind"][] = ["crash-loop", "health", "memory"]

const byName = (name: string) => dockerState().containers.find((c) => c.name === name)

function startMany(list: Container[], what: string) {
  for (const c of list) changeContainer(c.name, { ...fresh(c), state: "running", since: Date.now(), why: undefined, exit: undefined })
  toast.success(`Started ${what}`, { description: plural(list.length, "container") })
}
function stopMany(list: Container[], what: string) {
  for (const c of list) changeContainer(c.name, { state: "stopped", since: Date.now(), mem: 0, cpu: 0, why: undefined, exit: 0 })
  settle(list.map((c) => c.name), runKinds)
  toast.success(`Stopped ${what}`, { description: plural(list.length, "container"), action: { label: "Start again", onClick: () => startMany(list, what) } })
}

type Ask = { title: string; body: string; action: string; run: () => void }

export type ContainerActions = {
  start: (c: Container) => void
  stop: (c: Container) => void
  restart: (c: Container) => void
  terminal: (c: Container) => void
  limits: (c: Container) => void
  remove: (c: Container, then?: () => void) => void
  startAll: (list: Container[], what: string) => void
  // ask: a project is asked about, test containers are not.
  stopAll: (list: Container[], what: string, ask: boolean) => void
  restartAll: (list: Container[], what: string) => void
}

export function useContainerActions(): { act: ContainerActions; dialogs: React.ReactNode } {
  const [ask, setAsk] = React.useState<Ask>()
  const [asking, setAsking] = React.useState(false)
  const [limits, setLimits] = React.useState<{ name: string; open: boolean; n: number }>()
  const put = (a: Ask) => {
    setAsk(a)
    setAsking(true)
  }
  const act: ContainerActions = {
    start: (c) => {
      startContainer(c.name)
      changeContainer(c.name, fresh(c))
    },
    stop: (c) => {
      const others = neededBy(dockerState().containers, [c.name]).map((o) => o.name)
      const stop = () => {
        stopContainer(c.name)
        settle([c.name], runKinds)
      }
      if (!others.length) return stop()
      put({
        title: `Stop ${c.name}?`,
        body: `${nameList(others)} ${others.length === 1 ? "needs" : "need"} it and may fail until it runs again. What is stored in its volumes stays.`,
        action: "Stop it",
        run: stop,
      })
    },
    restart: (c) => {
      restartContainer(c.name)
      changeContainer(c.name, fresh(c))
      settle([c.name], runKinds)
    },
    terminal: (c) => toast.info(`Terminal in ${c.name}`, { description: "In the real app it opens at the bottom of the page, after your terminal password." }),
    limits: (c) => setLimits((l) => ({ name: c.name, open: true, n: (l?.n ?? 0) + 1 })),
    remove: (c, then) =>
      put({
        title: `Remove ${c.name}?`,
        body: "The container and its log go, with everything it wrote inside itself. This cannot be undone. Its image and its volumes stay.",
        action: "Remove",
        run: () => {
          setDocker({ containers: dockerState().containers.filter((o) => o.name !== c.name) })
          toast.success(`Removed ${c.name}`)
          then?.()
        },
      }),
    startAll: (list, what) => startMany(list.filter((c) => c.state === "stopped"), what),
    stopAll: (all, what, question) => {
      const list = all.filter((c) => c.state !== "stopped")
      if (!question) return stopMany(list, what)
      const others = neededBy(dockerState().containers, list.map((c) => c.name)).map((o) => o.name)
      const kept = list.filter((c) => c.protected).map((c) => c.name)
      put({
        title: `Stop all of ${what}?`,
        body: [
          `This stops ${plural(list.length, "container")}${kept.length ? `, ${nameList(kept)} too, which rules never stop` : ""}.`,
          others.length ? `${nameList(others)} outside of it ${others.length === 1 ? "needs" : "need"} them and may fail.` : "",
          "What is stored in volumes stays.",
        ].filter(Boolean).join(" "),
        action: "Stop all",
        run: () => stopMany(list, what),
      })
    },
    restartAll: (all, what) => {
      const list = all.filter((c) => c.state !== "stopped")
      for (const c of list) changeContainer(c.name, { ...fresh(c), state: "running", since: Date.now(), why: undefined, exit: undefined })
      settle(list.map((c) => c.name), runKinds)
      toast.success(`Restarted ${what}`, { description: plural(list.length, "container") })
    },
  }
  const limited = limits && byName(limits.name)
  const dialogs = (
    <>
      <AlertDialog open={asking} onOpenChange={setAsking}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle className="wrap-anywhere">{ask?.title}</AlertDialogTitle>
            <AlertDialogDescription>{ask?.body}</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction variant="destructive" onClick={() => ask?.run()}>
              {ask?.action}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
      {limits && limited && <LimitsDialog key={limits.n} c={limited} open={limits.open} onOpenChange={(open) => setLimits({ ...limits, open })} />}
    </>
  )
  return { act, dialogs }
}
