// default: a working setup with a bit of everything: hosts up, down and
// slow, an Include line in place, keys, AWS SSO sign-ins, a database
// tunnel, and some notifications.

import type { HostStatus, Notification } from "../../src/lib/api"
import type { KeyDetail } from "../../src/lib/keys-api"
import { awsLines, collect, TunnelStory } from "./tunnel-log"
import { day, hour, iso, min, prefs, signedIn, status, type Fixture, type FixtureFn } from "./types"

const pub = (type: string, tail: string) => `ssh-${type} AAAAC3NzaC1lZDI1NTE5AAAAIMockMockMockMockMockMockMock${tail} you@mac`

export const hostList = (now: number): HostStatus[] => [
  {
    name: "web-prod",
    source: "ferrybox",
    file: "/Users/you/.ssh/ferrybox/config",
    line: 1,
    hostname: "203.0.113.10",
    user: "deploy",
    port: 22,
    identity_files: ["/Users/you/.ssh/ferrybox/pubkeys/5e1f0a2b3c4d.pub"],
    group: "production",
    health: { state: "up", latency_ms: 38, checked_at: iso(now - 20_000) },
  },
  {
    name: "db-prod",
    source: "ferrybox",
    file: "/Users/you/.ssh/ferrybox/config",
    line: 7,
    hostname: "10.0.4.12",
    user: "ubuntu",
    port: 22,
    proxy_jump: "web-prod",
    group: "production",
    container: "postgres",
    health: {
      state: "slow",
      latency_ms: 1840,
      checked_at: iso(now - 20_000),
      via: "web-prod",
      jump: { state: "up", latency_ms: 38, checked_at: iso(now - 20_000) },
    },
  },
  {
    name: "staging",
    source: "ferrybox",
    file: "/Users/you/.ssh/ferrybox/config",
    line: 14,
    hostname: "staging.example.com",
    user: "deploy",
    port: 2222,
    group: "staging",
    health: { state: "down", checked_at: iso(now - 45_000), error: "dial tcp 198.51.100.7:2222: connect: connection refused" },
  },
  {
    name: "pi",
    source: "config",
    file: "/Users/you/.ssh/config",
    line: 12,
    hostname: "raspberrypi.local",
    user: "pi",
    port: 22,
    uncertain: ["HostName comes from a Match block ssh -G could not check"],
    health: { state: "unknown" },
  },
  {
    name: "github.com",
    source: "config",
    file: "/Users/you/.ssh/config",
    line: 3,
    hostname: "github.com",
    user: "git",
    port: 22,
    identity_files: ["/Users/you/.ssh/id_ed25519"],
    health: { state: "up", latency_ms: 112, checked_at: iso(now - 90_000) },
  },
  {
    name: "staging",
    source: "config",
    file: "/Users/you/.ssh/config",
    line: 20,
    shadowed: true,
    hostname: "old-staging.example.com",
    user: "deploy",
    port: 22,
    health: { state: "unknown" },
  },
]

export const keyList = (now: number): KeyDetail[] => [
  {
    id: "5e1f0a2b3c4d",
    name: "deploy-ed25519",
    type: "ed25519",
    bits: 256,
    fingerprint: "SHA256:mockdeploy0000000000000000000000000000000",
    comment: "deploy@ferrybox",
    public_key: pub("ed25519", "Dep"),
    created: iso(now - 40 * day),
    location: "store",
    encrypted: false,
    hosts: ["web-prod", "staging"],
  },
  {
    id: "1a2b3c4d5e6f",
    name: "laptop-rsa",
    type: "rsa",
    bits: 4096,
    fingerprint: "SHA256:mocklaptop0000000000000000000000000000000",
    comment: "you@mac",
    public_key: pub("rsa", "Lap"),
    created: iso(now - 400 * day),
    location: "file",
    path: "/Users/you/ferrybox/keys/laptop-rsa",
    encrypted: true,
    hosts: ["db-prod"],
  },
  {
    id: "9b8a7c6d5e4f",
    name: "yubikey",
    type: "ed25519-sk",
    bits: 256,
    fingerprint: "SHA256:mockyubikey000000000000000000000000000000",
    comment: "yubikey 5c",
    public_key: pub("ed25519", "Yub"),
    created: iso(now - 3 * day),
    location: "security-key",
    path: "/Users/you/.ssh/id_ed25519_sk",
    encrypted: false,
    hosts: [],
  },
]

