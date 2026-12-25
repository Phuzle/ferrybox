// The SSH Forwards screens' pure parts (lib/forwards, T-80): which
// forwards they list, a forward in words, the New forward dialog's checks
// and command, the command box's forwards, the forward page's route and
// links; and the small fixes that came with them (the namespace's ssh
// folder, the activity kinds' icons).

import { describe, expect, test } from "bun:test"

import { activityInvalidations, kindInfo } from "@/lib/activity"
import type { Forward } from "@/lib/aws-databases"
import {
  addrProblem,
  allTunnels,
  dashboardRefusal,
  draftCommand,
  draftComplete,
  draftProblems,
  draftRequest,
  draftSpec,
  draftWarning,
  emptyDraft,
  forwardCommands,
  forwardHost,
  forwardInWords,
  forwardLocal,
  forwardPath,
  forwardSpec,
  forwardTitle,
  isLoopback,
  kindLabel,
  kubectlTarget,
  portProblem,
  sshForwards,
  ssmDatabase,
  suggestPort,
  switchOnRefusal,
  type ForwardDraft,
} from "@/lib/forwards"
import { forwardHref, notificationPage } from "@/lib/links"
import { sshFolder } from "@/lib/namespace"
import { routeFor, pageTitle } from "@/lib/nav"
import { QueryCache, queryCache } from "@/lib/query"
import { TunnelWatch } from "@/lib/tunnel-watch"

const fwd = (over: Partial<Forward>): Forward => ({
  id: 3,
  host: "web-prod",
  kind: "L",
  bindPort: 5432,
  targetHost: "db",
  targetPort: 5432,
  enabled: true,
  created: "2026-12-01T00:00:00Z",
  state: "connected",
  retries: 0,
  ...over,
})

describe("a forward in words", () => {
  test("each kind says where it listens and where it goes", () => {
    expect(forwardInWords(fwd({}))).toBe("this Mac's 5432 → db:5432 on web-prod")
    expect(forwardInWords(fwd({ kind: "R", bindPort: 9000, targetHost: "localhost", targetPort: 3000 }))).toBe(
      "web-prod's 9000 → localhost:3000 on this Mac"
    )
    expect(forwardInWords(fwd({ kind: "D", bindPort: 1080, targetHost: undefined, targetPort: undefined }))).toBe(
      "SOCKS proxy on this Mac's 1080, out through web-prod"
    )
  })

  test("a bind address only when it is not loopback; IPv6 in brackets", () => {
    expect(forwardInWords(fwd({ bindAddr: "127.0.0.1" }))).toBe("this Mac's 5432 → db:5432 on web-prod")
    expect(forwardInWords(fwd({ bindAddr: "0.0.0.0" }))).toBe("this Mac's 0.0.0.0:5432 → db:5432 on web-prod")
    expect(forwardInWords(fwd({ targetHost: "fd00::5" }))).toBe("this Mac's 5432 → [fd00::5]:5432 on web-prod")
    expect(forwardInWords(fwd({ kind: "R", bindPort: 0 }))).toBe("web-prod's a port the host picks → db:5432 on this Mac")
  })

  test("a kubectl port-forward by its resource and cluster (T-54)", () => {
    const ctx = "arn:aws:eks:eu-west-1:111122223333:cluster/orders-eks"
    const k = fwd({ via: "kubectl", host: ctx, bindPort: 18080, targetHost: undefined, resource: "svc/web", targetPort: 80, namespace: "shop" })
    expect(forwardInWords(k)).toBe("this Mac's 18080 → svc/web:80 in shop on orders-eks (kubectl)")
    expect(forwardSpec(k)).toBe("-n shop svc/web 18080:80")
    expect(forwardTitle(k)).toBe("orders-eks svc/web 18080")
    expect(forwardHost(k)).toBe("orders-eks")
    // The daemon's cluster name wins over the context's.
    expect(forwardHost({ ...k, host: "my-alias", kubeCluster: "payments-eks" })).toBe("payments-eks")
    // Not EKS: the context as it is; no namespace: kubectl's default.
    const m = { ...k, host: "minikube", namespace: undefined }
    expect(forwardInWords(m)).toBe("this Mac's 18080 → svc/web:80 on minikube (kubectl)")
    expect(forwardSpec(m)).toBe("svc/web 18080:80")
    expect(kubectlTarget(k)).toBe("svc/web:80 in shop")
  })

  test("a kind the dashboard does not know is shown as it comes", () => {
    const k = fwd({ via: "kubectl", host: "prod-eks", bindPort: 8081, targetHost: "svc/api", targetPort: 80 })
    expect(forwardInWords(k)).toBe("this Mac's 8081 → svc/api:80 through prod-eks (kubectl)")
    expect(kindLabel(k)).toBe("kubectl")
    expect(forwardInWords(fwd({ kind: "X" }))).toBe("5432 → db:5432 through web-prod")
    expect(kindLabel(fwd({ kind: "X" }))).toBe("X")
  })

  test("labels, specs, titles and the local address", () => {
    expect([kindLabel(fwd({})), kindLabel(fwd({ kind: "R" })), kindLabel(fwd({ kind: "D" }))]).toEqual(["Local", "Remote", "SOCKS"])
    expect(forwardSpec(fwd({}))).toBe("-L 5432:db:5432")
    expect(forwardSpec(fwd({ kind: "D", bindAddr: "127.0.0.1", bindPort: 1080, targetHost: undefined }))).toBe("-D 127.0.0.1:1080")
    expect(forwardTitle(fwd({}))).toBe("web-prod -L 5432")
    expect(forwardLocal(fwd({ bindAddr: "127.0.0.1" }))).toBe("localhost:5432")
    expect(forwardLocal(fwd({ bindAddr: "::1" }))).toBe("[::1]:5432")
    expect(forwardLocal(fwd({ kind: "R" }))).toBeUndefined()
  })
})

