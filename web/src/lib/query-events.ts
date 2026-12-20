// What a daemon event (a notification on the stream, T-45) makes stale in
// the query cache: the keys (exact or path prefixes) about the same thing.

import type { DaemonChange, NotificationKind } from "@/lib/api"
import type { KeyMatch } from "@/lib/query"

const byPrefix: [string, string[]][] = [
  ["host.", ["/v1/hosts"]],
  ["forward.", ["/v1/forwards", "/v1/activity"]],
  // A sign-in ending or renewed changes the status, the SSO sessions, and
  // what the databases routes answer (409 aws_signed_out).
  ["aws.", ["/v1/aws", "/v1/forwards", "/v1/activity"]],
  ["key.", ["/v1/keys", "/v1/key-jobs", "/v1/prompts"]],
  ["prompt.", ["/v1/prompts"]],
  ["ferrybox.update", ["/v1/status", "/v1/update"]],
]

export function invalidationsFor(kind: NotificationKind | string): string[] {
  return byPrefix
    .filter(([p]) => kind.startsWith(p))
    .flatMap(([, keys]) => keys)
}

// changeInvalidations is what a change event (DaemonChange) makes stale: a
// forward's log, or its history, the forwards list (its state) and the
// activity list. Only that forward's keys, so a chatty tunnel does not
// refetch everything.
export function changeInvalidations(c: DaemonChange): KeyMatch {
  if (c.kind === "forward.log" && c.id) return [`/v1/forwards/${c.id}/log`]
  if (c.kind === "forward.history" && c.id) {
    const history = `/v1/forwards/${c.id}/history`
    return (key: string) =>
      key === "/v1/forwards" || key === "/v1/activity" || key === history || key.startsWith(history + "?")
  }
  return []
}
