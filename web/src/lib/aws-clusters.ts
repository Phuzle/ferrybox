// The daemon routes behind the AWS Clusters and Contexts screens (T-43,
// T-54): EKS clusters per AWS profile, adding one to the kubeconfig (with
// the daemon's confirm token), the kubeconfig's contexts with their
// health, switching the current context, and kubectl port-forwards (the
// /v1/forwards routes with via "kubectl"). Types mirror the daemon's JSON.

import { ContainerIcon, ShipWheelIcon } from "lucide-react"

import { confirmFirst, request, type Confirm, type HealthState } from "@/lib/api"
import type { AddForwardResponse, Forward } from "@/lib/aws-databases"
import { registerCommandProvider } from "@/lib/commands"
import { buildPath, withSearch } from "@/lib/paths"

export type AWSCluster = {
  name: string
  arn: string
  version: string
  platform_version?: string
  // ACTIVE | CREATING | UPDATING | DELETING | FAILED | PENDING
  status: string
  endpoint?: string
  region: string
  created?: string
  // The kubeconfig context that points at it; absent: not in the
  // kubeconfig yet.
  context?: string
}

export type AWSClusters = {
  profile: string
  region?: string
  // The file Add to kubeconfig writes.
  kubeconfig: string
  clusters: AWSCluster[]
}

// The 409 body of a first POST /v1/aws/clusters/{name}/kubeconfig: what
// it will run, the file it changes and where the backup goes.
export type KubeconfigConfirm = Confirm & {
  command: string
  file: string
  backup_dir: string
}

export type KubeconfigResult = {
  cluster: string
  context: string
  file: string
  backup?: string
  output: string
}

// What taking a context out of the kubeconfig removes (kube.RemoveConfirm):
// its cluster and user too, when no other context uses them.
export type RemoveContextAsk = Confirm & {
  file: string
  backup_dir: string
  context: string
  cluster?: string
  user?: string
  current: boolean
}

export type KubeHealthState = "ok" | "failing" | "aws-signed-out" | "checking" | "unknown"

export type KubeHealth = {
  state: KubeHealthState
  error?: string
  checked?: string
}

export type KubeContext = {
  name: string
  cluster: string
  user: string
  namespace?: string
  server?: string
  current: boolean
  // The AWS profile its credentials come from, the EKS cluster's name and
  // region, for an EKS context.
  profile?: string
  eks_cluster?: string
  region?: string
  health: KubeHealth
}

export type KubeContexts = {
  file: string
  // false: kubectl is not installed; contexts is empty and install says
  // how to install it.
  kubectl: boolean
  install?: string
  current?: string
  contexts: KubeContext[]
}

// The body of POST /v1/forwards for a kubectl port-forward.
export type KubeForwardRequest = {
  via: "kubectl"
  host: string // the context
  kind: "L"
  namespace?: string
  resource: string // svc/<name> or pod/<name>
  spec: string // LOCAL:REMOTE
}

const enc = encodeURIComponent
const contextURL = (name: string) => `/v1/kube/contexts/${enc(name)}`

function listQuery(profile: string, region?: string, refresh = false) {
  const p = new URLSearchParams({ profile })
  if (region) p.set("region", region)
  if (refresh) p.set("refresh", "1")
  return p.toString()
}

// The query cache's keys for these routes (lib/query: a key is the API
// path a plain GET uses).
export const clusterKeys = {
  // every profile's list, for invalidation and the command box
  lists: "/v1/aws/clusters?",
  list: (profile: string, region?: string) => `/v1/aws/clusters?${listQuery(profile, region)}`,
  contexts: "/v1/kube/contexts",
  forwards: "/v1/forwards",
}

export const awsClusters = {
  // list without refresh GETs clusterKeys.list; with it, the daemon asks
  // AWS again instead of answering from its one-minute cache.
  list: (profile: string, region?: string, refresh = false) =>
    request<AWSClusters>(
      "GET",
      refresh ? `/v1/aws/clusters?${listQuery(profile, region, true)}` : clusterKeys.list(profile, region)
    ),
  // addToKubeconfig changes nothing: it answers with what it will run and
  // the token to confirm it with.
  addToKubeconfig: (name: string, profile: string, region?: string) =>
    confirmFirst<KubeconfigResult>(
      "POST",
      `/v1/aws/clusters/${enc(name)}/kubeconfig?${listQuery(profile, region)}`
    ) as Promise<{ confirm: KubeconfigConfirm } | { done: KubeconfigResult }>,
  confirmAddToKubeconfig: (name: string, profile: string, region: string | undefined, token: string) =>
    request<KubeconfigResult>(
      "POST",
      `/v1/aws/clusters/${enc(name)}/kubeconfig?${listQuery(profile, region)}&confirm=${enc(token)}`
    ),
  contexts: (refresh = false) =>
    request<KubeContexts>("GET", refresh ? `${clusterKeys.contexts}?refresh=1` : clusterKeys.contexts),
  useContext: (context: string) => request<{ current: string }>("POST", "/v1/kube/current", { context }),
  askRemoveContext: async (context: string): Promise<RemoveContextAsk> => {
    const r = await confirmFirst<unknown>("DELETE", contextURL(context))
    if ("confirm" in r) return r.confirm as RemoveContextAsk
    throw new Error("the daemon did not ask to confirm")
  },
  removeContext: (context: string, token: string) => request<unknown>("DELETE", `${contextURL(context)}?confirm=${enc(token)}`),
  openPortForward: (r: Omit<KubeForwardRequest, "via" | "kind">) =>
    request<AddForwardResponse>("POST", "/v1/forwards", {
      via: "kubectl",
      kind: "L",
      host: r.host,
      namespace: r.namespace || undefined,
      resource: r.resource,
      spec: r.spec,
    } satisfies KubeForwardRequest),
}

