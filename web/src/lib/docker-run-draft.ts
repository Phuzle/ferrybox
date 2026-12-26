// What is filled in to run a container: where it comes from (an image, a
// pasted command, another container), what is wrong with it, and what is sent
// to the daemon or copied as a command.

import { blocked, cpusFit, cpusRange, GB, inGB, memFor, memoryFits, memoryRange, portText, type DockerView } from "@/lib/docker"
import type { Container, ContainerSetup, DockerImage, Machine, RestartRule, RunRequest } from "@/lib/docker-api"
import { joinWords, openToAll, splitWords, type RunCommand, type RunSpec } from "@/lib/docker-run-command"
import { isSecret } from "@/lib/docker-run-env"
import { inTerminal, unsafeFolder } from "@/lib/docker-run-safety"
import { thisComputer } from "@/lib/platform"

export type PortRow = { id: string; host: string; inside: string }
// missing: a value that was not copied and has to be filled in.
export type EnvRow = { id: string; name: string; value: string; missing?: boolean }
export type MountRow = { id: string; volume: boolean; from: string; to: string; readOnly: boolean }

// What was not touched is undefined, and follows the image.
export type Draft = {
  image: string
  name: string
  // What a name is made from, when not from the image.
  base?: string
  ports?: PortRow[]
  shared: boolean
  env: EnvRow[]
  mounts: MountRow[]
  memory?: string // GB
  cpus?: string
  restart: RestartRule
  tries?: number
  temporary: boolean
  command: string
  network: string // empty: Docker's own
}
export type Filled = Draft & Required<Pick<Draft, "ports" | "memory" | "cpus">>

export const emptyDraft: Draft = { image: "", name: "", shared: false, env: [], mounts: [], restart: "no", temporary: false, command: "", network: "" }

let rows = 0
export const rowId = () => `row-${++rows}`

// ---- what there is already

// Here is what the form goes by. setups are those of the containers that were
// read so far.
export type Here = {
  containers: Container[]
  machine?: Machine
  images: DockerImage[]
  setups: ReadonlyMap<string, ContainerSetup>
  // The home folder that "~" stands for.
  home?: string
  // Why nothing can be run now.
  why?: string
}

export const hereOf = (v: DockerView, images: DockerImage[], setups: Here["setups"], home: string | undefined): Here => ({ containers: v.containers, machine: v.machine, images, setups, home, why: blocked(v) })

// takenBy is the container that uses a port of this computer now. Other
// programs are only found when it runs.
export function takenBy(port: string, udp: boolean, h: Here): string | undefined {
  const want = portText({ host: Number(port), protocol: udp ? "udp" : "tcp" })
  return h.containers.find((c) => c.state !== "stopped" && c.ports.some((p) => p.host && portText(p) === want))?.name
}
export function freePort(from: number, udp: boolean, h: Here, used: string[] = []): string {
  let n = from
  while (n < 65535 && (takenBy(String(n), udp, h) || used.includes(String(n)))) n++
  return String(n)
}
// Ports below 1024 are often kept for the system: 80 becomes 8080.
const onHost = (inside: number) => (inside < 1024 ? 8000 + inside : inside)

const builtIn = ["bridge", "host", "none"]
const networksIn = (s: ContainerSetup) => s.networks.map((n) => n.name).filter((n) => !builtIn.includes(n))
export const networksOf = (h: Here) => [...new Set([...h.setups.values()].flatMap(networksIn))].sort()
export const onNetwork = (network: string, h: Here) => h.containers.filter((c) => h.setups.get(c.name)?.networks.some((n) => n.name === network)).map((c) => c.name)

