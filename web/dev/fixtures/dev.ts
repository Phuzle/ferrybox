// dev: the default scenario served by a development build (namespace
// ferrybox-dev), so the sidebar and the browser title say "dev".

import base from "./default"
import type { Fixture, FixtureFn } from "./types"

const fixture: FixtureFn = (now) => {
  const f = base(now)
  // A development build has no update check.
  // eslint-disable-next-line @typescript-eslint/no-unused-vars
  const { update, ...status } = f.status
  return {
    ...f,
    status: {
      ...status,
      namespace: "ferrybox-dev",
      ssh_dir: "~/.ssh/ferrybox-dev",
      workspace: "/Users/you/ferrybox-dev",
      socket: "/Users/you/ferrybox-dev/ferrybox.sock",
      http_addr: "127.0.0.1:7419",
    },
  } satisfies Fixture
}

export default fixture
