import { expect, test } from "bun:test"

import { connectionFor, draftIs, draftNow, draftOf, emptySetup, formOfDraft, hasProblems, setupProblems, type SetupForm } from "../src/lib/drafts"
import { newSource } from "../src/lib/pulls"

const shop = (more: Partial<SetupForm> = {}): SetupForm => ({
  ...emptySetup(),
  host: "web-prod",
  target: "shop-web",
  app: "shop",
  sources: [
    { kind: "folder", name: "uploads", what: "/app/uploads" },
    { kind: "postgres", name: "main", what: "shop" },
    { kind: "redis", name: "cache", what: "" },
  ],
  login: { container: "", host: "db", port: "5432", user: "shop", passwordEnv: "DB_PASSWORD" },
  ...more,
})

test("a draft holds what the daemon takes, and nothing else", () => {
  const login = { host: "db", port: 5432, user: "shop", passwordEnv: "DB_PASSWORD" }
  expect(draftOf(shop(), [])).toEqual({
    connection: { name: "web-prod", host: "web-prod" },
    app: "shop",
    runtime: "docker",
    target: "shop-web",
    job: "data",
    sources: [
      { kind: "folder", name: "uploads", path: "/app/uploads" },
      { kind: "postgres", name: "main", database: "shop", ...login },
      { kind: "redis", name: "cache", ...login },
    ],
    maxBytes: 0,
    schedule: { kind: "daily", at: "03:00", alertAfter: 0 },
    keepDays: 30,
    keepLast: 7,
  })
  expect(draftOf(shop({ every: "hours" }), []).schedule).toEqual({ kind: "hours", hours: 6, alertAfter: 0 })
  expect(draftOf(shop({ runtime: "host" }), []).target).toBe("")
})

test("what was sent fills the form again", () => {
  for (const f of [shop(), shop({ every: "weekly", weekday: "wed" }), shop({ host: "", runtime: "host", target: "" })]) expect(formOfDraft(draftOf(f, []))).toEqual(f)
})

test("a connection is used again, and a new one gets a free name", () => {
  const list = [{ name: "web", host: "web-prod" }, { name: "db-1", host: "other" }]
  expect(connectionFor("web-prod", list)).toEqual({ name: "web", host: "web-prod" })
  expect(connectionFor("DB.1", list)).toEqual({ name: "db-1-2", host: "DB.1" })
  expect(connectionFor("", list)).toEqual({ name: "this-mac", host: "" })
})

test("a form with a password or a missing part is not sent", () => {
  expect(hasProblems(setupProblems(shop()))).toBe(false)
  for (const bad of [{ host: undefined }, { target: "" }, { app: "" }, { app: "Shop" }, { job: "" }, { keepDays: "0" }, { at: "" }, { login: { ...shop().login, host: "shop:s3cret@db" } }, { login: { ...shop().login, passwordEnv: "s3cret!" } }, { sources: [{ kind: "folder" as const, name: "x", what: "uploads" }] }])
    expect(hasProblems(setupProblems(shop(bad)))).toBe(true)
})

test("a draft past its time has ended, though nothing says so", () => {
  const at = Date.parse("2026-12-23T10:15:00Z")
  const d = { state: "waiting", expires: "2026-12-23T10:15:00Z" }
  expect(draftIs(d, at - 1)).toBe("waiting")
  expect(draftIs(d, at)).toBe("ended")
  expect(draftIs({ ...d, state: "approved" }, at)).toBe("approved")
})

test("a container typed before Docker was picked is not sent", () => {
  const f = { ...emptySetup(), host: "web", app: "shop", target: "shop-web", sources: [newSource("postgres", [])], login: { container: "db", host: "", port: "", user: "", passwordEnv: "" } }
  expect("container" in draftOf({ ...f, runtime: "docker" }, []).sources[0]).toBe(false)
  expect(draftOf({ ...f, runtime: "host" }, []).sources[0].container).toBe("db")
})

test("a draft that is gone may have been approved", () => {
  const now = Date.parse("2026-12-24T10:00:00Z")
  const d = (state: string, expires = "2026-12-24T10:10:00Z") => ({ state, expires })
  expect(draftNow(undefined, true, now)).toBe("gone")
  expect(draftNow(d("waiting"), true, now)).toBe("gone")
  expect(draftNow(d("waiting"), false, now)).toBe("waiting")
  expect(draftNow(d("waiting", "2026-12-24T09:59:00Z"), false, now)).toBe("ended")
  expect(draftNow(d("refused"), true, now)).toBe("refused")
})
