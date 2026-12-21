// Static AWS access keys in the Keychain (internal/cloud/aws statickeys.go,
// T-44): moving a profile's key pair from ~/.aws/credentials into
// ferrybox's secret store (its section then runs `ferrybox aws
// credentials` as its credential_process) and back. The routes, the types
// they answer and the pure rules the dialog follows. No React here, so
// bun test drives it. No answer ever carries a secret: access key ids come
// masked (AKIA…WXYZ).

import { request } from "@/lib/api"
import type { AWSProfileConfig } from "@/lib/aws"
import type { AWSSectionChange } from "@/lib/aws-history"

const enc = encodeURIComponent

export type KeysAction = "move" | "restore"

// Where a profile's static keys are (aws.Profile.Keys): in a file in
// plaintext, or in ferrybox's secret store.
export type KeysState = "plaintext" | "ferrybox"

// GET /v1/aws/profiles/{name}/keys/{move,restore} (aws.KeysPreview).
export type KeysPreview = {
  action: KeysAction
  profile: string
  file: string
  access_key_id?: string
  session_token?: boolean
  credential_process?: string
  backup_dir: string
  store: string // "keychain" or "file"
  store_encrypted: boolean
  reuse?: boolean
  diff: string
  changes: AWSSectionChange[]
  warnings: string[]
  blocked?: string
  confirm?: string
}

// POST /v1/aws/profiles/{name}/keys/{move,restore} (aws.KeysResult).
export type KeysResult = {
  done: boolean
  action: KeysAction
  profile: string
  file: string
  summary: string
  credential_process?: string
  backup?: string
  history?: string
  warnings?: string[]
}

export const keysKeys = {
  preview: (profile: string, action: KeysAction) => `/v1/aws/profiles/${enc(profile)}/keys/${action}`,
}

export const keysApi = {
  preview: (profile: string, action: KeysAction) => request<KeysPreview>("GET", keysKeys.preview(profile, action)),
  // apply answers 409 with {error, preview} when the token is stale or
  // something blocks it.
  apply: (profile: string, action: KeysAction, confirm: string) =>
    request<KeysResult>("POST", keysKeys.preview(profile, action), { confirm }),
}

// ---- rules

// keysState is where conf's keys are, if it has static keys at all.
export function keysState(conf: Pick<AWSProfileConfig, "keys"> | undefined): KeysState | undefined {
  return conf?.keys === "plaintext" || conf?.keys === "ferrybox" ? conf.keys : undefined
}

// shortPath shows a path under the home folder as ~/…
export function shortPath(path: string | undefined): string {
  if (!path) return ""
  const m = /^\/(?:Users|home)\/[^/]+(\/.*)$/.exec(path)
  return m ? `~${m[1]}` : path
}

// storeLabel names the secret store: the Keychain, or the unencrypted file
// store (FERRYBOX_SECRET_STORE=file, a development setup).
export function storeLabel(store: string | undefined): string {
  return store === "file" ? "ferrybox's secret files" : "the Keychain"
}

// keysLabel says where a profile's keys are, for its page and the list:
// "In the Keychain (via ferrybox)", "Plaintext in ~/.aws/credentials".
export function keysLabel(conf: Pick<AWSProfileConfig, "keys" | "keys_file"> | undefined): string | undefined {
  switch (keysState(conf)) {
    case "ferrybox":
      return "In the Keychain (via ferrybox)"
    case "plaintext":
      return `Plaintext in ${shortPath(conf?.keys_file) || "the AWS files"}`
  }
  return undefined
}

// keysShort is the same in a few words, for the profiles table.
export function keysShort(conf: Pick<AWSProfileConfig, "keys"> | undefined): string | undefined {
  switch (keysState(conf)) {
    case "ferrybox":
      return "keys in Keychain"
    case "plaintext":
      return "plaintext keys"
  }
  return undefined
}

// canApplyKeys: the preview is not blocked and has a token to confirm.
export function canApplyKeys(p: Pick<KeysPreview, "blocked" | "confirm"> | undefined): boolean {
  return !!p && !p.blocked && !!p.confirm
}

// keysToast is the toast after a move or a restore.
export function keysToast(res: KeysResult): { title: string; description?: string } {
  const title =
    res.summary || (res.action === "move" ? `Moved the keys of ${res.profile} to the Keychain` : `Put the keys of ${res.profile} back`)
  return { title, description: res.backup ? `Backup: ${res.backup}` : undefined }
}
