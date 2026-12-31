// What a daemon event (a notification on the stream, T-45) makes stale in
// the query cache: the keys (exact or path prefixes) about the same thing.

import type { DaemonChange, NotificationKind } from "@/lib/api"
import { runData, scheduleData } from "@/lib/pulls"
import { testData } from "@/lib/restore-tests"
import type { KeyMatch } from "@/lib/query"

const byPrefix: [string, string[]][] = [
  ["host.", ["/v1/hosts", "/v1/alerts", "/v1/monitor"]],
  ["forward.", ["/v1/forwards", "/v1/activity"]],
  // A sign-in ending or renewed changes the status, the SSO sessions, and
  // what the databases routes answer (409 aws_signed_out).
  ["aws.", ["/v1/aws", "/v1/forwards", "/v1/activity"]],
  ["key.", ["/v1/keys", "/v1/key-jobs", "/v1/prompts"]],
  ["prompt.", ["/v1/prompts"]],
  ["sync.backup.", [...runData, "/v1/sync/tenants", "/v1/sync/jobs", "/v1/alerts"]],
  ["sync.test.", testData],
  // A setup that ended may have changed the host's entry.
  ["setup.", ["/v1/hosts", "/v1/setup-runs", "/v1/activity"]],
  ["docker.", ["/v1/docker/alerts", "/v1/docker/places", "/v1/alerts"]],
  ["server.", ["/v1/alerts", "/v1/monitor"]],
  ["ferrybox.update", ["/v1/status", "/v1/update"]],
  // A deployment that ended, a certificate: the Apps pages ask again.
  ["apps.", ["/v1/apps", "/v1/alerts"]],
]

export function invalidationsFor(kind: NotificationKind | string): string[] {
  return byPrefix
    .filter(([p]) => kind.startsWith(p))
    .flatMap(([, keys]) => keys)
}

// changeInvalidations is what a change event (DaemonChange) makes stale: a
// forward's log, or its history, the forwards list (its state) and the
// activity list. Only that forward's keys, so a chatty tunnel does not
// refetch everything. Sync's kinds carry no id.
export function changeInvalidations(c: DaemonChange): KeyMatch {
  if (c.kind === "forward.log" && c.id) return [`/v1/forwards/${c.id}/log`]
  if (c.kind === "forward.history" && c.id) {
    const history = `/v1/forwards/${c.id}/history`
    return (key: string) =>
      key === "/v1/forwards" || key === "/v1/activity" || key === history || key.startsWith(history + "?")
  }
  // Apps (apps-api section 2): one deployment's log by its id; the rest
  // by prefix, as every Apps key is under /v1/apps.
  if (c.kind === "apps.deployment.log" && c.id) return [`/v1/apps/deployments/${c.id}/log`]
  switch (c.kind) {
    case "apps":
    case "apps.deployment":
    case "apps.variables":
      return ["/v1/apps"]
    case "apps.domains":
      return ["/v1/apps/domains", "/v1/apps"]
    case "apps.hosts":
      return ["/v1/apps/hosts", "/v1/hosts"]
    case "dns":
      return ["/v1/dns"]
    case "monitor":
      return ["/v1/monitor", "/v1/activity"]
    case "alerts":
      return ["/v1/alerts"]
    case "timeline":
      return ["/v1/timeline"]
    case "history.hosts":
    case "history.tunnels":
    case "history.storage":
      return [`/v1/${c.kind.replace(".", "/")}`]
    case "sync.tenants":
      // A disabled app's jobs stop, and a removed one's are gone.
      return ["/v1/sync/tenants", "/v1/sync/jobs", ...runData]
    case "sync.snapshots":
      return ["/v1/sync/tenants", "/v1/sync/jobs"]
    case "sync.tasks":
      return ["/v1/sync/tasks", "/v1/activity"]
    case "sync.drafts":
      return ["/v1/sync/drafts"]
    case "sync.tests":
      return testData
    case "sync.runs":
      return runData
    case "sync.schedules":
      // A late job is late in its app's health too.
      return scheduleData
    case "setup.look":
      return ["/v1/hosts"]
    case "setup.step":
      return ["/v1/setup-runs", "/v1/activity"]
    case "setup.run":
    case "setup.runs":
      // An end may have changed the host's entry too.
      return ["/v1/hosts", "/v1/setup-runs", "/v1/activity"]
    case "sync.scrub":
      // Sent when a scrub starts and when it ends: what it found changes
      // the apps' and jobs' health.
      return ["/v1/sync/scrub", "/v1/sync/tenants", "/v1/sync/jobs"]
  }
  return []
}
