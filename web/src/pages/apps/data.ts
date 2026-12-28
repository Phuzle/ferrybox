// MOCKUP (T-109): made-up data for the Apps area, kept in memory in this
// browser tab. Nothing here talks to the daemon. Clicks change this store so
// the click-through feels real; a reload starts over.
//
// The scenario (normal, empty, broken, many, reading) is picked with the
// switch at the foot of every Apps page and kept in localStorage.

import * as React from "react"

export type Kind = "web" | "worker" | "job" | "data"

// The states of a deployment, as in the plan (docs/deploy-phase1.md).
export type DeployState =
  | "waiting"
  | "checking"
  | "fetching"
  | "backing_up"
  | "rehearsing"
  | "migrating"
  | "switching"
  | "verifying"
  | "live"
  | "went_back"
  | "stopped"
  | "unknown"

export const steps: { state: DeployState; name: string; doing: string }[] = [
  {
    state: "waiting",
    name: "Wait for the lock",
    doing: "Waiting for the lock",
  },
  { state: "checking", name: "Check room", doing: "Checking disk and memory" },
  { state: "fetching", name: "Fetch images", doing: "Fetching images" },
  {
    state: "backing_up",
    name: "Back up the database",
    doing: "Backing up the database",
  },
  { state: "rehearsing", name: "Rehearse", doing: "Rehearsing on a copy" },
  { state: "migrating", name: "Run the job", doing: "Running the job" },
  { state: "switching", name: "Switch", doing: "Switching to the new version" },
  {
    state: "verifying",
    name: "Ask through the domain",
    doing: "Asking through the domain",
  },
]

export type ServiceState =
  "running" | "starting" | "restarting" | "stopped" | "done" | "failed"

export type Service = {
  name: string
  kind: Kind
  image: string
  state: ServiceState
  container: string
  memMB: number
  memLimitMB?: number
  cpu: number
  port?: number
  why?: string
  // runtime is how its code runs; path is its folder in a repo.
  runtime?: Runtime
  path?: string
  // volume: a named volume it writes to. Two copies on one volume can
  // damage it, so such a service stops before the new one starts (a short
  // gap) unless parallel is switched on.
  volume?: string
  parallel?: boolean
}

// gapped: the service is replaced by stop-then-start, not new beside old.
export const gapped = (s: Service) =>
  s.kind === "worker" || (s.kind === "web" && !!s.volume && !s.parallel)

// Runtime: how a service's code runs. Everything but "docker" and
// "compose" gets a Dockerfile written by ferrybox (shown, editable), so the
// host still runs plain Docker.
export type Runtime =
  | "docker"
  | "compose"
  | "node"
  | "bun"
  | "pm2"
  | "go"
  | "python"
  | "static"
  | "image"

export const runtimes: Record<
  Runtime,
  {
    name: string
    brand?: "docker" | "nodedotjs" | "bun" | "pm2" | "go" | "python" | "caddy"
    how: string
  }
> = {
  docker: {
    name: "Dockerfile",
    brand: "docker",
    how: "Built from its Dockerfile",
  },
  compose: {
    name: "Compose",
    brand: "docker",
    how: "A service of the repo's compose.yaml",
  },
  node: {
    name: "Node.js",
    brand: "nodedotjs",
    how: "npm ci, npm run build, npm start: ferrybox writes the Dockerfile",
  },
  bun: {
    name: "Bun",
    brand: "bun",
    how: "bun install, bun run start: ferrybox writes the Dockerfile",
  },
  pm2: {
    name: "PM2",
    brand: "pm2",
    how: "pm2-runtime with ecosystem.config.js: ferrybox writes the Dockerfile",
  },
  go: {
    name: "Go",
    brand: "go",
    how: "go build, a small image with the binary: ferrybox writes the Dockerfile",
  },
  python: {
    name: "Python",
    brand: "python",
    how: "pip install, then the start command: ferrybox writes the Dockerfile",
  },
  static: {
    name: "Static files",
    brand: "caddy",
    how: "The build folder, served by Caddy",
  },
  image: {
    name: "Image",
    brand: "docker",
    how: "A ready image from a registry",
  },
}

// runtimeOf guesses a service's runtime from its image when none is set.
export function runtimeOf(s: Pick<Service, "runtime" | "image">): Runtime {
  return s.runtime ?? "image"
}

export type Version = {
  n: number
  made: number
  // from says where it came from: a commit, an image tag, an edit.
  from: string
  by: string
  images: { service: string; ref: string; digest: string }[]
  vars: number
  state: "live" | "old" | "failed" | "new"
  note?: string
}

