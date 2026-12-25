// dev: the default scenario served by a development build (namespace
// ferrybox-dev), so the sidebar and the browser title say "dev", and the
// commands to copy start with its own program.

import base from "./default"
import type { Fixture, FixtureFn } from "./types"

const fixture: FixtureFn = (now) => {
  const f = base(now)
  // A development build has no update check.
  // eslint-disable-next-line @typescript-eslint/no-unused-vars
  const { update, ...status } = f.status
  return {
    ...f,
    session: { ...f.session, program: "ferrybox-dev" },
    status: {
      ...status,
      namespace: "ferrybox-dev",
      // It is not the "ferrybox" on PATH, and its workspace is not the default.
      program: "FERRYBOX_WORKSPACE=/Users/you/ferrybox-dev ~/Devs/ferrybox-worktrees/a-long-branch-name/bin/ferrybox",
      ssh_dir: "~/.ssh/ferrybox-dev",
      workspace: "/Users/you/ferrybox-dev",
      socket: "/Users/you/ferrybox-dev/ferrybox.sock",
      http_addr: "127.0.0.1:7419",
    },
  } satisfies Fixture
}

export default fixture
