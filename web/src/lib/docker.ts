// What the Docker pages say about what the daemon answers: which containers
// run, what needs a look, why nothing can be done now, and what a chart shows.
// No React in here (bun test drives this).

import { ContainerIcon } from "lucide-react"

import type { Values } from "@/lib/chart"
import { registerCommandProvider } from "@/lib/commands"
import { cleanupPath, containerPath, placeAt, type Acted, type Container, type ContainerList, type ContainerState, type DockerHealth, type DockerStatus, type Machine, type Series } from "@/lib/docker-api"
import { atPlace, pageAt, placeName, placeOf } from "@/lib/docker-place"
import { clockText, dateTime, sentence, timeAgo } from "@/lib/format"
import { byTone, type Tone } from "@/lib/tone"

export const MB = 1024 ** 2
export const GB = 1024 ** 3

export function size(bytes: number): string {
  if (bytes >= GB) return `${(bytes / GB).toFixed(1).replace(/\.0$/, "")} GB`
  if (bytes >= MB) return `${Math.round(bytes / MB)} MB`
  return bytes === 0 ? "0" : `${Math.max(1, Math.round(bytes / 1024))} KB`
}
export const percent = (part: number, whole: number) => (whole ? Math.round((part / whole) * 100) : 0)
export const cpuText = (p: number) => `${p > 0 && p < 9.95 ? Number(p.toFixed(1)) : Math.round(p)}%`
export const cores = (n: number) => `${Number(n.toFixed(2))} ${n === 1 ? "core" : "cores"}`
export const inGB = (bytes: number) => String(Number((bytes / GB).toFixed(3)))

export function nameList(names: string[]): string {
  if (names.length < 2) return names.join("")
  return `${names.slice(0, -1).join(", ")} and ${names[names.length - 1]}`
}

// ---- Docker as a whole

// DockerView is the two answers every page is made from.
export type DockerView = {
  // Whose Docker it is: "" is this computer, else a server.
  place: string
  health: DockerHealth
  status?: DockerStatus
  containers: Container[]
  // When the list was read.
  at?: string
  machine?: Machine
  // Nothing is known yet.
  loading: boolean
}

export function viewOf(status: DockerStatus | undefined, list: ContainerList | undefined, place = ""): DockerView {
  const health = status?.health ?? list?.health ?? "checking"
  return {
    place,
    health,
    // A server's socket is one of ferrybox's own here: it says nothing about
    // the server.
    status: status && place ? { ...status, socket: "" } : status,
    containers: withOneShots(list?.containers ?? []),
    at: list?.at && Date.parse(list.at) > 0 ? list.at : undefined,
    machine: status?.machine ?? undefined,
    // Docker can answer before its first list is read.
    loading: !status || !list || health === "checking" || list.health === "checking",
  }
}

export const live = (v: DockerView) => v.health === "healthy" && !v.loading

// statesKnown: is each container's state true now? With Docker off nothing
// runs. When only the way to Docker is broken, the daemon reads the list
// inside the virtual machine, so one from after the break is true too. A
// server can't be looked into another way.
export function statesKnown(v: DockerView): boolean {
  if (live(v)) return true
  if (v.place) return false
  if (v.health === "stopped") return true
  return v.health === "unreachable" && !!v.at && !!v.status && Date.parse(v.at) >= Date.parse(v.status.since)
}

// starting: its machine is up already, and Docker in it is not ready yet.
export const starting = (v: DockerView) => v.health === "stopped" && !!v.status?.evidence.some((e) => e.ok && e.name === "The virtual machine runs")

// blocked is why nothing can be done to a container now.
export function blocked(v: DockerView): string | undefined {
  if (v.loading) return "Docker is still being read."
  switch (v.health) {
    case "healthy":
      return undefined
    case "stopped":
      return starting(v) ? "Docker is starting." : "Docker is turned off."
    case "absent":
      return "ferrybox found no Docker."
    case "no_permission":
      return `ferrybox may not use Docker on ${v.place}.`
    default:
      return v.place ? `Actions wait until Docker on ${v.place} answers again.` : "Actions wait until Docker answers again."
  }
}

// command is what helps, to be run on the server by its owner.
export type Trouble = { tone: Tone; title: string; body: string; command?: string }