// Keys in ~/.ssh that are not imported: the user's old key, and an
// org-managed one (only its .pub is here; the private key is in the org's
// agent) that the user hid (T-67).
export const sshDirList = (): Fixture["sshDir"] => [
  {
    ID: "7c3e9a1b2d4f",
    Type: "ed25519",
    Bits: 256,
    Fingerprint: "SHA256:mockidedfile00000000000000000000000000000",
    Comment: "you@mac",
    Path: "/Users/you/.ssh/id_ed25519",
    PubPath: "/Users/you/.ssh/id_ed25519.pub",
    HasPrivate: true,
    Encrypted: true,
  },
  {
    ID: "0f9e8d7c6b5a",
    Type: "ecdsa",
    Bits: 256,
    Fingerprint: "SHA256:mockorgmanaged0000000000000000000000000000",
    Comment: "managed by Acme IT",
    Path: "/Users/you/.ssh/acme_managed.pub",
    PubPath: "/Users/you/.ssh/acme_managed.pub",
    HasPrivate: false,
    Encrypted: false,
    hidden: true,
  },
]

export const notificationList = (now: number): Notification[] => [
  {
    id: 4,
    kind: "host.down",
    severity: "error",
    title: "staging is down",
    body: "connection refused on port 2222",
    link: "/ssh/hosts/staging",
    key: "host:staging",
    count: 3,
    createdAt: iso(now - 25 * min),
    updatedAt: iso(now - 45_000),
    read: false,
    dismissed: false,
    alerted: true,
  },
  {
    id: 3,
    kind: "key.installed",
    severity: "success",
    title: "deploy-ed25519 is on web-prod",
    link: "/keys/5e1f0a2b3c4d",
    count: 1,
    createdAt: iso(now - 2 * hour),
    updatedAt: iso(now - 2 * hour),
    read: false,
    dismissed: false,
  },
  {
    id: 2,
    kind: "forward.back",
    severity: "info",
    title: "Tunnel to orders-db is back",
    link: "/aws/databases/orders-db?profile=dev",
    count: 1,
    createdAt: iso(now - 5 * hour),
    updatedAt: iso(now - 5 * hour),
    read: true,
    dismissed: false,
  },
  {
    id: 1,
    kind: "host.up",
    severity: "success",
    title: "web-prod is up",
    link: "/ssh/hosts/web-prod",
    count: 1,
    createdAt: iso(now - day),
    updatedAt: iso(now - day),
    read: true,
    dismissed: false,
  },
]

// tunnelStories are the default forwards' pasts: the dev tunnel was opened
// a day ago, dropped once this morning and came back after a few tries;
// the ssh forward ran for a day and was switched off. Other fixtures add
// to them before collect.
export function tunnelStories(now: number, f: Pick<Fixture, "forwards">): Record<number, TunnelStory> {
  const byId = (id: number) => f.forwards.find((x) => x.id === id)!
  const notConnected = "exit status 254: An error occurred (TargetNotConnected) when calling the StartSession operation: i-0ba5710000000001 is not connected."
  const dev = new TunnelStory(byId(1))
    .starting(now - day)
    .connected(now - day + 3_000)
    .client(now - day + 60_000)
    .client(now - 20 * hour)
    .dropped(
      now - 6 * hour,
      awsLines.websocketDrop,
      "exit status 1: Cannot perform start session: read tcp 10.0.0.2:50612->52.95.120.8:443: read: connection reset by peer",
      1
    )
  for (let i = 0; i < 3; i++) dev.failed(now - 6 * hour + (i + 1) * 15 * min, awsLines.notConnected("i-0ba5710000000001"), notConnected, 30, i + 2)
  dev.connected(now - 5 * hour).client(now - 4 * hour).client(now - 40 * min)
  const web = new TunnelStory(byId(2))
    .starting(now - 3 * day)
    .connected(now - 3 * day + 2_000)
    .stopped(now - 2 * day, "switched off from the CLI")
  return { 1: dev, 2: web }
}

export function withTunnelLogs(f: Fixture, stories: Record<number, TunnelStory>): Fixture {
  const { logs, history } = collect(stories)
  f.forwardLogs = logs
  f.forwardHistory = history
  return f
}

