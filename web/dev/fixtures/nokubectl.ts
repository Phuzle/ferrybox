// nokubectl: the default setup on a Mac without kubectl (T-43, T-54): the
// Contexts tab shows the command that installs it, the cluster pages say
// so, and the orders-eks port-forward waits in "needs-tool" (Try again
// ends up the same way: nothing gets installed in the mock).

import base, { tunnelStories, withTunnelLogs } from "./default"
import { iso, min, type Fixture, type FixtureFn } from "./types"

const fixture: FixtureFn = (now) => {
  const f: Fixture = base(now)
  f.kube = { file: "/Users/you/.kube/config", kubectl: false, install: "brew install kubectl", contexts: [] }
  const message = "kubectl is not installed. Install it with: brew install kubectl, then press Try again"
  const web = f.forwards.find((x) => x.id === 20)!
  Object.assign(web, {
    state: "needs-tool",
    since: undefined,
    retries: 1,
    lastError: message,
    lastErrorAt: iso(now - 2 * min),
    needsTool: "kubectl",
    install: "brew install kubectl",
  } satisfies Partial<Fixture["forwards"][number]>)
  const stories = tunnelStories(now, f)
  stories[20].stopped(now - 2 * min - 5_000, "ferrybox stopped").starting(now - 2 * min).needsTool(now - 2 * min, message)
  return withTunnelLogs(f, stories)
}

export default fixture
