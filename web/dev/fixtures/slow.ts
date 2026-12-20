// slow: the default data, but every answer takes 1.5 s, and the routes
// that ask AWS 3 s (loading states, double clicks, the header's in-flight
// spinner, cached pages refetching in the background).

import base from "./default"
import type { Fixture, FixtureFn } from "./types"

const fixture: FixtureFn = (now) =>
  ({
    ...base(now),
    delayMs: 1500,
    routeDelayMs: {
      "GET /v1/aws/databases": 3000,
      "GET /v1/aws/databases/{id}/tunnels": 3000,
      "POST /v1/aws/status/refresh": 3000,
    },
  }) satisfies Fixture

export default fixture
