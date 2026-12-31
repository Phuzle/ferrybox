// What the Apps pages say about states, and in which order trouble comes.
// No React in here (bun test drives this).

import { timeAgo } from "@/lib/format"
import type { Tone } from "@/lib/tone"
import { byTone } from "@/lib/tone"
import type { App, AppsHost, Deployment, Domain, Environment, Kind, Restore, State } from "@/pages/apps/api"

export const stateWord: Record<State, string> = {
  waiting: "Waiting",
  checking: "Checking",
  fetching: "Fetching images",
  backing_up: "Backing up",
  rehearsing: "Rehearsing",
  migrating: "Running the job",
  switching: "Switching",
  verifying: "Checking the domain",
  live: "Live",
  went_back: "Went back",
  stopped: "Stopped",
  broken: "Broken",
  unknown: "Not known",
}

// The steps a deployment of this round goes through, in order (part 4:
// apps-api section 7). The others come with safe updates.
export const roundSteps: State[] = ["waiting", "checking", "fetching", "switching", "live"]

export const stepDoing: Partial<Record<State, string>> = {
  waiting: "Waiting for the host",
  checking: "Checking the host",
  fetching: "Fetching images",
  switching: "Starting the new version",
  live: "Live",
}

const ends: State[] = ["live", "went_back", "stopped", "broken"]
export const isRunning = (s: State) => !ends.includes(s) && s !== "unknown"

export function stateTone(s: State): Tone {
  switch (s) {
    case "live":
      return "ok"
    case "went_back":
    case "unknown":
      return "warn"
    case "broken":
      return "bad"
    case "stopped":
      return "idle"
  }
  return "ok"
}

export const kindWord: Record<Kind, string> = { web: "Web", worker: "Worker", job: "Job", data: "Data" }
export const kindWhat: Record<Kind, string> = {
  web: "Gets visitors through a domain.",
  worker: "Works in the background.",
  job: "Runs once before the new version starts, such as migrations.",
  data: "A database. A deployment never touches it.",
}

// codeWhy is a deployment's machine code in words (types.go Code*).
const codeWhy: Record<string, string> = {
  replaced: "A newer deployment took its place.",
  by_user: "You stopped it.",
  no_host: "The host did not answer.",
  other_owner: "Another ferrybox manages this host.",
  no_room: "Not enough disk or memory for one more copy.",
  pull: "An image could not be fetched.",
  health: "The new version never became healthy.",
  back_failed: "Going back failed too. Look at the host.",
  helper_gone: "The helper on the host stopped before it ended.",
  no_answer: "The host does not answer yet.",
}
export const deploymentWhy = (d: Pick<Deployment, "why" | "code" | "error">) => d.error || (d.code && codeWhy[d.code]) || d.why || undefined

// envState is what an environment shows: its running or last deployment's
// state; live when it has a version and nothing else is known.
export function envState(e: Environment): State {
  const d = e.deployment
  // Stopped by Stop, unless a deployment runs now (it starts a version).
  if (e.stopped && !(d && isRunning(d.state))) return "stopped"
  // A deployment that ended before the switch left the live version as it
  // was: Go's stopped says whether the app was stopped (T-122 second c2).
  if (d?.state === "stopped") return e.current ? "live" : "stopped"
  if (d) return d.state
  return e.current ? "live" : "stopped"
}

// A certificate that did not renew still serves until it ends: a warning
// until then, red only once it has ended.
const ended = (d: Domain, now: number) => !!d.certificate && !d.http && Date.parse(d.certificate.not_after) <= now

export function domainTone(d: Domain, now = Date.now()): Tone {
  if (ended(d, now)) return "bad"
  if (d.certificate?.renew_error && !d.http) return "warn"
  if (d.dns.state === "wrong" || d.dns.state === "missing" || d.dns.state === "no_ports" || d.dns.state === "no_address") return "warn"
  if (d.certificate && !d.http && Date.parse(d.certificate.not_after) - now < 14 * 86_400_000) return "warn"
  return "ok"
}

export const daysLeft = (iso: string, now = Date.now()) => Math.max(0, Math.round((Date.parse(iso) - now) / 86_400_000))

export function domainWord(d: Domain, now = Date.now()): string {
  if (ended(d, now)) return "Certificate ended"
  if (d.certificate?.renew_error && !d.http) return "Renewal failed"
  if (d.dns.state === "wrong") return "DNS points elsewhere"
  if (d.dns.state === "missing") return "No DNS record"
  if (d.dns.state === "no_ports") return "Ports 80 and 443 closed"
  if (d.dns.state === "no_address") return "Host address unknown"
  if (d.dns.state === "unchecked") return "Not checked yet"
  if (d.http) return "Works, HTTP only"
  if (!d.certificate) return "No certificate yet"
  return domainTone(d, now) === "warn" ? `Certificate ends in ${daysLeft(d.certificate.not_after, now)} days` : "Works"
}

// record is the DNS record to add, as one line.
export const record = (d: Domain) => `${d.dns.want.type} ${d.dns.want.name} ${d.dns.want.values.join(" ")}`

// worst is the environment an app's row speaks for: the one in trouble,
// else the one deploying, else production.
export function worst(a: App): Environment | undefined {
  const order = (e: Environment) => (stateTone(envState(e)) !== "ok" ? 0 : isRunning(envState(e)) ? 1 : e.name === "production" ? 2 : 3)
  return [...a.environments].sort((x, y) => order(x) - order(y))[0]
}

