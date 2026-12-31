// What the Apps screens ask about image logins and code (part 12):
// apps-api sections 1 and 7, internal/apps/code.

import { request } from "@/lib/api"
import { unlockHeaders } from "@/lib/terminals"
import { ask, confirmed, type App, type FirstAnswer, type SourceRef } from "@/pages/apps/api"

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

export const codeKeys = { logins: "/v1/apps/registry-logins", ghRepos: "/v1/apps/code/gh/repos" }

// The calls with unlockHeaders answer 423 to a page that did not type the
// dashboard password.
export const codeApi = {
  addLogin: (l: NewLogin) => request<Login>("POST", codeKeys.logins, l, { headers: unlockHeaders() }),
  removeLogin: (id: number) => ask<FirstAnswer>("DELETE", `${codeKeys.logins}/${id}`),
  removeLoginYes: (id: number, token: string) => request<void>("DELETE", confirmed(`${codeKeys.logins}/${id}`, token)),
  // The daemon reads it first: a source it can't read is not kept.
  setSource: (app: string, s: SourceRef) => request<App>("PUT", `/v1/apps/${encodeURIComponent(app)}/source`, s, { headers: unlockHeaders() }),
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
