// activity: a busy daemon, for the header's Activity panel and the
// /activity page. One of each kind of background job in each state: an
// SSO sign-in waiting on the browser and one that failed, tunnels up,
// starting, retrying, waiting for an AWS sign-in and refused by AWS,
// login checks running, done, failed and cancelled, and an AWS profile
// check.

import base from "./default"
import { iso, min, type Fixture, type FixtureFn } from "./types"

const fixture: FixtureFn = (now) => {
  const f: Fixture = base(now)
  const ssm = (id: number, host: string, port: number, db: string, extra: Partial<Fixture["forwards"][number]>) => ({
    id,
    host,
    kind: "L",
    bindAddr: "127.0.0.1",
    bindPort: port,
    targetHost: `${db}.abc123.eu-west-1.rds.amazonaws.com`,
    targetPort: 5432,
    via: "ssm",
    instance: "i-0ba5710000000001",
    enabled: true,
    created: iso(now - 2 * min),
    state: "starting" as const,
    retries: 0,
    ...extra,
  })
  f.forwards.push(
    ssm(3, "dev", 15433, "billing-db", { state: "starting" }),
    ssm(4, "dev", 15434, "events-db", {
      state: "retrying",
      retries: 3,
      lastError: "exit status 254: An error occurred (TargetNotConnected) when calling the StartSession operation: i-0ba5710000000001 is not connected.",
      lastErrorAt: iso(now - 20_000),
      nextTry: iso(now + 10_000),
    }),
    ssm(5, "sandbox-admin", 15435, "scratch-db", { state: "needs-aws-sign-in", lastError: "needs AWS sign-in", lastErrorAt: iso(now - 3 * min) }),
    ssm(6, "prod-readonly", 15436, "orders-db", {
      state: "not-allowed",
      retries: 1,
      lastError:
        "AWS did not allow it: arn:aws:sts::444455556666:assumed-role/ReadOnly/you is not authorized to perform ssm:StartSession on i-0ba5710000000001.",
      lastErrorAt: iso(now - 4 * min),
    })
  )
  f.signIns = {
    work: {
      session: "work",
      running: true,
      output:
        "Attempting to automatically open the SSO authorization page in your default browser.\n" +
        "If the browser does not open, open the following URL:\n\nhttps://device.sso.eu-west-1.amazonaws.com/?user_code=MOCK-CODE\n",
      started: iso(now - 40_000),
      token: { session: "work", signed_in: false },
    },
    sandbox: {
      session: "sandbox",
      running: false,
      output: "Attempting to automatically open the SSO authorization page in your default browser.\n",
      error: "aws sso login: exit status 255: Error when retrieving token from sso: Token has expired and refresh failed",
      started: iso(now - 6 * min),
      ended: iso(now - 5 * min),
      token: { session: "sandbox", signed_in: false },
    },
  }
  const sso = f.aws.sso.find((s) => s.name === "work")
  if (sso) sso.login_running = true
  f.activity = [
    {
      id: "host-check:web-prod",
      kind: "host-check",
      ref: "web-prod",
      title: "Test login to web-prod",
      detail: "ssh web-prod, in BatchMode",
      state: "running",
      started: iso(now - 4_000),
      updated: iso(now - 4_000),
      link: "/ssh/hosts/web-prod",
      actions: ["cancel"],
    },
    {
      id: "host-check:db-prod",
      kind: "host-check",
      ref: "db-prod",
      title: "Test login to db-prod",
      detail: "Logged in (420 ms)",
      state: "done",
      started: iso(now - 2 * min),
      updated: iso(now - 2 * min),
      link: "/ssh/hosts/db-prod",
      actions: [],
    },
    {
      id: "host-check:pi",
      kind: "host-check",
      ref: "pi",
      title: "Test login to pi",
      detail: "me@raspberrypi.local: Permission denied (publickey).",
      state: "failed",
      started: iso(now - 3 * min),
      updated: iso(now - 3 * min),
      link: "/ssh/hosts/pi",
      actions: [],
    },
    {
      id: "host-check:staging",
      kind: "host-check",
      ref: "staging",
      title: "Test login to staging",
      detail: "Cancelled",
      state: "stopped",
      started: iso(now - 8 * min),
      updated: iso(now - 8 * min),
      link: "/ssh/hosts/staging",
      actions: [],
    },
    {
      id: "aws-check:dev",
      kind: "aws-check",
      ref: "dev",
      title: "Check AWS profile dev",
      detail: "Asking AWS who this profile is",
      state: "running",
      started: iso(now - 2_000),
      updated: iso(now - 2_000),
      link: "/aws/sessions/dev",
      actions: [],
    },
  ]
  return f
}

export default fixture