export const permissionCommand = (user?: string) => `sudo usermod -aG docker ${user && /^[\w.-]+$/.test(user) ? user : "$USER"}`

// serverTrouble is the same for a server: since when, why, and how old the
// list is.
function serverTrouble(v: DockerView, now: number, user?: string): Trouble | undefined {
  const s = v.status!
  const why = s.why ? `${sentence(s.why).replace(/\.?$/, ".")} ` : ""
  const since = `Since ${asOf(s.since, now)}, ${timeAgo(s.since, now)}.`
  const old = v.at ? ` What you see here is the last known list, from ${asOf(v.at, now)}.` : ""
  switch (v.health) {
    case "unreachable":
      return { tone: "bad", title: `${v.place} can't be reached`, body: `${since} ${why}Its containers don't need this connection, so they most likely still run.${old}` }
    case "fault":
      return { tone: "bad", title: `Docker on ${v.place} does not answer`, body: `${since} ${why}Nobody can tell which containers still run.${old}` }
    case "stopped":
      return { tone: "bad", title: `Docker on ${v.place} is turned off`, body: `${since} ${why}Its containers don't run until it is started there.${old}`, command: "sudo systemctl start docker" }
    case "no_permission":
      return {
        tone: "bad",
        title: `ferrybox may not use Docker on ${v.place}`,
        body: `${since} The user it logs in with is not in the docker group. Run this on ${v.place}, then connect again. Who is in this group can do anything there, as root can.${old}`,
        command: permissionCommand(user),
      }
    default:
      return undefined
  }
}

// asOf is the moment of the last reading: the time, with the day when that
// was not today.
export const asOf = (iso: string, now = Date.now()) => (new Date(iso).toDateString() === new Date(now).toDateString() ? clockText(iso) : dateTime(iso))

// troubleOf is the one line above every Docker page while Docker does not
// answer. user is who ferrybox logs in as on a server.
export function troubleOf(v: DockerView, now = Date.now(), user?: string): Trouble | undefined {
  if (v.loading || !v.status) return undefined
  if (v.place) return serverTrouble(v, now, user)
  const why = v.status.why ? sentence(v.status.why).replace(/\.?$/, ".") : ""
  const from = v.at ? ` What you see here is from ${asOf(v.at, now)}.` : ""
  switch (v.health) {
    case "unreachable":
      return { tone: "bad", title: "Docker can't be reached", body: `Its containers are still running. Only the connection from ${placeName("")} to Docker broke, ${timeAgo(v.status.since, now)}.${from}` }
    case "fault":
      return {
        tone: "bad",
        title: v.status.provider === "colima" ? "Docker has stopped working" : "Docker does not answer",
        body: `${why} Nobody can tell which containers still run.${from}`.trim(),
      }
    case "stopped":
      if (starting(v)) return { tone: "idle", title: "Docker is starting", body: "Its virtual machine runs, and Docker in it is not ready yet." }
      return { tone: "idle", title: "Docker is turned off", body: v.status.provider === "colima" ? "Start Colima to use your containers." : `${why} Start it to use your containers.`.trim() }
    default:
      return undefined
  }
}

// homeOf is the user's home folder on this computer, as one of ferrybox's own
// paths shows it: a "~" in a form is not known to the daemon.
export function homeOf(paths: (string | undefined)[]): string | undefined {
  for (const p of paths) {
    const m = p && /^(\/(?:Users|home)\/[^/]+|\/root)\//.exec(p)
    if (m) return m[1]
  }
  return undefined
}

// ---- one container

export const stateTone: Record<ContainerState, Tone> = { running: "ok", stopped: "idle", restarting: "bad", unhealthy: "warn", paused: "idle" }
export const stateWord: Record<ContainerState, string> = { running: "Running", stopped: "Stopped", restarting: "Restarting", unhealthy: "Unhealthy", paused: "Paused" }

// isUp: it runs, well or not. One that keeps restarting does not count, nor
// one that is paused.
export const isUp = (c: Container) => c.state === "running" || c.state === "unhealthy"
export const countUp = (list: Container[]) => list.filter(isUp).length

