// The Keys screen's routes: /v1/keys (internal/keys/keysapi, T-46) and the
// held ssh questions, /v1/prompts (internal/sshm askpass_api.go). Types
// mirror the Go structs.

import { ApiError, confirmFirst, request, type Confirm } from "@/lib/api"

export type KeyType = "ed25519" | "rsa" | "ecdsa" | "ed25519-sk" | "ecdsa-sk"

// Where the private key is: the secret store (see SecretStore), a 0600
// file, a security key, or nowhere (a public key only).
export type KeyLocation = "store" | "file" | "security-key" | "public-only"

export type KeyDetail = {
  id: string
  name: string
  type: KeyType
  bits: number
  fingerprint: string
  comment: string
  public_key: string
  created: string
  location: KeyLocation
  path?: string
  encrypted: boolean
  hosts: string[] | null
  // hidden: left out of lists (display only: it still signs and stays on
  // its hosts). POST /v1/keys/hide and /unhide.
  hidden?: boolean
}

// A key file in ~/.ssh that ferrybox has not imported (keys.FoundKey: the
// Go struct has no json tags, so the names are Go's).
export type FoundKey = {
  ID: string
  Type: KeyType
  Bits: number
  Fingerprint: string
  Comment: string
  Path: string
  PubPath: string
  HasPrivate: boolean
  Encrypted: boolean
  imported?: string
  hidden?: boolean
}

// A hide (keys.HiddenKey): by fingerprint, so any key can be hidden, also
// one ferrybox does not hold (a file in ~/.ssh, an org-managed agent key).
export type HiddenKey = { fingerprint: string; label: string; hidden_at: string }

// The daemon's secret store (store.Store.Backend()): the macOS Keychain,
// or 0600 files in the workspace (FERRYBOX_SECRET_STORE=file, and off
// macOS), or memory (tests).
export type SecretStore = "keychain" | "file" | "memory"

export type KeyList = { keys: KeyDetail[]; ssh_dir: FoundKey[] | null; secret_store: SecretStore }

export type NewKeyRequest = {
  name: string
  type: KeyType
  bits?: number
  comment?: string
  passphrase?: string
  file?: boolean
}

export type ImportKeyRequest = {
  data: string
  pub?: string
  filename?: string
  name?: string
  comment?: string
  passphrase?: string
}

export type JobState = "running" | "waiting-for-you" | "done" | "failed"

export type KeyJob = {
  id: string
  action: "install" | "uninstall"
  key: string
  key_id: string
  host: string
  state: JobState
  result?: "added" | "present" | "removed" | "absent"
  error?: string
  started: string
  finished?: string
  // last_key: an uninstall was refused, as no key would be left on the host.
  last_key?: boolean
  host_key_changed?: { Host: string; Known: string[] | null; Now: string; Name: string }
}

export type PromptKind = "password" | "passphrase" | "host_key" | "confirm" | "other"

// A held ssh question. The dashboard sees only those asked in the last 2
// minutes (expires is capped to that) and answers only password ones.
export type Prompt = {
  id: string
  host: string
  job: string
  kind: PromptKind
  text: string
  state: string
  created: string
  expires: string
  note?: string
}

export type RemoveConfirm = { error: string; confirm: string; expires: string }

// Taking a key off a host can cut a login, so the daemon wants it confirmed
// (409 with a token for that key, host and force), as it does forgetting a
// host.
export type HostConfirm = Confirm & { key: KeyDetail; host: string }

const ref = (k: string) => encodeURIComponent(k)

async function askHost(path: string, body: unknown): Promise<HostConfirm> {
  const r = await confirmFirst<unknown>("POST", path, body)
  if ("confirm" in r) return r.confirm as HostConfirm
  throw new Error("the daemon did not ask to confirm")
}

export const keysApi = {
  list: () => request<KeyList>("GET", "/v1/keys"),
  create: (r: NewKeyRequest) => request<KeyDetail>("POST", "/v1/keys", r),
  import: (r: ImportKeyRequest) => request<KeyDetail>("POST", "/v1/keys/import", r),
  pub: (id: string) => request<{ public_key: string }>("GET", `/v1/keys/${ref(id)}/pub`),
  install: (id: string, host: string) => request<KeyJob>("POST", `/v1/keys/${ref(id)}/install`, { host }),
  // askUninstall, then uninstall with its token, takes the key's line out of
  // the host's authorized_keys. force removes it even when it is the last.
  askUninstall: (id: string, host: string, force = false) => askHost(`/v1/keys/${ref(id)}/uninstall`, { host, force }),
  uninstall: (id: string, host: string, force: boolean, token: string) =>
    request<KeyJob>("POST", `/v1/keys/${ref(id)}/uninstall?confirm=${ref(token)}`, { host, force }),
  // askForget, then forget, takes a host that is gone off the key's list.
  // Nothing is changed on the host.
  askForget: (id: string, host: string) => askHost(`/v1/keys/${ref(id)}/forget`, { host }),
  forget: (id: string, host: string, token: string) => request<KeyDetail>("POST", `/v1/keys/${ref(id)}/forget?confirm=${ref(token)}`, { host }),
  job: (id: string) => request<KeyJob>("GET", `/v1/key-jobs/${ref(id)}`),
  jobs: () => request<{ jobs: KeyJob[] }>("GET", "/v1/key-jobs"),
  // askRemove answers with the token to send back (409 with confirm).
  askRemove: async (id: string): Promise<RemoveConfirm> => {
    try {
      await request<void>("DELETE", `/v1/keys/${ref(id)}`)
    } catch (e) {
      if (e instanceof ApiError && e.status === 409 && e.body && typeof e.body === "object" && "confirm" in e.body) {
        return e.body as RemoveConfirm
      }
      throw e
    }
    throw new Error("the daemon removed the key without asking")
  },
  // hide and unhide take a key's ID, name or fingerprint, or a ~/.ssh file.
  hide: (key: string) => request<HiddenKey>("POST", "/v1/keys/hide", { key }),
  unhide: (key: string) => request<HiddenKey>("POST", "/v1/keys/unhide", { key }),
  remove: (id: string, token: string) => request<void>("DELETE", `/v1/keys/${ref(id)}?confirm=${ref(token)}`),
  prompts: () => request<{ prompts: Prompt[] }>("GET", "/v1/prompts"),
  answer: (id: string, answer: string) => request<{ state: string }>("POST", `/v1/prompts/${ref(id)}/answer`, { answer }),
  dismiss: (id: string) => request<{ state: string }>("POST", `/v1/prompts/${ref(id)}/dismiss`),
}

// promptFor finds the held question of a key job: the job registers
// its ssh as "key install <name>" for the job's host (keysapi).
export function promptFor(job: KeyJob, prompts: Prompt[]): Prompt | undefined {
  return prompts.find((p) => p.host === job.host && p.job === `key ${job.action} ${job.key}`)
}
