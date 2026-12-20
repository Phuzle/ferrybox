// What a daemon event (a notification on the stream, T-45) makes stale in
// the query cache: the keys (exact or path prefixes) about the same thing.

import type { NotificationKind } from "@/lib/api"

const byPrefix: [string, string[]][] = [
  ["host.", ["/v1/hosts"]],
  ["forward.", ["/v1/forwards"]],
  // A sign-in ending or renewed changes the status, the SSO sessions, and
  // what the databases routes answer (409 aws_signed_out).
  ["aws.", ["/v1/aws", "/v1/forwards"]],
  ["key.", ["/v1/keys", "/v1/key-jobs", "/v1/prompts"]],
  ["prompt.", ["/v1/prompts"]],
]

export function invalidationsFor(kind: NotificationKind | string): string[] {
  return byPrefix.filter(([p]) => kind.startsWith(p)).flatMap(([, keys]) => keys)
}