// isFinished: it was to run once, such as a migration, and did. That is no
// container that is off, and no trouble.
export const isFinished = (c: Container) => c.state === "stopped" && c.exit === 0 && !!c.one_shot
export const isOff = (c: Container) => c.state === "stopped" && !isFinished(c)

// withOneShots finds those that ran once where the daemon does not say: what
// ended well, and is not to start again, before something that needs it
// began. One that somebody stopped ended after that.
function withOneShots(all: Container[]): Container[] {
  const once = (c: Container) =>
    c.state === "stopped" && c.exit === 0 && (c.restart === "no" || c.restart === "on-failure") && all.some((o) => isUp(o) && o.project === c.project && o.depends_on.includes(c.name) && Date.parse(o.since) >= Date.parse(c.since))
  return all.map((c) => (c.one_shot === undefined && once(c) ? { ...c, one_shot: true } : c))
}

export const wordOf = (c: Container) => (isFinished(c) ? "Finished" : stateWord[c.state])

// runningText is the same as one figure of all that should run.
export function runningText(list: Container[]): string {
  const done = list.filter(isFinished).length
  const n = list.length - done
  return `${countUp(list)} of ${n === 1 ? "1 container" : `${n} containers`} running${done ? `, ${done} finished` : ""}`
}

// tally is how many are in which state: "8 running, 1 finished".
export function tally(list: Container[]): string {
  const n = (word: string, has: (c: Container) => boolean) => {
    const many = list.filter(has).length
    return many ? `${many} ${word}` : ""
  }
  return [n("running", isUp), n("restarting", (c) => c.state === "restarting"), n("paused", (c) => c.state === "paused"), n("stopped", isOff), n("finished", isFinished)].filter(Boolean).join(", ")
}

// imageParts takes an image apart: where it is from, its name, and the tag
// that says which version it is.
export function imageParts(image: string): { from: string; name: string; tag: string } {
  const [ref, digest] = image.split("@")
  const slash = ref.lastIndexOf("/")
  const colon = ref.indexOf(":", slash + 1)
  const end = colon < 0 ? ref.length : colon
  return { from: ref.slice(0, slash + 1), name: ref.slice(slash + 1, end), tag: colon < 0 ? (digest ? digest.replace(/^(sha256:)?(.{12}).*$/, "$2") : "") : ref.slice(colon + 1) }
}

export const memNow = (c: Container) => c.usage?.memory ?? 0
export const cpuNow = (c: Container) => c.usage?.cpu ?? 0

export const portText = (p: { host?: number; protocol: string }) => `${p.host}${p.protocol === "udp" ? "/udp" : ""}`
// published are the ports of this computer that lead into it, each once.
export const published = (c: Container) => [...new Set(c.ports.filter((p) => p.host).map(portText))]

// From here on they are worth a word.
const bigLog = 500 * MB
const bigWritten = GB
const nearLimit = 90
const diskFull = 85

const logText = (c: Container) => `${size(c.log_size ?? 0)}${c.log_cap ? `, kept under ${size(c.log_cap)}` : ", with no size limit"}`

// Look is one thing that needs a look, and where to look.
export type Look = { id: string; tone: Tone; title: string; body: string; href: string }

// killedOften: once can be bad luck.
export const killedOften = (c: Container) => (c.mem_kills ?? 0) > 1

// containerLooks is trouble, or what will become it.
function containerLooks(c: Container, at = ""): Look[] {
  const out: Look[] = []
  const say = (id: string, tone: Tone, title: string, body: string, tab?: "logs") => out.push({ id: `${id}:${c.name}`, tone, title, body, href: containerPath(c.name, at, tab) })
  if (c.state === "restarting") say("restarting", "bad", `${c.name} keeps restarting`, c.restarts > 0 ? `It ended and started again ${c.restarts === 1 ? "once" : `${c.restarts} times`}` : "It keeps ending and starting again", "logs")
  if (c.state === "unhealthy") say("unhealthy", "warn", `${c.name} is unhealthy`, "Its own health check fails", "logs")
  if (killedOften(c)) say("kills", "warn", `${c.name} was killed for memory ${c.mem_kills} times`, `Killed ${c.mem_kills} times in 7 days, at its memory limit${c.mem_limit ? ` of ${size(c.mem_limit)}` : ""}`)
  if (c.mem_limit && percent(memNow(c), c.mem_limit) >= nearLimit) say("memory", "warn", `${c.name} is near its memory limit`, `It uses ${size(memNow(c))} of ${size(c.mem_limit)}`)
  if ((c.log_size ?? 0) >= bigLog) say("log", "warn", `The log of ${c.name} is large`, `Its log is ${logText(c)}`, "logs")
  return out
}

