// confirm409: removing a host or key, or adding the Include line, asks for
// confirmation as usual, but the first token sent back is refused (the
// target changed meanwhile): the screen must ask again.

import base from "./default"
import type { Fixture, FixtureFn } from "./types"

const fixture: FixtureFn = (now) => ({ ...base(now), staleConfirm: true }) satisfies Fixture

export default fixture