const fixture: FixtureFn = (now) => {
  const f = {
    session: signedIn,
    status: status(now),
    hosts: {
      hosts: hostList(now),
      link: { linked: true, file: "/Users/you/.ssh/config", line: 1, at_top: true },
      warnings: ["/Users/you/.ssh/config:20: Host staging is also in ferrybox's file; ssh uses the first one it reads"],
    },
    keys: keyList(now),
    secretStore: "keychain",
    sshDir: sshDirList(),
    jobs: [
      {
        id: "j_1",
        action: "install",
        key: "deploy-ed25519",
        key_id: "5e1f0a2b3c4d",
        host: "web-prod",
        state: "done",
        result: "added",
        started: iso(now - 2 * hour - 5000),
        finished: iso(now - 2 * hour),
      },
    ],
    prompts: [],
    notifications: notificationList(now),
    prefs: prefs({ "host.up": "off" }),
    aws: {
      status: {
        profiles: [
          {
            profile: "dev",
            kind: "sso",
            sso_session: "work",
            default: true,
            healthy: true,
            account: "111122223333",
            role: "DeveloperAccess",
            checked_at: iso(now - 2 * min),
            sign_in_expires: iso(now + 6 * hour),
            sign_in_expires_in: 6 * 60 * 60,
            role_expires: iso(now + 50 * min),
            role_expires_in: 50 * 60,
          },
          {
            profile: "prod-readonly",
            kind: "sso",
            sso_session: "work",
            healthy: true,
            account: "444455556666",
            role: "ReadOnly",
            checked_at: iso(now - 2 * min),
            sign_in_expires: iso(now + 6 * hour),
            sign_in_expires_in: 6 * 60 * 60,
          },
          // A second SSO session nobody has signed in to yet: its page
          // shows "Not signed in" and its profile waits (no alert).
          {
            profile: "sandbox-admin",
            kind: "sso",
            sso_session: "sandbox",
            healthy: false,
            account: "999900001111",
            role: "AdministratorAccess",
          },
          {
            profile: "legacy",
            kind: "keys",
            healthy: true,
            account: "777788889999",
            role: "user/ci",
            checked_at: iso(now - 10 * min),
          },
        ],
        settings: { default_profile: "dev", warn_minutes: 15 },
        warn_minutes_effective: 15,
      },
      sso: [
        {
          name: "work",
          start_url: "https://example.awsapps.com/start",
          region: "eu-west-1",
          scopes: ["sso:account:access"],
          owner: "yours",
          line: 1,
          token: { session: "work", signed_in: true, expires_at: iso(now + 6 * hour) },
          login_running: false,
        },
        {
          name: "sandbox",
          start_url: "https://sandbox-example.awsapps.com/start",
          region: "us-east-1",
          scopes: ["sso:account:access"],
          owner: "ferrybox",
          line: 30,
          token: { session: "sandbox", signed_in: false },
          login_running: false,
        },
      ],
      accounts: {
        work: {
          accounts: [
            { id: "111122223333", name: "dev", email: "aws-dev@example.com", roles: ["DeveloperAccess", "ReadOnly"] },
            { id: "444455556666", name: "prod", email: "aws-prod@example.com", roles: ["ReadOnly", "AdministratorAccess"] },
          ],
          profiles: { "111122223333/DeveloperAccess": "dev", "444455556666/ReadOnly": "prod-readonly" },
          stale: [],
        },
        sandbox: {
          accounts: [
            { id: "999900001111", name: "sandbox", email: "aws-sandbox@example.com", roles: ["AdministratorAccess", "ReadOnly"] },
          ],
          profiles: { "999900001111/AdministratorAccess": "sandbox-admin" },
          stale: [],
        },
      },
      databases: {
        dev: [
          {
            id: "orders-db",
            kind: "instance",
            engine: "postgres",
            engine_version: "16.4",
            status: "available",
            host: "orders-db.abc123.eu-west-1.rds.amazonaws.com",
            port: 5432,
            db_name: "orders",
            master_user: "postgres",
            iam_auth: true,
            iam_token: true,
            public: false,
            vpc: "vpc-0mock1",
          },
          {
            id: "analytics",
            kind: "cluster",
            engine: "aurora-mysql",
            engine_version: "8.0.mysql_aurora.3.05.2",
            status: "available",
            host: "analytics.cluster-abc123.eu-west-1.rds.amazonaws.com",
            reader: "analytics.cluster-ro-abc123.eu-west-1.rds.amazonaws.com",
            port: 3306,
            master_user: "admin",
            iam_auth: false,
            iam_token: true,
            vpc: "vpc-0mock1",
          },
          // The cluster's instances: a database's page links them both ways.
          {
            id: "analytics-1",
            kind: "instance",
            engine: "aurora-mysql",
            engine_version: "8.0.mysql_aurora.3.05.2",
            status: "available",
            host: "analytics-1.abc123.eu-west-1.rds.amazonaws.com",
            port: 3306,
            master_user: "admin",
            iam_auth: false,
            iam_token: true,
            vpc: "vpc-0mock1",
            cluster: "analytics",
          },
          {
            id: "analytics-2",
            kind: "instance",
            engine: "aurora-mysql",
            engine_version: "8.0.mysql_aurora.3.05.2",
            status: "modifying",
            host: "analytics-2.abc123.eu-west-1.rds.amazonaws.com",
            port: 3306,
            master_user: "admin",
            iam_auth: false,
            iam_token: true,
            vpc: "vpc-0mock1",
            cluster: "analytics",
          },
          {
            // DocumentDB: listed and tunnelled to, but no IAM token.
            id: "catalog-docs",
            kind: "cluster",
            engine: "docdb",
            engine_version: "5.0.0",
            status: "available",
            host: "catalog-docs.cluster-abc123.eu-west-1.docdb.amazonaws.com",
            reader: "catalog-docs.cluster-ro-abc123.eu-west-1.docdb.amazonaws.com",
            port: 27017,
            master_user: "docadmin",
            iam_auth: false,
            iam_token: false,
            vpc: "vpc-0mock1",
          },
        ],
        "prod-readonly": [
          {
            id: "billing",
            kind: "instance",
            engine: "postgres",
            engine_version: "15.7",
            status: "backing-up",
            host: "billing.def456.eu-west-1.rds.amazonaws.com",
            port: 5432,
            iam_auth: true,
            iam_token: true,
            vpc: "vpc-0mock2",
          },
        ],
      },
      instances: [
        { id: "i-0ba5710000000001", name: "bastion", vpc: "vpc-0mock1", subnet: "subnet-0a", private_ip: "10.0.1.5", platform: "Linux", same_vpc: true },
        { id: "i-0f0e4e0000000002", name: "worker", vpc: "vpc-0mock9", subnet: "subnet-0z", private_ip: "10.9.2.8", platform: "Linux", same_vpc: false },
      ],
      signedOut: ["sandbox-admin"],
      // prod-readonly's role (ReadOnly) may not start SSM sessions.
      notAllowed: ["prod-readonly"],
    },
    forwards: [
      {
        id: 1,
        host: "dev",
        kind: "L",
        bindAddr: "127.0.0.1",
        bindPort: 15432,
        targetHost: "orders-db.abc123.eu-west-1.rds.amazonaws.com",
        targetPort: 5432,
        via: "ssm",
        instance: "i-0ba5710000000001",
        enabled: true,
        created: iso(now - day),
        state: "connected",
        since: iso(now - 5 * hour),
        retries: 0,
      },
      {
        id: 2,
        host: "web-prod",
        kind: "L",
        bindAddr: "127.0.0.1",
        bindPort: 8080,
        targetHost: "localhost",
        targetPort: 80,
        enabled: false,
        created: iso(now - 3 * day),
        state: "off",
        retries: 0,
      },
    ],
    knownHosts: {
      "web-prod": [
        {
          file: "/Users/you/.ssh/known_hosts",
          line: 4,
          hosts: ["203.0.113.10"],
          type: "ssh-ed25519",
          fingerprint: "SHA256:Wm0ckW3bPr0dH0stK3yF1ng3rpr1nt00000000000",
        },
        {
          file: "/Users/you/.ssh/known_hosts",
          line: 9,
          hosts: ["|1|mockhash"],
          hashed: true,
          type: "ecdsa-sha2-nistp256",
          fingerprint: "SHA256:Ec0ckW3bPr0dH0stK3yF1ng3rpr1nt00000000000",
        },
      ],
      "github.com": [
        {
          file: "/Users/you/.ssh/known_hosts",
          line: 1,
          hosts: ["github.com"],
          type: "ssh-ed25519",
          fingerprint: "SHA256:+DiY3wvvV6TuJJhbpZisF/zLDA0zPMSvHdkr4UvCOqU",
        },
      ],
    },
    loginRefused: ["pi"],
    installAsks: true,
    forwardLogs: {},
    forwardHistory: {},
  } satisfies Fixture
  return withTunnelLogs(f, tunnelStories(now, f))
}

export default fixture
