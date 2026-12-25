// What the mockup's alerts remember: what is snoozed, and what to tell.

import * as React from "react"

import { ago, alerts as firstAlerts, MIN, type DockerAlert } from "@/docker/data"
import type { DockerState } from "@/docker/store"

// remember is a value that outlives the page that changes it.
export function remember<T>(first: T) {
  let value = first
  const listeners = new Set<() => void>()
  const get = () => value
  const set = (next: T | ((old: T) => T)) => {
    value = typeof next === "function" ? (next as (old: T) => T)(value) : next
    listeners.forEach((l) => l())
  }
  const subscribe = (l: () => void) => {
    listeners.add(l)
    return () => {
      listeners.delete(l)
    }
  }
  return { get, set, use: () => React.useSyncExternalStore(subscribe, get) }
}

// until is a moment, or always: this kind of alert never comes again for
// this container.
export type Snooze = { until: number | "always" }
export const snoozed = remember<Record<string, Snooze>>({})

export function wake(id: string) {
  snoozed.set((s) => Object.fromEntries(Object.entries(s).filter(([k]) => k !== id)))
}

export type Told = { id: string; title: string; description: string; on: boolean }
export type Telling = { kinds: Told[]; quiet: boolean; from: string; to: string; urgent: boolean }
export const telling = remember<Telling>({
  kinds: [
    { id: "connection", title: "Docker can't be reached", description: "This Mac lost its connection to Docker.", on: true },
    { id: "low-memory", title: "Memory is running low", description: "Docker has little memory left for all containers together.", on: true },
    { id: "oom", title: "Something was ended for memory", description: "Docker ran out of memory, or a container hit its own limit.", on: true },
    { id: "crash-loop", title: "A container keeps restarting", description: "More than 5 times in 10 minutes.", on: true },
    { id: "health", title: "A health check fails", description: "3 times in a row.", on: true },
    { id: "disk", title: "Disk space is running low", description: "Less than 10% left for Docker.", on: true },
    { id: "logs", title: "A log is large", description: "More than 1 GB.", on: true },
    { id: "busy", title: "A container is busy for long", description: "Over 80% of its CPU or memory for 15 minutes.", on: false },
  ],
  quiet: true,
  from: "22:00",
  to: "08:00",
  urgent: true,
})

// The one alert there is while Docker does not answer.
export const connectionID = "connection"
const connectionAlert = (fault: boolean): DockerAlert => ({
  id: connectionID,
  kind: "connection",
  tone: "bad",
  title: fault ? "Docker has stopped working" : "Docker can't be reached",
  body: fault ? "Its virtual machine runs, but Docker inside it does not answer." : "Only the connection broke. The containers still run.",
  at: ago(2 * MIN),
})

// alertsNow: while Docker does not answer, alerts about containers wait, as
// nobody knows how those are. waiting is how many do.
export function alertsNow(s: DockerState): { open: DockerAlert[]; ended: DockerAlert[]; waiting: number } {
  const open = s.alerts.filter((a) => !a.ended)
  // What happened stays known when Docker is turned off.
  const all = s.demo === "stopped" ? firstAlerts : s.alerts
  const ended = all.filter((a) => a.ended).sort((a, b) => b.ended! - a.ended!)
  if (s.demo === "unreachable" || s.demo === "fault") return { open: [connectionAlert(s.demo === "fault")], ended, waiting: open.length }
  return { open, ended, waiting: 0 }
}