// ---- paths (convention 1 and 2)

export const clusterPattern = "/aws/clusters/:name"

export function clustersPath(profile?: string) {
  return withSearch("/aws/clusters", { profile })
}

export function contextsPath() {
  return "/aws/contexts"
}

// clusterPath is a cluster's own page; the profile (and region, when the
// list was asked for one) it is listed with are in the query.
export function clusterPath(profile: string, name: string, region?: string) {
  return withSearch(buildPath(clusterPattern, { name }), { profile, region })
}

// ---- pure helpers

// contextShortName is a context's name to show: an EKS context is named by
// its cluster's ARN (arn:aws:eks:region:account:cluster/name), shown as the
// cluster's name; any other name as it is.
export function contextShortName(name: string): string {
  const m = /^arn:aws[\w-]*:eks:[^:]*:[^:]*:cluster\/(.+)$/.exec(name)
  return m ? m[1] : name
}

// addedContext: aws added a context, rather than changing one that was
// there: only then does removing it put the kubeconfig back.
export const addedContext = (r: Pick<KubeconfigResult, "output">): boolean => /^Added new context /m.test(r.output)

// clusterForwards are the kubectl port-forwards to cluster: those whose
// context is the cluster's, and, when the cluster has no context (or AWS
// cannot list it), those the daemon says go to an EKS cluster of that name
// for profile. Newest last, as the daemon lists them.
export function clusterForwards(
  forwards: Forward[] | undefined,
  cluster: { name: string; context?: string },
  profile?: string
): Forward[] {
  return (forwards ?? []).filter(
    (f) =>
      f.via === "kubectl" &&
      (cluster.context
        ? f.host === cluster.context
        : f.kubeCluster === cluster.name && (!profile || !f.awsProfile || f.awsProfile === profile))
  )
}

// contextFor is the kubeconfig context of a cluster: the one the daemon
// named, else (an older list, or one asked before the context was added)
// one whose EKS cluster and profile are the cluster's.
export function contextFor(
  contexts: KubeContext[] | undefined,
  cluster: { name: string; context?: string; region?: string },
  profile?: string
): KubeContext | undefined {
  const all = contexts ?? []
  if (cluster.context) return all.find((c) => c.name === cluster.context)
  return all.find(
    (c) =>
      c.eks_cluster === cluster.name &&
      (!profile || c.profile === profile) &&
      (!cluster.region || !c.region || c.region === cluster.region)
  )
}

export type HealthLook = {
  dot: HealthState
  label: string
  // spinning: a check is running (show a spinner, not a dot).
  spinning?: boolean
}

// contextHealth is how a context's health shows: green ok, red failing,
// amber when its AWS sign-in is gone, a spinner while it is checked, grey
// when unknown.
export function contextHealth(state: KubeHealthState | undefined): HealthLook {
  switch (state) {
    case "ok":
      return { dot: "up", label: "Reachable" }
    case "failing":
      return { dot: "down", label: "Not reachable" }
    case "aws-signed-out":
      return { dot: "slow", label: "AWS sign-in ended" }
    case "checking":
      return { dot: "unknown", label: "Checking", spinning: true }
    default:
      return { dot: "unknown", label: "Not checked" }
  }
}

// anyChecking: a context's health is still being checked (poll again).
export function anyChecking(c: KubeContexts | undefined): boolean {
  return !!c?.contexts.some((x) => x.health.state === "checking")
}

// clusterHealth is the dot of an EKS cluster's status.
export function clusterHealth(status: string): HealthState {
  switch (status) {
    case "ACTIVE":
      return "up"
    case "FAILED":
    case "DELETING":
      return "down"
    case "CREATING":
    case "UPDATING":
    case "PENDING":
      return "slow"
    default:
      return "unknown"
  }
}

