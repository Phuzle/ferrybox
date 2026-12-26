// The gentle repair: a new connection from this computer to Docker, here or
// on a server, which restarts nothing. It can take half a minute, so what it
// does is kept here, for each place, and all of its pages show the same.

import * as React from "react"

import { runAction } from "@/lib/actions"
import { nameList } from "@/lib/docker"
import { placeAt, type Reconnected } from "@/lib/docker-api"
import { placesKey } from "@/lib/docker-places"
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
const none: Repair = {}
const states = new Map<string, Repair>()
const listeners = new Set<() => void>()

export async function repairConnection(at: string) {
  const set = (s: Repair) => {
    states.set(at, s)
    listeners.forEach((f) => f())
  }
  if (states.get(at)?.busy) return
  set({ busy: true })
  const place = placeAt(at)
  const r = await runAction(place.api.reconnect, {
    success: (did) => (at ? `Connected to ${at} again` : { title: "Docker works again", description: cameBack(did) }),
    error: "Could not repair the connection",
    quiet: true,
  })
  // The daemon looks again by itself; until then it still says "unreachable".
  await new Promise((done) => setTimeout(done, lookTime))
  queryCache.invalidate((key) => place.changed(key) || key === placesKey)
  if (r.ok) return set(r.value.lost?.length ? { lost: r.value.lost.map(lostPort) } : {})
  const no = refusal(r.error)
  // It answers already: the page shows that by itself.
  set(no.code === "not_needed" ? {} : { failed: { why: sentence(no.error), at: Date.now() } })
}

export function putAway(at: string) {
  states.delete(at)
  listeners.forEach((f) => f())
}

const subscribe = (f: () => void) => {
  listeners.add(f)
  return () => void listeners.delete(f)
}
export const useRepair = (at: string) => React.useSyncExternalStore(subscribe, () => states.get(at) ?? none)
