// The places there are: this computer and the servers whose Docker is looked
// after from here. What a row of them says, adding one and what can be in the
// way, and removing one. No React in here (bun test drives this).

import { ContainerIcon } from "lucide-react"

import { ApiError, confirmFirst, request, type Confirm, type HostStatus } from "@/lib/api"
import { registerCommandProvider, type CommandItem } from "@/lib/commands"
import { permissionCommand } from "@/lib/docker"
import { overviewPath, type DockerStatus } from "@/lib/docker-api"
import { atPlace, lastPlace, placeOf, rememberPlace } from "@/lib/docker-place"
import { sentence } from "@/lib/format"
import { hostPath, sshCommand } from "@/lib/hosts"
import { isMac } from "@/lib/platform"
import { queryCache, type QueryCache } from "@/lib/query"
import { canSetUp, setupPath } from "@/lib/server-setup"
import { errorCode } from "@/lib/sync"
import { byTone, type Tone } from "@/lib/tone"

export type PlaceInfo = {
  /** "" is this computer, else the ssh host's name. */
  at: string
  name: string
  kind: "local" | "server"
  status: DockerStatus
  containers: { running: number; stopped: number; problems: number }
}
export type PlaceList = { places: PlaceInfo[] }

export const placesKey = "/v1/docker/places"

export const placesApi = {
  // add looks at the server first, and adds it only when its Docker answers.
  add: (host: string) => request<PlaceInfo>("POST", placesKey, { host }),
  // askRemove changes nothing: it answers with the token for remove.
  askRemove: async (at: string): Promise<Confirm> => {
    const r = await confirmFirst<unknown>("DELETE", `${placesKey}/${encodeURIComponent(at)}`)
    if ("confirm" in r) return r.confirm
    throw new Error("the daemon answered without asking to confirm")
  },
  remove: (at: string, token: string) => request<void>("DELETE", `${placesKey}/${encodeURIComponent(at)}?confirm=${encodeURIComponent(token)}`),
}

export const placeTitle = (p: Pick<PlaceInfo, "at" | "name">) => p.at || p.name || (isMac ? "This Mac" : "This computer")

// unknownPlace: the server in the address is none of those here.
export const unknownPlace = (e: unknown) => e instanceof ApiError && e.status === 404 && errorCode(e) === "no_place"

const looks = (n: number) => (n === 1 ? "1 needs a look" : `${n} need a look`)

// placeState is how a place is, in one or a few words.
export function placeState(p: PlaceInfo): { tone: Tone; word: string } {
  switch (p.status.health) {
    case "healthy":
      return p.containers.problems > 0 ? { tone: "warn", word: looks(p.containers.problems) } : { tone: "ok", word: "Fine" }
    case "unreachable":
      return { tone: "bad", word: "Can't be reached" }
    case "no_permission":
      return { tone: "bad", word: "No permission" }
    case "fault":
      return { tone: "bad", word: "Does not answer" }
    case "stopped":
      return { tone: p.at ? "bad" : "idle", word: "Turned off" }
    case "absent":
      return { tone: "idle", word: "No Docker" }
    default:
      return { tone: "idle", word: "Connecting" }
  }
}

// countText is what runs there. Without an answer nobody knows that now.
export function countText(p: PlaceInfo): string {
  if (p.status.health !== "healthy") return ""
  const { running, stopped } = p.containers
  return running + stopped === 0 ? "No containers" : `${running} running`
}

// placeLine is the same with the trouble, for a row with one line.
export function placeLine(p: PlaceInfo): string {
  const s = placeState(p)
  return [countText(p), s.word !== "Fine" && s.word].filter(Boolean).join(", ")
}

// sortPlaces: this computer first, then the servers by name. A list to pick
// from does not jump about when one gets into trouble.
export const sortPlaces = (list: PlaceInfo[]) => [...list].sort((a, b) => Number(!!a.at) - Number(!!b.at) || a.at.localeCompare(b.at))

export const worstPlace = (list: PlaceInfo[]) => [...list].sort((a, b) => byTone(placeState(a).tone, placeState(b).tone))[0]

// findPlaces are those whose name has every word of q.
export function findPlaces(list: PlaceInfo[], q: string): PlaceInfo[] {
  const words = q.toLowerCase().split(/\s+/).filter(Boolean)
  return list.filter((p) => words.every((w) => placeTitle(p).toLowerCase().includes(w)))
}

