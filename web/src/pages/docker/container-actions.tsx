// What one can do with a container, the same on the list and on its page:
// each action, its toast, and the question before it when others need it.

import * as React from "react"

import { useConfirm } from "@/components/sync-bits"
import { AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent, AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle } from "@/components/ui/alert-dialog"
import { errorMessage, runAction, type Undo } from "@/lib/actions"
import { dockerChanged, nameList, neededBy, waves, withActed } from "@/lib/docker"
import { dockerApi, dockerKeys, type Acted, type Container, type ContainerDetail, type ContainerList } from "@/lib/docker-api"
import { plural } from "@/lib/format"
import { queryCache } from "@/lib/query"
import { errorCode } from "@/lib/sync"
import { LimitsDialog } from "@/pages/docker/container-limits"

type Verb = "start" | "stop" | "restart"
const words: Record<Verb, { doing: string; done: string }> = {
  start: { doing: "Starting", done: "Started" },
  stop: { doing: "Stopping", done: "Stopped" },
  restart: { doing: "Restarting", done: "Restarted" },
}

// The daemon reads its list again a moment after an action.
const listTime = 1_500

// took shows a container as an action left it, until the daemon's list has it.
export function took(a: Acted) {
  if (queryCache.state<ContainerList>(dockerKeys.containers).data) queryCache.set<ContainerList>(dockerKeys.containers, (l) => ({ ...l!, containers: l!.containers.map((c) => withActed(c, a)) }))
  const own = dockerKeys.container(a.name)
  if (queryCache.state<ContainerDetail>(own).data) queryCache.set<ContainerDetail>(own, (c) => withActed(c!, a))
  window.setTimeout(() => queryCache.invalidate(dockerChanged), listTime)
}

// did is one action. A container that was made to go when it stops is gone
// then, and that is no failure.
async function did(c: Container, verb: Verb) {
  try {
    took(await dockerApi.act(c.name, verb))
  } catch (e) {
    queryCache.invalidate(dockerChanged)
    if (errorCode(e) !== "gone") throw e
  }
}

const one = (c: Container, verb: Verb) => void runAction(() => did(c, verb), { loading: `${words[verb].doing} ${c.name}`, success: `${words[verb].done} ${c.name}`, error: `Could not ${verb} ${c.name}` })

async function many(list: Container[], what: string, verb: Verb, undo?: Undo) {
  const order = waves(list)
  // What others need stops after them.
  if (verb === "stop") order.reverse()
  await runAction(
    async () => {
      const failed: string[] = []
      for (const wave of order)
        (await Promise.allSettled(wave.map((c) => did(c, verb)))).forEach((r, i) => {
          if (r.status === "rejected") failed.push(`${wave[i].name}: ${errorMessage(r.reason)}`)
        })
      if (failed.length) throw new Error(failed.join(" "))
    },
    { loading: `${words[verb].doing} ${what}`, success: { title: `${words[verb].done} ${what}`, description: plural(list.length, "container"), undo }, error: `Could not ${verb} all of ${what}` }
  )
}

type Ask = { title: string; body: string; action: string; run: () => void }

export type ContainerActions = {
  start: (c: Container) => void
  stop: (c: Container) => void
  restart: (c: Container) => void
  limits: (c: Container) => void
  startAll: (list: Container[], what: string) => void
  // ask: a project is asked about, test containers are not.
  stopAll: (list: Container[], what: string, ask: boolean) => void
  restartAll: (list: Container[], what: string) => void
}

// useContainerActions: all are the containers there are, to know who needs
// whom.
export function useContainerActions(all: Container[]): { act: ContainerActions; dialogs: React.ReactNode } {
  const [ask, setAsk] = React.useState<Ask>()
  const [asking, setAsking] = React.useState(false)
  const [limits, setLimits] = React.useState<{ c: Container; open: boolean; n: number }>()
  const put = (a: Ask) => {
    setAsk(a)
    setAsking(true)
  }
  const stopMany = (list: Container[], what: string) => void many(list, what, "stop", { label: "Start again", undo: () => void many(list, what, "start") })
  const act: ContainerActions = {
    start: (c) => one(c, "start"),
    stop: (c) => {
      const others = neededBy(all, [c.name]).map((o) => o.name)
      if (!others.length) return one(c, "stop")
      put({
        title: `Stop ${c.name}?`,
        body: `${nameList(others)} ${others.length === 1 ? "needs" : "need"} it and may fail until it runs again. What is stored in its volumes stays.`,
        action: "Stop it",
        run: () => one(c, "stop"),
      })
    },
    restart: (c) => one(c, "restart"),
    limits: (c) => setLimits((l) => ({ c, open: true, n: (l?.n ?? 0) + 1 })),
    startAll: (list, what) => void many(list.filter((c) => c.state === "stopped"), what, "start"),
    stopAll: (group, what, question) => {
      const list = group.filter((c) => c.state !== "stopped")
      if (!question) return stopMany(list, what)
      const others = neededBy(all, list.map((c) => c.name)).map((o) => o.name)
      put({
        title: `Stop all of ${what}?`,
        body: [`This stops ${plural(list.length, "container")}.`, others.length ? `${nameList(others)} outside of it ${others.length === 1 ? "needs" : "need"} them and may fail.` : "", "What is stored in volumes stays."].filter(Boolean).join(" "),
        action: "Stop all",
        run: () => stopMany(list, what),
      })
    },
    restartAll: (list, what) => void many(list.filter((c) => c.state !== "stopped"), what, "restart"),
  }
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
      {limits && <LimitsDialog key={limits.n} c={all.find((c) => c.id === limits.c.id) ?? limits.c} open={limits.open} onOpenChange={(open) => setLimits({ ...limits, open })} />}
    </>
  )
  return { act, dialogs }
}

// useRemove is removing one that is stopped: the daemon wants it confirmed.
export function useRemove(name: string, onDone: () => void) {
  return useConfirm({
    ask: () => dockerApi.askRemove(name),
    run: (token) => dockerApi.remove(name, token),
    title: `Remove ${name}?`,
    body: () => "The container and its log go, with everything it wrote inside itself. This cannot be undone. Its image and its volumes stay.",
    action: "Remove",
    success: `Removed ${name}`,
    error: `Could not remove ${name}`,
    invalidate: dockerChanged,
    onDone,
  })
}
