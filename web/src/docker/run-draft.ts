// What is filled in to run a container: where it comes from (an image, a
// pasted command, another container), what is wrong with it, and what is made
// of it.

import { groupsOf } from "@/docker/cleanup-data"
import { networkOf, ownCommand, setupOf } from "@/docker/container-details"
import { inGB } from "@/docker/container-limits"
import { GB, MB, type Container, type Restart } from "@/docker/data"
import { joinWords, openToAll, splitWords, type RunCommand, type RunPort, type RunSpec } from "@/docker/run-command"
import { isSecret } from "@/docker/run-env"
import { factsOf, limitsFor, repoOf } from "@/docker/run-images"
import { inTerminal, unsafeFolder } from "@/docker/run-safety"
import type { DockerState } from "@/docker/store"

export const runPath = "/docker/containers?new=run"
export const likePath = (name: string) => `${runPath}&like=${encodeURIComponent(name)}`

export type PortRow = { id: string; mac: string; inside: string }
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
  mounts?: MountRow[]
  memory?: string // GB
  cpus?: string
  restart: Restart
  tries?: number
  temporary: boolean
  command: string
  network: string // empty: its own
}
export type Filled = Draft & Required<Pick<Draft, "ports" | "mounts" | "memory" | "cpus">>

export const emptyDraft: Draft = { image: "", name: "", shared: false, env: [], restart: "no", temporary: false, command: "", network: "" }

let rows = 0
export const rowId = () => `row-${++rows}`

// ---- what this Mac has

// Other programs that use a port here, made up.
const programs: Record<string, string> = { 5000: "AirPlay", 7000: "AirPlay", 7499: "ferrybox" }

// takenBy is what uses a port of this Mac now.
export function takenBy(mac: string, udp: boolean, s: DockerState): string | undefined {
  const port = `${Number(mac)}${udp ? "/udp" : ""}`
  return s.containers.find((c) => c.state !== "stopped" && c.ports.includes(port))?.name ?? (udp ? undefined : programs[port])
}
export function freePort(from: number, udp: boolean, s: DockerState, used: string[] = []): string {
  let n = from
  while (n < 65535 && (takenBy(String(n), udp, s) || used.includes(String(n)))) n++
  return String(n)
}
// Ports below 1024 are often kept for the system: 80 becomes 8080.
const onMac = (inside: number) => (inside < 1024 ? 8000 + inside : inside)

export const networksOf = (s: DockerState) => [...new Set(s.containers.flatMap((c) => (c.project ? [networkOf(c)] : [])))].sort()
export const onNetwork = (network: string, s: DockerState) => s.containers.filter((c) => networkOf(c) === network).map((c) => c.name)

export function volumesOf(s: DockerState): string[] {
  const used = s.containers.flatMap((c) => setupOf(c).mounts.filter((m) => m.volume && m.from !== unnamed).map((m) => m.from))
  return [...new Set([...used, ...(groupsOf(s).find((g) => g.id === "volumes")?.items.map((i) => i.name) ?? [])])].sort()
}
const unnamed = "A volume without a name"
export const volumeUsers = (volume: string, s: DockerState) => s.containers.filter((c) => c.state !== "stopped" && setupOf(c).mounts.some((m) => m.volume && m.from === volume)).map((c) => c.name)

const unused = (name: string, taken: string[]) => {
  let n = 2
  if (!taken.includes(name)) return name
  while (taken.includes(`${name}-${n}`)) n++
  return `${name}-${n}`
}
// nameFor is the name it gets when none is given.
export const nameFor = (image: string, s: DockerState, base?: string) => unused(base ?? ((repoOf(image).split("/").pop() || "container").replace(/[^\w.-]/g, "").replace(/^[^a-zA-Z0-9]+/, "") || "container"), s.containers.map((c) => c.name))

// ---- filling in

export const insideOf = (inside: string) => {
  const m = /^\s*(\d{1,5})(?:\/(tcp|udp))?\s*$/i.exec(inside)
  return m && Number(m[1]) >= 1 && Number(m[1]) <= 65535 ? { port: Number(m[1]), udp: m[2]?.toLowerCase() === "udp" } : undefined
}

// fill puts in what the image suggests, where nothing was typed. look is the
// image to go by: not each letter of one that is being typed.
export function fill(d: Draft, look: string, s: DockerState): Filled {
  const f = look ? factsOf(look) : undefined
  const limits = limitsFor(look, s)
  return {
    ...d,
    ports: d.ports ?? (f?.ports ?? []).map((p) => ({ id: `image-${p}`, mac: String(onMac(insideOf(p)?.port ?? 0)), inside: p })),
    mounts: d.mounts ?? (f?.keeps ? [{ id: "image-data", volume: true, from: unused(`${d.name.trim() || nameFor(look, s, d.base)}-data`, volumesOf(s)), to: f.keeps, readOnly: false }] : []),
    memory: d.memory ?? inGB(limits.memory),
    cpus: d.cpus ?? String(limits.cpus),
  }
}

