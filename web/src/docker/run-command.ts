// A `docker run` command as text, read and written. Nothing here runs it, asks
// a shell or knows this Mac: what only a shell could fill in is listed, and so
// is every option there is no place for.

export type RunPort = {
  // On this Mac; none when Docker is to pick one.
  mac?: number
  inside: number
  udp?: boolean
  // The address on this Mac it was given; none is Docker's own way, all.
  ip?: string
}
// No value: the command takes it from the shell it runs in.
export type RunEnv = { name: string; value?: string }
// from is empty for a volume without a name.
export type RunMount = { volume: boolean; from: string; to: string; readOnly?: boolean }
export type RunRestart = "no" | "on-failure" | "unless-stopped" | "always"

export type RunSpec = {
  image: string
  name?: string
  ports: RunPort[]
  // -P: every port the image names, each on one Docker picks.
  allPorts?: boolean
  env: RunEnv[]
  mounts: RunMount[]
  memory?: number // bytes
  cpus?: number
  restart: RunRestart
  // How often on-failure tries.
  tries?: number
  network?: string
  command: string[]
  detach?: boolean
  interactive?: boolean
  tty?: boolean
  // --rm
  remove?: boolean
}

export type RunCommand = {
  spec: RunSpec
  // --env-file: only the terminal can read these.
  envFiles: string[]
  // Gives the container power over the Mac or over Docker.
  unsafe: { option: string; why: string }[]
  // Options that are known to nobody here, or have no place in a RunSpec.
  left: string[]
  // Parts such as $(pwd) or $TOKEN, which a shell fills in.
  shell: string[]
  // Other commands in the same text.
  others: string[]
}

// ---- words, as a shell reads them

type Word = { text: string; shell: string[] }
type Shell = { commands: Word[][]; open: boolean }

// expansionAt is the $NAME, ${NAME}, $(command) or `command` that starts here.
function expansionAt(s: string, i: number): string | undefined {
  if (s[i] === "`") {
    const end = s.indexOf("`", i + 1)
    return end < 0 ? undefined : s.slice(i, end + 1)
  }
  const name = /^\$(?:[A-Za-z_]\w*|\{[^}\n]*\})/.exec(s.slice(i))
  if (name) return name[0]
  if (!s.startsWith("$(", i)) return undefined
  let depth = 0
  for (let j = i + 1; j < s.length; j++) {
    if (s[j] === "(") depth++
    else if (s[j] === ")" && --depth === 0) return s.slice(i, j + 1)
  }
  return undefined
}

function readShell(source: string): Shell {
  const s = source.replace(/\r\n?/g, "\n")
  const commands: Word[][] = [[]]
  let word: Word | undefined
  let open = false
  let i = 0
  const add = (text: string) => {
    word ??= { text: "", shell: [] }
    word.text += text
  }
  const endWord = () => {
    if (word) commands[commands.length - 1].push(word)
    word = undefined
  }
  const endCommand = () => {
    endWord()
    if (commands[commands.length - 1].length) commands.push([])
  }
  // expand takes a part only a shell knows as it is written.
  const expand = (): boolean => {
    const e = expansionAt(s, i)
    if (!e) return false
    add(e)
    word!.shell.push(e)
    i += e.length
    return true
  }
  while (i < s.length) {
    const ch = s[i]
    if (ch === "\\") {
      const gap = /^\\([ \t]*\n[ \t]*|[ \t]+|$)/.exec(s.slice(i))
      // The end of a line, also with spaces after it, or with the line break
      // lost on the way through a field of one line.
      if (s[i + 1] === "\n") i += 2
      else if (gap && (!word || gap[1].includes("\n"))) {
        endWord()
        i += gap[0].length
      } else {
        if (i + 1 < s.length) add(s[i + 1])
        i += 2
      }
    } else if (ch === "'") {
      const end = s.indexOf("'", i + 1)
      if (end < 0) open = true
      add(s.slice(i + 1, end < 0 ? undefined : end))
      i = end < 0 ? s.length : end + 1
    } else if (ch === '"') {
      add("")
      i++
      while (i < s.length && s[i] !== '"') {
        if (s[i] === "\\" && '"\\$`\n'.includes(s[i + 1] ?? " ")) {
          if (s[i + 1] !== "\n") add(s[i + 1])
          i += 2
        } else if ((s[i] !== "$" && s[i] !== "`") || !expand()) add(s[i++])
      }
      if (i >= s.length) open = true
      i++
    } else if ((ch === "$" || ch === "`") && expand()) {
      // expand has moved on.
    } else if (ch === "\n") {
      // An option on the next line belongs to this command: the backslash
      // before it got lost.
      if (/^\s*--?[A-Za-z]/.test(s.slice(i))) endWord()
      else endCommand()
      i++
    } else if (/\s/.test(ch)) {
      endWord()
      i++
    } else if (ch === "#" && !word) {
      while (i < s.length && s[i] !== "\n") i++
    } else if (";|&".includes(ch)) {
      endCommand()
      i++
    } else if (ch === ">" || (ch === "<" && !/^<[\w .-]+>/.test(s.slice(i)))) {
      // 2>&1, > file: where the output goes is not part of the command. A
      // <placeholder> is a word.
      if (word && /^\d$/.test(word.text)) word = undefined
      endWord()
      i += /^[<>]+&?[ \t]*[^\s;|&]*/.exec(s.slice(i))![0].length
    } else if (ch === "<") {
      const p = /^<[^>]+>/.exec(s.slice(i))![0]
      add(p)
      i += p.length
    } else {
      add(ch)
      i++
    }
  }
  endWord()
  return { commands: commands.filter((c) => c.length > 0), open }
}