// parsePortSpec reads "LOCAL:REMOTE" (or one port, the same on both
// sides): the two ports, or undefined.
export function parsePortSpec(s: string): { local: number; remote: number } | undefined {
  const m = /^\s*(\d{1,5})\s*(?::\s*(\d{1,5})\s*)?$/.exec(s)
  if (!m) return undefined
  const local = Number(m[1])
  const remote = Number(m[2] ?? m[1])
  if (!validPort(local) || !validPort(remote)) return undefined
  return { local, remote }
}

export function validPort(n: number): boolean {
  return Number.isInteger(n) && n >= 1 && n <= 65535
}

export type ResourceKind = "svc" | "pod"

// A namespace is a DNS label (RFC 1123): lower case letters, digits and
// "-", at most 63. A service's name is one too, starting with a letter
// (RFC 1035); a pod's may also have dots, up to 253.
const dnsLabel = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/
const svcName = /^[a-z]([-a-z0-9]*[a-z0-9])?$/
const podName = /^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$/

// namespaceProblem says what is wrong with a namespace ("" is fine: the
// context's default).
export function namespaceProblem(ns: string): string | undefined {
  if (!ns) return undefined
  if (ns.length > 63 || !dnsLabel.test(ns))
    return "A namespace is lower case letters, digits and -, at most 63."
  return undefined
}

// resourceProblem says what is wrong with a service's or pod's name.
export function resourceProblem(kind: ResourceKind, name: string): string | undefined {
  if (!name) return `Name the ${kind === "svc" ? "service" : "pod"}.`
  if (kind === "svc" && (name.length > 63 || !svcName.test(name)))
    return "A service's name is lower case letters, digits and -, starting with a letter, at most 63."
  if (kind === "pod" && (name.length > 253 || !podName.test(name)))
    return "A pod's name is lower case letters, digits, - and ., at most 253."
  return undefined
}

export type PortForwardForm = {
  namespace: string
  kind: ResourceKind
  name: string
  local: string
  remote: string
}

export type PortForwardCheck = {
  ok: boolean
  namespace?: string
  name?: string
  local?: string
  remote?: string
  // taken: another saved forward uses the local port (a warning: the
  // daemon answers 409 only when that one is on).
  taken?: boolean
  // The request's parts, when ok.
  resource?: string
  spec?: string
}

// checkPortForward checks the Open port-forward form: a problem per field,
// and the resource and spec to send when there is none.
export function checkPortForward(f: PortForwardForm, taken: number[] = []): PortForwardCheck {
  const ns = f.namespace.trim()
  const name = f.name.trim()
  const out: PortForwardCheck = { ok: false }
  out.namespace = namespaceProblem(ns)
  out.name = resourceProblem(f.kind, name)
  const local = Number(f.local)
  const remote = Number(f.remote)
  if (!f.local || !validPort(local)) out.local = "A port from 1 to 65535."
  if (!f.remote || !validPort(remote)) out.remote = "A port from 1 to 65535."
  out.taken = !out.local && taken.includes(local)
  out.ok = !out.namespace && !out.name && !out.local && !out.remote && !out.taken
  if (out.ok) {
    out.resource = `${f.kind}/${name}`
    out.spec = `${local}:${remote}`
  }
  return out
}

// forwardTarget names where a kubectl port-forward goes: "svc/web:80 in
// default".
export function forwardTarget(f: Pick<Forward, "resource" | "targetPort" | "namespace">): string {
  const r = `${f.resource ?? "?"}${f.targetPort ? `:${f.targetPort}` : ""}`
  return f.namespace ? `${r} in ${f.namespace}` : r
}

// ---- the command box

// Clusters of every profile whose list the dashboard has loaded, and the
// kubeconfig's contexts.
registerCommandProvider("aws-clusters", (cache) =>
  cache.data<AWSClusters>(clusterKeys.lists).flatMap(({ data }) =>
    data.clusters.map((c) => ({
      id: `aws-eks:${data.profile}/${c.region}/${c.name}`,
      group: "Clusters",
      label: c.name,
      hint: `EKS ${c.version} · ${data.profile}`,
      keywords: [c.region, c.status, c.context ? "kubeconfig" : ""].filter(Boolean),
      icon: ShipWheelIcon,
      href: clusterPath(data.profile, c.name, data.region),
    }))
  )
)

registerCommandProvider("kube-contexts", (cache) => {
  const c = cache.state<KubeContexts>(clusterKeys.contexts).data
  return (c?.contexts ?? []).map((x) => ({
    id: `kube-context:${x.name}`,
    group: "Kube contexts",
    label: contextShortName(x.name),
    hint: [x.current ? "current" : "", x.profile, x.namespace].filter(Boolean).join(" · "),
    keywords: [x.name, x.cluster, x.eks_cluster, x.region, "kubectl", "context"].filter((k): k is string => !!k),
    icon: ContainerIcon,
    href: x.eks_cluster && x.profile ? clusterPath(x.profile, x.eks_cluster) : contextsPath(),
  }))
})