export function fromCommand(c: RunCommand, s: DockerState): Draft {
  const { spec } = c
  const used = spec.ports.flatMap((p) => (p.mac ? [String(p.mac)] : []))
  const ports = spec.ports.map((p) => {
    const mac = String(p.mac ?? freePort(onMac(p.inside), !!p.udp, s, used))
    if (!p.mac) used.push(mac)
    return { id: rowId(), mac, inside: `${p.inside}${p.udp ? "/udp" : ""}` }
  })
  return {
    image: spec.image,
    name: spec.name ?? "",
    // -P is every port of the image, which is what is filled in anyway.
    ports: spec.allPorts && !ports.length ? undefined : ports,
    // Open to others only when the command says so for each of them.
    shared: spec.ports.length > 0 && spec.ports.every((p) => p.ip !== undefined && openToAll(p)),
    env: spec.env.map((e) => ({ id: rowId(), name: e.name, value: e.value ?? "", missing: e.value === undefined })),
    mounts: spec.mounts.map((m) => ({ id: rowId(), volume: m.volume, from: m.from, to: m.to, readOnly: !!m.readOnly })),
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
  if (spec.ports.some((p) => p.ip === undefined)) notes.push("Its ports are open to this Mac only. In a terminal, other computers could reach them too.")
  else if (spec.ports.some((p) => p.ip !== "127.0.0.1" && p.ip !== "::1" && !(openToAll(p) && spec.ports.every(openToAll)))) notes.push("It opens some ports on other addresses. Here they are open to this Mac only.")
  if (!spec.memory) notes.push("It sets no memory limit, so one is filled in.")
  if (spec.interactive || spec.tty) notes.push("It runs in the background here. Its page can open a terminal in it.")
  if (spec.remove) notes.push("--rm is left out: it stays in the list after it ends, so that you can read its log.")
  if (c.others.length) notes.push(`Only the docker run command is used, not: ${c.others.join("; ")}`)
  return notes
}

export function fromContainer(c: Container, s: DockerState): Draft {
  const setup = setupOf(c)
  const exposed = factsOf(c.image)?.ports ?? []
  const made: RunPort[] = setup.ports ?? c.ports.map((p, i) => ({ mac: Number(p), inside: Number(exposed.includes(p) ? p : (exposed[i] ?? p)) }))
  const used: string[] = []
  const volumes = volumesOf(s)
  return {
    ...emptyDraft,
    image: c.image,
    base: c.name.replace(/-\d+$/, ""),
    ports: made.map((p) => {
      const mac = freePort(p.mac ?? onMac(p.inside), !!p.udp, s, used)
      used.push(mac)
      return { id: rowId(), mac, inside: `${p.inside}${p.udp ? "/udp" : ""}` }
    }),
    shared: !!c.shared,
    env: setup.env.map((e) => ({ id: rowId(), name: e.name, value: e.value ?? "", missing: e.value === undefined })),
    // A volume of its own: two databases on one break it.
    mounts: setup.mounts.map((m) => {
      if (!m.volume || m.from === unnamed) return { id: rowId(), volume: m.volume, from: m.volume ? "" : m.from, to: m.to, readOnly: !!m.readOnly }
      const from = unused(m.from, volumes)
      volumes.push(from)
      return { id: rowId(), volume: true, from, to: m.to, readOnly: !!m.readOnly }
    }),
    memory: c.memLimit ? inGB(c.memLimit) : undefined,
    cpus: c.cpuLimit ? String(c.cpuLimit) : undefined,
    restart: c.restart,
    temporary: !!c.temporary,
    command: setup.command === ownCommand ? "" : setup.command,
    network: networkOf(c) === "bridge" ? "" : networkOf(c),
  }
}

// ---- what is wrong

const blankPort = (p: PortRow) => !p.mac.trim() && !p.inside.trim()
const blankEnv = (e: EnvRow) => !e.name.trim() && !e.value
const blankMount = (m: MountRow) => !m.from.trim() && !m.to.trim()

// empty: something is not filled in yet, which is said once one tries to run it.
export type Problem = { text: string; empty?: boolean }
export type Problems = Record<string, Problem>

const imageName = /^[a-z0-9][a-z0-9._-]*(:\d+)?(\/[a-z0-9][a-z0-9._-]*)*(:\w[\w.-]{0,127})?(@sha256:[a-f0-9]{64})?$/
const memoryOf = (d: Filled) => (d.memory.trim() ? Math.round(Number(d.memory) * GB) : undefined)
const cpusOf = (d: Filled) => (d.cpus.trim() ? Number(d.cpus) : undefined)

export function problemsOf(d: Filled, s: DockerState): Problems {
  const out: Problems = {}
  const say = (key: string, text: string, empty = false) => void (out[key] ??= { text, empty })
  const image = d.image.trim()
  if (!image) say("image", "Which image should it run?", true)
  else if (/^[^:@]*[A-Z]/.test(image)) say("image", "Image names have only small letters")
  else if (!imageName.test(image)) say("image", "This is not the name of an image, such as postgres:17")

  const name = d.name.trim()
  if (name && !/^[a-zA-Z0-9][\w.-]+$/.test(name)) say("name", "Two or more letters, numbers, dots, dashes or underscores")
  else if (s.containers.some((c) => c.name === name)) say("name", `There is a container named ${name} already`)

  const used = new Set<string>()
  for (const p of d.ports) {
    if (blankPort(p)) continue
    const inside = insideOf(p.inside)
    if (!p.inside.trim()) say(`${p.id}-inside`, "Which port in the container?", true)
    else if (!inside) say(`${p.id}-inside`, "In the container: a number from 1 to 65535")
    if (!p.mac.trim()) say(`${p.id}-mac`, "Which port on this Mac?", true)
    else if (!/^\s*\d+\s*$/.test(p.mac) || !insideOf(p.mac)) say(`${p.id}-mac`, "On this Mac: a number from 1 to 65535")
    const key = `${Number(p.mac)}${inside?.udp}`
    if (p.mac.trim() && used.has(key)) say(`${p.id}-mac`, `Port ${p.mac.trim()} on this Mac is used twice here`)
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
    const to = m.to.trim().replace(/(.)\/+$/, "$1")
    if (m.volume) {
      if (from && !/^[a-zA-Z0-9][\w.-]+$/.test(from)) say(`${m.id}-from`, from.includes("/") ? "This is a folder, not a volume" : "Two or more letters, numbers, dots, dashes or underscores")
    } else if (!from) say(`${m.id}-from`, "Which folder of this Mac?", true)
    else if (!/^(\/|~\/|~$)/.test(from)) say(`${m.id}-from`, "Write the whole path, from / or ~/")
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
  if (memory !== undefined && !(memory >= 16 * MB && memory <= s.vm.memory)) say("memory", `Between 0.02 and ${s.vm.memory / GB} GB`)
  const cpus = cpusOf(d)
  if (cpus !== undefined && !(cpus >= 0.1 && cpus <= s.vm.cpus)) say("cpus", `Between 0.1 and ${s.vm.cpus}`)
  if (d.network && !networksOf(s).includes(d.network)) say("network", `There is no network named ${d.network} on this Mac`)
  if (!splitWords(d.command)) say("command", "A quote is never closed")
  return out
}

// ---- what comes of it

export function specOf(d: Filled, s: DockerState): RunSpec {
  return {
    image: d.image.trim(),
    name: d.name.trim() || nameFor(d.image.trim(), s, d.base),
    detach: true,
    ports: d.ports.flatMap((p) => {
      const inside = insideOf(p.inside)
      return inside ? [{ mac: Number(p.mac) || undefined, inside: inside.port, ...(inside.udp && { udp: true }), ...(!d.shared && { ip: "127.0.0.1" }) }] : []
    }),
    env: d.env.filter((e) => e.name.trim()).map((e) => ({ name: e.name.trim(), value: e.missing && !e.value ? undefined : e.value })),
    mounts: d.mounts.filter((m) => m.to.trim()).map((m) => ({ volume: m.volume, from: m.from.trim(), to: m.to.trim(), readOnly: m.readOnly })),
    memory: memoryOf(d),
    cpus: cpusOf(d),
    restart: d.restart,
    tries: d.restart === "on-failure" ? d.tries : undefined,
    network: d.network || undefined,
    command: splitWords(d.command) ?? [],
  }
}

// withoutSecrets: their names stay, so that a shell fills them in.
export function withoutSecrets(spec: RunSpec): { spec: RunSpec; left: string[] } {
  const secret = (e: RunSpec["env"][number]) => !!e.value && isSecret(e.name, e.value)
  return { spec: { ...spec, env: spec.env.map((e) => (secret(e) ? { name: e.name } : e)) }, left: spec.env.filter(secret).map((e) => e.name) }
}

export function containerOf(d: Filled, s: DockerState, at: number): Container {
  const spec = specOf(d, s)
  const memory = (factsOf(spec.image)?.memory ?? 256 * MB) * 0.25
  const mem = Math.round(Math.min(memory, (spec.memory ?? Infinity) * 0.5))
  return {
    name: spec.name!,
    image: spec.image,
    state: "running",
    since: at,
    created: at,
    cpu: 3,
    cpuLimit: spec.cpus,
    mem,
    memPeak: Math.round(mem * 1.3),
    memLimit: spec.memory,
    netIn: 600,
    netOut: 300,
    disk: 48 * 1024,
    logSize: 4 * 1024,
    restart: spec.restart,
    ports: spec.ports.map((p) => `${p.mac}${p.udp ? "/udp" : ""}`),
    shared: d.shared && spec.ports.length > 0,
    temporary: d.temporary,
    setup: {
      command: spec.command.length ? joinWords(spec.command) : ownCommand,
      // A secret value goes to Docker and nowhere else.
      env: spec.env.filter((e) => e.value !== undefined).map((e) => (isSecret(e.name, e.value) ? { name: e.name } : e)),
      mounts: spec.mounts.map((m) => ({ ...m, from: m.from || unnamed })),
      network: spec.network ?? "bridge",
      ports: spec.ports,
    },
  }
}
