// servers: Docker on this computer and on three servers. shop-staging works,
// and has what a real one has: a compose project of 9 with a migration that
// ran once, a container that is killed for memory, old images and unnamed
// volumes. Beside it is guestbook, which ferrybox started from a compose file. far-away lost its connection, and billing-old lets ferrybox no
// longer use Docker (what each does is in dev/docker-servers.ts).
//
// A host's name says what comes of adding it: no-ssh, needs-password,
// host-key, no-docker, no-permission and old-docker fail; the others work.

import type { HostStatus } from "../../src/lib/api"
import base, { hostList } from "./default"
import { iso, type FixtureFn } from "./types"

const fixture: FixtureFn = (now) => {
  const f = base(now)
  let n = 60
  const host = (name: string, user: string, up = true): HostStatus => ({
    name,
    source: "ferrybox",
    file: "/Users/you/.ssh/ferrybox/config",
    line: 200 + n * 6,
    hostname: `203.0.113.${n++}`,
    user,
    port: 22,
    identity_files: ["/Users/you/.ssh/ferrybox/pubkeys/5e1f0a2b3c4d.pub"],
    health: up ? { state: "up", latency_ms: 24, checked_at: iso(now - 20_000) } : { state: "down", checked_at: iso(now - 20_000), error: "i/o timeout" },
  })
  return {
    ...f,
    hosts: {
      ...f.hosts,
      hosts: [
        host("shop-staging", "deploy"),
        host("far-away", "deploy", false),
        host("billing-old", "maya"),
        ...["shop-live", "metrics", "no-ssh", "needs-password", "host-key", "no-docker", "no-permission", "old-docker"].map((name) => host(name, "deploy")),
        ...hostList(now),
      ],
    },
    dockerServers: [{ at: "shop-staging" }, { at: "far-away", health: "unreachable" }, { at: "billing-old", health: "no_permission" }],
  }
}
export default fixture
