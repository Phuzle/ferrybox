// Deleting an SSO session and the history of ~/.aws/config
// (internal/cloud/aws sso_delete.go, history.go, history_api.go): the
// routes, the types they answer, the history page's path and the pure
// rules the dialogs follow. No React here, so bun test drives it.

import { request, type AWSOwner } from "@/lib/api"
import { withSearch } from "@/lib/paths"

const enc = encodeURIComponent

// A reason a delete cannot go ahead (blocked), or something else it does
// (effects). action names what unblocks it ("cancel_sign_in").
export type AWSNotice = { code: string; message: string; items?: string[]; action?: string }

// An SSM tunnel as the AWS side sees it (aws.Tunnel).
export type AWSTunnelRef = { id: number; title: string; profile: string; state: string; enabled: boolean }

// GET /v1/aws/sso/{name}/delete (aws.DeletePreview).
export type SSODeletePreview = {
  session: string
  owner: AWSOwner
  blocked: AWSNotice[]
  effects: AWSNotice[]
  profiles: string[]
  forwards: AWSTunnelRef[]
  signed_in: boolean
  confirm_name: boolean
  confirm: string
}

// DELETE /v1/aws/sso/{name} (aws.DeleteResult).
export type SSODeleteResult = {
  deleted: boolean
  session: string
  backup?: string
  history?: string
  stopped_forwards: number[]
  removed_profiles: string[]
  signed_out: boolean
  warnings?: string[]
}

// One setting a change adds (no from), removes (no to) or changes.
export type AWSFieldChange = { key: string; from?: string; to?: string }

// One section a change adds, removes or changes (aws.SectionChange).
export type AWSSectionChange = {
  kind: string // "sso-session", "profile", or another section's kind
  name: string
  change: "added" | "removed" | "changed"
  owner?: AWSOwner
  fields?: AWSFieldChange[]
}

// A tunnel a change switched off (aws.HistoryTunnel).
export type AWSHistoryTunnel = { id: number; title: string; profile: string; was_on: boolean }

// One change ferrybox made to ~/.aws/config (aws.HistoryEntry).
export type AWSHistoryEntry = {
  id: string
  time: string
  file: string
  file_kind: string
  action: string
  summary: string
  backup?: string
  before: string
  after: string
  tunnels?: AWSHistoryTunnel[]
  removed_profiles?: string[]
  signed_out?: string[]
  revert_of?: string
  // The profile whose keys a keys.move or keys.restore moved.
  keys_profile?: string
  changes?: AWSSectionChange[]
}

export type AWSHistoryList = { file: string; entries: AWSHistoryEntry[] }

// A tunnel a revert may switch back on (aws.RevertTunnel).
export type AWSRevertTunnel = AWSHistoryTunnel & { restore: boolean; reason?: string }

// A later change a revert loses too: a later entry, or an outside edit.
export type AWSConflict = { kind: "entry" | "outside"; entry?: AWSHistoryEntry; message: string }

// GET /v1/aws/config/history/{id}/revert (aws.RevertPreview).
export type AWSRevertPreview = {
  entry: AWSHistoryEntry
  unavailable?: string
  changes: AWSSectionChange[]
  diff: string
  tunnels: AWSRevertTunnel[]
  cannot_undo: string[]
  // Other things to know first (a moved key pair's Keychain copy stays).
  notes?: string[]
  conflicts: AWSConflict[]
  confirm: string
}

export type AWSRevertResult = {
  reverted: boolean
  summary: string
  backup?: string
  history?: string
  restored_forwards: number[]
  warnings?: string[]
}

export const historyKeys = {
  list: "/v1/aws/config/history",
  deletePreview: (session: string) => `/v1/aws/sso/${enc(session)}/delete`,
  revertPreview: (id: string) => `/v1/aws/config/history/${enc(id)}/revert`,
}

