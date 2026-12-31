// The mock's DNS (/v1/dns, T-125), for the DNS part of Domains. Records and
// changes live in memory until the mock restarts; no provider is asked.
//
// ?dns=<world> on the page's address picks what there is, until another one
// is given:
//
//	little        Cloudflare and Route 53, three zones
//	none          no provider yet
//	many          a zone with 60 records
//	down          Cloudflare refuses the token; Route 53 works
//	slow          every answer 4 s late (loading states)
//	failed        every DNS route answers 500
//
// A record whose name begins with "lost" gets no answer: its change stays
// "Not known" until Look again (done the second time). "refused" is refused.

import type { DNSChange, DNSHelp, DNSPlan, DNSRecord, Provider, Zone } from "../src/pages/domains/api"
import type { AppsCtx, AppsRoute } from "./apps"
import { iso } from "./fixtures/types"
import { asked, json, sleep } from "./monitor"

type World = { providers: Provider[]; zones: Zone[]; records: Record<string, DNSRecord[]>; changes: DNSChange[]; id: number; looks: Map<number, number>; broken?: number }

const careful = ["MX", "TXT", "NS"]
let sums = 0
const rec = (name: string, type: string, values: string[], more: Partial<DNSRecord> = {}): DNSRecord => ({ name, type, values, ttl: 300, sum: `s${++sums}`, ...more })
const own = "The zone's own name servers: ferrybox never changes them."

function newWorld(name: string): World {
  const w: World = { providers: [], zones: [], records: {}, changes: [], id: 2, looks: new Map() }
  if (name === "none") return w
  const ago = (d: number) => iso(Date.now() - d * 86_400_000)
  w.providers = [
    { id: 1, kind: "cloudflare", name: "Cloudflare", created: ago(20) },
    { id: 2, kind: "route53", name: "Work AWS", profile: "dev", created: ago(3) },
  ]
  const cf = { provider: 1, provider_name: "Cloudflare", kind: "cloudflare" as const }
  const aw = { provider: 2, provider_name: "Work AWS", kind: "route53" as const }
  w.zones = [
    { id: "1-0a1b2c", name: "example.com", ...cf },
    { id: "1-3d4e5f", name: "example.net", ...cf, note: "Not active at Cloudflare yet (pending): the domain still uses other name servers." },
    { id: "2-Z0EXAMPLE", name: "example.org", ...aw },
  ]
  w.records = {
    "1-0a1b2c": [
      rec("example.com", "A", ["203.0.113.10"], { proxied: true, ttl: 1 }),
      rec("example.com", "MX", ["10 mail.example.com", "20 mail2.example.com"]),
      rec("example.com", "NS", ["ada.ns.example.net", "bob.ns.example.net"], { ttl: 86400, read_only: own }),
      rec("example.com", "TXT", ["v=spf1 include:_spf.example.net -all", "site-verification=Zm9vYmFy"], { ttl: 1 }),
      rec("mixed.example.com", "A", ["203.0.113.10", "203.0.113.20"], { read_only: "Its values have different settings (TTL or proxy)." }),
      rec("shop.example.com", "A", ["203.0.113.10"], { ours: true }),
      rec("www.example.com", "CNAME", ["example.com"], { proxied: true, ttl: 1 }),
    ],
    "1-3d4e5f": [rec("example.net", "A", ["203.0.113.20"])],
    "2-Z0EXAMPLE": [
      rec("example.org", "NS", ["ns-1.example.net", "ns-2.example.net"], { ttl: 172800, read_only: own }),
      rec("example.org", "SOA", ["ns-1.example.net. hostmaster.example.net. 1 7200 900 1209600 86400"], { ttl: 900, read_only: own }),
      rec("cdn.example.org", "A", [], { ttl: 0, read_only: "An alias to d111111abcdef8.example.net. Change it in Route 53." }),
      rec("api.example.org", "A", ["203.0.113.20"], { ttl: 60, read_only: "Weighted 10 (blue). Change it in Route 53." }),
      rec("api.example.org", "A", ["203.0.113.21"], { ttl: 60, read_only: "Weighted 90 (green). Change it in Route 53." }),
      rec("docs.example.org", "CNAME", ["example.org"]),
    ],
  }
  if (name === "many") w.records["1-0a1b2c"].push(...Array.from({ length: 53 }, (_, i) => rec(`host-${String(i + 1).padStart(2, "0")}.example.com`, "A", [`203.0.113.${i + 30}`])))
  if (name === "down") w.broken = 1
  const shop = w.records["1-0a1b2c"].find((r) => r.name === "shop.example.com")!
  w.changes = [
    { id: 1, zone: "1-0a1b2c", zone_name: "example.com", name: shop.name, type: "A", want: { ...shop }, now: { ...shop }, state: "done", can_undo: true, made: ago(2), ended: ago(2) },
  ]
  return w
}