// So many can be taken in at a glance.
export const manyPlaces = 7

// ---- adding one

// AddFailure is why a server could not be added, and what to do: a command
// to run (where: on the server, or in a terminal here), or a page.
export type AddFailure = {
  title: string
  text: string
  // What ssh or Docker said, word for word.
  said?: string
  command?: string
  where?: "server" | "terminal"
  link?: { label: string; href: string }
}

export function addFailure(e: unknown, host: Pick<HostStatus, "name" | "user" | "hostname">): AddFailure {
  const said = e instanceof Error ? sentence(e.message) : String(e)
  const { name } = host
  switch (errorCode(e)) {
    case "ssh":
      return { title: `ferrybox can't log in to ${name}`, text: "Try it in a terminal. Once ssh logs in there without a question, it works here too.", said, command: sshCommand(name), where: "terminal", link: { label: `Open ${name}`, href: hostPath(name) } }
    case "needs_password":
      return { title: `${name} asks for a password`, text: "ferrybox keeps this connection open in the background, where nobody can type one. Put a key on the server, then try again.", link: { label: "Set up a key", href: hostPath(name) } }
    case "host_key":
      return { title: `The key of ${name} is not known, or it changed`, text: "Log in once in a terminal, compare the fingerprint that ssh shows with the server's, and accept it. If it changed and you don't know why, stop: it may be another server.", said, command: sshCommand(name), where: "terminal" }
    case "no_docker":
      return {
        title: `There is no Docker on ${name}`,
        text: canSetUp(host) ? "Server setup can install it. Then come back here." : "Install it there, then try again.",
        link: canSetUp(host) ? { label: "Open server setup", href: setupPath(name) } : undefined,
      }
    case "no_permission":
      return {
        title: `${host.user || "The user"} may not use Docker on ${name}`,
        text: "Run this on the server. The group counts from the next login, so log out there and in again, then try again here. Who is in this group can do anything on that server, as root can.",
        command: permissionCommand(host.user),
        where: "server",
      }
    case "old_docker":
      return { title: `Docker on ${name} is too old`, text: "ferrybox needs Docker 25 or newer (API 1.44). Update it there, then try again.", said }
    default:
      return { title: `${name} was not added`, text: said }
  }
}

// hostsToAdd are ssh's hosts that can have a Docker, those that are added
// already last.
export function hostsToAdd(hosts: HostStatus[], places: PlaceInfo[], q = ""): { host: HostStatus; added: boolean }[] {
  const words = q.toLowerCase().split(/\s+/).filter(Boolean)
  const has = new Set(places.map((p) => p.at))
  return hosts
    .filter((h) => !h.shadowed && canSetUp(h) && words.every((w) => `${h.name} ${h.hostname} ${h.group ?? ""}`.toLowerCase().includes(w)))
    .map((host) => ({ host, added: has.has(host.name) }))
    .sort((a, b) => Number(a.added) - Number(b.added) || a.host.name.localeCompare(b.host.name))
}

// addPath opens "Add a server", with this host picked.
export const addPath = (host?: string) => `${overviewPath}?new=server${host ? `&host=${encodeURIComponent(host)}` : ""}`

// forgetPlace drops all that is known here of a server that was removed: one
// that is added again under its name begins anew.
export function forgetPlace(at: string) {
  queryCache.drop((key) => key.startsWith("/v1/docker") && placeOf(key) === at)
  if (lastPlace() === at) rememberPlace("")
}

// ---- the command box

export function placeCommands(cache: QueryCache): CommandItem[] {
  const places = cache.state<PlaceList>(placesKey).data?.places
  if (!places) return []
  return [
    ...places
      .filter((p) => p.at)
      .map((p) => ({ id: `docker-place:${p.at}`, group: "Docker", label: `Docker on ${p.at}`, hint: placeLine(p) || undefined, keywords: ["containers", "server"], icon: ContainerIcon, href: atPlace(p.at, overviewPath) })),
    { id: "act:docker-server", group: "Actions", label: "Add a server to Docker", icon: ContainerIcon, keywords: ["containers", "ssh", "host"], href: addPath() },
  ]
}

registerCommandProvider("docker-places", placeCommands)
