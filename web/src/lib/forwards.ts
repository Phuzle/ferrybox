// The SSH Forwards screens' pure parts (T-80), without React so bun test
// drives them: which saved forwards they list, a forward in words, its
// page, the New forward dialog's checks and the command it equals, and
// the command box's forwards.
//
// The forwards themselves are sshm.ForwardStatus (Forward in
// lib/aws-databases, GET /v1/forwards). The Tunnels page lists them all;
// an SSM tunnel (via "ssm") has its page on AWS Databases, every other
// forward its own here: ssh's -L, -R and -D,
// kubectl port-forwards (T-54: also on their cluster's page, named by
// their resource and cluster), and kinds this dashboard does not know yet
// (another via), which are shown with what they say, not hidden.

import { CableIcon, PlusIcon } from "lucide-react"

import { request } from "@/lib/api"
import { contextShortName } from "@/lib/aws-clusters"
import { awsDBKeys, type AddForwardResponse, type Forward } from "@/lib/aws-databases"
import { registerCommandProvider, type CommandItem } from "@/lib/commands"
import { buildPath } from "@/lib/paths"
import { programLine, shellLine } from "@/lib/program"
import type { QueryCache } from "@/lib/query"

export const forwardsPath = "/tunnels"
export const forwardPattern = "/tunnels/:id"

// forwardPath is a forward's own page (convention 2).
export const forwardPath = (id: number | string) => buildPath(forwardPattern, { id: String(id) })

// The query cache's key: the same list the Databases screens read.
export const forwardsKeys = { list: awsDBKeys.forwards }

// isSSHForward: a forward through ssh (no via). isSSM: a tunnel to an AWS
// database through SSM, whose page is its database's. listedHere: a
// forward with its own page here (/tunnels/:id): everything but SSM.
export const isSSHForward = (f: Pick<Forward, "via">) => !f.via
export const isKubectl = (f: Pick<Forward, "via">) => f.via === "kubectl"
export const isSSM = (f: Pick<Forward, "via">) => f.via === "ssm"
export const listedHere = (f: Pick<Forward, "via">) => !isSSM(f)

const byHost = (a: Forward, b: Forward) => forwardHost(a).localeCompare(forwardHost(b)) || a.id - b.id

// sshForwards are the forwards with their own page (not SSM), by host (a
// kubectl port-forward's by its cluster, not its context's ARN).
export function sshForwards(list: Forward[] | undefined): Forward[] {
  return (list ?? []).filter(listedHere).sort(byHost)
}

// allTunnels is every saved forward, for the Tunnels page: ssh forwards,
// SSM database tunnels and kubectl port-forwards, by host.
export function allTunnels(list: Forward[] | undefined): Forward[] {
  return [...(list ?? [])].sort(byHost)
}

// ssmDatabase is the database an SSM tunnel reaches: its endpoint's first
// label, the RDS instance id (as tunnelHref).
export function ssmDatabase(f: Pick<Forward, "targetHost">): string | undefined {
  return f.targetHost?.split(".")[0] || undefined
}

// forwardHost is where a forward goes through, for people: the ssh host,
// or a kubectl port-forward's EKS cluster (else its context's short name).
export function forwardHost(f: Pick<Forward, "host" | "via" | "kubeCluster">): string {
  return isKubectl(f) ? (f.kubeCluster ?? contextShortName(f.host)) : f.host
}

// kubectlTarget is a kubectl port-forward's far end: "svc/web:80 in shop".
export function kubectlTarget(f: Pick<Forward, "resource" | "targetPort" | "namespace">): string {
  return `${f.resource ?? "?"}:${f.targetPort ?? "?"}${f.namespace ? ` in ${f.namespace}` : ""}`
}

// findForward is the forward a page address names (its id).
export function findForward(list: Forward[] | undefined, id: string): Forward | undefined {
  return (list ?? []).find((f) => String(f.id) === id)
}

// kindLabel is a forward's kind in a word: Local (-L), Remote (-R), SOCKS
// (-D); another kind as it comes.
export function kindLabel(f: Pick<Forward, "kind" | "via">): string {
  if (f.via === "ssm") return "Database"
  if (f.via) return f.via === "kubectl" ? "kubectl" : f.via
  switch (f.kind) {
    case "L":
      return "Local"
    case "R":
      return "Remote"
    case "D":
      return "SOCKS"
  }
  return f.kind || "Forward"
}

// kindFlag is the ssh flag of a kind ("-L"), or "" for one ssh does not have.
export function kindFlag(kind: string): string {
  return kind === "L" || kind === "R" || kind === "D" ? `-${kind}` : ""
}

const bracket = (a: string) => (a.includes(":") ? `[${a}]` : a)

