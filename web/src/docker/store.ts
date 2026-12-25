// What the Docker mockup remembers while it is open: which state it shows,
// and what was clicked. Nothing here reaches Docker.

import * as React from "react"
import { toast } from "sonner"

import { alerts as firstAlerts, containers as firstContainers, vm as firstVM, type Container, type DockerAlert, type VM } from "@/docker/data"

// How Docker is (plan section 4), and the states of a page being read.
export type Demo = "normal" | "calm" | "empty" | "loading" | "unreachable" | "fault" | "stopped"
export const demos: { id: Demo; name: string }[] = [
  { id: "normal", name: "Needs a look" },
  { id: "calm", name: "All fine" },
  { id: "empty", name: "No containers" },
  { id: "loading", name: "Loading" },
  { id: "unreachable", name: "Can't be reached" },
  { id: "fault", name: "Docker broken" },
  { id: "stopped", name: "Turned off" },
]

export type DockerState = { demo: Demo; containers: Container[]; alerts: DockerAlert[]; vm: VM; repairOpen: boolean }

const item = "ferrybox-docker-mockup"
const asked = new URLSearchParams(window.location.search).get("demo") ?? sessionStorage.getItem(item)
const demoAt = demos.find((d) => d.id === asked)?.id ?? "normal"
sessionStorage.setItem(item, demoAt)

function dataFor(demo: Demo): Omit<DockerState, "demo" | "repairOpen"> {
  if (demo === "empty") return { containers: [], alerts: [], vm: { ...firstVM, memoryUsed: 0.6 * 1024 ** 3, diskUsed: 4 * 1024 ** 3, cpu: 1 } }
  if (demo === "stopped") return { containers: firstContainers.map((c) => ({ ...c, state: "stopped" as const, cpu: 0, mem: 0, why: undefined })), alerts: [], vm: { ...firstVM, memoryUsed: 0, cpu: 0 } }
  if (demo === "calm") {
    return {
      containers: firstContainers.filter((c) => !c.temporary).map((c) => ({ ...c, state: c.state === "stopped" ? c.state : ("running" as const), why: undefined, exit: undefined, mem: c.name === "analytics-clickhouse" ? 1.2 * 1024 ** 3 : c.mem || 90 * 1024 ** 2, logSize: Math.min(c.logSize, 40 * 1024 ** 2) })),
      alerts: firstAlerts.filter((a) => a.ended),
      vm: { ...firstVM, memoryUsed: 5.1 * 1024 ** 3, diskUsed: 46 * 1024 ** 3 },
    }
  }
  return { containers: firstContainers, alerts: firstAlerts, vm: firstVM }
}

let state: DockerState = { demo: demoAt, repairOpen: false, ...dataFor(demoAt) }
const listeners = new Set<() => void>()
export function setDocker(change: Partial<DockerState>) {
  state = { ...state, ...change }
  listeners.forEach((l) => l())
}
export function showDemo(demo: Demo) {
  sessionStorage.setItem(item, demo)
  setDocker({ demo, repairOpen: false, ...dataFor(demo) })
}
export const dockerState = () => state
export function useDocker(): DockerState {
  return React.useSyncExternalStore((l) => (listeners.add(l), () => listeners.delete(l)), dockerState)
}

// known: Docker answers, so states and figures are live. Otherwise the last
// known ones show, marked as such.
export const live = (s: DockerState) => s.demo === "normal" || s.demo === "calm" || s.demo === "empty"

export function changeContainer(name: string, change: Partial<Container>) {
  setDocker({ containers: state.containers.map((c) => (c.name === name ? { ...c, ...change } : c)) })
}

// addContainer puts one that was just made in every list.
export function addContainer(c: Container) {
  setDocker({ containers: [...state.containers, c] })
}

// The three plain actions, with their toast.
export function startContainer(name: string) {
  changeContainer(name, { state: "running", since: Date.now(), mem: 90 * 1024 ** 2, cpu: 2, why: undefined, exit: undefined })
  toast.success(`Started ${name}`)
}
export function stopContainer(name: string) {
  changeContainer(name, { state: "stopped", since: Date.now(), mem: 0, cpu: 0, why: undefined, exit: 0 })
  toast.success(`Stopped ${name}`, { action: { label: "Start again", onClick: () => startContainer(name) } })
}
export function restartContainer(name: string) {
  changeContainer(name, { state: "running", since: Date.now(), why: undefined, exit: undefined })
  toast.success(`Restarted ${name}`)
}
export function endAlert(id: string, said: string) {
  setDocker({ alerts: state.alerts.map((a) => (a.id === id ? { ...a, ended: Date.now() } : a)) })
  toast.success(said)
}
