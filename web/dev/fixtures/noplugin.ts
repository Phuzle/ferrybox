// noplugin: session-manager-plugin is not installed (it is a Homebrew
// cask, brew install --cask session-manager-plugin). The daemon restarted
// three minutes ago; the dev tunnel to orders-db did not run aws at all
// and waits in "needs-tool", not retried, with the command to copy and
// Try again. Try again (or any new tunnel) ends up the same way, as no
// plugin gets installed in the mock.

import base, { tunnelStories, withTunnelLogs } from "./default"
import { noPluginMessage } from "./tunnel-log"
import { iso, min, type Fixture, type FixtureFn } from "./types"

const fixture: FixtureFn = (now) => {
  const f: Fixture = base(now)
  f.aws.noPlugin = true
  const dev = f.forwards.find((x) => x.id === 1)!
  Object.assign(dev, {
    state: "needs-tool",
    since: undefined,
    retries: 1,
    lastError: noPluginMessage,
    lastErrorAt: iso(now - 3 * min),
    nextTry: undefined,
    needsTool: "session-manager-plugin",
    install: "brew install --cask session-manager-plugin",
  } satisfies Partial<Fixture["forwards"][number]>)
  const stories = tunnelStories(now, f)
  stories[1].stopped(now - 3 * min - 5_000, "ferrybox stopped").starting(now - 3 * min).needsTool(now - 3 * min, noPluginMessage)
  f.notifications.unshift({
    id: 9,
    kind: "forward.dropped",
    severity: "error",
    title: "ferrybox: session-manager-plugin is not installed",
    body: "Tunnels through AWS Session Manager need it. Install it with: brew install --cask session-manager-plugin, then press Try again on the tunnel.",
    link: `/aws/databases/${dev.targetHost?.split(".")[0]}?profile=dev`,
    key: "tool:session-manager-plugin",
    count: 1,
    createdAt: iso(now - 3 * min),
    updatedAt: iso(now - 3 * min),
    read: false,
    dismissed: false,
    alerted: true,
  })
  return withTunnelLogs(f, stories)
}

export default fixture
