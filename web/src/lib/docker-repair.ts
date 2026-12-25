// The gentle repair: a new connection from this computer to Docker, which
// restarts nothing. It can take half a minute, so what it does is kept here
// and every Docker page shows the same.

import * as React from "react"

import { runAction } from "@/lib/actions"
import { dockerChanged, nameList } from "@/lib/docker"
import { dockerApi, type Reconnected } from "@/lib/docker-api"
import { refusal } from "@/lib/docker-run"
import { sentence } from "@/lib/format"
import { queryCache } from "@/lib/query"

export type Repair = {
  busy?: boolean
  failed?: { why: string; at: number }
  // Ports that did not come back, to be seen until they are put away.
  lost?: { port: string; why: string }[]
}

// portOf is the port of an address: "127.0.0.1:8080" is "8080".
const portOf = (address: string) => /:(\d+)$/.exec(address)?.[1] ?? address

// lostPort splits "127.0.0.1:8080: address already in use".
export function lostPort(text: string): { port: string; why: string } {
  const m = /^(\S+): (.*)$/s.exec(text)
  return m ? { port: portOf(m[1]), why: sentence(m[2]) } : { port: "", why: sentence(text) }
}

// cameBack says what works again.
export function cameBack(r: Reconnected): string {
  const ports = [...new Set(r.ports.map(portOf))]
  const some = ports.length > 6 ? `${ports.length} ports work` : ports.length ? `${ports.length === 1 ? "Port" : "Ports"} ${nameList(ports)} ${ports.length === 1 ? "works" : "work"}` : ""
  return [some && `${some} again.`, "No container was restarted."].filter(Boolean).join(" ")
}

const lookTime = 1_000
let state: Repair = {}
const listeners = new Set<() => void>()
const set = (s: Repair) => {
  state = s
  listeners.forEach((f) => f())
}

export async function repairConnection() {
  if (state.busy) return
  set({ busy: true })
  const r = await runAction(dockerApi.reconnect, {
    success: (did) => ({ title: "Docker works again", description: cameBack(did) }),
    error: "Could not repair the connection",
    quiet: true,
  })
  // The daemon looks again by itself; until then it still says "unreachable".
  await new Promise((done) => setTimeout(done, lookTime))
  queryCache.invalidate(dockerChanged)
  if (r.ok) return set(r.value.lost.length ? { lost: r.value.lost.map(lostPort) } : {})
  const no = refusal(r.error)
  // It answers already: the page shows that by itself.
  set(no.code === "not_needed" ? {} : { failed: { why: sentence(no.error), at: Date.now() } })
}

export const putAway = () => set({})

const subscribe = (f: () => void) => {
  listeners.add(f)
  return () => void listeners.delete(f)
}
export const useRepair = () => React.useSyncExternalStore(subscribe, () => state)
