// The AWS SSO and profile pages' pure parts: paths, routes, sign-in state
// and the command box's providers.

import { describe, expect, test } from "bun:test"

import type { AWSSSOSession, AWSStatus } from "@/lib/api"
import {
  profileWords,
  awsKeys,
  lastSignInError,
  profileCommands,
  profilePath,
  profilesOf,
  profilesPath,
  signingIn,
  signInState,
  ssoCommands,
  ssoPath,
} from "@/lib/aws"
import { databasesPath, sessionPath } from "@/lib/aws-databases"
import { linkPage, notificationPage } from "@/lib/links"
import { redirectFor, routeFor } from "@/lib/nav"
import { QueryCache } from "@/lib/query"

const session = (name: string, token: AWSSSOSession["token"]): AWSSSOSession => ({
  name,
  start_url: `https://${name}.awsapps.com/start`,
  region: "eu-west-1",
  owner: "yours",
  token,
  login_running: false,
})

describe("aws paths", () => {
  test("pages, filters and links", () => {
    expect(ssoPath("work")).toBe("/aws/sso/work")
    expect(ssoPath("a b", { signIn: true })).toBe("/aws/sso/a%20b?signin=1")
    expect(profilePath("dev")).toBe("/aws/profiles/dev")
    expect(profilesPath("work")).toBe("/aws/profiles?sso=work")
    expect(profilesPath()).toBe("/aws/profiles")
    expect(databasesPath("dev")).toBe("/aws/databases?profile=dev")
    expect(sessionPath("dev")).toBe("/aws/profiles/dev")
  })

  test("routes: the SSO list and both detail pages", () => {
    expect(routeFor("/aws/sso")?.page.title).toBe("SSO")
    const sso = routeFor("/aws/sso/work")
    expect(sso?.detail?.pattern).toBe("/aws/sso/:name")
    expect(sso?.page.path).toBe("/aws/sso")
    expect(sso?.detail?.title(sso.params)).toBe("work")
    const prof = routeFor("/aws/profiles/prod%2Dro")
    expect(prof?.detail?.pattern).toBe("/aws/profiles/:profile")
    expect(prof?.page.path).toBe("/aws/profiles")
    expect(prof?.params.profile).toBe("prod-ro")
  })

  // The profiles were at /aws/sessions: old notifications, the timeline and
  // bookmarks link there.
  test("the old addresses lead to the profiles", () => {
    expect(redirectFor("/aws/sessions")).toBe("/aws/profiles")
    expect(redirectFor("/aws/sessions/")).toBe("/aws/profiles")
    expect(redirectFor("/aws/sessions", "?sso=work")).toBe("/aws/profiles?sso=work")
    expect(redirectFor("/aws/sessions/dev")).toBe("/aws/profiles/dev")
    expect(redirectFor("/aws/sessions/a%2Fb%20c", "?x=1")).toBe("/aws/profiles/a%2Fb%20c?x=1")
    expect(redirectFor("/aws/sessions/dev/more")).toBeUndefined()
    expect(redirectFor("/aws/profiles")).toBeUndefined()
    for (const link of ["/aws/sessions", "/aws/sessions/dev"]) {
      expect(linkPage(link)).toBe(link)
      expect(notificationPage({ kind: "aws.session.expired", link })).toBe(link)
      expect(routeFor(redirectFor(link)!)?.page.title).toBe("Profiles")
    }
  })
})

describe("signInState", () => {
  const now = Date.parse("2026-12-20T12:00:00Z")
  const warn = 15 * 60_000
  test("from the token and the clock", () => {
    expect(signInState(session("a", { session: "a", signed_in: false }), now, warn)).toBe("signed-out")
    expect(signInState(session("a", { session: "a", signed_in: true, expires_at: "2026-12-20T18:00:00Z" }), now, warn)).toBe("signed-in")
    expect(signInState(session("a", { session: "a", signed_in: true, expires_at: "2026-12-20T12:10:00Z" }), now, warn)).toBe("expiring")
    expect(signInState(session("a", { session: "a", signed_in: false, expires_at: "2026-12-20T11:00:00Z" }), now, warn)).toBe("expired")
    // It expired since the answer came.
    expect(signInState(session("a", { session: "a", signed_in: true, expires_at: "2026-12-20T11:59:00Z" }), now, warn)).toBe("expired")
  })
})

