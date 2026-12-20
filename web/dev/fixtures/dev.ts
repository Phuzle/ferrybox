// dev: the default scenario served by a development build (namespace
// ferrybox-dev), so the sidebar and the browser title say "dev".

import base from "./default"
import type { Fixture, FixtureFn } from "./types"

const fixture: FixtureFn = (now) => {
  const f = base(now)
  return {
    ...f,
    status: {
      ...f.status,
      namespace: "ferrybox-dev",
      workspace: "/Users/you/ferrybox-dev",
      socket: "/Users/you/ferrybox-dev/ferrybox.sock",
      http_addr: "127.0.0.1:7419",
      // A development build does not check for or install updates.
      update: undefined,
    },
  } satisfies Fixture
}

export default fixture
