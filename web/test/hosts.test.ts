// The Hosts screens' pure parts (lib/hosts, T-68): the host page's route,
// the daemon's field checks, the name the inline "Create a new key"
// suggests, a host's forwards, the command box's hosts, and the links
// other screens make to a host.

import { describe, expect, test } from "bun:test"

import type { HostStatus, HostsResponse } from "@/lib/api"
import type { Forward } from "@/lib/aws-databases"
import { crumbsFor } from "@/components/page-breadcrumbs"
import { address, addressProblem, findHost, forwardsOf, hostCommands, hostPath, hostsKeys, nameProblem, suggestKeyName, userProblem } from "@/lib/hosts"
import { hostPath as keysHostPath } from "@/lib/keys"
import { routeFor } from "@/lib/nav"
import { needsFrom } from "@/lib/needs"
import { QueryCache } from "@/lib/query"

const host = (over: Partial<HostStatus>): HostStatus => ({
  name: "web",
  source: "ferrybox",
  file: "/Users/you/.ssh/ferrybox/config",
  line: 1,
  hostname: "203.0.113.10",
  user: "deploy",
  port: 22,
  health: { state: "up" },
  ...over,
})

const list: HostsResponse = {
  hosts: [
    host({}),
    host({
      name: "staging",
      hostname: "staging.example.com",
      port: 2222,
      group: "staging",
      health: { state: "down", error: "timed out" },
    }),
    host({ name: "staging", source: "config", shadowed: true }),
  ],
  link: { linked: true, at_top: true },
}

describe("the host page", () => {
  test("/ssh/hosts/:name is a detail page under Hosts", () => {
    const r = routeFor(hostPath("web"))
    expect(r?.page.path).toBe("/ssh/hosts")
    expect(r?.detail?.pattern).toBe("/ssh/hosts/:name")
    expect(r?.params).toEqual({ name: "web" })
    expect(crumbsFor(r).map((c) => c.label)).toEqual(["SSH", "Hosts", "web"])
  })

  test("names are escaped and read back", () => {
    expect(hostPath("a b")).toBe("/ssh/hosts/a%20b")
    expect(routeFor(hostPath("a b"))?.params).toEqual({ name: "a b" })
    // The Keys screens link to the same page.
    expect(keysHostPath("web")).toBe("/ssh/hosts/web")
  })

  test("findHost skips a shadowed copy", () => {
    expect(findHost(list, "staging")?.source).toBe("ferrybox")
    expect(findHost(list, "nope")).toBeUndefined()
    expect(findHost(undefined, "web")).toBeUndefined()
  })

  test("address shows a port other than 22", () => {
    expect(address(list.hosts[0])).toBe("203.0.113.10")
    expect(address(list.hosts[1])).toBe("staging.example.com:2222")
  })

  test("known_hosts is under /v1/hosts, which host events invalidate", () => {
    expect(hostsKeys.knownHosts("a b")).toBe("/v1/hosts/a%20b/known-hosts")
  })

  test("a host that is down links to its own page from home", () => {
    const needs = needsFrom({ hosts: list })
    expect(needs.find((n) => n.key === "down-staging")?.href).toBe("/ssh/hosts/staging")
  })
})

describe("the daemon's field checks (T-47)", () => {
  test("names", () => {
    expect(nameProblem("")).toBeUndefined()
    expect(nameProblem("web-1.prod_x")).toBeUndefined()
    for (const bad of ["-oProxyCommand", ".hidden", "a b", "a;b", "$(x)", "a`b`"]) expect(nameProblem(bad)).toBeDefined()
  })

  test("addresses, IPv6 included", () => {
    expect(addressProblem("203.0.113.7")).toBeUndefined()
    expect(addressProblem("2001:db8::1")).toBeUndefined()
    expect(addressProblem("vps.example.com")).toBeUndefined()
    for (const bad of ["-x", "a b", "a|b", "host:22"]) expect(addressProblem(bad)).toBeDefined()
  })

  test("users", () => {
    expect(userProblem("me+ci@corp")).toBeUndefined()
    for (const bad of ["-l", "a b", "a&b"]) expect(userProblem(bad)).toBeDefined()
  })
})

describe("the inline new key", () => {
  test("is named after the host, unique among the keys", () => {
    expect(suggestKeyName("web", [])).toBe("web")
    expect(suggestKeyName(" web ", ["web", "web-2"])).toBe("web-3")
    expect(suggestKeyName("", [])).toBe("new-key")
  })
})

describe("a host's forwards", () => {
  const fwd = (over: Partial<Forward>): Forward => ({
    id: 1,
    host: "web",
    kind: "L",
    bindPort: 8080,
    enabled: true,
    created: "2026-12-01T00:00:00Z",
    state: "connected",
    retries: 0,
    ...over,
  })
  test("ssh forwards through it, not SSM tunnels of a profile with its name", () => {
    const all = [fwd({ id: 1 }), fwd({ id: 2, host: "web", via: "ssm" }), fwd({ id: 3, host: "other" })]
    expect(forwardsOf(all, "web").map((f) => f.id)).toEqual([1])
    expect(forwardsOf(undefined, "web")).toEqual([])
  })
})

describe("the command box's hosts", () => {
  test("each host's page and its ssh command, plus Add a host", () => {
    const cache = new QueryCache({ fetch: async () => list })
    cache.set(hostsKeys.list, list)
    // Another key under /v1/hosts is not a list.
    cache.set(hostsKeys.knownHosts("web"), {
      name: "web",
      port: 22,
      files: [],
      entries: [],
    })
    const items = hostCommands(cache)
    expect(items.map((i) => i.id)).toEqual(["act:new-host", "host:web", "host-ssh:web", "host-here:web", "host:staging", "host-ssh:staging", "host-here:staging"])
    expect(items.find((i) => i.id === "host:staging")?.href).toBe("/ssh/hosts/staging")
    expect(items.find((i) => i.id === "act:new-host")?.href).toBe("/ssh/hosts?new=1")
    expect(items.find((i) => i.id === "host-ssh:web")?.run).toBeDefined()
  })
})