describe("aws command providers", () => {
  test("SSO sessions, their sign-in actions, and profiles", async () => {
    const status: AWSStatus = {
      profiles: [
        { profile: "dev", kind: "sso", sso_session: "work", healthy: true, account: "111122223333", role: "Dev" },
        { profile: "ci", kind: "keys", healthy: true },
      ],
      settings: {},
      warn_minutes_effective: 15,
    }
    const cache = new QueryCache({
      fetch: async (key) =>
        key === awsKeys.sso
          ? { sessions: [session("work", { session: "work", signed_in: false })] }
          : key === awsKeys.accounts("work")
            ? { accounts: [] }
            : status,
    })
    expect(ssoCommands(cache)).toEqual([])
    await cache.fetch(awsKeys.sso)
    await cache.fetch(awsKeys.status)
    // A session's accounts sit under the list's key; they are not sessions.
    await cache.fetch(awsKeys.accounts("work"))
    const sso = ssoCommands(cache)
    expect(sso.map((i) => [i.group, i.label, i.href])).toEqual([
      ["SSO sessions", "work", "/aws/sso/work"],
      ["Actions", "Sign in to work", "/aws/sso/work?signin=1"],
    ])
    const prof = profileCommands(cache)
    expect(prof.map((i) => [i.label, i.href, i.hint])).toEqual([
      ["dev", "/aws/profiles/dev", "111122223333 · work"],
      ["ci", "/aws/profiles/ci", "keys"],
    ])
    expect(profilesOf(status.profiles, "work").map((p) => p.profile)).toEqual(["dev"])
  })
})

describe("aws sign-ins the daemon runs", () => {
  const out = { session: "work", signed_in: false }
  const login = (l: Partial<NonNullable<AWSSSOSession["login"]>>): AWSSSOSession["login"] => ({
    session: "work",
    running: false,
    started: "2026-12-20T10:00:00Z",
    token: out,
    ...l,
  })

  test("signing in: the login object, else login_running (an older daemon)", () => {
    expect(signingIn({ login_running: true })).toBe(true)
    expect(signingIn({ login_running: false })).toBe(false)
    expect(signingIn({ login_running: false, login: login({ running: true }) })).toBe(true)
    expect(signingIn({ login_running: true, login: login({ running: false }) })).toBe(false)
  })

  test("the last sign-in's error: not while running, not a cancel, not once signed in", () => {
    expect(lastSignInError({ token: out })).toBeUndefined()
    expect(lastSignInError({ token: out, login: login({ error: "aws sso login: exit status 2" }) })).toBe(
      "aws sso login: exit status 2"
    )
    expect(lastSignInError({ token: out, login: login({ running: true, error: "x" }) })).toBeUndefined()
    expect(lastSignInError({ token: out, login: login({ cancelled: true, error: "sign-in cancelled" }) })).toBeUndefined()
    expect(
      lastSignInError({ token: { ...out, signed_in: true }, login: login({ error: "x" }) })
    ).toBeUndefined()
  })

  test("the logins list is under the AWS key mutations invalidate", () => {
    expect(awsKeys.logins.startsWith(awsKeys.all)).toBe(true)
    // ssoCommands reads only the sessions list, not the logins list.
    expect(awsKeys.logins).not.toBe(awsKeys.sso)
  })
})

test("a check that failed is not called a refusal", () => {
  expect(profileWords({ healthy: false, checked_at: "2026-12-24T10:00:00Z", error: "timed out" } as AWSStatus["profiles"][0])).toBe("Check failed")
  expect(profileWords({ healthy: false, needs_sign_in: true } as AWSStatus["profiles"][0])).toBe("Sign in")
  expect(profileWords({ healthy: false } as AWSStatus["profiles"][0])).toBe("Not checked")
})