export type LogLine = { at: number; text: string; tone?: "warn" | "bad" | "ok" }

export type Deployment = {
  id: string
  app: string
  env: string
  to: number
  from?: number
  started: number
  ended?: number
  state: DeployState
  // at is the step it is on (or ended on), an index in steps.
  at: number
  by: string
  log: LogLine[]
  why?: string
  // lost: ferrybox lost the connection; the host goes on alone.
  lost?: boolean
}

export type Domain = {
  name: string
  service: string
  port: number
  dns: "ok" | "wrong" | "checking"
  // record is what to add when dns is wrong.
  record?: { type: string; name: string; value: string; now?: string }
  cert: "ok" | "renew_failed" | "waiting" | "none"
  certUntil?: number
  www: boolean
  password: boolean
  zone?: string
  // http: plain HTTP on port 80, no certificate (behind a VPN or another
  // proxy). Default is HTTPS.
  http?: boolean
}

export type Variable = {
  key: string
  value: string
  secret: boolean
  service: string
  changed: number
}

export type VarChange = {
  at: number
  key: string
  what: "added" | "changed" | "removed"
  by: string
  rev: number
}

export type Backup = {
  service: string
  engine: string
  schedule: string
  last?: number
  size: string
  state: "ok" | "late" | "failed" | "off"
  why?: string
  snapshots: number
}

export type Environment = {
  name: string
  // hosts is a list; for now exactly one.
  hosts: string[]
  state: DeployState
  current?: number
  services: Service[]
  versions: Version[]
  deployments: Deployment[]
  domains: Domain[]
  variables: Variable[]
  varHistory: VarChange[]
  backups: Backup[]
  auto: "tell" | "deploy" | "off"
  limits: { memMB: number; cpu: number }
}

export type SourceKind = "template" | "image" | "compose" | "repo"

// CodeVia: how ferrybox reaches the code. gh: the GitHub CLI's sign-in on
// this Mac; local: a folder with git on this Mac; app: ferrybox's own GitHub
// App (commit statuses, repos picked one by one); url: any git URL over ssh.
export type CodeVia = "gh" | "local" | "app" | "url"

export type App = {
  name: string
  source: { kind: SourceKind; label: string; branch?: string; via?: CodeVia }
  made: number
  envs: Environment[]
  // news: a new commit waits (auto "tell").
  news?: string
}

export type HostForApps = {
  name: string
  state: "on" | "off" | "unreachable" | "refused"
  why?: string
  docker?: string
  caddy?: string
  diskFreeGB?: number
  memFreeMB?: number
  arch: "amd64" | "arm64"
}

export type Zone = {
  name: string
  provider: "Cloudflare" | "Route 53" | "None"
  records: number
  linked: boolean
}

export type Scenario = "normal" | "empty" | "broken" | "many" | "reading"

export const scenarios: { id: Scenario; name: string; what: string }[] = [
  { id: "normal", name: "Normal", what: "A few apps, one deploying now" },
  {
    id: "broken",
    name: "Broken",
    what: "Lost connection, wrong DNS, failed renewal",
  },
  { id: "empty", name: "Nothing yet", what: "No apps, no host for apps" },
  { id: "many", name: "Many", what: "40 apps" },
  { id: "reading", name: "Reading", what: "Still loading" },
]

const min = 60_000
const hour = 60 * min
const day = 24 * hour

const digest = (seed: string) => {
  let h = 0
  for (const c of seed) h = (h * 31 + c.charCodeAt(0)) >>> 0
  return `sha256:${h.toString(16).padStart(8, "0")}${"e3b0c44298fc1c149afbf4c8996fb924".slice(0, 24)}`
}

function versions(
  now: number,
  app: string,
  refs: [service: string, image: string][],
  count: number,
  liveAt: number,
  froms: string[]
): Version[] {
  return Array.from({ length: count }, (_, i) => {
    const n = count - i
    return {
      n,
      made: now - i * 2.3 * day - 3 * hour,
      from: froms[i % froms.length],
      by: i % 3 === 1 ? "GitHub" : "you",
      images: refs.map(([service, image]) => ({
        service,
        ref: image.includes(":") ? image : `${image}:${n}`,
        digest: digest(`${app}${service}${n}`),
      })),
      vars: Math.max(1, n - 2),
      state: n === liveAt ? "live" : "old",
    } satisfies Version
  })
}

