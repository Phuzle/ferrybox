// How to connect a client to a database through its tunnel (T-79): the
// sign-in method, and connection URLs and command lines built from the
// tunnel's local port, from this Mac and from a Docker container. The
// same URLs as `fbx aws db url` (internal/cloud/aws/connect.go).
//
// The password is always a placeholder: ferrybox never keeps or asks for
// it. An IAM token is never fetched here (the token route is socket-only):
// the page shows the `fbx aws db token` command to copy instead.
//
// No React here, so bun test drives it.

import type { AWSDatabase, Forward } from "@/lib/aws-databases"

export type ConnectFamily = "postgres" | "mysql" | "mongodb"

// dockerHost is this machine as a container sees it (Docker Desktop,
// Colima, OrbStack; on Linux with --add-host=host.docker.internal:host-gateway).
export const dockerHost = "host.docker.internal"
export const passwordPlaceholder = "<password>"
export const userPlaceholder = "<user>"

// engineFamily is the family of an RDS engine name, or undefined for
// those without a URL form here (Neptune, SQL Server, Oracle, Db2).
export function engineFamily(engine: string): ConnectFamily | undefined {
  const e = engine.toLowerCase()
  if (e.includes("postgres")) return "postgres"
  if (
    e.startsWith("mysql") ||
    e.startsWith("mariadb") ||
    e === "aurora" ||
    e.startsWith("aurora-mysql")
  )
    return "mysql"
  if (e.startsWith("docdb")) return "mongodb"
  return undefined
}

export type ConnectInfo = {
  family: ConnectFamily
  // url has the password placeholder; command is the engine's own client
  // (psql, mysql, mongosh), which asks for the password.
  url: string
  command: string
  host: string
  user: string
  database?: string
}

type DB = Pick<AWSDatabase, "engine" | "master_user" | "db_name" | "iam_auth">

const userPart = (user: string) =>
  user === userPlaceholder ? user : encodeURIComponent(user)

// shellWord quotes s for a shell when it needs it.
export function shellWord(s: string) {
  return s && /^[A-Za-z0-9_.@-]+$/.test(s) ? s : `'${s.replaceAll("'", `'\\''`)}'`
}

// connectInfo is how to reach d through a tunnel on local port port; with
// docker, from a container on this machine.
export function connectInfo(
  d: DB,
  port: number,
  docker = false
): ConnectInfo | undefined {
  const family = engineFamily(d.engine)
  if (!family || !Number.isInteger(port) || port < 1 || port > 65535)
    return undefined
  const user = d.master_user || userPlaceholder
  // mysql takes "localhost" for its Unix socket, not TCP.
  const host = docker
    ? dockerHost
    : family === "mysql"
      ? "127.0.0.1"
      : "localhost"
  const addr = `${host}:${port}`
  const who = userPart(user)
  switch (family) {
    case "postgres": {
      // Every RDS and Aurora Postgres has it; without one, libpq would
      // try a database named after the user.
      const database = d.db_name || "postgres"
      const path = `/${encodeURIComponent(database)}?sslmode=require`
      return {
        family,
        host,
        user,
        database,
        url: `postgresql://${who}:${passwordPlaceholder}@${addr}${path}`,
        command: `psql "postgresql://${who}@${addr}${path}"`,
      }
    }
    case "mysql": {
      const database = d.db_name || undefined
      const path = database ? `/${encodeURIComponent(database)}` : ""
      const cmd = ["mysql", "-h", host, "-P", String(port), "-u", shellWord(user), "-p", "--ssl-mode=REQUIRED"]
      // mysql sends an IAM token only with the cleartext plugin.
      if (d.iam_auth) cmd.push("--enable-cleartext-plugin")
      if (database) cmd.push(shellWord(database))
      return {
        family,
        host,
        user,
        database,
        url: `mysql://${who}:${passwordPlaceholder}@${addr}${path}?ssl-mode=REQUIRED`,
        command: cmd.join(" "),
      }
    }
    case "mongodb": {
      const q =
        "/?tls=true&tlsAllowInvalidCertificates=true&directConnection=true&retryWrites=false"
      return {
        family,
        host,
        user,
        url: `mongodb://${who}:${passwordPlaceholder}@${addr}${q}`,
        command: `mongosh "mongodb://${who}@${addr}${q}"`,
      }
    }
  }
}

// tokenCommand copies an IAM token in a terminal (the dashboard never
// gets one).
export const tokenCommand = (profile: string, db: string) =>
  `fbx aws db token -copy ${profile} ${db}`

// urlCommand prints the URL in a terminal.
export const urlCommand = (profile: string, db: string, docker = false) =>
  `fbx aws db url ${docker ? "-docker " : ""}${profile} ${db}`

export type SignIn =
  | { kind: "password"; text: string; why: "no-iam-tokens" | "iam-off" }
  | { kind: "iam"; text: string; command: string }

// tokenWarning: the token can be made, but the database will not take it.
export const tokenWarning = (d: Pick<AWSDatabase, "iam_auth" | "iam_token">): string | undefined =>
  d.iam_token && !d.iam_auth ? "IAM sign-in is off for this database: it refuses the token until it is turned on" : undefined

// signIn says plainly how d signs in: its password only, or an IAM token
// (fbx aws db token) or its password.
export function signIn(
  d: Pick<AWSDatabase, "id" | "engine" | "iam_auth" | "iam_token">,
  profile: string
): SignIn {
  if (!d.iam_token)
    return {
      kind: "password",
      why: "no-iam-tokens",
      text: `Password only (${d.engine} has no IAM tokens)`,
    }
  if (!d.iam_auth)
    return {
      kind: "password",
      why: "iam-off",
      text: "Password only (IAM database authentication is off)",
    }
  return {
    kind: "iam",
    text: "IAM token or password",
    command: tokenCommand(profile, d.id),
  }
}

export type Connection =
  // ready: the URLs for the tunnel's port; off: the tunnel is switched
  // off (the URLs work once it is on again).
  | { state: "ready"; port: number; local: ConnectInfo; docker: ConnectInfo; off: boolean }
  | { state: "no-tunnel" }
  | { state: "unsupported"; port: number }

// connection is what the database page's Connect section shows.
export function connection(
  d: DB,
  tunnel?: Pick<Forward, "bindPort" | "enabled">
): Connection {
  if (!tunnel) return { state: "no-tunnel" }
  const local = connectInfo(d, tunnel.bindPort)
  const docker = connectInfo(d, tunnel.bindPort, true)
  if (!local || !docker) return { state: "unsupported", port: tunnel.bindPort }
  return { state: "ready", port: tunnel.bindPort, local, docker, off: !tunnel.enabled }
}
