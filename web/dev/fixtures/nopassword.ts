// nopassword: a development build without a dashboard password yet, so the
// sign-in page says how to set one.

import dev from "./dev"
import type { FixtureFn } from "./types"

const fixture: FixtureFn = (now) => ({ ...dev(now), session: { authenticated: false, password_set: false, program: "ferrybox-dev" } })

export default fixture
