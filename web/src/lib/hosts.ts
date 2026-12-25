// The Hosts screens' shared parts without React (bun test drives them): the
// cache keys, a host's page, the daemon's field checks, the key name the
// host dialog suggests, a host's forwards, and the command box's hosts.

import { PanelBottomIcon, PlusIcon, TerminalIcon, TerminalSquareIcon } from "lucide-react"

import { copyText, runAction } from "@/lib/actions"
import { request, type HostRequest, type HostStatus, type HostsResponse, type LoginCheck, type LoginResult } from "@/lib/api"

export type { LoginCheck, LoginResult } from "@/lib/api"
import type { Forward } from "@/lib/aws-databases"
import { registerCommandProvider, type CommandItem } from "@/lib/commands"
import { buildPath } from "@/lib/paths"
import { queryCache, type QueryCache } from "@/lib/query"
import { terminalName } from "@/lib/settings"
import { terminals } from "@/lib/terminals"

const ref = (name: string) => encodeURIComponent(name)

// The cache keys: the list, and a host's known_hosts entries. Both are
// under "/v1/hosts", which host events and edits invalidate.
export const hostsKeys = {
  list: "/v1/hosts",
  knownHosts: (name: string) => `/v1/hosts/${ref(name)}/known-hosts`,
}

// hostPath is a host's own page (convention 2).
export const hostPath = (name: string) => buildPath("/ssh/hosts/:name", { name })

// A known_hosts entry (sshm.KnownHost).
export type KnownHost = {
  file: string
  line: number
  marker?: string
  hosts: string[]
  hashed?: boolean
  type: string
  fingerprint: string
  comment?: string
}

// GET /v1/hosts/{name}/known-hosts (sshm.HostKnownHosts): the entries ssh
// checks the host's key against, under the name and port it looks up.
export type HostKnownHosts = {
  name: string
  port: number
  proxied?: boolean
  files: string[]
  entries: KnownHost[]
}

export const hostsApi = {
  check: (name: string) => request<LoginCheck>("POST", `/v1/hosts/${ref(name)}/check`),
  knownHosts: (name: string) => request<HostKnownHosts>("GET", hostsKeys.knownHosts(name)),
  open: (name: string) => request<{ terminal: string; command?: string }>("POST", `/v1/hosts/${ref(name)}/open`),
}

export const loginLabel: Record<LoginResult, string> = {
  ok: "Logged in",
  auth_failed: "The host refused every key",
  host_key: "The host key is unknown or changed",
  unreachable: "No connection",
  error: "ssh failed",
}

// address is how a host is shown: its HostName, with the port when not 22.
export function address(h: Pick<HostStatus, "name" | "hostname" | "port">) {
  const host = h.hostname || h.name
  return h.port && h.port !== 22 ? `${host}:${h.port}` : host
}

export function fileName(path: string) {
  return path.split("/").pop() ?? path
}

// findHost is the host a page address names (the copy ssh uses).
export function findHost(list: HostsResponse | undefined, name: string): HostStatus | undefined {
  return list?.hosts.find((h) => h.name === name && !h.shadowed)
}

// sshCommand is what connects to a host: ssh and its name.
export const sshCommand = (name: string) => `ssh ${name}`

export function copySSH(name: string) {
  return copyText(sshCommand(name), `ssh ${name}`)
}

// openTerminal opens the terminal app of Settings > General, on the Mac that
// ferrybox runs on, logged in to the host. With no app chosen it copies the
// command.
export async function openTerminal(name: string) {
  const r = await runAction(() => hostsApi.open(name), {
    success: (v) => (v.command ? undefined : { title: `Opened ${name} in ${terminalName(v.terminal)}` }),
    error: "Could not open a terminal",
  })
  if (r.ok && r.value.command) await copyText(r.value.command, "the command")
}

// After a change, ssh's config is read again by the daemon on its next file
// poll (every 2 s): ask for the list now and once that has passed.
export function invalidateHostsSoon(cache: QueryCache = queryCache) {
  cache.invalidate(hostsKeys.list)
  setTimeout(() => cache.invalidate(hostsKeys.list), 2500)
}

// ---- undoing an edit

const files = (h: HostStatus) => (h.identity_files ?? []).join("\n")