// isLoopback: a bind address only this machine reaches ("" is ssh's
// default, loopback), as sshm's loopbackBind.
export function isLoopback(addr: string | undefined): boolean {
  const a = (addr ?? "").trim().toLowerCase()
  if (a === "" || a === "localhost" || a === "::1") return true
  return /^127\.\d{1,3}\.\d{1,3}\.\d{1,3}$/.test(a)
}

// isWildcard: a bind address that listens on every interface.
export function isWildcard(addr: string | undefined): boolean {
  const a = (addr ?? "").trim()
  return a === "*" || a === "0.0.0.0" || a === "::"
}

// where is "5432", or "0.0.0.0:5432" when it does not listen on loopback.
function listen(addr: string | undefined, port: number, kind: string): string {
  if (kind === "R" && port === 0) return "a port the host picks"
  return isLoopback(addr) ? String(port) : `${bracket(addr!)}:${port}`
}

function target(f: Pick<Forward, "targetHost" | "targetPort">): string {
  return `${bracket(f.targetHost ?? "?")}:${f.targetPort ?? "?"}`
}

// forwardInWords says what a forward does, for people:
//
//	-L  this Mac's 5432 → db:5432 on web-prod
//	-R  web-prod's 9000 → localhost:3000 on this Mac
//	-D  SOCKS proxy on this Mac's 1080, out through jump
//	kubectl  this Mac's 18080 → svc/web:80 in shop on orders-eks (kubectl)
//	ssm  this Mac's 5432 → orders-db through SSM (prod)
//
// A via this dashboard does not know is "this Mac's 8080 → svc/api:80
// through cluster (via)".
export function forwardInWords(
  f: Pick<Forward, "host" | "kind" | "bindAddr" | "bindPort" | "targetHost" | "targetPort" | "via"> &
    Partial<Pick<Forward, "resource" | "namespace" | "kubeCluster">>,
  here = "this Mac"
): string {
  const at = listen(f.bindAddr, f.bindPort, f.kind)
  if (isKubectl(f) && f.resource) return `${here}'s ${at} → ${kubectlTarget(f)} on ${forwardHost(f)} (kubectl)`
  if (isSSM(f)) return `${here}'s ${at} → ${ssmDatabase(f) ?? target(f)} through SSM (${f.host})`
  if (f.via && f.via !== "ssm") {
    return `${here}'s ${at}${f.targetHost ? ` → ${target(f)}` : ""} through ${f.host} (${f.via})`
  }
  switch (f.kind) {
    case "L":
      return `${here}'s ${at} → ${target(f)} on ${f.host}`
    case "R":
      return `${f.host}'s ${at} → ${target(f)} on ${here}`
    case "D":
      return `SOCKS proxy on ${here}'s ${at}, out through ${f.host}`
  }
  return `${at}${f.targetHost ? ` → ${target(f)}` : ""} through ${f.host}`
}

// forwardSpec is the forward in ssh's syntax, as `ferrybox forwards ls` shows
// it: "-L 5432:db:5432", "-D 127.0.0.1:1080"; a kubectl port-forward's in
// kubectl's: "-n shop svc/web 18080:80".
export function forwardSpec(
  f: Pick<Forward, "kind" | "bindAddr" | "bindPort" | "targetHost" | "targetPort"> &
    Partial<Pick<Forward, "via" | "resource" | "namespace">>
): string {
  if (f.via === "kubectl" && f.resource)
    return `${f.namespace ? `-n ${f.namespace} ` : ""}${f.resource} ${f.bindPort}:${f.targetPort ?? "?"}`
  const bind = `${f.bindAddr ? `${bracket(f.bindAddr)}:` : ""}${f.bindPort}`
  const to = f.kind === "D" || !f.targetHost ? "" : `:${bracket(f.targetHost)}:${f.targetPort}`
  const flag = kindFlag(f.kind) || f.kind
  return `${flag} ${bind}${to}`
}

// forwardTitle names a forward's page: "web-prod -L 5432"; a kubectl
// port-forward's "orders-eks svc/web 18080".
export function forwardTitle(
  f: Pick<Forward, "host" | "kind" | "bindPort"> & Partial<Pick<Forward, "via" | "resource" | "kubeCluster">>
): string {
  if (f.via === "kubectl" && f.resource) return `${forwardHost(f)} ${f.resource} ${f.bindPort}`
  return `${f.host} ${kindFlag(f.kind) || f.kind} ${f.bindPort}`
}

// forwardLocal is the address clients of a local forward (-L, -D) connect
// to on this Mac; undefined for -R, which listens on the server.
export function forwardLocal(f: Pick<Forward, "kind" | "bindAddr" | "bindPort">): string | undefined {
  if (f.kind === "R") return undefined
  const a = !f.bindAddr || f.bindAddr === "127.0.0.1" || f.bindAddr === "*" || f.bindAddr === "0.0.0.0" ? "localhost" : f.bindAddr
  return `${bracket(a)}:${f.bindPort}`
}

