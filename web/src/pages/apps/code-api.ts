// What the Apps screens ask about image logins and code (part 12):
// apps-api sections 1 and 7, internal/apps/code.

import { request } from "@/lib/api"
import { unlockHeaders } from "@/lib/terminals"
import { ask, confirmed, type App, type Environment, type FirstAnswer, type SourceRef } from "@/pages/apps/api"

// Login is a registry's login as the daemon tells of it: never its token.
export type Login = {
  id: number
  registry: string
  username: string
  expires?: string // its last day, 2027-03-01
  added: string
  state: "ok" | "soon" | "ended"
}

export type NewLogin = { registry: string; username: string; token: string; expires?: string; replace?: boolean }

// Repo is one to pick from; a fork can't be.
export type Repo = { repo: string; branch: string; private?: boolean; fork?: boolean }

// GitHubApp is ferrybox's own App (internal/apps/github): never its key.
export type GitHubApp = {
  made: boolean
  name?: string
  owner?: string
  url?: string
  install_url?: string
  installations: { id: number; account: string; all?: boolean }[]
  problem?: string
}

// Seen is what the last look found at an environment's source: the commit
// that runs, and the newest one when it is another.
export type Seen = { updates: "tell" | "deploy"; live?: string; new?: string; problem?: string; at?: string }

const envPath = (app: string, env: string) => `/v1/apps/${encodeURIComponent(app)}/environments/${encodeURIComponent(env)}`

export const codeKeys = {
  logins: "/v1/apps/registry-logins",
  ghRepos: "/v1/apps/code/gh/repos",
  github: "/v1/apps/github",
  appRepos: "/v1/apps/github/repos",
  seen: (app: string, env: string) => `${envPath(app, env)}/source`,
}

// The calls with unlockHeaders answer 423 to a page that did not type the
// dashboard password.
export const codeApi = {
  addLogin: (l: NewLogin) => request<Login>("POST", codeKeys.logins, l, { headers: unlockHeaders() }),
  removeLogin: (id: number) => ask<FirstAnswer>("DELETE", `${codeKeys.logins}/${id}`),
  removeLoginYes: (id: number, token: string) => request<void>("DELETE", confirmed(`${codeKeys.logins}/${id}`, token)),
  // The daemon reads it first: a source it can't read is not kept.
  setSource: (app: string, s: SourceRef) => request<App>("PUT", `/v1/apps/${encodeURIComponent(app)}/source`, s, { headers: unlockHeaders() }),
  updates: (app: string, env: string) => ask<FirstAnswer>("PATCH", envPath(app, env), { updates: "deploy" }, unlockHeaders()),
  updatesDeploy: (app: string, env: string, token: string) => request<Environment>("PATCH", confirmed(envPath(app, env), token), { updates: "deploy" }, { headers: unlockHeaders() }),
  updatesTell: (app: string, env: string) => request<Environment>("PATCH", envPath(app, env), { updates: "tell" }),
  githubBegin: (org?: string) => request<{ action: string; manifest: string; state: string; key: string }>("POST", `${codeKeys.github}/manifest`, { org }, { headers: unlockHeaders() }),
  githubBack: (r: Return) => request<GitHubApp>("POST", `${codeKeys.github}/callback`, r, { headers: unlockHeaders() }),
  githubForget: () => ask<FirstAnswer>("DELETE", codeKeys.github),
  githubForgetYes: (token: string) => request<void>("DELETE", confirmed(codeKeys.github, token)),
}

export const shortCommit = (c: string) => c.slice(0, 7)

// ---- The way to GitHub and back, in one tab

// Return is what GitHub sent the tab back with, and the tab's own word.
export type Return = { code: string; state: string; key: string }

const begunKey = "ferrybox.github.begun"

export function keepBegun(state: string, key: string, store: Pick<Storage, "setItem"> = sessionStorage) {
  store.setItem(begunKey, JSON.stringify({ state, key }))
}

// readReturn is the way back in the address, with the word this tab kept
// for that state; key is "" in any other tab, and ferrybox refuses it.
export function readReturn(search: string, kept: string | null): Return | undefined {
  const q = new URLSearchParams(search)
  const code = q.get("code")
  const state = q.get("state")
  if (!code || !state) return undefined
  let begun: { state?: unknown; key?: unknown } | null = null
  try {
    begun = JSON.parse(kept ?? "null")
  } catch {
    // not ours
  }
  return { code, state, key: begun?.state === state && typeof begun.key === "string" ? begun.key : "" }
}

// takeReturn reads it once: the code leaves the address and the history, the
// word leaves the tab.
export function takeReturn(): Return | undefined {
  const r = readReturn(window.location.search, sessionStorage.getItem(begunKey))
  if (/[?&](code|state|installation_id|setup_action)=/.test(window.location.search)) window.history.replaceState(null, "", window.location.pathname)
  if (r) sessionStorage.removeItem(begunKey)
  return r
}

// tokenHelp says how to make the token for a registry, and which rights it
// needs: no more than reading.
export function tokenHelp(registry: string): string {
  switch (registry.trim().toLowerCase()) {
    case "ghcr.io":
      return "On GitHub: Settings, Developer settings, Personal access tokens, Tokens (classic). Tick only read:packages."
    case "docker.io":
      return "On Docker Hub: Account settings, Personal access tokens. Pick Read-only."
    default:
      return "A token that may only read images. A registry without tokens takes its password."
  }
}