const worlds = new Map<string, World>()
let picked = Bun.env.MOCK_DNS ?? ""
const world = () => {
  const name = picked === "slow" ? "" : picked
  if (!worlds.has(name)) worlds.set(name, newWorld(name))
  return worlds.get(name)!
}

// dnsLeads: a record made in the mock leads name to one of values.
export const dnsLeads = (name: string, values: string[]) =>
  Object.values(world().records).some((rs) => {
    const here = rs.filter((r) => r.name === name)
    return here.some((r) => r.type === "A" && !r.proxied && r.values.every((v) => values.includes(v))) && !here.some((r) => r.type === "AAAA")
  })

const fail = (status: number, code: string, error: string, more: object = {}) => json(status, { error, code, ...more })
const tokens = new Map<string, string>()

type Body = { was?: { name: string; type: string; sum?: string }; want?: DNSRecord }

const same = (a?: DNSRecord, b?: DNSRecord) => !!a && !!b && a.type === b.type && a.ttl === b.ttl && !!a.proxied === !!b.proxied && [...a.values].sort().join() === [...b.values].sort().join()

function warnings(was?: DNSRecord, want?: DNSRecord): string[] {
  const has = (t: string) => was?.type === t || want?.type === t
  const out: string[] = []
  const name = (want ?? was)!.name
  if (was && !was.ours) out.push("ferrybox did not make this record. Be sure that nothing else needs it as it is.")
  if (has("MX")) out.push(`It says where mail for ${name} goes. A mistake loses mail.`)
  if (has("TXT")) out.push("Texts prove who owns a domain and which servers may send its mail (SPF, DKIM, DMARC). A mistake sends mail to spam.")
  if (has("NS")) out.push(`It hands ${name} and all names below it to other name servers.`)
  if (was?.proxied && !want?.proxied) out.push("Cloudflare's proxy no longer stands in front: visitors see the host's own address.")
  if (was && want && was.type !== want.type) out.push(`The ${was.type} record goes and the ${want.type} record takes its place, in one step.`)
  return out
}

async function change(c: AppsCtx, w: World, zoneID: string, b: Body, undoOf?: number): Promise<Response> {
  const zone = w.zones.find((z) => z.id === zoneID)
  if (!zone) return fail(404, "not_found", "Not found: the provider lists no such zone.")
  if (!b.was && !b.want) return fail(400, "bad_request", "Not allowed: say which record.")
  const rs = w.records[zoneID]
  const name = (b.want ?? b.was)!.name
  for (const x of [b.was, b.want]) if (x && (x.type === "SOA" || (x.type === "NS" && x.name === zone.name))) return fail(422, "protected", "Ferrybox never changes a zone's own name servers (NS) or its SOA.")
  if (w.changes.some((x) => x.zone === zoneID && x.name === name && x.state === "unknown")) return fail(409, "unsettled", "Ferrybox does not know yet how an earlier change of this name ended; look at that one first.")
  const was = b.was && rs.find((r) => r.name === b.was!.name && r.type === b.was!.type && r.sum === b.was!.sum)
  if (b.was && !was) return fail(409, "changed", "It changed since ferrybox looked; look again.")
  if (was?.read_only) return fail(409, "read_only", `Ferrybox only shows this record: ${was.read_only}`)
  const want: DNSRecord | undefined = b.want && { name, type: b.want.type, values: b.want.values, ttl: b.want.ttl, ...(b.want.proxied && { proxied: true }) }
  if (want) {
    if (want.type === "A") for (const v of want.values) if (!/^(\d{1,3}\.){3}\d{1,3}$/.test(v)) return fail(400, "bad_request", `Not allowed: "${v}" is not an IPv4 address.`)
    if (want.type === "MX") for (const v of want.values) if (!/^\d+ \S+$/.test(v)) return fail(400, "bad_request", "Not allowed: a mail server is a priority and a name, like 10 mail.example.com.")
    if (was?.type !== want.type && rs.some((r) => r.name === name && r.type === want.type)) return fail(409, "exists", "There is a record of that name and type already.")
    if (rs.some((r) => r !== was && r.name === name && (r.type === "CNAME" || want.type === "CNAME"))) return fail(409, "exists", `There is a record of that name and type already: ${name} has another record, and nothing can be beside a CNAME.`)
    if (same(was, want)) return fail(409, "same", "The record is like that already.")
  }
  const steps = careful.includes(was?.type ?? "") || careful.includes(want?.type ?? "") ? 2 : 1
  const target = (step: number) => JSON.stringify([step, zoneID, was, want, undoOf])
  const ask = (step: 1 | 2) => {
    const confirm = crypto.randomUUID()
    tokens.set(confirm, target(step))
    const q = undoOf ? `Put ${name} back as it was?` : `${!was ? "Make" : !want ? "Delete" : "Change"} the ${(was ?? want)!.type} record of ${name}?`
    const plan: DNSPlan = { code: step === 2 ? "confirm_again" : "confirm_needed", error: step === 2 ? `Are you sure? ${q}` : q, confirm, expires: iso(Date.now() + 120_000), zone, was, want, warnings: warnings(was, want), steps, step }
    return json(409, plan)
  }
  const sent = c.url.searchParams.get("confirm") ?? ""
  const of = tokens.get(sent)
  tokens.delete(sent)
  if (of !== target(steps)) return ask(steps === 2 && of === target(1) ? 2 : 1)
  await sleep(900)
  const label = name.split(".")[0]
  if (label === "refused") return fail(502, "not_done", "Cloudflare refused it (400): DNS Validation Error (1004).")
  const ch: DNSChange = { id: w.id++, zone: zoneID, zone_name: zone.name, name, type: (want ?? was)!.type, was, want, state: "done", can_undo: false, made: iso(Date.now()), ...(undoOf && { undo_of: undoOf }) }
  w.changes.unshift(ch)
  if (label === "lost") {
    ch.state = "unknown"
    ch.error = "ferrybox sent the change and got no answer, and it is not there yet: Cloudflare did not answer."
  } else done(w, ch)
  c.changed("dns")
  return json(200, ch)
}