export const historyApi = {
  deletePreview: (session: string) => request<SSODeletePreview>("GET", historyKeys.deletePreview(session)),
  // deleteSession answers 409 with {preview} when the token is stale or
  // something blocks it.
  deleteSession: (session: string, confirm: string) =>
    request<SSODeleteResult>("DELETE", `/v1/aws/sso/${enc(session)}`, { confirm }),
  list: () => request<AWSHistoryList>("GET", historyKeys.list),
  revertPreview: (id: string) => request<AWSRevertPreview>("GET", historyKeys.revertPreview(id)),
  revert: (id: string, body: { confirm: string; restore_forwards: boolean; acknowledge: boolean }) =>
    request<AWSRevertResult>("POST", historyKeys.revertPreview(id), body),
}

// ---- paths

export const historyPath = "/aws/history"

// revertPath is the history page with entry id's revert dialog open (the
// delete toast's Undo).
export function revertPath(id: string) {
  return withSearch(historyPath, { revert: id })
}

// ---- rules

// deleteNeedsName: typing the session's name is asked for when the delete
// stops running tunnels or signs out; otherwise a plain confirm.
export function deleteNeedsName(p: Pick<SSODeletePreview, "signed_in" | "forwards">): boolean {
  return p.signed_in || p.forwards.some((f) => f.enabled)
}

// canDelete: nothing blocks it, and the name is typed when it must be.
export function canDelete(p: SSODeletePreview, typed: string): boolean {
  if (p.blocked.length > 0) return false
  return !deleteNeedsName(p) || typed.trim() === p.session
}

// canRevert: the backup is there, and later changes it loses too are
// acknowledged.
export function canRevert(p: Pick<AWSRevertPreview, "unavailable" | "conflicts">, acknowledged: boolean): boolean {
  if (p.unavailable) return false
  return p.conflicts.length === 0 || acknowledged
}

// previewOf409 is the fresh preview a 409 carries ({error, preview}).
export function previewOf409<T>(body: unknown): T | undefined {
  const p = (body as { preview?: T } | undefined)?.preview
  return p && typeof p === "object" ? p : undefined
}

// sectionLabel names a section for people: "SSO session corp", "profile
// dev", "[services local]".
export function sectionLabel(c: Pick<AWSSectionChange, "kind" | "name">): string {
  if (c.kind === "sso-session") return `SSO session ${c.name}`
  if (c.kind === "profile") return `profile ${c.name}`
  return c.name === c.kind || c.name.includes(" ") ? `[${c.name}]` : `[${c.kind} ${c.name}]`
}

// A revert's changes as the dialog lists them: what comes back (added
// again), what goes, what changes.
export type ChangeGroups = { restored: AWSSectionChange[]; removed: AWSSectionChange[]; changed: AWSSectionChange[] }

export function groupChanges(changes: AWSSectionChange[]): ChangeGroups {
  return {
    restored: changes.filter((c) => c.change === "added"),
    removed: changes.filter((c) => c.change === "removed"),
    changed: changes.filter((c) => c.change === "changed"),
  }
}

// fieldText says what happens to one setting: "region: us-east-1 → eu-west-1".
export function fieldText(f: AWSFieldChange): string {
  if (f.from === undefined || f.from === "") return `${f.key}: set to ${f.to ?? ""}`
  if (f.to === undefined || f.to === "") return `${f.key}: removed (was ${f.from})`
  return `${f.key}: ${f.from} → ${f.to}`
}

// actionLabels name the history's actions.
const actionLabels: Record<string, string> = {
  "sso.add": "Added SSO session",
  "sso.edit": "Edited SSO session",
  "sso.delete": "Deleted SSO session",
  "profiles.add": "Added profiles",
  "keys.move": "Moved keys to the Keychain",
  "keys.restore": "Put keys back in the file",
  revert: "Revert",
  edit: "Edit",
}

export function actionLabel(action: string): string {
  return actionLabels[action] ?? action
}
