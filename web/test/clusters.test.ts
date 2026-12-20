// The EKS clusters, kube contexts and kubectl port-forwards' pure parts
// (T-43, T-54): context names, which forwards belong to a cluster, health
// looks, the Open port-forward form's checks, paths and links.

import { describe, expect, test } from "bun:test"

import {
  anyChecking,
  checkPortForward,
  clusterForwards,
  clusterHealth,
  clusterKeys,
  clusterPath,
  clustersPath,
  contextFor,
  contextHealth,
  contextShortName,
  forwardTarget,
  namespaceProblem,
  parsePortSpec,
  resourceProblem,
  type KubeContext,
  type KubeContexts,
} from "@/lib/aws-clusters"
import { forwardNoun, toolInstall, type Forward } from "@/lib/aws-databases"
import { tunnelHref } from "@/lib/links"
import { routeFor } from "@/lib/nav"
import { matches } from "@/lib/query"
import { TunnelWatch } from "@/lib/tunnel-watch"

const arn = "arn:aws:eks:eu-west-1:111122223333:cluster/orders-eks"

const fwd = (over: Partial<Forward>): Forward => ({
  id: 1,
  host: arn,
  kind: "L",
  bindPort: 8080,
  targetPort: 80,
  via: "kubectl",
  resource: "svc/web",
  enabled: true,
  created: "2026-12-20T10:00:00Z",
  state: "connected",
  retries: 0,
  ...over,
})

const ctx = (over: Partial<KubeContext>): KubeContext => ({
  name: arn,
  cluster: arn,
  user: arn,
  current: false,
  health: { state: "ok" },
  ...over,
})

describe("contextShortName", () => {
  test("an EKS ARN shows as the cluster's name", () => {
    expect(contextShortName(arn)).toBe("orders-eks")
    expect(contextShortName("arn:aws-cn:eks:cn-north-1:1:cluster/a.b")).toBe("a.b")
  })
  test("other names stay", () => {
    expect(contextShortName("minikube")).toBe("minikube")
    expect(contextShortName("arn:aws:iam::1:role/x")).toBe("arn:aws:iam::1:role/x")
  })
})

describe("clusterForwards", () => {
  const all = [
    fwd({ id: 1 }),
    fwd({ id: 2, host: "minikube" }),
    fwd({ id: 3, via: "ssm", host: "dev" }),
    fwd({ id: 4, host: "other-ctx", kubeCluster: "orders-eks", awsProfile: "dev" }),
    fwd({ id: 5, host: "x", kubeCluster: "orders-eks", awsProfile: "prod" }),
  ]
  test("by the cluster's context", () => {
    expect(clusterForwards(all, { name: "orders-eks", context: arn }, "dev").map((f) => f.id)).toEqual([1])
  })
  test("no context: by EKS cluster name and profile", () => {
    expect(clusterForwards(all, { name: "orders-eks" }, "dev").map((f) => f.id)).toEqual([4])
    expect(clusterForwards(all, { name: "orders-eks" }).map((f) => f.id)).toEqual([4, 5])
  })
  test("never SSM tunnels", () => {
    expect(clusterForwards(all, { name: "dev", context: "dev" })).toEqual([])
    expect(clusterForwards(undefined, { name: "x" })).toEqual([])
  })
})

describe("contextFor", () => {
  const list = [ctx({}), ctx({ name: "b", eks_cluster: "search-eks", profile: "dev", region: "eu-west-1" })]
  test("the named context", () => {
    expect(contextFor(list, { name: "orders-eks", context: arn })?.name).toBe(arn)
    expect(contextFor(list, { name: "orders-eks", context: "gone" })).toBeUndefined()
  })
  test("else by EKS cluster, profile and region", () => {
    expect(contextFor(list, { name: "search-eks", region: "eu-west-1" }, "dev")?.name).toBe("b")
    expect(contextFor(list, { name: "search-eks" }, "prod")).toBeUndefined()
    expect(contextFor(list, { name: "search-eks", region: "us-east-1" }, "dev")).toBeUndefined()
  })
})

describe("health looks", () => {
  test("contexts", () => {
    expect(contextHealth("ok").dot).toBe("up")
    expect(contextHealth("failing").dot).toBe("down")
    expect(contextHealth("aws-signed-out").dot).toBe("slow")
    expect(contextHealth("checking").spinning).toBeTrue()
    expect(contextHealth("unknown").dot).toBe("unknown")
    expect(contextHealth(undefined).label).toBe("Not checked")
  })
  test("clusters", () => {
    expect(clusterHealth("ACTIVE")).toBe("up")
    expect(clusterHealth("CREATING")).toBe("slow")
    expect(clusterHealth("FAILED")).toBe("down")
    expect(clusterHealth("WHATEVER")).toBe("unknown")
  })
  test("anyChecking", () => {
    const list = (states: KubeContext["health"]["state"][]): KubeContexts => ({
      file: "f",
      kubectl: true,
      contexts: states.map((state, i) => ctx({ name: String(i), health: { state } })),
    })
    expect(anyChecking(list(["ok", "checking"]))).toBeTrue()
    expect(anyChecking(list(["ok", "failing"]))).toBeFalse()
    expect(anyChecking(undefined)).toBeFalse()
  })
})

