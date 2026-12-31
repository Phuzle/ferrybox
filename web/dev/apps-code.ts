// The mock's image logins (part 12), for /apps/code and New app. They stay
// in memory until the mock restarts. A token with "wrong" in it is refused
// by its registry; one is there already and ends soon.

import type { Login, NewLogin } from "../src/pages/apps/code-api"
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

const stateFor = (expires?: string): Login["state"] => (!expires ? "ok" : Date.parse(expires) < Date.now() ? "ended" : Date.parse(expires) < Date.now() + 14 * day ? "soon" : "ok")

export const codeRoutes: AppsRoute[] = [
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
