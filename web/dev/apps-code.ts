// The mock's image logins and code (part 12), for /apps/code, New app and an
// app's Settings. A repo, folder or address with "missing" in it is not
// there, and one with "build" has no compose file. The logins stay
// in memory until the mock restarts. A token with "wrong" in it is refused
// by its registry; one is there already and ends soon.

import type { SourceRef } from "../src/pages/apps/api"
import type { GitHubApp, Login, NewLogin, Repo } from "../src/pages/apps/code-api"
import type { AppsRoute } from "./apps"
import { iso } from "./fixtures/types"
import { json, sleep } from "./monitor"

const day = 24 * 3_600_000
const date = (ms: number) => iso(Date.now() + ms).slice(0, 10)
const fail = (status: number, code: string, error: string, more: object = {}) => json(status, { error, code, ...more })

let ids = 1
let logins: Login[] = [{ id: 1, registry: "registry.example.com", username: "deploy", expires: date(9 * day), added: iso(Date.now() - 80 * day), state: "soon" }]

// needsLogin answers for an image ferrybox can't read without a login.
export function needsLogin(image: string): Response | undefined {
  const first = image.split("/")[0]
  const registry = image.includes("/") && /[.:]/.test(first) ? first : "docker.io"
  if (logins.some((l) => l.registry === registry)) return undefined
  return fail(400, "image_login", `The image ${image} needs a login for ${registry}.`, { registry })
}

const repos: Repo[] = [
  { repo: "example/shop", branch: "main", private: true },
  { repo: "example/wiki", branch: "main" },
  { repo: "ana/shop-fork", branch: "main", fork: true },
  { repo: "ana/build-me", branch: "develop", private: true },
  ...Array.from({ length: 24 }, (_, i) => ({ repo: `example/service-${i + 1}`, branch: "main", private: i % 3 === 0 })),
]

export const codeCompose = "services:\n  web:\n    image: ghcr.io/example/shop:1.4\n  worker:\n    image: ghcr.io/example/shop:1.4\n  db:\n    image: postgres:17\n"

