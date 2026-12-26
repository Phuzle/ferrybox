// What one can do with a container, the same on the list and on its page:
// each action, its toast, and the question before it when others need it.

import * as React from "react"

import { useConfirm } from "@/components/sync-bits"
import { AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent, AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle } from "@/components/ui/alert-dialog"
import { errorMessage, runAction, type Undo } from "@/lib/actions"
import { isOff, nameList, neededBy, waves, withActed } from "@/lib/docker"
import type { Acted, Container, ContainerDetail, ContainerList, Place } from "@/lib/docker-api"
import { onPlace } from "@/lib/docker-place"
import { plural } from "@/lib/format"
import { queryCache } from "@/lib/query"
import { errorCode } from "@/lib/sync"
import { usePlace } from "@/lib/use-place"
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
export function took(p: Place, a: Acted) {
  if (queryCache.state<ContainerList>(p.keys.containers).data) queryCache.set<ContainerList>(p.keys.containers, (l) => ({ ...l!, containers: l!.containers.map((c) => withActed(c, a)) }))
  const own = p.keys.container(a.name)
  if (queryCache.state<ContainerDetail>(own).data) queryCache.set<ContainerDetail>(own, (c) => withActed(c!, a))
  window.setTimeout(() => queryCache.invalidate(p.changed), listTime)
}

// did is one action. A container that was made to go when it stops is gone
// then, and that is no failure.
async function did(p: Place, c: Container, verb: Verb) {
  try {
    took(p, await p.api.act(c.name, verb))
  } catch (e) {
    queryCache.invalidate(p.changed)
    if (errorCode(e) !== "gone") throw e
  }
}

const one = (p: Place, c: Container, verb: Verb) =>
  void runAction(() => did(p, c, verb), { loading: `${words[verb].doing} ${c.name}${onPlace(p.at)}`, success: `${words[verb].done} ${c.name}${onPlace(p.at)}`, error: `Could not ${verb} ${c.name}${onPlace(p.at)}` })

async function many(p: Place, list: Container[], what: string, verb: Verb, undo?: Undo) {
  const order = waves(list)
  // What others need stops after them.
  if (verb === "stop") order.reverse()
  await runAction(
    async () => {
      const failed: string[] = []
      for (const wave of order)
        (await Promise.allSettled(wave.map((c) => did(p, c, verb)))).forEach((r, i) => {
          if (r.status === "rejected") failed.push(`${wave[i].name}: ${errorMessage(r.reason)}`)
        })
      if (failed.length) throw new Error(failed.join(" "))
    },
    { loading: `${words[verb].doing} ${what}${onPlace(p.at)}`, success: { title: `${words[verb].done} ${what}${onPlace(p.at)}`, description: plural(list.length, "container"), undo }, error: `Could not ${verb} all of ${what}${onPlace(p.at)}` }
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
  const p = usePlace()
  const [ask, setAsk] = React.useState<Ask>()
  const [asking, setAsking] = React.useState(false)
  const [limits, setLimits] = React.useState<{ c: Container; open: boolean; n: number }>()
  const put = (a: Ask) => {
    setAsk(a)
    setAsking(true)
  }
  const stopMany = (list: Container[], what: string) => void many(p, list, what, "stop", { label: "Start again", undo: () => void many(p, list, what, "start") })
  const act: ContainerActions = {
    start: (c) => one(p, c, "start"),
    stop: (c) => {
      const others = neededBy(all, [c.name]).map((o) => o.name)
      if (!others.length) return one(p, c, "stop")
      put({
        title: `Stop ${c.name}${onPlace(p.at)}?`,
        body: `${nameList(others)} ${others.length === 1 ? "needs" : "need"} it and may fail until it runs again. What is stored in its volumes stays.`,
        action: "Stop it",
        run: () => one(p, c, "stop"),
      })
    },
    restart: (c) => one(p, c, "restart"),
    limits: (c) => setLimits((l) => ({ c, open: true, n: (l?.n ?? 0) + 1 })),
    // What runs once and is done is left alone: its owner says when it runs again.
    startAll: (list, what) => void many(p, list.filter(isOff), what, "start"),
    stopAll: (group, what, question) => {
      const list = group.filter((c) => c.state !== "stopped")
      if (!question) return stopMany(list, what)
      const others = neededBy(all, list.map((c) => c.name)).map((o) => o.name)
      put({
        title: `Stop all of ${what}${onPlace(p.at)}?`,
        body: [`This stops ${plural(list.length, "container")}.`, others.length ? `${nameList(others)} outside of it ${others.length === 1 ? "needs" : "need"} them and may fail.` : "", "What is stored in volumes stays."].filter(Boolean).join(" "),
        action: "Stop all",
        run: () => stopMany(list, what),
      })
    },
    restartAll: (list, what) => void many(p, list.filter((c) => c.state !== "stopped"), what, "restart"),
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
  const p = usePlace()
  return useConfirm({
    ask: () => p.api.askRemove(name),
    run: (token) => p.api.remove(name, token),
    title: `Remove ${name}${onPlace(p.at)}?`,
    body: () => "The container and its log go, with everything it wrote inside itself. This cannot be undone. Its image and its volumes stay.",
    action: "Remove",
    success: `Removed ${name}${onPlace(p.at)}`,
    error: `Could not remove ${name}${onPlace(p.at)}`,
    invalidate: p.changed,
    onDone,
  })
}
