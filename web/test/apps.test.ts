import { describe, expect, test } from "bun:test"

import { crumbsFor } from "../src/components/page-breadcrumbs"
import { notificationPage } from "../src/lib/links"
import { routeFor } from "../src/lib/nav"
import { changeInvalidations, invalidationsFor } from "../src/lib/query-events"
import { ApiError } from "../src/lib/api"
import { appPath, confirmed, deploymentPath, errorCode, domainHref, newAppPath, restorePath, type App, type Deployment, type Domain, type Environment } from "../src/pages/apps/api"
import { appTone, appWhy, daysLeft, deploymentWhy, domainTone, domainWord, envState, hostWord, isRunning, nameProblem, newName, seenNote, sortApps, worst } from "../src/pages/apps/words"

const now = new Date(2026, 11, 29, 12, 0).getTime()
const day = 86_400_000
const at = (ms: number) => new Date(now + ms).toISOString()

const dom = (name: string, x: Partial<Domain> = {}, dns: Domain["dns"]["state"] = "ok"): Domain => ({
  name,
  service: "web",
  dns: { state: dns, want: { name, type: "A", values: ["203.0.113.10"], ttl: 300 }, ports: true, checked: at(-60_000) },
  certificate: { domain: name, issuer: "R11", not_before: at(-30 * day), not_after: at(60 * day) },
  ...x,
})
const dep = (state: Deployment["state"], x: Partial<Deployment> = {}): Deployment => ({ id: 1, run: "r", app: "a", environment: "production", host: "app-1", from: 1, to: 2, state, steps: [], why: "deploy", started: at(-day), ...x })
const env = (name: string, x: Partial<Environment> = {}): Environment => ({ id: 1, app: "a", name, hosts: [{ host: "app-1" }], domains: [], current: 1, variables_revision: 1, updates: "tell", created: at(-day), ...x })
const app = (name: string, envs: Environment[]): App => ({ id: 1, name, title: "", source: { kind: "image", image: "example/app" }, services: [], environments: envs, created: at(-day) })

describe("states", () => {
  test("running and ended", () => {
    expect(isRunning("fetching")).toBe(true)
    expect(isRunning("live")).toBe(false)
    expect(isRunning("unknown")).toBe(false)
  })
  test("an environment with no deployment is live with a version, else stopped", () => {
    expect(envState(env("production"))).toBe("live")
    expect(envState(env("production", { current: 0 }))).toBe("stopped")
    expect(envState(env("production", { deployment: dep("went_back") }))).toBe("went_back")
  })
  test("an old look at the host says how old it is", () => {
    expect(seenNote(env("production"), now)).toBeUndefined()
    expect(seenNote(env("production", { seen: at(-60_000) }), now)).toBeUndefined()
    expect(seenNote(env("production", { seen: at(-6 * 60_000) }), now)).toBe("As app-1 said 6 min ago")
  })
  test("why: the error, then the code in words, then why", () => {
    expect(deploymentWhy(dep("went_back", { code: "health", error: "GET / 502" }))).toBe("GET / 502")
    expect(deploymentWhy(dep("went_back", { code: "health" }))).toBe("The new version never became healthy.")
    expect(deploymentWhy(dep("stopped", { code: "made_up", why: "deploy" }))).toBe("deploy")
  })
})

describe("domains", () => {
  test("tone and word", () => {
    expect(domainTone(dom("a.example.com"), now)).toBe("ok")
    expect(domainTone(dom("a.example.com", {}, "missing"), now)).toBe("warn")
    expect(domainWord(dom("a.example.com", {}, "wrong"), now)).toBe("DNS points elsewhere")
    const ending = dom("a.example.com", { certificate: { domain: "a.example.com", issuer: "R11", not_before: at(-80 * day), not_after: at(5 * day) } })
    expect(domainTone(ending, now)).toBe("warn")
    expect(daysLeft(ending.certificate!.not_after, now)).toBe(5)
    // A failed renewal still serves: a warning until the certificate ends.
    expect(domainTone(dom("a.example.com", { certificate: { ...ending.certificate!, renew_error: "acme" } }), now)).toBe("warn")
    const gone = dom("a.example.com", { certificate: { ...ending.certificate!, not_after: at(-day), renew_error: "acme" } })
    expect(domainTone(gone, now)).toBe("bad")
    expect(domainWord(gone, now)).toBe("Certificate ended")
    // HTTP only has no certificate to end.
    expect(domainTone(dom("a.example.com", { http: true, certificate: { ...ending.certificate!, renew_error: "acme" } }), now)).toBe("ok")
  })
  test("href", () => {
    expect(domainHref({ name: "a.example.com" })).toBe("https://a.example.com")
    expect(domainHref({ name: "a.example.com", http: true })).toBe("http://a.example.com")
  })
})

