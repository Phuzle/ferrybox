// error: the daemon is up but things fail: ~/.ssh/config does not parse,
// some routes answer errors, and writes are refused.

import base from "./default"
import type { Fixture, FixtureFn } from "./types"

const fixture: FixtureFn = (now) => {
  const f = base(now)
  f.hosts.config_error = "/Users/you/.ssh/config:31: Bad configuration option: IdentitiesOnlyy"
  f.hosts.link = { linked: false, at_top: false, problem: "the Include line is inside a Host block at /Users/you/.ssh/config:18" }
  f.configProblem = `config /Users/you/ferrybox/config.json: json: unknown field "colour"`
  f.errors = {
    "GET /v1/keys": { status: 500, error: "keys: database is locked" },
    "GET /v1/aws/status": { status: 503, error: "aws config: not read yet" },
    "GET /v1/aws/sso": { status: 503, error: "aws config: not read yet" },
    "GET /v1/prompts": { status: 500, error: "prompts: askpass server is not running" },
    "GET /v1/forwards": { status: 500, error: "forwards: supervisor is not running" },
    "GET /v1/sync/tenants": { status: 503, error: "sync is not started: its folder cannot be opened" },
    "GET /v1/sync/tenants/acme": { status: 503, error: "sync is not started: its folder cannot be opened" },
    "GET /v1/sync/tenants/acme/jobs/nightly/snapshots": { status: 500, error: "sync: database is locked" },
    "GET /v1/sync/jobs": { status: 503, error: "sync is not started: its folder cannot be opened" },
    "GET /v1/sync/tasks": { status: 503, error: "sync is not started: its folder cannot be opened" },
    "GET /v1/sync/connections": { status: 503, error: "pulls are not running" },
    "GET /v1/sync/pulls": { status: 503, error: "pulls are not running" },
    "GET /v1/sync/schedules": { status: 503, error: "pulls are not running" },
    "GET /v1/sync/runs": { status: 503, error: "pulls are not running" },
    "GET /v1/sync/runs/1/log": { status: 500, error: "sync: database is locked" },
    "POST /v1/sync/pulls/shop/jobs/data/run": { status: 409, error: "a backup of this job is running already" },
    "GET /v1/sync/scrub": { status: 503, error: "sync is not started: its folder cannot be opened" },
    "GET /v1/notifications/prefs": { status: 500, error: "notify: database is locked" },
    "POST /v1/hosts": { status: 500, error: "write /Users/you/.ssh/ferrybox/config: permission denied" },
    "POST /v1/ssh/include": { status: 409, error: "the Include line is inside a Host block at /Users/you/.ssh/config:18" },
  }
  return f satisfies Fixture
}

export default fixture
