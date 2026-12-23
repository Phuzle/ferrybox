// The database page's Connect section (T-79): engine to URL scheme and
// TLS parameter, the Docker variant, the sign-in method, and a database
// without a tunnel. The same URLs as `fbx aws db url`
// (internal/cloud/aws/connect_test.go).

import { describe, expect, test } from "bun:test"

import type { AWSDatabase } from "@/lib/aws-databases"
import {
  tokenWarning,
  connectInfo,
  connection,
  engineFamily,
  shellWord,
  signIn,
  urlCommand,
} from "@/lib/db-connect"

const db = (over: Partial<AWSDatabase>): AWSDatabase => ({
  id: "x",
  kind: "instance",
  engine: "postgres",
  status: "available",
  iam_auth: false,
  iam_token: true,
  ...over,
})

// A password-only Postgres, an IAM-enabled Aurora MySQL, a DocumentDB.
const pg = db({ id: "orders-db", engine: "postgres", master_user: "postgres", db_name: "orders" })
const aurora = db({ id: "events", kind: "cluster", engine: "aurora-mysql", master_user: "admin", db_name: "events", iam_auth: true })
const docs = db({ id: "catalog-docs", engine: "docdb", master_user: "docadmin", iam_token: false })

describe("engineFamily", () => {
  test("schemes by engine", () => {
    expect(engineFamily("postgres")).toBe("postgres")
    expect(engineFamily("aurora-postgresql")).toBe("postgres")
    expect(engineFamily("mysql")).toBe("mysql")
    expect(engineFamily("mariadb")).toBe("mysql")
    expect(engineFamily("aurora-mysql")).toBe("mysql")
    expect(engineFamily("aurora")).toBe("mysql")
    expect(engineFamily("docdb")).toBe("mongodb")
    expect(engineFamily("neptune")).toBeUndefined()
    expect(engineFamily("sqlserver-ex")).toBeUndefined()
  })
})

describe("connectInfo", () => {
  test("postgres: sslmode=require, localhost, password placeholder", () => {
    const c = connectInfo(pg, 15432)!
    expect(c.url).toBe("postgresql://postgres:<password>@localhost:15432/orders?sslmode=require")
    expect(c.command).toBe(`psql "postgresql://postgres@localhost:15432/orders?sslmode=require"`)
  })

  test("from docker: host.docker.internal", () => {
    expect(connectInfo(pg, 15432, true)!.url).toBe(
      "postgresql://postgres:<password>@host.docker.internal:15432/orders?sslmode=require"
    )
    expect(connectInfo(aurora, 13306, true)!.url).toBe(
      "mysql://admin:<password>@host.docker.internal:13306/events?ssl-mode=REQUIRED"
    )
  })

  test("mysql: 127.0.0.1, ssl-mode, cleartext plugin for IAM", () => {
    const c = connectInfo(aurora, 13306)!
    expect(c.url).toBe("mysql://admin:<password>@127.0.0.1:13306/events?ssl-mode=REQUIRED")
    expect(c.command).toBe(
      "mysql -h 127.0.0.1 -P 13306 -u admin -p --ssl-mode=REQUIRED --enable-cleartext-plugin events"
    )
    expect(connectInfo(db({ engine: "mariadb", master_user: "admin" }), 3306)!.command).toBe(
      "mysql -h 127.0.0.1 -P 3306 -u admin -p --ssl-mode=REQUIRED"
    )
    expect(connectInfo(db({ engine: "mariadb", master_user: "admin" }), 3306)!.url).toBe(
      "mysql://admin:<password>@127.0.0.1:3306?ssl-mode=REQUIRED"
    )
  })

  test("documentdb: mongodb with TLS", () => {
    expect(connectInfo(docs, 27017)!.url).toBe(
      "mongodb://docadmin:<password>@localhost:27017/?tls=true&tlsAllowInvalidCertificates=true&directConnection=true&retryWrites=false"
    )
  })

  test("no user or database name; odd names escaped", () => {
    expect(connectInfo(db({ engine: "aurora-postgresql" }), 5432)!.url).toBe(
      "postgresql://<user>:<password>@localhost:5432/postgres?sslmode=require"
    )
    expect(connectInfo(db({ master_user: "a b", db_name: "x/y" }), 5432)!.url).toBe(
      "postgresql://a%20b:<password>@localhost:5432/x%2Fy?sslmode=require"
    )
    expect(shellWord("it's")).toBe(`'it'\\''s'`)
  })

  test("none for neptune or a bad port", () => {
    expect(connectInfo(db({ engine: "neptune" }), 8182)).toBeUndefined()
    expect(connectInfo(pg, 0)).toBeUndefined()
  })
})

describe("connection", () => {
  test("no tunnel: open one first", () => {
    expect(connection(pg, undefined)).toEqual({ state: "no-tunnel" })
  })

  test("a tunnel: both URLs; off is said", () => {
    const c = connection(pg, { bindPort: 15432, enabled: true })
    expect(c.state).toBe("ready")
    if (c.state !== "ready") return
    expect(c.local.host).toBe("localhost")
    expect(c.docker.host).toBe("host.docker.internal")
    expect(c.off).toBe(false)
    const off = connection(pg, { bindPort: 15432, enabled: false })
    expect(off.state === "ready" && off.off).toBe(true)
  })

  test("an engine without a URL form", () => {
    expect(connection(db({ engine: "neptune" }), { bindPort: 8182, enabled: true })).toEqual({
      state: "unsupported",
      port: 8182,
    })
  })
})

describe("signIn", () => {
  test("plain words from iam_auth", () => {
    expect(signIn(pg, "dev")).toEqual({
      kind: "password",
      why: "iam-off",
      text: "Password only (IAM database authentication is off)",
    })
    expect(signIn(aurora, "dev")).toEqual({
      kind: "iam",
      text: "IAM token or password",
      command: "fbx aws db token -copy dev events",
    })
    expect(signIn(docs, "dev").text).toBe("Password only (docdb has no IAM tokens)")
    expect(urlCommand("dev", "events", true)).toBe("fbx aws db url -docker dev events")
  })
})

test("a token warns where IAM sign-in is off", () => {
  expect(tokenWarning({ iam_token: true, iam_auth: false })).toContain("IAM sign-in is off")
  expect(tokenWarning({ iam_token: true, iam_auth: true })).toBe(undefined)
  expect(tokenWarning({ iam_token: false, iam_auth: false })).toBe(undefined)
})