export const needsLook = (c: Container) => containerLooks(c).length > 0

// looksOf is everything that needs a look now, the worst first. While Docker
// does not answer nobody knows.
export function looksOf(v: DockerView): Look[] {
  if (!live(v)) return []
  const out = v.containers.flatMap((c) => containerLooks(c, v.place))
  const m = v.machine
  const full = m?.disk && m.disk_used !== undefined ? percent(m.disk_used, m.disk) : 0
  if (full >= diskFull) out.push({ id: "disk", tone: fullTone(full), title: v.place ? `The disk of ${v.place} is nearly full` : "Docker's disk is nearly full", body: `${size(m!.disk_used!)} of ${size(m!.disk!)} are used. See what can be freed`, href: atPlace(v.place, cleanupPath) })
  return out.sort((a, b) => byTone(a.tone, b.tone))
}

export const fullTone = (p: number): Tone => (p >= 90 ? "bad" : p >= 75 ? "warn" : "ok")

// Ended by "docker stop" (or its kill) is no failure.
const calmExits = [0, 137, 143]

// whyOf is what stands under a container's name.
export function whyOf(c: Container): string {
  return [
    ...containerLooks(c).map((l) => l.body),
    isFinished(c) && "It runs once, and ended well",
    c.state === "stopped" && c.exit !== undefined && !calmExits.includes(c.exit) && `It ended with exit code ${c.exit}`,
    c.written >= bigWritten && `It wrote ${size(c.written)} inside itself`,
  ]
    .filter(Boolean)
    .join(". ")
}

// neededBy is who depends on one of names and runs, or tries to.
export const neededBy = (all: Container[], names: string[]) => all.filter((c) => c.state !== "stopped" && !names.includes(c.name) && c.depends_on.some((d) => names.includes(d)))

// waves puts what a container needs before it: each wave can go once the one
// before is done. Those that need each other in a circle go last, together.
export function waves(list: Container[]): Container[][] {
  const out: Container[][] = []
  let left = list
  while (left.length) {
    const names = left.map((c) => c.name)
    const ready = left.filter((c) => !c.depends_on.some((d) => d !== c.name && names.includes(d)))
    out.push(ready.length ? ready : left)
    left = ready.length ? left.filter((c) => !ready.includes(c)) : []
  }
  return out
}

// ---- the list

type Filter = "all" | "trouble" | "running" | "stopped"
export const filters: { id: Filter; name: string; has: (c: Container) => boolean }[] = [
  { id: "all", name: "All", has: () => true },
  { id: "trouble", name: "Needs a look", has: needsLook },
  { id: "running", name: "Running", has: isUp },
  { id: "stopped", name: "Stopped", has: isOff },
]

// matches: q is in its name, project, image or ports.
export function matches(c: Container, q: string): boolean {
  const want = q.trim().toLowerCase()
  return !want || [c.name, c.project ?? "", c.image, ...published(c)].some((v) => v.toLowerCase().includes(want))
}

// Trouble first, what is off last.
const rank = (c: Container) => (c.state === "restarting" ? 0 : c.state === "unhealthy" ? 1 : needsLook(c) ? 2 : c.state === "running" ? 3 : isFinished(c) ? 5 : 4)

export type Group = { id: string; name: string; kind: "project" | "test" | "none"; all: Container[]; rows: Container[] }