function done(w: World, ch: DNSChange) {
  const rs = w.records[ch.zone].filter((r) => !(ch.was && r.name === ch.name && r.type === ch.was.type))
  if (ch.want) {
    ch.now = rec(ch.name, ch.want.type, ch.want.values, { ttl: ch.want.ttl, ...(ch.want.proxied && { proxied: true }), ...((!ch.was || ch.was.ours) && !ch.undo_of && { ours: true }), ...(ch.undo_of && ch.want.ours && { ours: true }) })
    rs.push(ch.now)
  }
  w.records[ch.zone] = rs.sort((a, b) => Number(b.name === w.zones.find((z) => z.id === ch.zone)?.name) - Number(a.name === w.zones.find((z) => z.id === ch.zone)?.name) || a.name.localeCompare(b.name) || a.type.localeCompare(b.type))
  Object.assign(ch, { state: "done", error: undefined, can_undo: true, ended: iso(Date.now()) })
  const back = w.changes.find((x) => x.id === ch.undo_of)
  if (back) Object.assign(back, { undone_by: ch.id, can_undo: false })
}

const zonesOf = (w: World) => w.zones.filter((z) => z.provider !== w.broken)

const routes: { method: string; pattern: string; handle: (c: AppsCtx, w: World) => Response | Promise<Response> }[] = [
  { method: "GET", pattern: "/v1/dns/providers", handle: (_, w) => json(200, { providers: w.providers }) },
  { method: "POST", pattern: "/v1/dns/providers", handle: async (c, w) => {
    if (!c.unlocked()) return fail(423, "locked", "Type the dashboard password first.")
    const b = await c.body<{ kind: "cloudflare" | "route53"; name: string; token?: string; profile?: string }>()
    if (w.providers.some((p) => p.name.toLowerCase() === b.name.toLowerCase())) return fail(409, "taken", `There is a DNS provider of that name already: ${b.name}.`)
    if (b.kind === "cloudflare" && !/^[\w-]{30,200}$/.test(b.token ?? "")) return fail(400, "bad_request", "Not allowed: that is not a Cloudflare API token.")
    await sleep(900)
    if (b.token?.startsWith("bad")) return fail(502, "token", "Cloudflare refuses the token (is it for this zone, with Zone Read and DNS Edit?): Cloudflare says: Invalid API Token (1000).")
    const id = Math.max(0, ...w.providers.map((p) => p.id)) + 1
    const p: Provider = { id, kind: b.kind, name: b.name, ...(b.profile && { profile: b.profile }), created: iso(Date.now()) }
    const z: Zone = { id: `${id}-ZNEW`, name: b.kind === "cloudflare" ? "example.com" : "example.org", provider: id, provider_name: b.name, kind: b.kind }
    w.providers.push(p)
    w.zones.push(z)
    w.records[z.id] = [rec(z.name, "NS", ["ns1.example.net"], { ttl: 86400, read_only: own }), rec(z.name, "A", ["203.0.113.10"])]
    c.changed("dns")
    return json(201, { provider: p, zones: [z] })
  } },
  { method: "DELETE", pattern: "/v1/dns/providers/{id}", handle: (c, w) => {
    const p = w.providers.find((x) => String(x.id) === c.p.id)
    if (!p) return fail(404, "not_found", `Not found: DNS provider ${c.p.id}.`)
    const no = c.confirm(`dns:${p.id}`, (confirm, expires) => fail(409, "confirm_needed", `Remove ${p.name}? Its records stay as they are. ferrybox forgets which ones it made, and earlier changes can't be undone here any more.${p.kind === "cloudflare" ? " The token goes from this computer; delete it at Cloudflare too." : ""}`, { confirm, expires }))
    if (no) return no
    w.providers = w.providers.filter((x) => x !== p)
    w.zones = w.zones.filter((z) => z.provider !== p.id)
    c.changed("dns")
    return new Response(null, { status: 204 })
  } },
  { method: "GET", pattern: "/v1/dns/zones", handle: (_, w) => {
    const bad = w.providers.find((p) => p.id === w.broken)
    return json(200, { zones: zonesOf(w), errors: bad ? [{ provider: bad.id, name: bad.name, code: "token", error: "Cloudflare refuses the token (is it for this zone, with Zone Read and DNS Edit?): Cloudflare says: Invalid API Token (1000)." }] : [] })
  } },
  { method: "GET", pattern: "/v1/dns/zones/{zone}/records", handle: (c, w) => {
    const zone = zonesOf(w).find((z) => z.id === c.p.zone)
    return zone ? json(200, { zone, records: w.records[zone.id] }) : fail(404, "not_found", "Not found: the provider lists no such zone.")
  } },
  { method: "POST", pattern: "/v1/dns/zones/{zone}/changes", handle: async (c, w) => change(c, w, c.p.zone, await c.body<Body>()) },
  { method: "GET", pattern: "/v1/dns/changes", handle: (c, w) => {
    const z = c.url.searchParams.get("zone")
    return json(200, { changes: w.changes.filter((x) => !z || x.zone === z) })
  } },
  { method: "POST", pattern: "/v1/dns/changes/{id}/undo", handle: (c, w) => {
    const ch = w.changes.find((x) => String(x.id) === c.p.id)
    if (!ch) return fail(404, "not_found", `Not found: change ${c.p.id}.`)
    if (!ch.can_undo) return fail(409, "same", "The record is like that already: this change was undone already.")
    return change(c, w, ch.zone, { was: ch.now, want: ch.was }, ch.id)
  } },
  { method: "POST", pattern: "/v1/dns/changes/{id}/check", handle: async (c, w) => {
    const ch = w.changes.find((x) => String(x.id) === c.p.id)
    if (!ch) return fail(404, "not_found", `Not found: change ${c.p.id}.`)
    await sleep(600)
    if (ch.state === "unknown") {
      const n = (w.looks.get(ch.id) ?? 0) + 1
      w.looks.set(ch.id, n)
      if (n > 1) done(w, ch)
      else ch.error = "It is not there yet. A request without an answer can still arrive: look again in a few minutes."
      c.changed("dns")
    }
    return json(200, ch)
  } },
  { method: "GET", pattern: "/v1/dns/domains/{domain}", handle: async (c, w) => {
    const domain = c.p.domain
    await sleep(500)
    const zone = zonesOf(w).filter((z) => !z.note && (domain === z.name || domain.endsWith(`.${z.name}`))).sort((a, b) => b.name.length - a.name.length)[0]
    const say = (h: Omit<DNSHelp, "domain">) => json(200, { domain, zone, ...h })
    if (!w.providers.length) return say({ state: "cannot", why: "Connect your DNS provider first." })
    if (!zone) return say({ state: "cannot", why: `None of your DNS providers has a zone for ${domain}.` })
    const here = w.records[zone.id].filter((r) => r.name === domain)
    const was = here.find((r) => r.type === "A" || r.type === "CNAME")
    const ip = domain.includes("notes") ? "203.0.113.20" : "203.0.113.10"
    const want: DNSRecord = { name: domain, type: "A", values: [ip], ttl: was?.ttl ?? 300 }
    if (!was) return say({ state: "add", want, why: `There is no A record for ${domain} yet.` })
    if (!same(was, want)) return say({ state: "change", was, want, why: `The record leads to ${was.values.join(", ")}.` })
    return say({ state: "nothing", why: "The record is right. DNS servers may still have the old one: look again in a while." })
  } },
]

export const dnsRoutes: AppsRoute[] = routes.map((r) => ({
  method: r.method,
  pattern: r.pattern,
  handle: async (c) => {
    const given = asked(c, "dns")
    if (given !== undefined) picked = given === "little" ? "" : given
    if (picked === "failed") return fail(500, "failed", "The DNS tables could not be read: disk I/O error.")
    if (picked === "slow") await sleep(4_000)
    return r.handle(c, world())
  },
}))
