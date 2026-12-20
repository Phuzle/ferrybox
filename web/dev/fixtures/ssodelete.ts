// ssodelete: deleting SSO sessions and the config history. work is signed
// in with two tunnels on (Delete warns and asks for its name), sandbox has
// a sign-in running (Delete is blocked, with Cancel sign-in), scratch has
// nothing (a plain confirm). The history has a delete (its tunnel comes
// back with a revert), a plain edit, one followed by an outside edit
// (conflicts), and one whose backup is gone.

import base from "./default"
import { day, hour, iso, min, type Fixture, type FixtureFn } from "./types"

const fixture: FixtureFn = (now) => {
  const f: Fixture = base(now)
  // No default profile in work, so its delete is not blocked.
  f.aws.status.settings.default_profile = "legacy"
  for (const p of f.aws.status.profiles) p.default = p.profile === "legacy"
  f.aws.notAllowed = []
  f.aws.sso.push({
    name: "scratch",
    start_url: "https://scratch-example.awsapps.com/start",
    region: "eu-west-2",
    scopes: ["sso:account:access"],
    owner: "ferrybox",
    line: 40,
    token: { session: "scratch", signed_in: false },
    login_running: false,
  })
  f.signIns = {
    sandbox: {
      session: "sandbox",
      running: true,
      output:
        "Attempting to automatically open the SSO authorization page in your default browser.\n" +
        "If the browser does not open, open the following URL:\n\nhttps://device.sso.us-east-1.amazonaws.com/?user_code=MOCK-CODE\n",
      started: iso(now - 30_000),
      token: { session: "sandbox", signed_in: false },
    },
  }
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
    created: iso(now - day),
    state: "connected" as const,
    since: iso(now - hour),
    retries: 0,
    ...extra,
  })
  f.forwards.push(
    ssm(7, "prod-readonly", 15437, "billing", {}),
    // A tunnel whose profile went with a deleted session (old-corp).
    ssm(8, "old-corp-dev", 15438, "legacy-db", { enabled: false, state: "off", since: undefined }),
  )
  const file = "/Users/you/.aws/config"
  const backup = (ago: number) => `/Users/you/.aws/ferrybox/backups/config-${iso(now - ago).replace(/[-:]/g, "").replace(/\.\d+Z$/, "Z")}`
  const id = (ago: number) => iso(now - ago).replace(/[-:]/g, "").replace(/\.\d+Z$/, "Z")
  const h = (ago: number) => ({ id: id(ago), time: iso(now - ago), file, file_kind: "aws-config", backup: backup(ago), before: "b" + ago, after: "a" + ago })
  f.awsHistory = [
    {
      entry: {
        ...h(20 * min),
        action: "sso.delete",
        summary: "Deleted SSO session old-corp: removed 1 profile, stopped 1 tunnel, signed out",
        tunnels: [{ id: 8, title: "localhost:15438 → legacy-db", profile: "old-corp-dev", was_on: true }],
        removed_profiles: ["old-corp-dev"],
        signed_out: ["old-corp"],
        changes: [
          { kind: "profile", name: "old-corp-dev", change: "removed", fields: [{ key: "sso_session", from: "old-corp" }, { key: "sso_account_id", from: "121212121212" }] },
          { kind: "sso-session", name: "old-corp", change: "removed", owner: "ferrybox", fields: [{ key: "sso_start_url", from: "https://old-corp.awsapps.com/start" }, { key: "sso_region", from: "eu-west-1" }] },
        ],
      },
      undo: {
        sso: [
          {
            name: "old-corp",
            start_url: "https://old-corp.awsapps.com/start",
            region: "eu-west-1",
            scopes: ["sso:account:access"],
            owner: "ferrybox",
            token: { session: "old-corp", signed_in: false },
            login_running: false,
          },
        ],
        profiles: [{ profile: "old-corp-dev", kind: "sso", sso_session: "old-corp", healthy: false, needs_sign_in: true, account: "121212121212", role: "DeveloperAccess" }],
      },
    },
    {
      entry: {
        ...h(2 * hour),
        action: "sso.edit",
        summary: "Changed SSO session work (sso_region)",
        changes: [{ kind: "sso-session", name: "work", change: "changed", owner: "yours", fields: [{ key: "sso_region", from: "us-east-1", to: "eu-west-1" }] }],
      },
    },
    {
      entry: {
        ...h(day),
        action: "profiles.add",
        summary: "Added profiles dev, prod-readonly",
        changes: [
          { kind: "profile", name: "dev", change: "added", owner: "ferrybox", fields: [{ key: "sso_session", to: "work" }, { key: "sso_role_name", to: "DeveloperAccess" }] },
          { kind: "profile", name: "prod-readonly", change: "added", owner: "ferrybox", fields: [{ key: "sso_session", to: "work" }, { key: "sso_role_name", to: "ReadOnly" }] },
        ],
      },
      outsideEdit: true,
    },
    {
      entry: { ...h(3 * day), action: "sso.add", summary: "Added SSO session work", changes: [{ kind: "sso-session", name: "work", change: "added", owner: "ferrybox" }] },
      unavailable: `the backup ${backup(3 * day)} is gone`,
    },
  ]
  return f
}

export default fixture
