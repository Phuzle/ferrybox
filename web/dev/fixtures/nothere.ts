// nothere: the dashboard is open on another computer (or through a public
// name), so it opens no terminals.

import base from "./default"
import type { FixtureFn } from "./types"

const fixture: FixtureFn = (now) => ({ ...base(now), terminalsNotHere: "Terminals open only on the Mac that ferrybox runs on. Open the dashboard there, at http://localhost:7319." })

export default fixture
