// pulls: every state of a backup that ferrybox pulls (T-86). shop has one
// job for each: running (with a live log), queued, retrying (the server
// does not answer), failing and late, never run, paused, done but sent in
// full, cancelled; crm waits for an answer in the terminal; old-shop is
// disabled; bare has no job yet. The connection spare has no app, and
// moved's host is not in the SSH config. acme is sent by its app and late.
// metrics/hourly has over 50 runs (pages). Names, paths and logs that came
// from a server are meant to mislead.

import base from "./default"
import { pullJob, push, run, schedule, site, snapshot, type MockPull, type MockSync } from "./sync-data"
import { day, hour, iso, min, type Fixture, type FixtureFn } from "./types"

function pulls(now: number): MockPull {
  const made = iso(now - 30 * day)
  const uploads = [{ kind: "folder" as const, name: "uploads", path: "/app/uploads" }]
  const unreachable = { state: "failed" as const, code: "unreachable", error: "ssh: connect to host 203.0.113.10 port 22: Operation timed out" }
  const hostKey = { state: "failed" as const, code: "host_key", error: "the host key of 10.0.4.12 has changed: check it, then log in once with ssh db-prod" }
  const long = now - 6 * day
  return {
    connections: [
      { name: "db-1", host: "db-prod", created: made },
      { name: "moved", host: "old-vps", created: made },
      { name: "spare", host: "staging", created: iso(now - hour) },
      { name: "this-mac", host: "", created: made },
      { name: "vps", host: "web-prod", created: made },
    ],
    apps: [
      { tenant: "bare", connection: "vps", runtime: "docker", target: "bare", created: iso(now - 10 * min), jobs: [] },
      {
        tenant: "crm",
        connection: "db-1",
        runtime: "systemd",
        target: "crm.service",
        created: made,
        jobs: [pullJob("main", made, [{ kind: "postgres", name: "main", database: "crm", host: "127.0.0.1", port: 5432, user: "backup", passwordEnv: "CRM_DB_PASSWORD" }])],
      },
      { tenant: "metrics", connection: "this-mac", runtime: "host", created: made, jobs: [pullJob("hourly", made, [{ kind: "file", name: "points", path: "~/metrics/points.bin" }], 2 * 1024 ** 3)] },
      { tenant: "old-shop", connection: "moved", runtime: "pm2", target: "shop", created: made, jobs: [pullJob("data", made, uploads)] },
      {
        tenant: "shop",
        connection: "vps",
        runtime: "docker",
        target: "web",
        node: "/usr/local/bin/node",
        created: made,
        jobs: [
          pullJob("cancelled", made, uploads),
          pullJob("data", made, [...uploads, { kind: "sqlite", name: "db", path: "/app/data/it's a \u202Egnp.db" }, { kind: "mongodb", name: "events" }], 200 * 1024 ** 3),
          pullJob("db", made, [
            { kind: "postgres", name: "main", database: "shop" },
            { kind: "mysql", name: "legacy", database: "shop_old", tool: "mariadb-dump" },
            { kind: "redis", name: "cache" },
          ]),
          pullJob("failing", made, uploads),
          pullJob("full", made, uploads),
          pullJob("never", made, uploads),
          pullJob("paused", made, uploads),
          pullJob("queued", made, uploads),
          pullJob("retrying", made, uploads),
        ],
      },
    ],
    runs: [
      run(2009, "shop", "data", now - 3 * min, { state: "running", trigger: "manual", live: true, files: 310, bytes: 91_000_000, stored: 18_000_000 }),
      run(2008, "crm", "main", now - 70_000, { state: "running", trigger: "manual", waiting: true, lines: [{ id: 2_008_000, at: iso(now - 70_000), text: "starting on db-prod (systemd crm.service)" }] }),
      run(2007, "shop", "retrying", now - 4 * min, { ...unreachable, attempt: 2 }),
      run(2006, "shop", "retrying", now - 10 * min, unreachable),
      run(2005, "shop", "full", now - 2 * hour, {
        mode: "stream",
        warnings: 2,
        drained: 1,
        stored: 1_200_000,
        lines: [
          "starting on web-prod (docker web)",
          "no Node or bun there: sent in full",
          "warning: uploads/a\u001B[31mred\u202Egnp.exe changed while it was read",
          "warning: <img src=x onerror=alert(1)> is a socket: left out",
          "snapshot shop/full@20261221T030000Z from the app's outbox saved",
          "done",
        ].map((text, i) => ({ id: 2_005_000 + i, at: iso(now - 2 * hour + i * 900), text })),
      }),
      run(2004, "shop", "cancelled", now - 5 * hour, { state: "cancelled", trigger: "manual", error: "cancelled" }),
      run(2003, "shop", "failing", now - 8 * hour, hostKey),
      run(2002, "shop", "db", now - 9 * hour, { state: "interrupted", trigger: "manual", code: "interrupted", error: "ferrybox stopped during this backup" }),
      run(2001, "shop", "paused", now - 9 * day),
      run(2000, "old-shop", "data", now - 40 * day),
      ...Array.from({ length: 60 }, (_, i) => run(1000 - i, "metrics", "hourly", now - 20 * min - i * hour, { files: 1, bytes: 5_000_000, stored: 21_000 })),
    ],
    schedules: [
      schedule("acme", "nightly", { kind: "none", at: undefined, alertAfter: 3 * 86_400, alertAfterSeconds: 3 * 86_400, state: "none", late: true, lateSince: iso(now - 2 * day), lastGood: iso(now - 5 * day) }),
      schedule("crm", "main", { kind: "weekly", weekday: "sun", alertAfterSeconds: 8 * 86_400, next: iso(now + 3 * day) }),
      schedule("metrics", "hourly", { kind: "hours", hours: 1, at: undefined, alertAfter: -1, alertAfterSeconds: 0, next: iso(now + 40 * min), lastGood: iso(now - 20 * min) }),
      schedule("old-shop", "data", { state: "disabled" }),
      schedule("shop", "data", { next: iso(now + 9 * hour), lastGood: iso(now - 15 * hour) }),
      schedule("shop", "failing", { next: iso(now + 16 * hour), failing: true, failingSince: iso(now - 3 * day), late: true, lateSince: iso(long + 2 * day), lastGood: iso(long) }),
      schedule("shop", "full", { kind: "hours", hours: 6, at: undefined, next: iso(now + 4 * hour), lastGood: iso(now - 2 * hour) }),
      schedule("shop", "paused", { state: "paused", paused: true, lastGood: iso(now - 9 * day) }),
      schedule("shop", "queued", { state: "queued", next: iso(now - 2 * min) }),
      schedule("shop", "retrying", { state: "retrying", next: iso(now + 12 * hour), retryAt: iso(now + 11 * min), attempt: 3, lastGood: iso(now - 26 * hour) }),
    ],
  }
}