function deployLog(
  now: number,
  ok: boolean,
  app = "shop",
  v = 12,
  domain = "shop.example.com"
): LogLine[] {
  const t = now - 3 * min
  const lines: LogLine[] = [
    { at: t, text: "Lock taken on the host" },
    {
      at: t + 2_000,
      text: "Room: 14 GB disk free, 1.1 GB memory free, one more copy needs 380 MB",
    },
    {
      at: t + 9_000,
      text: `Pulled ghcr.io/example/${app}@sha256:4f1c… (linux/amd64)`,
    },
    {
      at: t + 31_000,
      text: `Database dump: 48 MB, kept as before-${v}.sql.gz`,
    },
    { at: t + 40_000, text: "Job: 3 migrations ran" },
    { at: t + 52_000, text: "web: new container healthy after 6 s" },
    { at: t + 53_000, text: "Caddy now sends visitors to the new web" },
    { at: t + 60_000, text: "Old web finished its last request and stopped" },
  ]
  if (ok)
    lines.push({
      at: t + 64_000,
      text: `https://${domain} answered 200 in 140 ms`,
      tone: "ok",
    })
  return lines
}

function shop(now: number, broken: boolean): App {
  const refs: [string, string][] = [
    ["web", "ghcr.io/example/shop-web"],
    ["api", "ghcr.io/example/shop-api"],
    ["worker", "ghcr.io/example/shop-worker"],
    ["migrate", "ghcr.io/example/shop-api"],
    ["postgres", "postgres:17-alpine"],
  ]
  const froms = [
    "Commit 4f1c2ab: Faster checkout",
    "Commit 9e0d771: Fix tax for EU",
    "Variables changed",
    "Commit 21aa0f3: New product page",
    "Commit 7b3e9c0: Update packages",
  ]
  const prod: Environment = {
    name: "production",
    hosts: ["shop-live"],
    state: "live",
    current: 12,
    services: [
      {
        name: "web",
        kind: "web",
        image: "ghcr.io/example/shop-web:12",
        state: "running",
        container: "shop-production-web-12",
        memMB: 212,
        memLimitMB: 512,
        cpu: 4,
        port: 3000,
        runtime: "node",
        path: "apps/web",
      },
      {
        name: "api",
        kind: "web",
        image: "ghcr.io/example/shop-api:12",
        state: "running",
        container: "shop-production-api-12",
        memMB: 88,
        memLimitMB: 256,
        cpu: 2,
        port: 8080,
        runtime: "bun",
        path: "apps/api",
      },
      {
        name: "worker",
        kind: "worker",
        image: "ghcr.io/example/shop-web:12",
        state: broken ? "restarting" : "running",
        container: "shop-production-worker-12",
        memMB: 140,
        memLimitMB: 256,
        cpu: 2,
        why: broken ? "Ended 6 times in 10 minutes: out of memory" : undefined,
        runtime: "pm2",
        path: "apps/worker",
      },
      {
        name: "migrate",
        kind: "job",
        image: "ghcr.io/example/shop-web:12",
        state: "done",
        container: "shop-production-migrate-12",
        memMB: 0,
        cpu: 0,
        runtime: "bun",
        path: "apps/api",
      },
      {
        name: "postgres",
        kind: "data",
        image: "postgres:17-alpine",
        state: "running",
        container: "shop-production-postgres",
        memMB: 96,
        memLimitMB: 512,
        cpu: 1,
      },
    ],
    versions: versions(now, "shop", refs, 12, 12, froms),
    deployments: [
      {
        id: "d-shop-12",
        app: "shop",
        env: "production",
        to: 12,
        from: 11,
        started: now - 3 * hour,
        ended: now - 3 * hour + 64_000,
        state: "live",
        at: 7,
        by: "you",
        log: deployLog(now - 3 * hour, true),
      },
      {
        id: "d-shop-11",
        app: "shop",
        env: "production",
        to: 11,
        from: 10,
        started: now - 2 * day,
        ended: now - 2 * day + 70_000,
        state: "live",
        at: 7,
        by: "GitHub",
        log: deployLog(now - 2 * day, true),
      },
      {
        id: "d-shop-10b",
        app: "shop",
        env: "production",
        to: 10,
        from: 9,
        started: now - 4 * day,
        ended: now - 4 * day + 90_000,
        state: "went_back",
        at: 6,
        by: "you",
        why: "The new web did not get healthy in 60 s: /health answered 500. Visitors stayed on version 9.",
        log: [
          ...deployLog(now - 4 * day, false).slice(0, 5),
          {
            at: now - 4 * day + 80_000,
            text: "web: /health answered 500 for 60 s",
            tone: "bad",
          },
          {
            at: now - 4 * day + 85_000,
            text: "Went back: version 9 serves visitors, new web removed",
            tone: "warn",
          },
        ],
      },
    ],
    domains: [
      {
        name: "shop.example.com",
        service: "web",
        port: 3000,
        dns: "ok",
        cert: "ok",
        certUntil: now + 61 * day,
        www: true,
        password: false,
        zone: "example.com",
      },
      {
        name: "shop.example.org",
        service: "web",
        port: 3000,
        dns: "ok",
        cert: "ok",
        certUntil: now + 61 * day,
        www: false,
        password: false,
        zone: "example.org",
      },
      {
        name: "shop.internal",
        service: "web",
        port: 3000,
        dns: "ok",
        cert: "none",
        www: false,
        password: false,
        http: true,
      },
      broken
        ? {
            name: "api.shop.example.com",
            service: "api",
            port: 8080,
            dns: "wrong",
            record: {
              type: "A",
              name: "api.shop",
              value: "203.0.113.60",
              now: "198.51.100.7",
            },
            cert: "waiting",
            www: false,
            password: false,
            zone: "example.com",
          }
        : {
            name: "api.shop.example.com",
            service: "api",
            port: 8080,
            dns: "ok",
            cert: "ok",
            certUntil: now + 61 * day,
            www: false,
            password: false,
            zone: "example.com",
          },
    ],
    variables: [
      {
        key: "NODE_ENV",
        value: "production",
        secret: false,
        service: "all",
        changed: now - 20 * day,
      },
      {
        key: "DATABASE_URL",
        value: "postgres://shop:mock-password-1@postgres:5432/shop",
        secret: true,
        service: "all",
        changed: now - 20 * day,
      },
      {
        key: "STRIPE_KEY",
        value: ["sk", "test", "fake", "4eC39"].join("_"),
        secret: true,
        service: "web",
        changed: now - 6 * day,
      },
      {
        key: "MAIL_FROM",
        value: "shop@example.com",
        secret: false,
        service: "worker",
        changed: now - 6 * day,
      },
      {
        key: "SESSION_SECRET",
        value: "mock-session-secret",
        secret: true,
        service: "web",
        changed: now - 20 * day,
      },
    ],
    varHistory: [
      {
        at: now - 6 * day,
        key: "STRIPE_KEY",
        what: "changed",
        by: "you",
        rev: 10,
      },
      {
        at: now - 6 * day,
        key: "MAIL_FROM",
        what: "added",
        by: "you",
        rev: 10,
      },
      { at: now - 20 * day, key: "DEBUG", what: "removed", by: "you", rev: 9 },
    ],
    backups: [
      {
        service: "postgres",
        engine: "PostgreSQL 17",
        schedule: "Every night at 03:00",
        last: broken ? now - 2 * day : now - 9 * hour,
        size: "48 MB",
        state: broken ? "late" : "ok",
        why: broken
          ? "The last two nights failed: the host did not answer"
          : undefined,
        snapshots: 30,
      },
    ],
    auto: "tell",
    limits: { memMB: 1536, cpu: 2 },
  }
  const staging: Environment = {
    ...prod,
    name: "staging",
    hosts: ["shop-staging"],
    current: 13,
    services: prod.services.map((s) => ({
      ...s,
      state: s.kind === "job" ? "done" : "running",
      why: undefined,
      container: s.container
        .replace("production", "staging")
        .replace("-12", "-13"),
      image: s.image.replace(":12", ":13"),
    })),
    versions: [
      {
        ...versions(now, "shop", refs, 1, 1, ["Commit 0c4d5e6: Gift cards"])[0],
        n: 13,
        made: now - 5 * hour,
        state: "live",
      },
      ...versions(now, "shop", refs, 12, 0, froms),
    ],
    deployments: [
      {
        id: "d-shop-s13",
        app: "shop",
        env: "staging",
        to: 13,
        from: 12,
        started: now - 5 * hour,
        ended: now - 5 * hour + 58_000,
        state: "live",
        at: 7,
        by: "GitHub",
        log: deployLog(now - 5 * hour, true),
      },
    ],
    domains: [
      {
        name: "staging.shop.example.com",
        service: "web",
        port: 3000,
        dns: "ok",
        cert: "ok",
        certUntil: now + 70 * day,
        www: false,
        password: true,
        zone: "example.com",
      },
    ],
    backups: [
      {
        service: "postgres",
        engine: "PostgreSQL 17",
        schedule: "Off: filled from production",
        size: "41 MB",
        state: "off",
        snapshots: 0,
      },
    ],
    auto: "deploy",
    limits: { memMB: 1024, cpu: 1 },
  }
  return {
    name: "shop",
    source: { kind: "repo", label: "example/shop", branch: "main", via: "gh" },
    made: now - 40 * day,
    envs: [prod, staging],
    news: "Commit 0c4d5e6: Gift cards",
  }
}

