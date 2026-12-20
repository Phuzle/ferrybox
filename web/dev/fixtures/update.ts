// update: a newer ferrybox is out (Settings > Updates, "Check for
// updates", the header's Upgrade button). Installed with Homebrew and run
// as its service, so it restarts itself. Upgrade (POST /v1/update/upgrade)
// prints brew's lines for a few seconds, waits 3 s for the "restart", then
// answers as the new version (the page reloads).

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
    auto_restart: true,
  }
  return f
}

export default fixture
