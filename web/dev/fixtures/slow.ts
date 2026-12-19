// slow: the default data, but every answer takes 1.5 s (loading states,
// double clicks, spinners).

import base from "./default"
import type { Fixture, FixtureFn } from "./types"

const fixture: FixtureFn = (now) => ({ ...base(now), delayMs: 1500 }) satisfies Fixture

export default fixture