function simple(
  now: number,
  o: {
    name: string
    host: string
    source: App["source"]
    image: string
    port: number
    domain: string
    state?: DeployState
    services?: Service[]
    versions?: number
    data?: string
    why?: string
    lost?: boolean
    volume?: string
  }
): App {
  const v = o.versions ?? 3
  const services: Service[] = o.services ?? [
    {
      name: "web",
      kind: "web",
      image: o.image,
      state: o.state === "unknown" ? "running" : "running",
      container: `${o.name}-production-web-${v}`,
      memMB: 120,
      memLimitMB: 256,
      cpu: 2,
      port: o.port,
      volume: o.volume,
    },
    ...(o.data
      ? [
          {
            name: "db",
            kind: "data" as const,
            image: o.data,
            state: "running" as const,
            container: `${o.name}-production-db`,
            memMB: 80,
            memLimitMB: 256,
            cpu: 1,
          },
        ]
      : []),
  ]
  const state = o.state ?? "live"
  const dep: Deployment = {
    id: `d-${o.name}-${v}`,
    app: o.name,
    env: "production",
    to: v,
    from: v - 1,
    started: now - (o.lost ? 25 * min : 3 * day),
    ended: o.lost ? undefined : now - 3 * day + 50_000,
    state,
    at: o.lost ? 6 : state === "went_back" ? 7 : 7,
    by: "you",
    log: o.lost
      ? [
          ...deployLog(now - 25 * min, false, o.name, v, o.domain).slice(0, 6),
          {
            at: now - 24 * min,
            text: "Connection to the host lost. The host goes on alone.",
            tone: "warn",
          },
        ]
      : state === "went_back"
        ? [
            ...deployLog(now - 3 * day, false, o.name, v, o.domain).slice(0, 7),
            {
              at: now - 3 * day + 70_000,
              text: `https://${o.domain} answered 502 three times`,
              tone: "bad",
            },
            {
              at: now - 3 * day + 75_000,
              text: `Went back: version ${v - 1} serves visitors`,
              tone: "warn",
            },
          ]
        : deployLog(now - 3 * day, true, o.name, v, o.domain),
    why: o.why,
    lost: o.lost,
  }
  const live = state === "went_back" ? v - 1 : v
  return {
    name: o.name,
    source: o.source,
    made: now - 12 * day,
    envs: [
      {
        name: "production",
        hosts: [o.host],
        state,
        current: live,
        services,
        versions: versions(
          now,
          o.name,
          services.map((s) => [s.name, s.image] as [string, string]),
          v,
          live,
          ["Template " + o.source.label, "Variables changed", "Image updated"]
        ).map((x) =>
          state === "went_back" && x.n === v
            ? { ...x, state: "failed" as const, note: o.why }
            : x
        ),
        deployments: [dep],
        domains: [
          {
            name: o.domain,
            service: services[0].name,
            port: o.port,
            dns: "ok",
            cert: "ok",
            certUntil: now + 44 * day,
            www: false,
            password: false,
            zone: o.domain.split(".").slice(-2).join("."),
          },
        ],
        variables: [
          {
            key: "TZ",
            value: "Europe/Berlin",
            secret: false,
            service: "all",
            changed: now - 12 * day,
          },
          ...(o.data
            ? [
                {
                  key: "DB_PASSWORD",
                  value: "mock-password-2",
                  secret: true,
                  service: "all",
                  changed: now - 12 * day,
                },
              ]
            : []),
        ],
        varHistory: [],
        backups: o.data
          ? [
              {
                service: "db",
                engine: o.data.split(":")[0],
                schedule: "Every night at 03:30",
                last: now - 10 * hour,
                size: "6 MB",
                state: "ok",
                snapshots: 12,
              },
            ]
          : [],
        auto: "off",
        limits: { memMB: 512, cpu: 1 },
      },
    ],
  }
}