describe("which forwards are listed", () => {
  test("everything but SSM tunnels, by host then id", () => {
    const list = [
      fwd({ id: 1, host: "dev", via: "ssm" }),
      fwd({ id: 5, host: "web" }),
      fwd({ id: 2, host: "db" }),
      fwd({ id: 4, host: "web" }),
      fwd({ id: 6, host: "eks", via: "kubectl" }),
    ]
    expect(sshForwards(list).map((f) => f.id)).toEqual([2, 6, 4, 5])
    expect(sshForwards(undefined)).toEqual([])
  })

  test("the dashboard does not switch on -R or public forwards", () => {
    expect(switchOnRefusal(fwd({}))).toBeUndefined()
    expect(switchOnRefusal(fwd({ bindAddr: "localhost" }))).toBeUndefined()
    expect(switchOnRefusal(fwd({ kind: "R" }))).toContain("ferrybox forwards on 3")
    expect(switchOnRefusal(fwd({ bindAddr: "0.0.0.0", public: true }))).toContain("other machines")
  })
})

describe("the New forward dialog", () => {
  const draft = (over: Partial<ForwardDraft>): ForwardDraft => ({ ...emptyDraft("web"), bindPort: "5432", targetPort: "5432", ...over })

  test("ports: 1 to 65535, 0 only where the server picks; empty is not yet a problem", () => {
    expect(portProblem("")).toBeUndefined()
    expect(portProblem("22")).toBeUndefined()
    expect(portProblem("65535")).toBeUndefined()
    expect(portProblem("0")).toBeDefined()
    expect(portProblem("0", true)).toBeUndefined()
    expect(portProblem("65536")).toBeDefined()
    expect(portProblem("80a")).toBeDefined()
    expect(portProblem("-1")).toBeDefined()
    expect(portProblem("+80")).toBeDefined()
  })

  test("addresses: names and IPs; * and empty only to bind", () => {
    expect(addrProblem("db.internal", false)).toBeUndefined()
    expect(addrProblem("10.0.4.12", false)).toBeUndefined()
    expect(addrProblem("[::1]", true)).toBeUndefined()
    expect(addrProblem("*", true)).toBeUndefined()
    expect(addrProblem("*", false)).toBeDefined()
    expect(addrProblem("-oProxyCommand=x", false)).toBeDefined()
    expect(addrProblem(".hidden", false)).toBeDefined()
    expect(addrProblem("a b", false)).toBeDefined()
    expect(addrProblem("/tmp/sock", false)).toContain("Unix socket")
    expect(isLoopback("")).toBeTrue()
    expect(isLoopback("127.0.0.2")).toBeTrue()
    expect(isLoopback("LOCALHOST")).toBeTrue()
    expect(isLoopback("0.0.0.0")).toBeFalse()
    expect(isLoopback("192.168.1.5")).toBeFalse()
  })

  test("problems by field, and when it is complete", () => {
    expect(draftProblems(draft({}))).toEqual({})
    expect(draftComplete(draft({}))).toBeTrue()
    expect(Object.keys(draftProblems(draft({ bindPort: "0", targetHost: "-x", targetPort: "99999" })))).toEqual([
      "bindPort",
      "targetHost",
      "targetPort",
    ])
    expect(draftProblems(draft({ kind: "R", bindPort: "0" }))).toEqual({})
    // -D has no target: its target fields do not count.
    expect(draftComplete(draft({ kind: "D", targetHost: "", targetPort: "" }))).toBeTrue()
    expect(draftComplete(draft({ host: "" }))).toBeFalse()
    expect(draftComplete(draft({ targetPort: "" }))).toBeFalse()
  })

  test("the spec, the request and the equivalent command", () => {
    expect(draftSpec(draft({}))).toBe("5432:localhost:5432")
    expect(draftSpec(draft({ bindAddr: "::1", targetHost: "fd00::5" }))).toBe("[::1]:5432:[fd00::5]:5432")
    expect(draftSpec(draft({ kind: "D", bindPort: "1080" }))).toBe("1080")
    expect(draftRequest(draft({ targetHost: " db " }))).toEqual({ host: "web", kind: "L", spec: "5432:db:5432" })
    expect(draftCommand(draft({}))).toBe("ferrybox forwards add web -L 5432:localhost:5432")
    expect(draftCommand(draft({ kind: "D", bindAddr: "0.0.0.0", bindPort: "1080" }))).toBe("ferrybox forwards add web -D 0.0.0.0:1080 -public")
    expect(draftCommand(emptyDraft())).toBe("ferrybox forwards add HOST -L PORT:localhost:PORT")
  })

  test("a public bind address is warned about and left to the CLI, as -R is", () => {
    expect(draftWarning(draft({}))).toBeUndefined()
    expect(draftWarning(draft({ bindAddr: "0.0.0.0" }))).toContain("every network this Mac is on")
    expect(draftWarning(draft({ bindAddr: "192.168.1.5" }))).toContain("reachable from other machines")
    expect(draftWarning(draft({ kind: "R", bindAddr: "*" }))).toContain("web's network")
    expect(dashboardRefusal(draft({}))).toBeUndefined()
    expect(dashboardRefusal(draft({ bindAddr: "127.0.0.1" }))).toBeUndefined()
    expect(dashboardRefusal(draft({ kind: "R" }))).toContain("-R")
    expect(dashboardRefusal(draft({ bindAddr: "0.0.0.0" }))).toContain("-public")
  })

  test("a free port near the one wanted", () => {
    expect(suggestPort(5432, [])).toBe(5432)
    expect(suggestPort(5432, [5432, 5433])).toBe(5434)
  })
})

