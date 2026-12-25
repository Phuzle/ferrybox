// Which keys are on which hosts, for "On these hosts", "Keys on this host"
// and "Remove from host". No React here, so bun test drives it.
//
// A key's hosts are what ferrybox installed it on, as ssh takes them: a
// name in the SSH config, or an address given by hand (me@203.0.113.7,
// ssh://me@example.com:2222). Two names can lead to one server, so what
// happens to a login is worked out by place: address, port and user.

import type { HostStatus } from "@/lib/api"
import { hostsUsing } from "@/lib/keys"
import type { KeyDetail } from "@/lib/keys-api"

type Host = Pick<HostStatus, "name" | "hostname" | "user" | "port" | "identity_files" | "shadowed" | "proxy_jump" | "proxy_command">
type Key = Pick<KeyDetail, "id" | "name" | "hosts" | "location" | "path">

type Place = { address: string; port: number; user?: string; via: string }

const placeOf = (h: Host): Place => ({
  address: (h.hostname || h.name).toLowerCase(),
  port: h.port || 22,
  user: h.user || undefined,
  // The same address behind another host is another server.
  via: h.proxy_jump || h.proxy_command || "",
})

// placeFor is where dest leads: a host of the config by its name, else an
// address as ssh reads it.
export function placeFor(dest: string, hosts: Host[]): Place {
  const h = hosts.find((x) => x.name === dest && !x.shadowed)
  if (h) return placeOf(h)
  const url = /^ssh:\/\/(?:([^@/]+)@)?(\[[^\]]+\]|[^:/]+)(?::(\d+))?\/?$/.exec(dest)
  if (url) return { user: url[1], address: url[2].replace(/^\[|\]$/g, "").toLowerCase(), port: Number(url[3] ?? 22), via: "" }
  const at = dest.lastIndexOf("@")
  const name = dest.slice(at + 1)
  const user = at > 0 ? dest.slice(0, at) : undefined
  // me@vps: a name of the config, with another user.
  const named = hosts.find((x) => x.name === name && !x.shadowed)
  if (named) return { ...placeOf(named), user: user ?? (named.user || undefined) }
  return { user, address: name.toLowerCase(), port: 22, via: "" }
}

// authorized_keys is one user's: another user is another place. An unknown
// user may be the same one.
const same = (a: Place, b: Place) => a.address === b.address && a.port === b.port && a.via === b.via && (!a.user || !b.user || a.user === b.user)

export type KeyHost<H extends Host = HostStatus> = {
  // dest is what ssh is given: the host's name, or an address.
  dest: string
  // host is its entry in the SSH config, when it has one.
  host?: H
  // installed: ferrybox put the key there. logsIn: the host's entry logs in
  // with the key.
  installed: boolean
  logsIn: boolean
}

// onHostText says how a key is on a host. Only what ferrybox installed is
// known to be there; an entry can name a key that the server does not have.
export function onHostText(x: { installed: boolean; logsIn: boolean }): string {
  if (!x.installed) return "Set as its login key"
  return x.logsIn ? "Installed, logs in with it" : "Installed"
}

// keyHosts are the hosts a key is on, or that log in with it.
export function keyHosts<H extends Host>(k: Key & KeyDetail, hosts: H[]): KeyHost<H>[] {
  const using = hostsUsing({ kind: "key", key: k }, hosts)
  const installed = k.hosts ?? []
  const names = [...new Set([...using.map((h) => h.name), ...installed])].sort((a, b) => a.localeCompare(b))
  return names.map((dest) => ({
    dest,
    host: hosts.find((h) => h.name === dest && !h.shadowed),
    installed: installed.includes(dest),
    logsIn: using.some((h) => h.name === dest),
  }))
}

export type HostKey = { key: KeyDetail; dest: string; installed: boolean; logsIn: boolean }

// hostKeys are the ferrybox keys on a host: those ferrybox installed there,
// by this name or another that leads there, and the one it logs in with.
export function hostKeys<H extends Host>(h: H, hosts: H[], keys: KeyDetail[]): HostKey[] {
  const here = placeOf(h)
  return keys
    .flatMap((key) => {
      const logsIn = hostsUsing({ kind: "key", key }, [h]).length > 0
      const known = key.hosts ?? []
      const dest = known.includes(h.name) ? h.name : known.find((d) => same(placeFor(d, hosts), here))
      return logsIn || dest ? [{ key, dest: dest ?? h.name, installed: !!dest, logsIn }] : []
    })
    .sort((a, b) => Number(b.logsIn) - Number(a.logsIn) || a.key.name.localeCompare(b.key.name))
}

export type RemovalRisk = {
  // loses are the hosts whose entry logs in to that place with the key: the
  // next login fails.
  loses: string[]
  // others are other keys ferrybox installed there, which can still log in.
  others: string[]
  // unknown: dest is not in the SSH config, so ssh gets it as it is.
  unknown: boolean
}

// removalRisk is what taking key k off dest does to logins there, as far
// as ferrybox knows: it does not see passwords or keys put there by hand.
export function removalRisk<H extends Host>(k: KeyDetail, dest: string, hosts: H[], keys: KeyDetail[]): RemovalRisk {
  const there = placeFor(dest, hosts)
  return {
    loses: hostsUsing({ kind: "key", key: k }, hosts)
      .filter((h) => same(placeOf(h), there))
      .map((h) => h.name),
    others: keys.filter((o) => o.id !== k.id && (o.hosts ?? []).some((d) => same(placeFor(d, hosts), there))).map((o) => o.name),
    unknown: !hosts.some((h) => h.name === dest && !h.shadowed),
  }
}

// destinationProblem is why ssh cannot take an address typed by hand.
export function destinationProblem(dest: string): string | undefined {
  if (!dest) return "Say which host."
  if (dest.startsWith("-") || /\s/.test(dest)) return "Use a name from your SSH config or user@address, without spaces."
  return undefined
}

// listed is names in a sentence: "a", "a and b", "a, b and 3 more".
export function listed(names: string[]): string {
  if (names.length < 2) return names.join("")
  const shown = names.length > 3 ? [...names.slice(0, 2), `${names.length - 2} more`] : names
  return `${shown.slice(0, -1).join(", ")} and ${shown[shown.length - 1]}`
}