// running is the deployment that goes on while one looks (n8n, normal).
function running(now: number): App {
  const a = simple(now, {
    name: "n8n",
    host: "metrics",
    source: { kind: "template", label: "n8n" },
    image: "n8nio/n8n:1.112.3",
    port: 5678,
    domain: "flows.example.com",
    data: "postgres:17-alpine",
    versions: 4,
    volume: "n8n_data",
  })
  const env = a.envs[0]
  env.state = "fetching"
  env.current = 3
  env.versions = env.versions.map((v) => ({
    ...v,
    state: v.n === 3 ? "live" : v.n === 4 ? "new" : "old",
  }))
  env.deployments = [
    {
      id: "d-n8n-4",
      app: "n8n",
      env: "production",
      to: 4,
      from: 3,
      started: now - 20_000,
      state: "fetching",
      at: 2,
      by: "you",
      log: [
        { at: now - 20_000, text: "Lock taken on the host" },
        {
          at: now - 18_000,
          text: "Room: 9 GB disk free, 700 MB memory free, one more copy needs 300 MB",
        },
      ],
    },
    ...env.deployments.map((d) => ({ ...d, id: "d-n8n-3", to: 3, from: 2 })),
  ]
  return a
}

export function seed(
  s: Scenario,
  now = Date.now()
): { apps: App[]; hosts: HostForApps[]; zones: Zone[] } {
  const hosts: HostForApps[] = [
    {
      name: "shop-live",
      state: "on",
      docker: "28.4",
      caddy: "2.10",
      diskFreeGB: 14,
      memFreeMB: 1100,
      arch: "amd64",
    },
    {
      name: "shop-staging",
      state: "on",
      docker: "28.4",
      caddy: "2.10",
      diskFreeGB: 22,
      memFreeMB: 1800,
      arch: "amd64",
    },
    {
      name: "metrics",
      state: "on",
      docker: "28.1",
      caddy: "2.10",
      diskFreeGB: 9,
      memFreeMB: 700,
      arch: "arm64",
    },
    {
      name: "far-away",
      state: s === "broken" ? "unreachable" : "on",
      why:
        s === "broken" ? "No answer since 25 minutes: i/o timeout" : undefined,
      docker: "27.5",
      caddy: "2.10",
      diskFreeGB: 30,
      memFreeMB: 2400,
      arch: "amd64",
    },
    {
      name: "billing-old",
      state: "refused",
      why: "Port 443 is held by nginx, which ferrybox did not start",
      docker: "26.1",
      arch: "amd64",
    },
    { name: "no-docker", state: "off", arch: "amd64" },
    { name: "pi", state: "off", arch: "arm64" },
  ]
  const zones: Zone[] = [
    { name: "example.com", provider: "Cloudflare", records: 14, linked: true },
    { name: "example.org", provider: "Route 53", records: 6, linked: true },
    { name: "example.net", provider: "None", records: 0, linked: false },
  ]
  if (s === "empty")
    return {
      apps: [],
      hosts: hosts.map((h) => ({
        ...h,
        state: h.state === "refused" ? "refused" : "off",
        docker: h.name === "no-docker" ? undefined : h.docker,
        caddy: undefined,
      })),
      zones: [],
    }
  const broken = s === "broken"
  const apps: App[] = [
    shop(now, broken),
    simple(now, {
      name: "guestbook",
      host: "shop-staging",
      source: { kind: "compose", label: "compose.yaml" },
      image: "ghcr.io/example/guestbook:3.1",
      port: 80,
      domain: "guestbook.example.org",
      data: "mariadb:11.8",
      services: [
        {
          name: "pages",
          kind: "web",
          image: "ghcr.io/example/guestbook:3.1",
          state: "running",
          container: "guestbook-pages-1",
          memMB: 41,
          memLimitMB: 128,
          cpu: 1,
          port: 80,
        },
        {
          name: "db",
          kind: "data",
          image: "mariadb:11.8",
          state: "running",
          container: "guestbook-db-1",
          memMB: 96,
          memLimitMB: 256,
          cpu: 1,
        },
      ],
    }),
    simple(now, {
      name: "status",
      host: "shop-live",
      source: { kind: "template", label: "Uptime Kuma" },
      image: "louislam/uptime-kuma:2.0.2",
      port: 3001,
      domain: "status.example.com",
      volume: "kuma_data",
    }),
    broken
      ? simple(now, {
          name: "blog",
          host: "shop-live",
          source: {
            kind: "repo",
            label: "example/blog",
            branch: "main",
            via: "local",
          },
          image: "ghcr.io/example/blog",
          port: 8080,
          domain: "blog.example.com",
          state: "went_back",
          versions: 7,
          why: "https://blog.example.com answered 502: the new version listens on 3000, not 8080",
        })
      : simple(now, {
          name: "blog",
          host: "shop-live",
          source: {
            kind: "repo",
            label: "example/blog",
            branch: "main",
            via: "local",
          },
          image: "ghcr.io/example/blog",
          port: 8080,
          domain: "blog.example.com",
          versions: 7,
        }),
    s === "normal"
      ? running(now)
      : simple(now, {
          name: "n8n",
          host: "metrics",
          source: { kind: "template", label: "n8n" },
          image: "n8nio/n8n:1.112.3",
          port: 5678,
          domain: "flows.example.com",
          data: "postgres:17-alpine",
          versions: 4,
          volume: "n8n_data",
        }),
    simple(now, {
      name: "billing",
      host: "far-away",
      source: { kind: "image", label: "ghcr.io/example/billing" },
      image: "ghcr.io/example/billing:2.4",
      port: 8000,
      domain: "billing.example.com",
      data: "postgres:17-alpine",
      ...(broken
        ? {
            state: "unknown" as const,
            lost: true,
            why: "Connection lost while switching. The host goes on alone; ferrybox reads the result when it answers again.",
          }
        : {}),
    }),
  ]
  if (broken) {
    const status = apps.find((a) => a.name === "status")!
    status.envs[0].domains[0] = {
      ...status.envs[0].domains[0],
      cert: "renew_failed",
      certUntil: now + 6 * day,
    }
  }
  if (s === "many") {
    const words = [
      "api",
      "admin",
      "docs",
      "mail",
      "wiki",
      "chat",
      "cdn",
      "auth",
      "files",
      "search",
      "forms",
      "jobs",
      "notes",
      "crm",
      "pay",
      "maps",
      "media",
      "feed",
      "ads",
      "lab",
      "help",
      "news",
      "shop2",
      "store",
      "tasks",
      "board",
      "photos",
      "music",
      "video",
      "book",
      "learn",
      "game",
      "poll",
      "vote",
    ]
    for (const [i, w] of words.entries()) {
      apps.push(
        simple(now, {
          name: w,
          host: ["shop-live", "shop-staging", "metrics", "far-away"][i % 4],
          source:
            i % 2
              ? { kind: "template", label: "Web app" }
              : { kind: "image", label: `ghcr.io/example/${w}` },
          image: `ghcr.io/example/${w}:1`,
          port: 3000,
          domain: `${w}.example.com`,
          versions: 1 + (i % 5),
        })
      )
    }
  }
  return { apps, hosts, zones }
}