// splitWords reads the words of a container's own command; undefined while a
// quote is open.
export function splitWords(text: string): string[] | undefined {
  const { commands, open } = readShell(text)
  return open ? undefined : commands.flat().map((w) => w.text)
}

const plain = /^[\w@%+=:,./-]+$/
// quote writes one word so that a shell reads it back as it is. ~/ stays open,
// as the shell has to fill it in.
export function quote(word: string): string {
  if (plain.test(word)) return word
  if (word.startsWith("~/")) return word === "~/" ? word : `~/${quote(word.slice(2))}`
  return `'${word.replaceAll("'", `'\\''`)}'`
}
export const joinWords = (words: string[]) => words.map(quote).join(" ")

// ---- the options docker run has

const short: Record<string, string> = { a: "attach", c: "cpu-shares", d: "detach", e: "env", h: "hostname", i: "interactive", l: "label", m: "memory", P: "publish-all", p: "publish", q: "quiet", t: "tty", u: "user", v: "volume", w: "workdir" }
const alias: Record<string, string> = { net: "network", "net-alias": "network-alias", "dns-opt": "dns-option" }
// These stand alone.
const switches = new Set("detach disable-content-trust help init interactive no-healthcheck oom-kill-disable privileged publish-all quiet read-only rm sig-proxy tty use-api-socket".split(" "))
// These take a value, so that the word after them is not the image.
const valued = new Set(
  "add-host annotation attach blkio-weight blkio-weight-device cap-add cap-drop cgroup-parent cgroupns cidfile cpu-count cpu-percent cpu-period cpu-quota cpu-rt-period cpu-rt-runtime cpu-shares cpus cpuset-cpus cpuset-mems detach-keys device device-cgroup-rule device-read-bps device-read-iops device-write-bps device-write-iops dns dns-option dns-search domainname entrypoint env env-file expose gpus group-add health-cmd health-interval health-retries health-start-interval health-start-period health-timeout hostname io-maxbandwidth io-maxiops ip ip6 ipc isolation kernel-memory label label-file link link-local-ip log-driver log-opt mac-address memory memory-reservation memory-swap memory-swappiness mount name network network-alias oom-score-adj pid pids-limit platform publish pull restart runtime security-opt shm-size stop-signal stop-timeout storage-opt sysctl tmpfs ulimit user userns uts volume volume-driver volumes-from workdir".split(" ")
)
// docker's own options, before "run".
const valuedBefore = new Set(["--config", "-c", "--context", "-H", "--host", "-l", "--log-level", "--tlscacert", "--tlscert", "--tlskey"])

const takesOver = "It gives the container control of the machine Docker runs on."
const outOfItsBox = "It lets the container see or change what runs outside of it."
// unsafeOption is why an option is not one for a web page.
function unsafeOption(name: string, value: string): string | undefined {
  if (name === "privileged") return takesOver
  if (name === "use-api-socket") return "It hands Docker itself to the container, and with it every other container."
  if (name === "cap-add" || name === "device" || name === "device-cgroup-rule") return outOfItsBox
  if (name === "network" && /^(name=)?host$/.test(value)) return "It takes away the wall between the container and the network of the machine Docker runs on."
  if (["pid", "ipc", "uts", "userns", "cgroupns"].includes(name) && value === "host") return outOfItsBox
  if (name === "security-opt" && /unconfined|disable|no-new-privileges[:=]false/.test(value)) return "It turns off a protection of Docker."
  return undefined
}

// ---- values

const units: Record<string, number> = { "": 1, b: 1, k: 1024, m: 1024 ** 2, g: 1024 ** 3, t: 1024 ** 4 }
// readBytes is Docker's way to write a size: 512m, 1.5g, 1gb, 268435456.
export function readBytes(text: string): number | undefined {
  const m = /^(\d+(?:\.\d+)?|\.\d+) ?([bkmgt]?)(?:i?b)?$/i.exec(text.trim())
  return m ? Math.round(Number(m[1]) * units[m[2].toLowerCase()]) : undefined
}
export function writeBytes(bytes: number): string {
  for (const u of ["g", "m", "k"]) if (bytes >= units[u] && bytes % units[u] === 0) return `${bytes / units[u]}${u}`
  return String(bytes)
}

const portNumber = (t: string): number | undefined => (/^\d{1,5}$/.test(t) && Number(t) >= 1 && Number(t) <= 65535 ? Number(t) : undefined)
function portRange(t: string): number[] | undefined {
  const [a, b, more] = t.split("-").map(portNumber)
  if (more !== undefined || t.split("-").length > 2 || a === undefined) return undefined
  if (!t.includes("-")) return [a]
  // More than a few dozen ports are no form's business.
  return b === undefined || b < a || b - a >= 32 ? undefined : Array.from({ length: b - a + 1 }, (_, i) => a + i)
}

// readPorts reads -p: 8080:80, 127.0.0.1:8080:80, [::1]:8080:80, 80, 53:53/udp
// and ranges of the same length.
export function readPorts(text: string): RunPort[] | undefined {
  const m = /^(?:(?:\[([\da-fA-F:]+)\]|(\d+(?:\.\d+){3})):(?=[^:]*:))?(?:([\d-]*):)?([\d-]+)(?:\/(tcp|udp))?$/i.exec(text)
  if (!m) return undefined
  const ip = m[1] ?? m[2]
  const inside = portRange(m[4])
  const mac = m[3] ? portRange(m[3]) : undefined
  if (!inside || (m[3] && !mac) || (mac && mac.length !== inside.length)) return undefined
  return inside.map((n, i) => ({ ...(mac && { mac: mac[i] }), inside: n, ...(m[5]?.toLowerCase() === "udp" && { udp: true }), ...(ip && { ip }) }))
}

export const openToAll = (p: RunPort) => p.ip === undefined || p.ip === "0.0.0.0" || /^[0:]+$/.test(p.ip)
export const onlyThisMac = (p: RunPort) => p.ip === "::1" || !!p.ip?.startsWith("127.")

// The home folder is the one thing of a shell that is known anyway.
const homely = (path: string) => path.replace(/^(\$HOME|\$\{HOME\})(?=\/|$)/, "~")
const isPath = (from: string) => /^[/.~$`]/.test(from) || from.includes("/")

