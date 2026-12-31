// The DNS API (/v1/dns, internal/dns), as the dashboard uses it. No answer
// ever has a token.

import { ApiError, request } from "@/lib/api"
import { buildPath, withSearch } from "@/lib/paths"
import { unlockHeaders } from "@/lib/terminals"
import { confirmed, errorCode } from "@/pages/apps/api"

export type ProviderKind = "cloudflare" | "route53"
export type Provider = { id: number; kind: ProviderKind; name: string; profile?: string; created: string }
// note says why the internet does not ask this zone.
export type Zone = { id: string; name: string; provider: number; provider_name: string; kind: ProviderKind; note?: string }
export type ProviderProblem = { provider: number; name: string; code: string; error: string }
// DNSRecord: ttl 1 is "automatic". read_only says why ferrybox does not
// change it; sum is what a change names, so that nothing changed in between.
export type DNSRecord = { name: string; type: string; values: string[]; ttl: number; proxied?: boolean; ours?: boolean; read_only?: string; sum?: string }
export type WantRecord = Pick<DNSRecord, "name" | "type" | "values" | "ttl" | "proxied">
export type ChangeState = "writing" | "done" | "not_done" | "unknown" | "other"
export type DNSChange = {
  id: number
  zone: string
  zone_name: string
  name: string
  type: string
  was?: DNSRecord
  want?: DNSRecord
  now?: DNSRecord
  state: ChangeState
  error?: string
  undo_of?: number
  undone_by?: number
  can_undo: boolean
  made: string
  ended?: string
}
// DNSPlan is the question before a change (409): nothing was done yet.
export type DNSPlan = { code: "confirm_needed" | "confirm_again"; error: string; confirm: string; expires: string; zone: Zone; was?: DNSRecord; want?: DNSRecord; warnings: string[]; steps: 1 | 2; step: 1 | 2 }
export type DNSHelp = { domain: string; state: "add" | "change" | "remove" | "nothing" | "cannot"; zone?: Zone; was?: DNSRecord; want?: DNSRecord; why: string }

export type ChangeBody = { was?: Pick<DNSRecord, "name" | "type" | "sum">; want?: WantRecord }
// Asked is what a change answers: a question to show, or the change.
export type Asked = { plan: DNSPlan; done?: undefined } | { done: DNSChange; plan?: undefined }

export const zonePath = (zone: string) => buildPath("/apps/domains/:zone", { zone })

export const dnsKeys = {
  all: "/v1/dns",
  providers: "/v1/dns/providers",
  zones: "/v1/dns/zones",
  records: (zone: string) => `/v1/dns/zones/${encodeURIComponent(zone)}/records`,
  changes: (zone: string) => withSearch("/v1/dns/changes", { zone }),
  help: (domain: string) => `/v1/dns/domains/${encodeURIComponent(domain)}`,
}

// asks sends a change or a yes. Both questions come back as a plan: no
// screen can send the second yes without having shown the second question.
export async function asks(path: string, body: unknown, token?: string): Promise<Asked> {
  try {
    return { done: await request<DNSChange>("POST", token ? confirmed(path, token) : path, body) }
  } catch (e) {
    const code = errorCode(e)
    if (code === "confirm_needed" || code === "confirm_again") return { plan: (e as ApiError).body as DNSPlan }
    throw e
  }
}

// saysNo: ferrybox itself answered with an error, which it does only for a
// change that was certainly not made. A lost connection says nothing.
export const saysNo = (e: unknown) => !!errorCode(e)

const bare = (r: DNSRecord): WantRecord => ({ name: r.name, type: r.type, values: r.values, ttl: r.ttl, ...(r.proxied && { proxied: true }) })
export const changeBody = (was?: DNSRecord, want?: DNSRecord | WantRecord): ChangeBody => ({
  ...(was && { was: { name: was.name, type: was.type, sum: was.sum } }),
  ...(want && { want: bare(want) }),
})

export const dnsApi = {
  // The token goes only from an unlocked page (423 otherwise).
  addProvider: (p: { kind: ProviderKind; name: string; token?: string; profile?: string }) => request<{ provider: Provider; zones: Zone[] }>("POST", dnsKeys.providers, p, { headers: unlockHeaders() }),
  removeProvider: async (id: number, token?: string): Promise<{ confirm: string; error: string } | undefined> => {
    const path = `${dnsKeys.providers}/${id}`
    try {
      await request<unknown>("DELETE", token ? confirmed(path, token) : path)
      return undefined
    } catch (e) {
      if (errorCode(e) === "confirm_needed") return (e as ApiError).body as { confirm: string; error: string }
      throw e
    }
  },
  change: (zone: string, body: ChangeBody, token?: string) => asks(`/v1/dns/zones/${encodeURIComponent(zone)}/changes`, body, token),
  undo: (id: number, token?: string) => asks(`/v1/dns/changes/${id}/undo`, undefined, token),
  check: (id: number) => request<DNSChange>("POST", `/v1/dns/changes/${id}/check`),
  help: (domain: string) => request<DNSHelp>("GET", dnsKeys.help(domain)),
}