export function appTone(a: App, now = Date.now()): Tone {
  const e = worst(a)
  if (!e) return "idle"
  const t = stateTone(envState(e))
  if (t !== "ok") return t
  const d = e.domains.map((x) => domainTone(x, now))
  return d.includes("bad") ? "bad" : d.includes("warn") ? "warn" : "ok"
}

// appWhy is the one line under an app's name that says what is wrong.
export function appWhy(a: App, now = Date.now()): string | undefined {
  const e = worst(a)
  if (!e) return undefined
  const s = envState(e)
  if (e.deployment && stateTone(s) !== "ok" && s !== "stopped") return deploymentWhy(e.deployment)
  const d = e.domains.find((x) => domainTone(x, now) !== "ok")
  if (d) return d.dns.state === "wrong" || d.dns.state === "missing" ? `${d.name}: add ${record(d)}` : `${d.name}: ${domainWord(d, now).toLowerCase()}`
  return undefined
}

// sortApps: trouble first, then those deploying, then by name.
export function sortApps(apps: App[], now = Date.now()): { a: App; tone: Tone; busy: boolean }[] {
  return apps
    .map((a) => {
      const e = worst(a)
      return { a, tone: appTone(a, now), busy: !!e && isRunning(envState(e)) }
    })
    .sort((x, y) => byTone(x.tone, y.tone) || Number(y.busy) - Number(x.busy) || x.a.name.localeCompare(y.a.name))
}

// hostWord is a host's place for apps.
export function hostWord(h: AppsHost): [string, Tone] {
  if (h.unreachable) return ["Does not answer", "bad"]
  if (h.on) return ["Used for apps", "ok"]
  if (h.blocked) return ["Cannot be used", "warn"]
  return ["Not used", "idle"]
}

// seenNote says how old the picture of an environment's containers is, once
// it is older than the pages' own asking makes it.
export function seenNote(e: Environment, now = Date.now()): string | undefined {
  if (!e.seen || now - Date.parse(e.seen) < 2 * 60_000) return undefined
  return `As ${e.hosts[0]?.host ?? "the host"} said ${timeAgo(e.seen, now)}`
}

export const appsOn = (apps: App[], host: string) => apps.filter((a) => a.environments.some((e) => e.hosts.some((h) => h.host === host)))

// newName is a name that is not taken: shop, then shop-2, shop-3.
export function newName(base: string, taken: (n: string) => boolean): string {
  const b =
    base
      .toLowerCase()
      .replace(/[^a-z0-9-]+/g, "-")
      .replace(/^[^a-z]+|-+$/g, "")
      .slice(0, 26) || "app"
  let n = b
  for (let i = 2; taken(n); i++) n = `${b}-${i}`
  return n
}

export const namePattern = /^[a-z][a-z0-9-]{0,29}$/
export const reservedNames = ["builds", "check", "code", "deployments", "domains", "github", "hosts", "new", "registry-logins", "templates"]

// nameProblem says why an app name can't be used, or nothing.
export function nameProblem(name: string, apps: Pick<App, "name">[]): string | undefined {
  if (!namePattern.test(name)) return "Small letters, numbers and dashes, starting with a letter. At most 30."
  if (reservedNames.includes(name)) return "That name is taken by a page of ferrybox."
  if (apps.some((a) => a.name === name)) return `There is an app called ${name} already.`
  return undefined
}

// restoreFinding is what the restore screen says while a restore's state is
// unknown (T-122 must 6): ferrybox is still finding out whether the swap or
// the way back took place. Go's sentence, when it sent one, says why.
export function restoreFinding(r: Pick<Restore, "state" | "error" | "progress">): { title: string; body: string } | undefined {
  if (r.state !== "unknown") return undefined
  const what = isWayBack(r) ? "the way back" : "the swap"
  return {
    title: `Finding out whether ${what} took place`,
    body: r.error || `The host did not answer at the end of ${what}. ferrybox asks it again by itself; nothing can be done with this restore until it knows.`,
  }
}

// isWayBack: the restore's unknown (or last) step was the way back, not the swap.
export const isWayBack = (r?: Pick<Restore, "progress">) => typeof r?.progress === "string" && /back/i.test(r.progress)

// restoreDecide are the words of "It took place" / "It did not" (T-122
// third): they follow what was asked, the swap or the way back after it.
export function restoreDecide(r: Pick<Restore, "progress">, service: string): Record<"took" | "didNot", { title: string; body: string; action: string; success: string }> {
  const only = "Only when the host does not answer any more and you know"
  // Go asks the host once more first (T-122 third b).
  const asks = "ferrybox asks the host once more first; if it answers, its answer counts."
  return isWayBack(r)
    ? {
        took: { title: "Say it went back?", body: `${only} ${service} has its data from before the swap again. ${asks}`, action: "It went back", success: "ferrybox takes it that it went back: the data from before is in use" },
        didNot: { title: "Say it did not go back?", body: `${only} ${service} still uses the backup. ${asks}`, action: "It did not", success: "ferrybox takes it that it did not go back: the backup stays in use" },
      }
    : {
        took: { title: "Say the swap took place?", body: `${only} ${service} uses the backup now. ${asks}`, action: "It took place", success: "ferrybox takes it that the swap took place: the backup is in use" },
        didNot: { title: "Say the swap did not take place?", body: `${only} ${service} still has its data from before. ${asks}`, action: "It did not", success: "ferrybox takes it that the swap did not take place: the data from before stays in use" },
      }
}