describe("the list", () => {
  const ok = app("blog", [env("production")])
  const back = app("shop", [env("production"), env("staging", { deployment: dep("went_back", { code: "health" }) })])
  const busy = app("notes", [env("production", { deployment: dep("fetching") })])
  const dns = app("crm", [env("production", { domains: [dom("crm.example.com", {}, "missing")] })])
  const broken = app("wiki", [env("production", { deployment: dep("broken", { code: "back_failed" }) })])

  test("worst speaks for the environment in trouble", () => {
    expect(worst(back)?.name).toBe("staging")
    // It went back: the old version runs, so a warning, not trouble.
    expect(appTone(back, now)).toBe("warn")
    expect(appTone(broken, now)).toBe("bad")
    expect(appWhy(back, now)).toBe("The new version never became healthy.")
  })
  test("a missing record says what to add", () => {
    expect(appTone(dns, now)).toBe("warn")
    expect(appWhy(dns, now)).toBe("crm.example.com: add A crm.example.com 203.0.113.10")
  })
  test("trouble first, then busy, then by name", () => {
    expect(sortApps([ok, busy, dns, back, broken], now).map((r) => r.a.name)).toEqual(["wiki", "crm", "shop", "notes", "blog"])
  })
  test("hosts", () => {
    expect(hostWord({ host: "app-1", on: true, apps: 1, unreachable: "no answer" })).toEqual(["Does not answer", "bad"])
    expect(hostWord({ host: "app-1", on: false, apps: 0, blocked: "nginx" })[1]).toBe("warn")
    expect(hostWord({ host: "app-1", on: false, apps: 0 })).toEqual(["Not used", "idle"])
  })
})

describe("names", () => {
  test("a new name that is free", () => {
    const taken = new Set(["shop", "shop-2"])
    expect(newName("shop", (n) => taken.has(n))).toBe("shop-3")
    expect(newName("My App!", () => false)).toBe("my-app")
    expect(newName("123", () => false)).toBe("app")
  })
  test("problems", () => {
    expect(nameProblem("shop", [])).toBeUndefined()
    expect(nameProblem("Shop", [])).toBeDefined()
    expect(nameProblem("new", [])).toBe("That name is taken by a page of ferrybox.")
    expect(nameProblem("shop", [{ name: "shop" }])).toBe("There is an app called shop already.")
  })
})

describe("paths", () => {
  test("production is the default environment", () => {
    expect(appPath("shop")).toBe("/apps/shop")
    expect(appPath("shop", "logs", "production")).toBe("/apps/shop/logs")
    expect(appPath("shop", "logs", "staging")).toBe("/apps/shop/logs?env=staging")
    expect(deploymentPath(12)).toBe("/apps/deployments/12")
    expect(newAppPath("app-1")).toBe("/apps/new?host=app-1")
    expect(restorePath("shop", "production", "db")).toBe("/apps/shop/backups/restore?db=db")
  })
  test("the path at the top", () => {
    const at = (path: string) => crumbsFor(routeFor(path)).map((c) => c.label)
    expect(at("/apps/new")).toEqual(["Apps", "New app"])
    expect(at("/apps/hosts/pi")).toEqual(["Apps", "Hosts", "pi"])
    expect(at("/sync/new")).toEqual(["Sync", "Backups", "New backup"])
  })
  test("an error's code is in code; error is a sentence", () => {
    expect(errorCode(new ApiError(409, "x", { error: "The plan is old.", code: "confirm_stale" }))).toBe("confirm_stale")
    // No more guessing from error: a word there is not a code.
    expect(errorCode(new ApiError(409, "x", { error: "confirm_needed", confirm: "t1" }))).toBeUndefined()
    expect(errorCode(new ApiError(409, "x", { error: "Restore 4 is not ready." }))).toBeUndefined()
    expect(errorCode(new Error("x"))).toBeUndefined()
  })
  test("a token joins a query that is there already", () => {
    expect(confirmed("/v1/apps/shop", "t1")).toBe("/v1/apps/shop?confirm=t1")
    expect(confirmed("/v1/x/restore?snapshot=s1", "t1")).toBe("/v1/x/restore?snapshot=s1&confirm=t1")
    expect(confirmed("/v1/apps/shop?volume=a&volume=b", "t1")).toBe("/v1/apps/shop?volume=a&volume=b&confirm=t1")
  })
})

describe("events", () => {
  test("notifications make the Apps pages ask again", () => {
    expect(invalidationsFor("apps.deploy.live")).toEqual(["/v1/apps", "/v1/alerts"])
  })
  test("changes", () => {
    expect(changeInvalidations({ kind: "apps.deployment.log", id: 7 })).toEqual(["/v1/apps/deployments/7/log"])
    expect(changeInvalidations({ kind: "apps.deployment", id: 7 })).toEqual(["/v1/apps"])
    expect(changeInvalidations({ kind: "apps.hosts" })).toEqual(["/v1/apps/hosts", "/v1/hosts"])
  })
  test("links", () => {
    expect(notificationPage({ kind: "apps.deploy.live", link: "/apps/deployments/7" })).toBe("/apps/deployments/7")
    expect(notificationPage({ kind: "apps.cert.expiring", link: "" })).toBe("/apps/domains")
    expect(notificationPage({ kind: "apps.version.new", link: "/elsewhere/x/y" })).toBe("/apps")
  })
})