type ReadMount = { mount: RunMount; left: string[] }
// readVolume reads -v: from:to, from:to:ro, or a place alone.
export function readVolume(text: string): ReadMount | undefined {
  // A colon can be inside of ${NAME:-default}.
  const parts: string[] = text.match(/(?:\$\{[^}]*\}|\$\([^)]*\)|[^:])+/g) ?? []
  if (parts.length === 0 || parts.length > 3) return undefined
  const from = parts.length === 1 ? "" : parts[0]
  const to = parts.length === 1 ? parts[0] : parts[1]
  if (!to.startsWith("/")) return undefined
  const options = parts[2]?.split(",") ?? []
  return {
    mount: { volume: !isPath(from), from: homely(from), to, ...(options.includes("ro") && { readOnly: true }) },
    left: options.filter((o) => o !== "ro" && o !== "rw").map((o) => `:${o}`),
  }
}

// readMount reads --mount: type=bind,source=/a,target=/b,readonly.
export function readMount(text: string): ReadMount | undefined {
  const fields = (text.match(/(?:"(?:[^"]|"")*"|[^,"])+/g) ?? []).map((f) => f.replace(/^"|"$/g, "").replaceAll('""', '"'))
  const left: string[] = []
  let type = "volume"
  let from = ""
  let to = ""
  let readOnly = false
  for (const f of fields) {
    const at = f.indexOf("=")
    const key = (at < 0 ? f : f.slice(0, at)).trim().toLowerCase()
    const value = at < 0 ? "" : f.slice(at + 1)
    if (key === "type") type = value.toLowerCase()
    else if (key === "source" || key === "src") from = value
    else if (key === "target" || key === "dst" || key === "destination") to = value
    else if (key === "readonly" || key === "ro") readOnly = at < 0 || isTrue(value)
    else left.push(f)
  }
  if ((type !== "bind" && type !== "volume") || !to.startsWith("/") || (type === "bind" && !from)) return undefined
  return { mount: { volume: type === "volume", from: type === "bind" ? homely(from) : from, to, ...(readOnly && { readOnly }) }, left }
}