// The store.

const key = "ferrybox-apps-mockup-scenario"

function readScenario(): Scenario {
  try {
    const v = localStorage.getItem(key)
    return scenarios.some((s) => s.id === v) ? (v as Scenario) : "normal"
  } catch {
    return "normal"
  }
}

type Data = ReturnType<typeof seed> & { scenario: Scenario }

let data: Data = { ...seed(readScenario()), scenario: readScenario() }
const listeners = new Set<() => void>()
const emit = () => listeners.forEach((l) => l())

export const store = {
  get: () => data,
  subscribe: (l: () => void) => {
    listeners.add(l)
    return () => listeners.delete(l)
  },
  set(change: (d: Data) => Data) {
    data = change(data)
    emit()
  },
  pick(s: Scenario) {
    try {
      localStorage.setItem(key, s)
    } catch {
      // storage off: for this tab only
    }
    data = { ...seed(s), scenario: s }
    emit()
  },
}

export const useApps = () =>
  React.useSyncExternalStore(store.subscribe, store.get)

// change edits one environment of one app.
export function changeEnv(
  app: string,
  env: string,
  edit: (e: Environment, a: App) => Environment
) {
  store.set((d) => ({
    ...d,
    apps: d.apps.map((a) =>
      a.name !== app
        ? a
        : { ...a, envs: a.envs.map((e) => (e.name === env ? edit(e, a) : e)) }
    ),
  }))
}