// editRequest is what puts a host back as h is now; key is the ferrybox key
// it logs in with. Undefined when it logs in with a key file of its own,
// which a request cannot name.
export function editRequest(h: HostStatus, key: string | undefined): HostRequest | undefined {
  if (!key && files(h)) return undefined
  return { address: h.hostname, user: h.user || undefined, port: h.port && h.port !== 22 ? h.port : undefined, key }
}

// sameLogin: a and b say the same of what an edit changes.
export const sameLogin = (a: HostStatus, b: HostStatus): boolean =>
  a.hostname === b.hostname && (a.user || "") === (b.user || "") && (a.port || 22) === (b.port || 22) && files(a) === files(b)

// ---- the daemon's field checks (internal/sshm: plainWord, validAddr)

// ssh puts the name, address and user into shell-run lines of the user's
// own config, so these stay plain: none may start with - or ".". The form
// says what is wrong before it sends; the daemon checks again either way.
export function plainWord(s: string, extra: string, max: number) {
  if (s === "" || s.length > max || s[0] === "-" || s[0] === ".") return false
  for (const c of s) {
    if (!/[A-Za-z0-9]/.test(c) && !extra.includes(c)) return false
  }
  return true
}

export function nameProblem(s: string) {
  if (s === "") return undefined
  return plainWord(s, "._-", 253) ? undefined : "Use letters, digits and . _ - only, not starting with - or a dot."
}

export function addressProblem(s: string) {
  if (s === "") return undefined
  // An IPv6 address; the daemon parses it properly.
  if (s.includes(":") && /^[0-9A-Fa-f:.]+$/.test(s)) return undefined
  return plainWord(s, "._-", 253) ? undefined : "Use an IP address or a host name (letters, digits and . _ -), not starting with - or a dot."
}

export function userProblem(s: string) {
  if (s === "") return undefined
  return plainWord(s, "._-@+", 255) ? undefined : "Use letters, digits and . _ - @ + only, not starting with - or a dot."
}

// suggestKeyName is the name the host dialog's "Create a new key" starts
// with: the host's name, made unique among the keys' names (web, web-2...).
export function suggestKeyName(alias: string, taken: string[]): string {
  const base = alias.trim() || "new-key"
  const names = new Set(taken)
  if (!names.has(base)) return base
  for (let i = 2; ; i++) {
    if (!names.has(`${base}-${i}`)) return `${base}-${i}`
  }
}

// forwardsOf are a host's ssh forwards (not SSM tunnels, whose host is an
// AWS profile).
export function forwardsOf(forwards: Forward[] | undefined, name: string): Forward[] {
  return (forwards ?? []).filter((f) => f.via !== "ssm" && f.host === name)
}

// ---- the command box

// hostCommands are the hosts the command box finds (go to a host's page, or
// connect to it, in the terminal app or here) and the Hosts screen's action.
export function hostCommands(cache: QueryCache): CommandItem[] {
  const items: CommandItem[] = [
    {
      id: "act:new-host",
      group: "Actions",
      label: "Add a host",
      icon: PlusIcon,
      keywords: ["new host", "ssh config"],
      href: "/ssh/hosts?new=1",
    },
  ]
  for (const { data } of cache.data<HostsResponse>((k) => k === hostsKeys.list)) {
    for (const h of data.hosts) {
      if (h.shadowed) continue
      const keywords = [h.hostname, h.user, h.group ?? ""].filter(Boolean)
      items.push({
        id: `host:${h.name}`,
        group: "Hosts",
        label: h.name,
        hint: address(h),
        keywords,
        icon: TerminalIcon,
        href: hostPath(h.name),
      })
      items.push({
        id: `host-ssh:${h.name}`,
        group: "Hosts",
        label: `Connect to ${h.name}`,
        hint: "opens a terminal",
        keywords: ["ssh", "terminal", ...keywords],
        icon: TerminalSquareIcon,
        run: () => void openTerminal(h.name),
      })
      items.push({
        id: `host-here:${h.name}`,
        group: "Hosts",
        label: `Connect to ${h.name} here`,
        hint: "in this page",
        keywords: ["ssh", "terminal", "open here", ...keywords],
        icon: PanelBottomIcon,
        takesFocus: true,
        run: () => void terminals.openHere(h.name),
      })
    }
  }
  return items
}

registerCommandProvider("hosts", hostCommands)