// leadsTo is a tunnel's far end in a list: what it reaches, and its port.
export function leadsTo(f: Pick<Forward, "host" | "kind" | "targetHost" | "targetPort" | "via" | "resource">): { name: string; port?: number } {
  if (isKubectl(f)) return { name: f.resource?.replace(/^(svc|service)\//, "") ?? "service", port: f.targetPort }
  if (isSSM(f)) return { name: ssmDatabase(f) ?? f.targetHost ?? "database", port: f.targetPort }
  if (f.kind === "D") return { name: "anywhere (SOCKS)" }
  if (f.kind === "R") return { name: isLoopback(f.targetHost) ? "this Mac" : f.targetHost!, port: f.targetPort }
  return { name: isLoopback(f.targetHost) ? f.host : f.targetHost!, port: f.targetPort }
}

// listensAt is where a tunnel is reached: "localhost:5432", or on the host
// for -R.
export const listensAt = (f: Pick<Forward, "host" | "kind" | "bindAddr" | "bindPort">): string => forwardLocal(f) ?? `${f.host}:${f.bindPort || "any"}`

// switchOnRefusal is why the dashboard may not switch f on (the daemon
// answers 403, sshm dashboardForward): -R listens on the server, and a
// public bind address is the CLI's to open. Switching off is always
// allowed.
export function switchOnRefusal(
  f: Pick<Forward, "id" | "kind" | "bindAddr" | "public"> & Partial<Pick<Forward, "profileMissing">>
): string | undefined {
  if (f.profileMissing) return "Its AWS profile is gone: pick another on its database's page."
  const on = programLine(`forwards on ${f.id}`)
  if (f.kind === "R") return `A -R forward listens on the server: switch it on with ${on}.`
  if (f.public || !isLoopback(f.bindAddr)) return `It listens where other machines can connect: switch it on with ${on}.`
  return undefined
}

// ---- the New forward dialog

export type ForwardKind = "L" | "R" | "D"

// A forward being written in the dialog: every field as typed.
export type ForwardDraft = {
  host: string
  kind: ForwardKind
  bindAddr: string
  bindPort: string
  targetHost: string
  targetPort: string
}

export const emptyDraft = (host = ""): ForwardDraft => ({
  host,
  kind: "L",
  bindAddr: "",
  bindPort: "",
  targetHost: "localhost",
  targetPort: "",
})

// portProblem checks a port as typed: 1 to 65535 (0 too where the server
// picks, -R). "" is not a problem yet (the form is not complete).
export function portProblem(s: string, zeroOK = false): string | undefined {
  const t = s.trim()
  if (t === "") return undefined
  if (!/^\d+$/.test(t)) return "A port is a number."
  const n = Number(t)
  if (n > 65535 || (n === 0 && !zeroOK)) return zeroOK ? "A port from 0 (the host picks) to 65535." : "A port from 1 to 65535."
  return undefined
}

// addrProblem checks a host name or IP address as typed, as sshm's
// validAddr: "" and * are a bind address's only ("" is loopback).
export function addrProblem(s: string, bind: boolean): string | undefined {
  const t = s.trim().replace(/^\[(.*)\]$/, "$1")
  if (t === "") return undefined
  if (bind && t === "*") return undefined
  if (t.includes(":")) return /^[0-9A-Fa-f:.]+$/.test(t) ? undefined : "Not an IPv6 address."
  if (t.startsWith("/")) return "Unix socket forwards are not supported."
  if (t.length > 253 || t.startsWith("-") || t.startsWith(".") || !/^[A-Za-z0-9._-]+$/.test(t))
    return "Use an IP address or a host name (letters, digits and . _ -), not starting with - or a dot."
  return undefined
}

export type DraftProblems = Partial<Record<"host" | "bindAddr" | "bindPort" | "targetHost" | "targetPort", string>>

export function draftProblems(d: ForwardDraft): DraftProblems {
  const out: DraftProblems = {}
  if (d.host && /[\s"'\\#,=*?!]/.test(d.host)) out.host = "Pick a host from the list."
  const b = addrProblem(d.bindAddr, true)
  if (b) out.bindAddr = b
  const p = portProblem(d.bindPort, d.kind === "R")
  if (p) out.bindPort = p
  if (d.kind !== "D") {
    const th = addrProblem(d.targetHost, false)
    if (th) out.targetHost = th
    const tp = portProblem(d.targetPort)
    if (tp) out.targetPort = tp
  }
  return out
}

// draftComplete: every field the kind needs is filled in, and none has a
// problem.
export function draftComplete(d: ForwardDraft): boolean {
  if (!d.host.trim() || !d.bindPort.trim()) return false
  if (d.kind !== "D" && (!d.targetHost.trim() || !d.targetPort.trim())) return false
  return Object.keys(draftProblems(d)).length === 0
}

const clean = (a: string) => a.trim().replace(/^\[(.*)\]$/, "$1")

// draftExposed: it listens where other machines can connect (for -R, on
// the server's network), which needs -public.
export const draftExposed = (d: ForwardDraft) => !isLoopback(clean(d.bindAddr))

// draftSpec is the draft in ssh's syntax: [bind:]port[:host:hostport].
export function draftSpec(d: ForwardDraft): string {
  const bind = clean(d.bindAddr)
  const parts = [bind ? bracket(bind) : "", d.bindPort.trim() || "PORT"].filter(Boolean)
  if (d.kind !== "D") parts.push(bracket(clean(d.targetHost)) || "HOST", d.targetPort.trim() || "PORT")
  return parts.join(":")
}

// draftCommand is the `ferrybox forwards add` that saves the same forward: the
// way to add what the dashboard will not (-R, a public bind address).
export function draftCommand(d: ForwardDraft): string {
  return programLine(shellLine(["forwards", "add", d.host.trim() || "HOST", `-${d.kind}`, draftSpec(d), ...(draftExposed(d) ? ["-public"] : [])]))
}

// draftWarning is what to know before saving: a bind address other
// machines can reach.
export function draftWarning(d: ForwardDraft): string | undefined {
  if (!draftExposed(d)) return undefined
  const bind = clean(d.bindAddr)
  const where = d.kind === "R" ? `${d.host.trim() || "the host"}'s network` : "every network this Mac is on"
  return isWildcard(bind)
    ? `${bind} listens on ${where}: anyone who can reach it can use the forward.`
    : `${bind} is reachable from other machines (${where.replace(/^every network/, "a network")}): anyone who can reach it can use the forward.`
}

// dashboardRefusal is why the daemon will not take this draft from the
// dashboard (sshm dashboardForward), so the dialog offers the command
// instead of a button that fails: -R listens on the server, and a bind
// address other machines reach needs -public, which only the CLI says.
export function dashboardRefusal(d: ForwardDraft): string | undefined {
  if (d.kind === "R")
    return "The dashboard does not add -R forwards: they listen on the host, where its sshd (GatewayPorts) decides the address. Run the command in a terminal."
  if (draftExposed(d))
    return "The dashboard only opens forwards on this Mac's loopback (localhost, 127.0.0.1, ::1). Run the command in a terminal: it has -public."
  return undefined
}

// draftRequest is the body of POST /v1/forwards (sshm.AddForwardRequest).
export function draftRequest(d: ForwardDraft): { host: string; kind: ForwardKind; spec: string } {
  return { host: d.host.trim(), kind: d.kind, spec: draftSpec(d) }
}

// forwardsApi adds a forward (POST /v1/forwards, behind the session; the
// daemon takes only loopback -L and -D from the dashboard). Switching and
// removing are awsDB.switchForward and awsDB.removeForward.
export const forwardsApi = {
  add: (d: ForwardDraft) => request<AddForwardResponse>("POST", "/v1/forwards", draftRequest(d)),
}

// suggestPort is a free local port near want: want itself unless a saved
// forward has it.
export function suggestPort(want: number, taken: number[]): number {
  let p = want
  while (taken.includes(p) && p < 65535) p++
  return p
}

// ---- the command box

// forwardCommands are the New forward action and every listed forward the
// cache knows (go to its page).
export function forwardCommands(cache: QueryCache): CommandItem[] {
  const items: CommandItem[] = [
    {
      id: "act:new-forward",
      group: "Actions",
      label: "New forward",
      icon: PlusIcon,
      keywords: ["port forward", "tunnel", "ssh -L", "socks", "add forward"],
      href: `${forwardsPath}?new=1`,
    },
  ]
  for (const { data } of cache.data<{ forwards: Forward[] }>((k) => k === forwardsKeys.list)) {
    for (const f of sshForwards(data.forwards)) {
      items.push({
        id: `forward:${f.id}`,
        group: "Forwards",
        label: forwardInWords(f),
        hint: `${kindLabel(f)} · ${forwardHost(f)}`,
        keywords: [
          f.host,
          forwardHost(f),
          forwardSpec(f),
          String(f.bindPort),
          f.targetHost ?? "",
          f.resource ?? "",
          f.namespace ?? "",
          "forward",
          isKubectl(f) ? "port-forward kubernetes" : "",
        ].filter(Boolean),
        icon: CableIcon,
        href: forwardPath(f.id),
      })
    }
  }
  return items
}

registerCommandProvider("ssh-forwards", forwardCommands)