// Docker names a volume without a name with 64 digits.
const nameless = (volume: string) => /^[0-9a-f]{64}$/.test(volume)
const volumesIn = (s: ContainerSetup | undefined) => (s?.mounts ?? []).filter((m) => m.type === "volume").map((m) => m.source)
export const volumesOf = (h: Here) => [...new Set([...h.setups.values()].flatMap(volumesIn))].filter((v) => !nameless(v)).sort()
export const volumeUsers = (volume: string, h: Here) => h.containers.filter((c) => c.state !== "stopped" && volumesIn(h.setups.get(c.name)).includes(volume)).map((c) => c.name)

function unused(name: string, taken: string[]): string {
  let n = 2
  if (!taken.includes(name)) return name
  while (taken.includes(`${name}-${n}`)) n++
  return `${name}-${n}`
}

const short = (image: string) => image.replace(/^(docker\.io|index\.docker\.io)\//, "").replace(/^library\//, "").replace(/@sha256:.*$/, "")
// repoOf is an image without its version.
const repoOf = (image: string) => short(image).replace(/:[^:/]*$/, "")
const full = (image: string) => (/:[^:/]*$/.test(short(image)) ? short(image) : `${short(image)}:latest`)
export const imageOf = (image: string, h: Here) => (image ? h.images.find((i) => full(i.name) === full(image)) : undefined)

// nameFor is the name it gets when none is given.
export function nameFor(image: string, h: Here, base?: string): string {
  const own = (repoOf(image).split("/").pop() || "").replace(/[^\w.-]/g, "").replace(/^[^a-zA-Z0-9]+/, "")
  return unused(base ?? (own.length > 1 ? own : "container"), h.containers.map((c) => c.name))
}

// limitsFor: what the same image needed here before, else enough for most.
export function limitsFor(image: string, h: Here): { memory: number; cpus: number; why: string } {
  const peak = Math.max(0, ...h.containers.filter((c) => image && repoOf(c.image) === repoOf(image)).map((c) => c.mem_peak))
  return {
    memory: Math.min(peak ? memFor(peak) : GB, h.machine?.memory ?? Infinity),
    cpus: Math.min(2, h.machine?.cpus ?? 2),
    why: peak ? "Enough for what this image used here before." : "Enough for most.",
  }
}

// ---- filling in

export const insideOf = (inside: string) => {
  const m = /^\s*(\d{1,5})(?:\/(tcp|udp))?\s*$/i.exec(inside)
  return m && Number(m[1]) >= 1 && Number(m[1]) <= 65535 ? { port: Number(m[1]), udp: m[2]?.toLowerCase() === "udp" } : undefined
}
const insideText = (port: number, udp: boolean) => `${port}${udp ? "/udp" : ""}`

// fill puts in what the image suggests, where nothing was typed. look is the
// image to go by: not each letter of one that is being typed.
export function fill(d: Draft, look: string, h: Here): Filled {
  const limits = limitsFor(look, h)
  return {
    ...d,
    ports: d.ports ?? (imageOf(look, h)?.ports ?? []).map((p) => ({ id: `image-${p.container}-${p.protocol}`, host: String(onHost(p.container)), inside: insideText(p.container, p.protocol === "udp") })),
    memory: d.memory ?? inGB(limits.memory),
    cpus: d.cpus ?? String(limits.cpus),
  }
}

export function fromCommand(c: RunCommand, h: Here): Draft {
  const { spec } = c
  const used = spec.ports.flatMap((p) => (p.host ? [String(p.host)] : []))
  const ports = spec.ports.map((p) => {
    const host = String(p.host ?? freePort(onHost(p.inside), !!p.udp, h, used))
    if (!p.host) used.push(host)
    return { id: rowId(), host, inside: insideText(p.inside, !!p.udp) }
  })
  const volumes = volumesOf(h)
  return {
    image: spec.image,
    name: spec.name ?? "",
    // -P is every port of the image, which is what is filled in anyway.
    ports: spec.allPorts && !ports.length ? undefined : ports,
    // Open to others only when the command says so for each of them.
    shared: spec.ports.length > 0 && spec.ports.every((p) => p.ip !== undefined && openToAll(p)),
    env: spec.env.map((e) => ({ id: rowId(), name: e.name, value: e.value ?? "", missing: e.value === undefined })),
    mounts: spec.mounts.map((m) => {
      const from = m.volume && !m.from ? unused(`${spec.name ?? nameFor(spec.image, h)}-data`, volumes) : m.from
      volumes.push(from)
      return { id: rowId(), volume: m.volume, from, to: m.to, readOnly: !!m.readOnly }
    }),
    memory: spec.memory ? inGB(spec.memory) : undefined,
    cpus: spec.cpus ? String(spec.cpus) : undefined,
    restart: spec.restart,
    tries: spec.tries,
    temporary: false,
    command: joinWords(spec.command),
    network: spec.network ?? "",
  }
}

// notesOf is what a pasted command did not bring along.
export function notesOf(c: RunCommand): string[] {
  const { spec } = c
  const notes: string[] = []
  if (c.left.length) notes.push(`Left out, as there is no place for it here: ${c.left.join(", ")}`)
  if (c.envFiles.length) notes.push(`ferrybox can't read ${c.envFiles.join(", ")} from here. Paste its text under Environment.`)
  if (c.shell.length) notes.push(`A terminal fills in ${c.shell.join(", ")}. Put the real value there.`)
  if (spec.ports.some((p) => p.ip === undefined)) notes.push(`Its ports are open to ${thisComputer} only. In a terminal, other computers could reach them too.`)
  else if (spec.ports.some((p) => p.ip !== "127.0.0.1" && p.ip !== "::1" && !(openToAll(p) && spec.ports.every(openToAll)))) notes.push(`It opens some ports on other addresses. Here they are open to ${thisComputer} only.`)
  if (!spec.memory) notes.push("It sets no memory limit, so one is filled in.")
  if (spec.mounts.some((m) => m.volume && !m.from)) notes.push("A volume without a name got one, so that you find it again.")
  if (spec.interactive || spec.tty) notes.push("It runs in the background here.")
  if (spec.remove) notes.push("--rm is left out: it stays in the list after it ends, so that you can read its log.")
  if (c.others.length) notes.push(`Only the docker run command is used, not: ${c.others.join("; ")}`)
  return notes
}

// fromContainer is one like c. Its command stays the image's own: the daemon
// does not tell which part of it was given.
export function fromContainer(c: Container, setup: ContainerSetup | undefined, h: Here): Draft {
  const used: string[] = []
  const volumes = volumesOf(h)
  const base = c.name.replace(/-\d+$/, "")
  const seen = new Set<string>()
  const ports = c.ports.filter((p) => p.host && !seen.has(portText(p)) && seen.add(portText(p)))
  return {
    ...emptyDraft,
    image: c.image,
    base,
    ports: ports.map((p) => {
      const udp = p.protocol === "udp"
      const host = freePort(p.host!, udp, h, used)
      used.push(host)
      return { id: rowId(), host, inside: insideText(p.container, udp) }
    }),
    // Open to others only when all of its ports were: the form has one answer.
    shared: ports.length > 0 && ports.every((p) => p.open),
    // PATH is the image's, always.
    env: (setup?.env ?? []).filter((e) => e.name !== "PATH").map((e) => ({ id: rowId(), name: e.name, value: e.hidden ? "" : e.value, missing: !!e.hidden })),
    mounts: (setup?.mounts ?? []).flatMap((m): MountRow[] => {
      if (m.type === "bind") return [{ id: rowId(), volume: false, from: m.source, to: m.target, readOnly: !!m.read_only }]
      if (m.type !== "volume") return []
      // A volume of its own: two databases on one break it.
      const from = unused(nameless(m.source) ? `${base}-data` : m.source, volumes)
      volumes.push(from)
      return [{ id: rowId(), volume: true, from, to: m.target, readOnly: !!m.read_only }]
    }),
    memory: c.mem_limit ? inGB(c.mem_limit) : undefined,
    cpus: c.cpu_limit ? String(c.cpu_limit) : undefined,
    restart: c.restart,
    temporary: !!c.temporary,
    network: (setup && networksIn(setup)[0]) ?? "",
  }
}

// ---- what is wrong

const blankPort = (p: PortRow) => !p.host.trim() && !p.inside.trim()
const blankEnv = (e: EnvRow) => !e.name.trim() && !e.value
const blankMount = (m: MountRow) => !m.from.trim() && !m.to.trim()

// empty: something is not filled in yet, which is said once one tries to run it.
type Problem = { text: string; empty?: boolean }
export type Problems = Record<string, Problem>

const imageName = /^[a-z0-9][a-z0-9._-]*(:\d+)?(\/[a-z0-9][a-z0-9._-]*)*(:\w[\w.-]{0,127})?(@sha256:[a-f0-9]{64})?$/
const dockerName = /^[a-zA-Z0-9][\w.-]{1,127}$/
const nameRule = "Two or more letters, numbers, dots, dashes or underscores"
const memoryOf = (d: Filled) => (d.memory.trim() ? Math.round(Number(d.memory) * GB) : undefined)
const cpusOf = (d: Filled) => (d.cpus.trim() ? Number(d.cpus) : undefined)
const targetOf = (to: string) => to.trim().replace(/(.)\/+$/, "$1")

// folderOf is a folder's whole path; none when it is not known.
function folderOf(from: string, h: Here): string | undefined {
  if (from.startsWith("/")) return from
  return h.home && /^~(\/|$)/.test(from) ? h.home + from.slice(1) : undefined
}

export function problemsOf(d: Filled, h: Here): Problems {
  const out: Problems = {}
  const say = (key: string, text: string, empty = false) => void (out[key] ??= { text, empty })
  const image = d.image.trim()
  if (!image) say("image", "Which image should it run?", true)
  else if (/^[^:@]*[A-Z]/.test(image)) say("image", "Image names have only small letters")
  else if (!imageName.test(image)) say("image", "This is not the name of an image, such as postgres:17")

  const name = d.name.trim()
  if (name && !dockerName.test(name)) say("name", nameRule)
  else if (h.containers.some((c) => c.name === name)) say("name", `There is a container named ${name} already`)

  const used = new Set<string>()
  for (const p of d.ports) {
    if (blankPort(p)) continue
    const inside = insideOf(p.inside)
    if (!p.inside.trim()) say(`${p.id}-inside`, "Which port in the container?", true)
    else if (!inside) say(`${p.id}-inside`, "In the container: a number from 1 to 65535")
    if (!p.host.trim()) say(`${p.id}-host`, `Which port on ${thisComputer}?`, true)
    else if (!/^\s*\d+\s*$/.test(p.host) || !insideOf(p.host)) say(`${p.id}-host`, `On ${thisComputer}: a number from 1 to 65535`)
    const key = `${Number(p.host)}${inside?.udp}`
    if (p.host.trim() && used.has(key)) say(`${p.id}-host`, `Port ${p.host.trim()} on ${thisComputer} is used twice here`)
    used.add(key)
  }

  const names = new Set<string>()
  for (const e of d.env) {
    if (blankEnv(e)) continue
    const n = e.name.trim()
    if (!n) say(`${e.id}-name`, "This value has no name", true)
    else if (/[\s=]/.test(n)) say(`${e.id}-name`, "A name has no spaces and no =")
    else if (names.has(n)) say(`${e.id}-name`, `${n} is set twice`)
    names.add(n)
  }

  const places = new Set<string>()
  for (const m of d.mounts) {
    if (blankMount(m)) continue
    const from = m.from.trim()
    const to = targetOf(m.to)
    if (m.volume) {
      if (!from) say(`${m.id}-from`, "What is the volume's name?", true)
      else if (!dockerName.test(from)) say(`${m.id}-from`, from.includes("/") ? "This is a folder, not a volume" : nameRule)
    } else if (!from) say(`${m.id}-from`, `Which folder of ${thisComputer}?`, true)
    else if (!folderOf(from, h)) say(`${m.id}-from`, h.home ? "Write the whole path, from / or ~/" : "Write the whole path, from /")
    else {
      const why = unsafeFolder(from)
      if (why) say(`${m.id}-from`, `${why} ${inTerminal}`)
    }
    if (!to) say(`${m.id}-to`, "Where in the container?", true)
    else if (!to.startsWith("/") || to === "/") say(`${m.id}-to`, "A path in the container, such as /data")
    else if (places.has(to)) say(`${m.id}-to`, `${to} is used twice`)
    places.add(to)
  }

  const memory = memoryOf(d)
  if (memory !== undefined && !memoryFits(memory, h.machine)) say("memory", memoryRange(h.machine))
  const cpus = cpusOf(d)
  if (cpus !== undefined && !cpusFit(cpus, h.machine)) say("cpus", cpusRange(h.machine))
  if (d.network === "none" && d.ports.some((p) => !blankPort(p))) say("network", "Without a network it can't have ports")
  if (!splitWords(d.command)) say("command", "A quote is never closed")
  return out
}

// ---- what comes of it

export function specOf(d: Filled, h: Here): RunSpec {
  return {
    image: d.image.trim(),
    name: d.name.trim() || nameFor(d.image.trim(), h, d.base),
    detach: true,
    ports: d.ports.flatMap((p) => {
      const inside = insideOf(p.inside)
      return inside ? [{ host: Number(p.host) || undefined, inside: inside.port, ...(inside.udp && { udp: true }), ...(!d.shared && { ip: "127.0.0.1" }) }] : []
    }),
    env: d.env.filter((e) => e.name.trim()).map((e) => ({ name: e.name.trim(), value: e.missing && !e.value ? undefined : e.value })),
    mounts: d.mounts.filter((m) => m.to.trim()).map((m) => ({ volume: m.volume, from: m.from.trim(), to: targetOf(m.to), readOnly: m.readOnly })),
    memory: memoryOf(d),
    cpus: cpusOf(d),
    restart: d.restart,
    tries: d.restart === "on-failure" ? d.tries : undefined,
    network: d.network || undefined,
    command: splitWords(d.command) ?? [],
  }
}

// requestOf is the same for the daemon: every field it knows, and no other.
export function requestOf(d: Filled, h: Here): RunRequest {
  const s = specOf(d, h)
  return {
    image: s.image,
    name: s.name!,
    ports: s.ports.map((p) => ({ host: p.host ?? 0, container: p.inside, protocol: p.udp ? "udp" : "tcp", open: d.shared })),
    env: Object.fromEntries(s.env.flatMap((e) => (e.value === undefined ? [] : [[e.name, e.value]]))),
    mounts: s.mounts.map((m) => ({ ...(m.volume ? { volume: m.from } : { folder: folderOf(m.from, h) ?? m.from }), target: m.to, ...(m.readOnly && { read_only: true }) })),
    memory: s.memory ?? 0,
    cpus: s.cpus ?? 0,
    restart: s.tries ? `${s.restart}:${s.tries}` : s.restart,
    temporary: d.temporary,
    command: s.command,
    network: s.network ?? "",
  }
}

// withoutSecrets: their names stay, so that a shell fills them in.
export function withoutSecrets(spec: RunSpec): { spec: RunSpec; left: string[] } {
  const secret = (e: RunSpec["env"][number]) => !!e.value && isSecret(e.name, e.value)
  return { spec: { ...spec, env: spec.env.map((e) => (secret(e) ? { name: e.name } : e)) }, left: spec.env.filter(secret).map((e) => e.name) }
}