// groupsOf: projects, the one in trouble first, then the test containers and
// what belongs to nothing. all of a group is there whatever rows are shown.
export function groupsOf(all: Container[], rows: Container[]): Group[] {
  const groups = new Map<string, Group>()
  for (const c of all) {
    const kind = c.temporary ? "test" : c.project ? "project" : "none"
    const id = kind === "project" ? `project-${c.project}` : kind
    const g = groups.get(id) ?? { id, kind, name: kind === "project" ? c.project! : kind === "test" ? "Test containers" : "Without a project", all: [], rows: [] }
    g.all.push(c)
    if (rows.includes(c)) g.rows.push(c)
    groups.set(id, g)
  }
  const kinds = ["project", "test", "none"]
  const worst = (g: Group) => Math.min(...g.rows.map(rank))
  return [...groups.values()]
    .filter((g) => g.rows.length)
    .map((g) => ({ ...g, rows: g.rows.sort((a, b) => rank(a) - rank(b) || a.name.localeCompare(b.name)) }))
    .sort((a, b) => kinds.indexOf(a.kind) - kinds.indexOf(b.kind) || worst(a) - worst(b) || a.name.localeCompare(b.name))
}

// ---- limits

const smallMem = [128 * MB, 256 * MB, 512 * MB, 768 * MB, GB]
// memFor is a quarter over the most it used, on a round step.
export const memFor = (peak: number) => smallMem.find((v) => v >= peak * 1.25) ?? Math.ceil((peak * 1.25) / (GB / 2) - 0.01) * (GB / 2)

// suggestMemory is a limit that fits what it used; none before it was
// measured.
export function suggestMemory(c: Container, machine: Machine | undefined): number | undefined {
  const peak = Math.max(c.mem_peak, memNow(c))
  return peak > 0 ? Math.min(memFor(peak), machine?.memory ?? Infinity) : undefined
}

// The least a form takes: a bit over what Docker does.
export const least = { memory: 0.01 * GB, cpus: 0.01 }
export const memoryFits = (bytes: number, m: Machine | undefined) => bytes >= least.memory && bytes <= (m?.memory ?? Infinity)
export const cpusFit = (n: number, m: Machine | undefined) => n >= least.cpus && n <= (m?.cpus ?? Infinity)
export const memoryRange = (m: Machine | undefined) => (m ? `Between 0.01 and ${inGB(m.memory)} GB` : "0.01 GB or more")
export const cpusRange = (m: Machine | undefined) => (m ? `Between 0.01 and ${m.cpus}` : "0.01 or more")

// ---- charts

export type Metric = "memory" | "cpu"

// Drawn is a series as the chart takes it. The last step is still going on:
// when nothing was measured in it yet, that is no gap.
type Drawn = { values: Values; from: number; to: number }

export function drawn(s: Series, metric: Metric): Drawn {
  const all = s[metric]
  const values = all.length > 1 && all[all.length - 1] === null ? all.slice(0, -1) : all
  const from = Date.parse(s.from)
  return { values, from, to: from + Math.max(1, values.length - 1) * s.step * 1000 }
}

// gapOf says what a moment without a value was. When the machine was measured
// then, Docker was there and the container did not run.
export function gapOf(at: number, machine: Series | undefined): string {
  const i = machine ? Math.floor((at - Date.parse(machine.from)) / (machine.step * 1000)) : -1
  return machine && machine.memory[Math.min(i, machine.memory.length - 1)] != null ? "It did not run" : "Not measured"
}

// ---- the cache

// dockerChanged are the keys to ask again after something was done, of the
// page's place: not the histories. usePlace has them of one place.
export const dockerChanged = (key: string) => placeAt(pageAt()).changed(key)

// withActed is c after an action, before the daemon's list has it.
export function withActed<T extends Container>(c: T, a: Acted): T {
  if (c.id !== a.id && c.name !== a.name) return c
  const off = a.state === "stopped" || a.since !== c.since
  return { ...c, id: a.id, state: a.state, since: a.since, exit: a.exit ?? undefined, restarts: a.restarts, usage: off ? null : c.usage, mem_limit: a.mem_limit || undefined, cpu_limit: a.cpu_limit || undefined }
}

// Every place that was looked at has its containers here.
registerCommandProvider("docker-containers", (cache) =>
  cache.data<ContainerList>((key) => key.split("?")[0] === placeAt("").keys.containers).flatMap(({ key, data }) => {
    const at = placeOf(key)
    return data.containers.map((c) => ({
      id: `container:${at}:${c.name}`,
      group: "Containers",
      label: c.name,
      hint: [c.project ?? c.image, at].filter(Boolean).join(", "),
      keywords: ["docker", "container", c.image, ...published(c)],
      icon: ContainerIcon,
      href: containerPath(c.name, at),
    }))
  })
)
