// update: a newer ferrybox is out (Settings > Updates, "Check for
// updates"). Installed with Homebrew; a tunnel running in the background
// would be cut off by the upgrade (blocked_by). Upgrade (POST
// /v1/update/upgrade) runs for a few seconds, then waits for a restart.

import base from "./default"
import { hour, iso, type Fixture, type FixtureFn } from "./types"

const fixture: FixtureFn = (now) => {
  const f: Fixture = base(now)
  f.status.update = {
    current: "0.1.0-mock",
    latest: "0.2.0",
    available: true,
    install_method: "brew",
    notes_url: "https://github.com/Phuzle/ferrybox/releases",
    checked_at: iso(now - 5 * hour),
    blocked_by: ["the SSM tunnel dev → orders-db"],
  }
  return f
}

export default fixture