// codeProblem is what ferrybox says of code it can't take.
export function codeProblem(s: SourceRef): string | undefined {
  const at = s.repo ?? s.folder ?? s.url ?? ""
  if (s.via === "git" && !/^(https:\/\/[^@?#\s-][^@?#\s]*\/|ssh:\/\/|[\w.-]+@[\w.-]+:)[^\s]+$/.test(at)) return "Write the address as https://host/owner/repo, ssh://git@host/repo or git@host:owner/repo."
  if (s.via === "folder" && !at.startsWith("/")) return "Give the folder's whole path, from /."
  if (repos.find((r) => r.repo === at)?.fork) return "It is a fork. ferrybox deploys no forks: pick the repo it came from, or your own copy of it that is no fork."
  if (at.includes("missing")) return "There is no such repo, or it is private."
  if (at.includes("build")) return "It has no compose.yaml at its top. ferrybox runs ready images for now; building an app from its code comes later."
  return undefined
}

const stateFor = (expires?: string): Login["state"] => (!expires ? "ok" : Date.parse(expires) < Date.now() ? "ended" : Date.parse(expires) < Date.now() + 14 * day ? "soon" : "ok")

let github: GitHubApp = { made: false, installations: [] }
let begun: { state: string; key: string } | undefined

export const codeRoutes: AppsRoute[] = [
  { method: "GET", pattern: "/v1/apps/github", handle: () => json(200, github) },
  { method: "GET", pattern: "/v1/apps/github/repos", handle: () => (github.made ? json(200, { repos: repos.slice(0, 4) }) : fail(409, "no_app", "ferrybox has no GitHub App: make it under Code and images.")) },
  { method: "POST", pattern: "/v1/apps/github/manifest", handle: (c) => {
    if (!c.unlocked()) return fail(423, "locked", "To make the GitHub App, type your dashboard password: ferrybox keeps its key.")
    begun = { state: crypto.randomUUID(), key: crypto.randomUUID() }
    // The mock is GitHub too: it says yes and sends the tab back.
    return json(200, { action: `/v1/apps/github/mock?state=${begun.state}`, manifest: "{}", ...begun })
  } },
  { method: "POST", pattern: "/v1/apps/github/mock", handle: (c) => new Response(null, { status: 303, headers: { Location: `/apps/code?code=made-up&state=${c.url.searchParams.get("state")}` } }) },
  { method: "POST", pattern: "/v1/apps/github/callback", handle: async (c) => {
    if (!c.unlocked()) return fail(423, "locked", "To make the GitHub App, type your dashboard password: ferrybox keeps its key.")
    const b = await c.body<{ code: string; state: string; key: string }>()
    const was = begun
    begun = undefined
    if (!was || was.state !== b.state || was.key !== b.key) return fail(400, "state", "This way back from GitHub is not from this page, or it is used or more than an hour old. Nothing was saved: begin again, and delete the App on GitHub if one was made.")
    await sleep(700)
    github = { made: true, name: "ferrybox-3f9a1c", owner: "example", url: "https://github.com/settings/apps/ferrybox-3f9a1c", install_url: "https://github.com/apps/ferrybox-3f9a1c/installations/new", installations: [{ id: 1, account: "example" }] }
    return json(200, github)
  } },
  { method: "DELETE", pattern: "/v1/apps/github", handle: (c) => {
    if (!github.made) return fail(404, "not_found", "ferrybox has no GitHub App: make it under Code and images.")
    const no = c.confirm("github", (confirm, expires) => fail(409, "confirm_needed", `Remove the GitHub App ${github.name} from ferrybox? Its key is deleted here. The App itself stays on GitHub until you delete it there: ${github.url}`, { confirm, expires }))
    if (no) return no
    github = { made: false, installations: [] }
    return new Response(null, { status: 204 })
  } },
  { method: "GET", pattern: "/v1/apps/code/gh/repos", handle: () => json(200, { repos }) },
  { method: "GET", pattern: "/v1/apps/registry-logins", handle: () => json(200, { logins }) },
  { method: "POST", pattern: "/v1/apps/registry-logins", handle: async (c) => {
    if (!c.unlocked()) return fail(423, "locked", "To save a token, type your dashboard password.")
    const n = await c.body<NewLogin>()
    const registry = n.registry.trim().toLowerCase().replace(/^https:\/\//, "").replace(/\/$/, "")
    if (!/^[a-z0-9][a-z0-9.-]*(:\d+)?$/.test(registry) || !/[.:]/.test(registry)) return fail(400, "bad_request", `"${n.registry}" is not a registry: type its name, such as ghcr.io.`)
    if (logins.some((l) => l.registry === registry) && !n.replace) return fail(409, "exists", `There is a login for ${registry} already. Docker keeps one for each registry: a new one takes its place.`)
    await sleep(700)
    if (n.token.includes("wrong")) return fail(400, "login_refused", `${registry} does not take this user name and token. Nothing was saved.`)
    const l: Login = { id: ++ids, registry, username: n.username, expires: n.expires, added: iso(Date.now()), state: stateFor(n.expires) }
    logins = [...logins.filter((x) => x.registry !== registry), l]
    return json(201, l)
  } },
  { method: "DELETE", pattern: "/v1/apps/registry-logins/{id}", handle: (c) => {
    const l = logins.find((x) => String(x.id) === c.p.id)
    if (!l) return fail(404, "not_found", "There is no such login.")
    const no = c.confirm(`login:${l.id}`, (confirm, expires) => fail(409, "confirm_needed", `Remove the login for ${l.registry}? Its private images can't be deployed until you save another. What runs goes on running.`, { confirm, expires }))
    if (no) return no
    logins = logins.filter((x) => x !== l)
    return new Response(null, { status: 204 })
  } },
]
