// dropped: the dev tunnel to orders-db was up for hours, dropped four
// minutes ago (the session's websocket was reset) and has not come back:
// the instance's SSM agent is not connected, so each try fails and
// ferrybox keeps trying with backoff. The list shows why without a
// hover; the database's page has the history and the log.

import base, { tunnelStories, withTunnelLogs } from "./default"
import { awsLines } from "./tunnel-log"
import { iso, min, type Fixture, type FixtureFn } from "./types"

const fixture: FixtureFn = (now) => {
  const f: Fixture = base(now)
  const notConnected =
    "exit status 254: An error occurred (TargetNotConnected) when calling the StartSession operation: i-0ba5710000000001 is not connected."
  const dev = f.forwards.find((x) => x.id === 1)!
  Object.assign(dev, {
    state: "retrying",
    since: undefined,
    retries: 4,
    lastError: notConnected,
    lastErrorAt: iso(now - 20_000),
    nextTry: iso(now + 40_000),
  } satisfies Partial<Fixture["forwards"][number]>)
  const stories = tunnelStories(now, f)
  stories[1].dropped(
    now - 4 * min,
    awsLines.websocketDrop,
    "exit status 1: Cannot perform start session: read tcp 10.0.0.2:50612->52.95.120.8:443: read: connection reset by peer",
    1
  )
  for (const [i, ago] of [230_000, 170_000, 90_000, 20_000].entries())
    stories[1].failed(now - ago, awsLines.notConnected("i-0ba5710000000001"), notConnected, [2, 4, 8, 16][i] * 5, i + 2)
  f.notifications.unshift({
    id: 9,
    kind: "forward.dropped",
    severity: "warning",
    title: "ferrybox: forward to dev dropped",
    body: `-L 15432:${dev.targetHost}:5432 via SSM i-0ba5710000000001: exit status 1: Cannot perform start session: connection reset by peer. ferrybox keeps trying.`,
    link: `/aws/databases/${dev.targetHost?.split(".")[0]}?profile=dev`,
    key: "forward:1",
    count: 1,
    createdAt: iso(now - 4 * min),
    updatedAt: iso(now - 4 * min),
    read: false,
    dismissed: false,
    alerted: true,
  })
  return withTunnelLogs(f, stories)
}

export default fixture