export function findApp(d: Data, name: string) {
  return d.apps.find((a) => a.name === name)
}

export function envOf(a: App, name?: string) {
  return a.envs.find((e) => e.name === name) ?? a.envs[0]
}

export function findDeployment(
  d: Data,
  id: string
): { app: App; env: Environment; dep: Deployment } | undefined {
  for (const app of d.apps)
    for (const env of app.envs)
      for (const dep of env.deployments)
        if (dep.id === id) return { app, env, dep }
  return undefined
}

// startDeployment puts a new deployment of version `to` at the top and lets it
// run through the steps by itself, a step every ~2.5 s. fail makes it go back
// at the health check.
export function startDeployment(
  app: string,
  env: string,
  to: number,
  opts: { by?: string; fail?: boolean } = {}
): string {
  const id = `d-${app}-${env}-${to}-${Date.now().toString(36)}`
  const now = Date.now()
  changeEnv(app, env, (e) => ({
    ...e,
    state: "waiting",
    deployments: [
      {
        id,
        app,
        env,
        to,
        from: e.current,
        started: now,
        state: "waiting",
        at: 0,
        by: opts.by ?? "you",
        log: [{ at: now, text: "Asked the host for the lock" }],
      },
      ...e.deployments,
    ],
  }))
  run(app, env, id, !!opts.fail)
  return id
}