export function pullSync(now: number): MockSync {
  const made = iso(now - 30 * day)
  const app = (name: string, more: { disabled?: boolean; tokenCreated?: string } = {}) => ({ name, created: made, disabled: false, createJobs: true, ...more })
  const job = (tenant: string, name: string, ...ages: number[]) => ({ tenant, name, created: made, keepDays: 30, keepLast: 7, snapshots: ages.map((a, i) => snapshot(tenant, name, now - a, site(ages.length - i))) })
  return {
    push: push(now),
    apps: [app("acme", { tokenCreated: made }), app("bare"), app("crm"), app("metrics"), app("old-shop", { disabled: true }), app("shop")],
    jobs: [
      job("acme", "nightly", 5 * day, 6 * day),
      job("crm", "main", 4 * day),
      job("metrics", "hourly", 20 * min, 80 * min),
      job("old-shop", "data", 40 * day),
      job("shop", "data", 15 * hour, 39 * hour),
      job("shop", "failing", 6 * day),
      job("shop", "full", 2 * hour, 8 * hour),
      job("shop", "paused", 9 * day),
      job("shop", "retrying", 26 * hour),
    ],
    tasks: [],
    scrub: { bad: [] },
    taken: [],
    pull: pulls(now),
  }
}

const fixture: FixtureFn = (now) => ({ ...base(now), sync: pullSync(now) }) satisfies Fixture

export default fixture
