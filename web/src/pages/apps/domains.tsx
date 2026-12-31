// Domains (/apps/domains): every app's domains on every host, trouble first,
// and the DNS zones ferrybox may change.

import { Failed, Nothing, PageHeader, Reading } from "@/components/page"
import { State, Why } from "@/components/state"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { Link, rowLink } from "@/lib/router"
import { byTone } from "@/lib/tone"
import { useQuery } from "@/lib/use-query"
import { appPath, appsKeys, type Domain } from "@/pages/apps/api"
import { Beta, link } from "@/pages/apps/bits"
import { AddRecord, wantsRecord } from "@/pages/domains/add-record"
import { Zones } from "@/pages/domains/zones"
import { daysLeft, domainTone, domainWord, record } from "@/pages/apps/words"

// AppDomain is one line of GET /v1/apps/domains: a domain and whose it is.
export type AppDomain = Domain & { app: string; environment: string; host: string; not_loaded?: string }

export function DomainsPage() {
  const q = useQuery<{ domains: AppDomain[] }>(appsKeys.domains, { pollMs: 60_000 })
  const rows = (q.data?.domains ?? []).map((d) => ({ d, t: d.not_loaded && domainTone(d) === "ok" ? ("warn" as const) : domainTone(d) })).sort((x, y) => byTone(x.t, y.t) || x.d.name.localeCompare(y.d.name))
  const multi = new Set((q.data?.domains ?? []).filter((d) => d.environment !== "production").map((d) => d.app))
  return (
    <>
      <PageHeader title="Domains" badges={<Beta />} summary="Every app's domains, their DNS and certificates." />
      {q.error && !q.data ? (
        <Failed title="Could not read the domains" error={q.error} onRetry={() => void q.refresh()} />
      ) : q.loading ? (
        <Reading what="the domains" />
      ) : rows.length === 0 ? (
        <Nothing>No domains yet. An app's domain shows here once it has one.</Nothing>
      ) : (
        <Table aria-label="Domains">
          <TableHeader>
            <TableRow>
              <TableHead>State</TableHead>
              <TableHead>Domain</TableHead>
              <TableHead className="hidden sm:table-cell">App</TableHead>
              <TableHead className="hidden md:table-cell">Host</TableHead>
              <TableHead className="hidden lg:table-cell">Certificate</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {rows.map(({ d, t }) => (
              <TableRow key={`${d.app}/${d.environment}/${d.name}`} {...rowLink(appPath(d.app, "domains", d.environment))}>
                <TableCell className="align-top">
                  <State tone={t}>{t === "ok" ? "Works" : d.not_loaded && domainTone(d) === "ok" ? "Not loaded yet" : domainWord(d)}</State>
                </TableCell>
                <TableCell className="align-top">
                  <Link href={appPath(d.app, "domains", d.environment)} className={`font-medium wrap-anywhere ${link}`}>
                    {d.name}
                  </Link>
                  <Why text={d.not_loaded ? `Not loaded into Caddy yet: ${d.not_loaded}` : t !== "ok" ? (d.advice ?? (d.dns.state === "wrong" || d.dns.state === "missing" ? `Add ${record(d)}` : d.certificate?.renew_error)) : undefined} />
                  {wantsRecord(d) && (
                    <div className="mt-2">
                      <AddRecord app={d.app} env={d.environment} domain={d.name} />
                    </div>
                  )}
                </TableCell>
                <TableCell className="hidden align-top sm:table-cell">
                  {d.app}
                  {multi.has(d.app) && <span className="text-muted-foreground"> {d.environment}</span>}
                </TableCell>
                <TableCell className="hidden align-top md:table-cell">{d.host}</TableCell>
                <TableCell className="hidden align-top text-muted-foreground lg:table-cell">{d.http ? "HTTP only" : d.certificate ? `${daysLeft(d.certificate.not_after)} days left` : "None yet"}</TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}
      <Zones />
    </>
  )
}