const stepLines: Partial<Record<DeployState, string>> = {
  waiting: "Lock taken on the host",
  checking: "Room: enough disk and memory for one more copy",
  fetching: "Pulled the images, digests pinned (linux/amd64)",
  backing_up: "Database dump written and checked",
  rehearsing: "Skipped: no rehearsal set for this app",
  migrating: "Job ran and ended with 0",
  switching:
    "New web healthy; Caddy switched; old web stopped after its last request",
  verifying: "The domain answered 200",
}

function run(app: string, env: string, id: string, fail: boolean) {
  const timer = setInterval(() => {
    const found = findDeployment(data, id)
    if (!found || found.dep.ended || found.dep.lost) return clearInterval(timer)
    const next = found.dep.at + 1
    const now = Date.now()
    changeEnv(app, env, (e) => {
      const deps = e.deployments.map((d) => {
        if (d.id !== id) return d
        if (fail && steps[d.at].state === "switching") {
          return {
            ...d,
            ended: now,
            state: "went_back" as const,
            why: "The new web did not get healthy in 60 s. Visitors stayed on the old version.",
            log: [
              ...d.log,
              {
                at: now,
                text: "web: /health answered 500 for 60 s",
                tone: "bad" as const,
              },
              {
                at: now,
                text: "Went back to the old version",
                tone: "warn" as const,
              },
            ],
          }
        }
        if (next >= steps.length)
          return {
            ...d,
            ended: now,
            state: "live" as const,
            log: [...d.log, { at: now, text: "Live", tone: "ok" as const }],
          }
        return {
          ...d,
          at: next,
          state: steps[next].state,
          log: [
            ...d.log,
            { at: now, text: stepLines[steps[d.at].state] ?? steps[d.at].name },
          ],
        }
      })
      const dep = deps.find((d) => d.id === id)!
      const done = dep.state === "live"
      return {
        ...e,
        deployments: deps,
        state: dep.state,
        current: done ? dep.to : e.current,
        versions: e.versions.map((v) =>
          done
            ? {
                ...v,
                state:
                  v.n === dep.to
                    ? "live"
                    : v.state === "live"
                      ? "old"
                      : v.state,
              }
            : dep.state === "went_back" && v.n === dep.to
              ? { ...v, state: "failed" }
              : v
        ),
        services: done
          ? e.services.map((s) => ({
              ...s,
              image: s.image.replace(/:\d+$/, `:${dep.to}`),
              container: s.container.replace(/-\d+$/, `-${dep.to}`),
            }))
          : e.services,
      }
    })
  }, 2_500)
}

// Running deployments of the seed (n8n) move too, once a page shows them.
let started = false
export function startSeedRuns() {
  if (started) return
  started = true
  for (const app of data.apps)
    for (const env of app.envs)
      for (const dep of env.deployments)
        if (!dep.ended && !dep.lost) run(app.name, env.name, dep.id, false)
}

// newVersion makes the next version of an environment (a variable edit, a
// new image), never changing one that exists.
export function newVersion(app: string, env: string, from: string): number {
  let n = 0
  changeEnv(app, env, (e) => {
    n = Math.max(0, ...e.versions.map((v) => v.n)) + 1
    const base = e.versions.find((v) => v.n === e.current) ?? e.versions[0]
    // A new commit is a new image; a variable alone keeps the images.
    const commit = from.startsWith("Commit")
    const images = base.images.map((i) =>
      commit && /:\d+$/.test(i.ref)
        ? {
            ...i,
            ref: i.ref.replace(/:\d+$/, `:${n}`),
            digest: `sha256:${(n * 2654435761).toString(16).padStart(8, "0")}f00dfeed`,
          }
        : i
    )
    return {
      ...e,
      versions: [
        {
          ...base,
          n,
          made: Date.now(),
          from,
          by: "you",
          state: "new",
          vars: commit ? base.vars : base.vars + 1,
          images,
          note: undefined,
        },
        ...e.versions,
      ],
    }
  })
  return n
}