describe("the Tunnels page lists every kind", () => {
  test("ssh, SSM and kubectl, by host", () => {
    const ssm = fwd({ id: 7, via: "ssm", host: "dev", targetHost: "orders.abc.rds.amazonaws.com", targetPort: 5432, bindPort: 5432 })
    const kube = fwd({ id: 8, via: "kubectl", host: "arn:ctx", kubeCluster: "eks", resource: "svc/web", targetPort: 80, bindPort: 18080 })
    expect(allTunnels([fwd({}), ssm, kube]).map((f) => f.id)).toEqual([7, 8, 3])
    expect(sshForwards([fwd({}), ssm, kube]).map((f) => f.id)).toEqual([8, 3])
  })

  test("an SSM tunnel in words, its kind and its switch", () => {
    const ssm = fwd({ id: 7, via: "ssm", host: "dev", targetHost: "orders.abc.rds.amazonaws.com", targetPort: 5432, bindPort: 5432 })
    expect(forwardInWords(ssm)).toBe("this Mac's 5432 → orders through SSM (dev)")
    expect(kindLabel(ssm)).toBe("Database")
    expect(ssmDatabase(ssm)).toBe("orders")
    expect(switchOnRefusal({ ...ssm, profileMissing: true })).toContain("AWS profile is gone")
    expect(switchOnRefusal(ssm)).toBeUndefined()
  })
})