const isTrue = (v: string) => /^(1|t|true)$/i.test(v)

// ---- reading

// findRun is the words after "docker run", when that is what they are.
function findRun(words: Word[]): { rest: Word[]; left: string[] } | undefined {
  let i = 0
  // What stands before it: a prompt, sudo, NAME=value.
  while (i < words.length && (/^[$%#>]$/.test(words[i].text) || ["sudo", "time", "exec", "env", "command"].includes(words[i].text) || /^[A-Za-z_]\w*=/.test(words[i].text))) i++
  if (!/^(?:.*\/)?(docker|podman|nerdctl)$/.test(words[i]?.text ?? "")) return undefined
  const left: string[] = []
  for (i++; words[i]?.text.startsWith("-"); i++) {
    const value = valuedBefore.has(words[i].text) ? words[i + 1]?.text : undefined
    left.push(value === undefined ? words[i].text : `${words[i].text} ${quote(value)}`)
    if (value !== undefined) i++
  }
  if (words[i]?.text === "container") i++
  if (words[i]?.text !== "run") return undefined
  return { rest: words.slice(i + 1), left }
}

// readRunCommand reads a text with a `docker run` in it. undefined: there is
// none. error: there is one, and it cannot be used.
export function readRunCommand(text: string): RunCommand | { error: string } | undefined {
  const { commands, open } = readShell(text)
  let at = -1
  let found: ReturnType<typeof findRun>
  for (let i = 0; i < commands.length && !found; i++) {
    found = findRun(commands[i])
    at = i
  }
  if (!found) return undefined
  if (open) return { error: "A quote in this command is never closed." }

  const words = found.rest
  const spec: RunSpec = { image: "", ports: [], env: [], mounts: [], restart: "no", command: [] }
  const out: RunCommand = { spec, envFiles: [], unsafe: [], left: found.left, shell: [], others: commands.filter((_, i) => i !== at).map((c) => joinWords(c.map((w) => w.text))) }
  const leave = (what: string) => out.left.push(what)

  // take puts one option in its place. shown is how it was written.
  const take = (name: string, value: string, shown: string) => {
    const why = switches.has(name) && !isTrue(value) ? undefined : unsafeOption(name, value)
    if (why) return void out.unsafe.push({ option: shown, why })
    const on = isTrue(value)
    switch (name) {
      case "detach":
        spec.detach = on
        return
      case "interactive":
        spec.interactive = on
        return
      case "tty":
        spec.tty = on
        return
      case "rm":
        spec.remove = on
        return
      case "publish-all":
        spec.allPorts = on
        return
      case "privileged":
      case "use-api-socket":
        // Turned off, as it is anyway.
        return
      case "name":
        spec.name = value
        return
      case "publish": {
        const ports = readPorts(value)
        if (ports) spec.ports.push(...ports)
        else leave(shown)
        return
      }
      case "env": {
        const eq = value.indexOf("=")
        if (eq === 0 || !value) return leave(shown)
        spec.env.push(eq < 0 ? { name: value } : { name: value.slice(0, eq), value: value.slice(eq + 1) })
        return
      }
      case "env-file":
        out.envFiles.push(homely(value))
        return
      case "volume":
      case "mount": {
        const m = name === "volume" ? readVolume(value) : readMount(value)
        if (!m) return leave(shown)
        spec.mounts.push(m.mount)
        for (const l of m.left) leave(`${l} of ${shown}`)
        return
      }
      case "memory": {
        const bytes = readBytes(value)
        if (bytes === undefined) return leave(shown)
        spec.memory = bytes || undefined
        return
      }
      case "cpus": {
        const n = Number(value)
        if (!value.trim() || !(n >= 0) || !Number.isFinite(n)) return leave(shown)
        spec.cpus = n || undefined
        return
      }
      case "restart": {
        const m = /^(no|always|unless-stopped|on-failure)(?::(\d+))?$/.exec(value)
        if (!m || (m[2] && m[1] !== "on-failure")) return leave(shown)
        spec.restart = m[1] as RunRestart
        spec.tries = Number(m[2]) || undefined
        return
      }
      case "network": {
        // The long way: name=shop_default,alias=db.
        const parts = value.includes("=") ? value.split(",") : [`name=${value}`]
        const net = parts.find((p) => p.startsWith("name="))?.slice(5)
        if (!net || net === "none" || net.startsWith("container:") || (spec.network && spec.network !== net)) return leave(shown)
        for (const p of parts) if (!p.startsWith("name=")) leave(`${p} of ${shown}`)
        if (net !== "bridge" && net !== "default") spec.network = net
        return
      }
      default:
        leave(shown)
    }
  }

  let i = 0
  // valueAfter is the next word, for an option that needs one.
  const valueAfter = () => words[++i]?.text
  for (; i < words.length; i++) {
    const t = words[i].text
    if (t === "--") {
      i++
      break
    }
    if (!t.startsWith("-") || t === "-") break
    if (t.startsWith("--")) {
      const eq = t.indexOf("=")
      const written = t.slice(2, eq < 0 ? undefined : eq)
      const name = alias[written] ?? written
      if (eq > 0) take(name, t.slice(eq + 1), `--${written}=${quote(t.slice(eq + 1))}`)
      else if (valued.has(name)) {
        const value = valueAfter()
        if (value === undefined) return { error: `${t} has no value in this command.` }
        take(name, value, `${t} ${quote(value)}`)
      } else take(name, "true", t)
      continue
    }
    // Short ones can stand together, the last one with its value: -dp 80:80.
    for (let j = 1; j < t.length; j++) {
      const name = short[t[j]]
      if (!name) {
        leave(`-${t.slice(j)}`)
        break
      }
      if (switches.has(name)) {
        const own = t[j + 1] === "="
        take(name, own ? t.slice(j + 2) : "true", `-${t[j]}${own ? t.slice(j + 1) : ""}`)
        if (own) break
        continue
      }
      const value = t.length > j + 1 ? t.slice(j + 1).replace(/^=/, "") : valueAfter()
      if (value === undefined) return { error: `-${t[j]} has no value in this command.` }
      take(name, value, `-${t[j]} ${quote(value)}`)
      break
    }
  }
  spec.image = words[i]?.text ?? ""
  if (!spec.image) return { error: "This command names no image." }
  spec.command = words.slice(i + 1).map((w) => w.text)
  // What a shell fills in, but for the home folder at the start of a path.
  const homes = new Set(["$HOME", "${HOME}"])
  const inPaths = (e: string) => homes.has(e) && !spec.env.some((v) => v.value?.includes(e)) && !spec.command.some((c) => c.includes(e)) && !spec.mounts.some((m) => m.from.includes(e))
  out.shell = [...new Set(words.flatMap((w) => w.shell))].filter((e) => !inPaths(e))
  return out
}

// ---- writing

function writePort(p: RunPort): string {
  const ip = p.ip === undefined ? "" : p.ip.includes(":") ? `[${p.ip}]:` : `${p.ip}:`
  return `${ip}${p.mac ?? ""}${p.mac !== undefined || ip ? ":" : ""}${p.inside}${p.udp ? "/udp" : ""}`
}
function writeMount(m: RunMount): string[] {
  const field = (key: string, v: string) => (/[,"]/.test(v) ? `"${key}=${v.replaceAll('"', '""')}"` : `${key}=${v}`)
  // A colon would end a part of -v.
  if (/:/.test(m.from + m.to)) return ["--mount", [`type=${m.volume ? "volume" : "bind"}`, ...(m.from ? [field("source", m.from)] : []), field("target", m.to), ...(m.readOnly ? ["readonly"] : [])].join(",")]
  return ["-v", `${m.from ? `${m.from}:` : ""}${m.to}${m.readOnly ? ":ro" : ""}`]
}

// writeRunCommand is the command that does the same in a terminal; long ones
// have an option on each line.
export function writeRunCommand(s: RunSpec): string {
  const options: string[][] = []
  if (s.detach) options.push(["-d"])
  if (s.interactive) options.push(["-i"])
  if (s.tty) options.push(["-t"])
  if (s.remove) options.push(["--rm"])
  if (s.name) options.push(["--name", s.name])
  if (s.restart !== "no") options.push(["--restart", s.tries && s.restart === "on-failure" ? `on-failure:${s.tries}` : s.restart])
  if (s.network) options.push(["--network", s.network])
  if (s.memory) options.push(["--memory", writeBytes(s.memory)])
  if (s.cpus) options.push(["--cpus", String(s.cpus)])
  if (s.allPorts) options.push(["-P"])
  for (const p of s.ports) options.push(["-p", writePort(p)])
  for (const e of s.env) options.push(["-e", e.value === undefined ? e.name : `${e.name}=${e.value}`])
  for (const m of s.mounts) options.push(writeMount(m))
  const parts = [...options.map(joinWords), joinWords([s.image, ...s.command])]
  const line = `docker run ${parts.join(" ")}`
  return line.length <= 80 ? line : `docker run ${parts.join(" \\\n  ")}`
}