describe("port-forward form", () => {
  test("parsePortSpec", () => {
    expect(parsePortSpec("8080:80")).toEqual({ local: 8080, remote: 80 })
    expect(parsePortSpec(" 5432 ")).toEqual({ local: 5432, remote: 5432 })
    expect(parsePortSpec("0:80")).toBeUndefined()
    expect(parsePortSpec("8080:70000")).toBeUndefined()
    expect(parsePortSpec("a:b")).toBeUndefined()
    expect(parsePortSpec("1:2:3")).toBeUndefined()
  })
  test("names", () => {
    expect(namespaceProblem("")).toBeUndefined()
    expect(namespaceProblem("kube-system")).toBeUndefined()
    expect(namespaceProblem("Kube")).toBeDefined()
    expect(namespaceProblem("a".repeat(64))).toBeDefined()
    expect(resourceProblem("svc", "web")).toBeUndefined()
    expect(resourceProblem("svc", "1web")).toBeDefined()
    expect(resourceProblem("svc", "")).toBe("Name the service.")
    expect(resourceProblem("pod", "web-6d4cf.abc")).toBeUndefined()
    expect(resourceProblem("pod", "web_1")).toBeDefined()
  })
  test("checkPortForward builds the request", () => {
    const ok = checkPortForward({ namespace: " shop ", kind: "svc", name: " web ", local: "8080", remote: "80" })
    expect(ok.ok).toBeTrue()
    expect(ok.resource).toBe("svc/web")
    expect(ok.spec).toBe("8080:80")
    const bad = checkPortForward({ namespace: "", kind: "pod", name: "", local: "0", remote: "" }, [8080])
    expect(bad.ok).toBeFalse()
    expect(bad.name).toBe("Name the pod.")
    expect(bad.local).toBeDefined()
    expect(bad.remote).toBeDefined()
    expect(bad.resource).toBeUndefined()
    const taken = checkPortForward({ namespace: "", kind: "svc", name: "web", local: "8080", remote: "80" }, [8080])
    expect(taken.ok).toBeFalse()
    expect(taken.taken).toBeTrue()
  })
  test("forwardTarget", () => {
    expect(forwardTarget({ resource: "svc/web", targetPort: 80, namespace: "shop" })).toBe("svc/web:80 in shop")
    expect(forwardTarget({ resource: "pod/x", targetPort: 9090 })).toBe("pod/x:9090")
  })
})

describe("paths and links", () => {
  test("cluster pages", () => {
    expect(clustersPath()).toBe("/aws/clusters")
    expect(clustersPath("dev")).toBe("/aws/clusters?profile=dev")
    expect(clusterPath("dev", "orders-eks")).toBe("/aws/clusters/orders-eks?profile=dev")
    expect(clusterPath("dev", "a b", "eu-west-1")).toBe("/aws/clusters/a%20b?profile=dev&region=eu-west-1")
    expect(routeFor("/aws/clusters/orders-eks")?.detail?.title({ name: "orders-eks" })).toBe("orders-eks")
    expect(routeFor("/aws/contexts")?.page.parent).toBe("/aws/clusters")
  })
  test("query keys", () => {
    expect(clusterKeys.list("dev")).toBe("/v1/aws/clusters?profile=dev")
    expect(clusterKeys.list("dev", "eu-west-1")).toBe("/v1/aws/clusters?profile=dev&region=eu-west-1")
    expect(matches(clusterKeys.lists, clusterKeys.list("dev"))).toBeTrue()
    expect(matches(clusterKeys.lists, "/v1/aws/clusters/x/kubeconfig")).toBeFalse()
  })
  test("a kubectl forward opens its cluster", () => {
    expect(tunnelHref(fwd({ kubeCluster: "orders-eks", awsProfile: "dev" }))).toBe("/aws/clusters/orders-eks?profile=dev")
    expect(tunnelHref(fwd({ kubeCluster: "orders-eks" }))).toBe("/aws/clusters")
    expect(tunnelHref(fwd({}))).toBe("/aws/clusters")
  })
})

describe("kubectl forwards elsewhere", () => {
  test("needs-tool is kubectl", () => {
    expect(toolInstall(fwd({ state: "needs-tool" }))).toEqual({ tool: "kubectl", command: "brew install kubectl" })
    expect(forwardNoun(fwd({}))).toBe("port-forward")
    expect(forwardNoun({ via: "ssm" })).toBe("tunnel")
  })
  test("the toast after starting one", () => {
    let now = 1_000_000
    const w = new TunnelWatch(() => now)
    w.expect(1, "localhost:8080")
    now += 3_000
    const toasts = w.settle([fwd({ namespace: "shop", since: new Date(now).toISOString() })])
    expect(toasts).toEqual([
      { id: 1, kind: "success", title: "Port-forward on localhost:8080 connected", description: "svc/web:80 in shop" },
    ])
    w.expect(1, "localhost:8080")
    expect(w.settle([fwd({ state: "needs-aws-sign-in", awsProfile: "dev" })])[0].description).toBe(
      "Sign in to dev again; the port-forward starts by itself then."
    )
  })
})
