// The mock's drafts of a backup (T-98's contract). Approving is not a route
// of the browser: POST /__mock/draft?answer=approved does what the terminal
// would. drafts: null on MockSync is a daemon without these routes.

import { connectionFor, type Draft, type DraftState } from "../src/lib/drafts"
import type { MockSync } from "./fixtures/sync-data"
import { schedule } from "./fixtures/sync-data"
import { hour, iso, min } from "./fixtures/types"
import { pullCLI, startRun } from "./pulls"
import { fail, json, need, type SyncCtx, type SyncRoute } from "./sync-route"

const draftsOf = (s: MockSync): DraftState[] => {
  if (s.drafts === null) throw json(404, { error: "404 page not found" })
  const now = Date.now()
  const list = (s.drafts ??= [])
  for (const d of list) if (d.state === "waiting" && Date.parse(d.expires) <= now) settle(d, "ended")
  return (s.drafts = list.filter((d) => d.state === "waiting" || Date.parse(d.expires) + 15 * min > now))
}
function settle(d: DraftState, state: string, error?: string) {
  Object.assign(d, { state, ...(error && { error }) })
  delete d.code
  delete d.command
}
const letters = "ABCDEFGHJKMNPQRSTVWXYZ23456789"
const word = () => Array.from(crypto.getRandomValues(new Uint8Array(4)), (b) => letters[b % letters.length]).join("")

export function answerDraft(s: MockSync, answer: string, changed: (kind: string) => void): DraftState | undefined {
  const d = draftsOf(s).find((x) => x.state === "waiting")
  if (!d) return undefined
  const { draft } = d
  settle(d, answer, answer === "failed" ? "the connection web-prod has another host now" : undefined)
  if (answer === "approved") {
    const created = iso(Date.now())
    const old = s.pull.apps.find((a) => a.tenant === draft.app)
    pullCLI(s, {
      connections: s.pull.connections.some((c) => c.name === draft.connection.name) ? [] : [{ ...draft.connection, created }],
      apps: old ? [] : [{ tenant: draft.app, connection: draft.connection.name, runtime: draft.runtime, target: draft.target, created, jobs: [] }],
      job: { tenant: draft.app, job: draft.job, sources: draft.sources, maxBytes: draft.maxBytes || 50 * 1024 ** 3, created },
    })
    s.pull.schedules.push(schedule(draft.app, draft.job, { ...draft.schedule, next: iso(Date.now() + 6 * hour) }))
    startRun(s, draft.app, draft.job, changed)
    for (const k of ["sync.tenants", "sync.schedules"]) changed(k)
  }
  changed("sync.drafts")
  return d
}

function refuse(c: SyncCtx, d: Draft): Response | undefined {
  const { pull } = c.sync
  const app = pull.apps.find((a) => a.tenant === d.app)
  if (!/^[a-z0-9][a-z0-9-]{0,62}$/.test(d.app)) return fail(400, "bad_request", "app: want 1 to 63 of a-z, 0-9 and -")
  if (d.schedule.kind === "none") return fail(400, "bad_request", "schedule: say when")
  if (app?.jobs.some((j) => j.job === d.job)) return fail(409, "conflict", `there is a job ${d.app}/${d.job} already: change it with the command line`)
  if (app && (app.runtime !== d.runtime || (app.target ?? "") !== d.target)) return fail(409, "conflict", `the app ${d.app} is reached in another way`)
  if (connectionFor(d.connection.host, pull.connections).name !== d.connection.name) return fail(409, "conflict", `the connection ${d.connection.name} has another host`)
  if (draftsOf(c.sync).filter((x) => x.state === "waiting").length >= 3) return fail(429, "too_many", "3 drafts wait already")
}

export const draftRoutes: SyncRoute[] = [
  { method: "GET", pattern: "/v1/sync/drafts", handle: (c) => json(200, { drafts: draftsOf(c.sync) }) },
  {
    method: "POST",
    pattern: "/v1/sync/drafts",
    handle: async (c) => {
      draftsOf(c.sync)
      const draft = await c.body<Draft>()
      const no = refuse(c, draft)
      if (no) return no
      const now = Date.now()
      const code = `${word()}-${word()}`
      const d: DraftState = { id: crypto.randomUUID().replaceAll("-", ""), state: "waiting", created: iso(now), expires: iso(now + 15 * min), code, command: `ferrybox approve ${code}`, draft }
      c.sync.drafts!.unshift(d)
      c.changed("sync.drafts")
      return json(201, d)
    },
  },
  { method: "GET", pattern: "/v1/sync/drafts/{id}", handle: (c) => json(200, need(draftsOf(c.sync).find((d) => d.id === c.p.id), "not_found", "no such draft")) },
  {
    method: "DELETE",
    pattern: "/v1/sync/drafts/{id}",
    handle: (c) => {
      const d = need(draftsOf(c.sync).find((x) => x.id === c.p.id), "not_found", "no such draft")
      c.sync.drafts = c.sync.drafts!.filter((x) => x !== d)
      c.changed("sync.drafts")
      return json(200, {})
    },
  },
]