describe("pages, links and the command box", () => {
  test("a forward's page is a detail page under Tunnels", () => {
    expect(forwardPath(3)).toBe("/tunnels/3")
    const r = routeFor("/tunnels/3")
    expect(r?.page.path).toBe("/tunnels")
    expect(r?.detail?.pattern).toBe("/tunnels/:id")
    expect(pageTitle(r)).toBe("Tunnel 3 · Tunnels")
    queryCache.set("/v1/forwards", { forwards: [fwd({})] })
    expect(pageTitle(r)).toBe("web-prod -L 5432 · Tunnels")
    expect(routeFor("/tunnels")?.page.section).toBe("Tunnels")
  })

  test("an SSM tunnel links its database, any other forward its own page", () => {
    expect(forwardHref(fwd({}))).toBe("/tunnels/3")
    expect(forwardHref(fwd({ via: "kubectl" }))).toBe("/tunnels/3")
    expect(forwardHref(fwd({ via: "ssm", host: "dev", targetHost: "orders.abc.rds.amazonaws.com" }))).toBe("/aws/databases/orders?profile=dev")
    expect(notificationPage({ kind: "forward.dropped", link: "/tunnels/4" })).toBe("/tunnels/4")
    expect(notificationPage({ kind: "forward.back", link: "/tunnels" })).toBe("/tunnels")
  })

  test("New forward, and every listed forward the cache knows", () => {
    const cache = new QueryCache()
    expect(forwardCommands(cache).map((i) => i.id)).toEqual(["act:new-forward"])
    cache.set("/v1/forwards", { forwards: [fwd({}), fwd({ id: 1, via: "ssm" })] })
    const items = forwardCommands(cache)
    expect(items.map((i) => i.id)).toEqual(["act:new-forward", "forward:3"])
    expect([items[1].group, items[1].href, items[1].label]).toEqual(["Forwards", "/tunnels/3", "this Mac's 5432 → db:5432 on web-prod"])
    expect(items[0].href).toBe("/tunnels?new=1")
  })

  test("the toasts after switching a forward on name it as a forward", () => {
    let now = 1_000_000
    const w = new TunnelWatch(() => now)
    w.expect(3, "web-prod -L 5432")
    now += 3_000
    const t = w.settle([fwd({ since: new Date(now).toISOString() })])
    expect(t).toEqual([{ id: 3, kind: "success", title: "Tunnel web-prod -L 5432 connected", description: "this Mac's 5432 → db:5432 on web-prod" }])
    w.expect(3, "web-prod -L 5432")
    expect(w.settle([fwd({ state: "waiting-for-you" })])[0].title).toBe("Tunnel web-prod -L 5432 waits for you")
  })
})

describe("small fixes", () => {
  test("the namespace's ssh folder", () => {
    expect(sshFolder({ namespace: "ferrybox-dev", ssh_dir: "~/.ssh/ferrybox-dev" })).toBe("~/.ssh/ferrybox-dev")
    expect(sshFolder({ namespace: "ferrybox-dev" })).toBe("~/.ssh/ferrybox-dev")
    expect(sshFolder(undefined)).toBe("~/.ssh/ferrybox")
  })

  test("activity kinds get an icon and a label, unknown ones too", () => {
    expect(kindInfo("upgrade").label).toBe("ferrybox upgrade")
    expect(kindInfo("upgrade").icon).not.toBe(kindInfo("something-new").icon)
    expect(kindInfo("kubectl-forward")).toEqual({ label: "Kubectl forward", icon: kindInfo("forward").icon })
    expect(kindInfo("kubectl").label).toBe("Kubectl")
    expect(kindInfo("something-new").label).toBe("Something new")
    expect(activityInvalidations({ kind: "upgrade" })).toEqual(["/v1/activity", "/v1/status", "/v1/update"])
    expect(activityInvalidations({ kind: "kubectl-forward" })).toEqual(["/v1/activity", "/v1/forwards"])
  })
})
