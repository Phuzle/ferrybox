// MOCKUP (T-109): Domains (/apps/domains), all apps' domains on all hosts,
// then the DNS zones ferrybox may change.

import { PlusIcon } from "lucide-react"
import { toast } from "sonner"

import { Nothing, PageHeader, Reading, Section } from "@/components/page"
import { State, Why } from "@/components/state"
import { Button } from "@/components/ui/button"
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table"
import { Link, rowLink } from "@/lib/router"
import { byTone, type Tone } from "@/lib/tone"
import { appPath, Beta, days, MockupBar, useReading } from "@/pages/apps/bits"
import { useApps, type Domain } from "@/pages/apps/data"

function tone(x: Domain): Tone {
  if (x.cert === "renew_failed") return "bad"
  if (x.dns === "wrong") return "warn"
  return "ok"
}

export function DomainsPage() {
  const d = useApps()
  const reading = useReading()
  const rows = d.apps
    .flatMap((a) =>
      a.envs.flatMap((e) => e.domains.map((x) => ({ a, e, x, t: tone(x) })))
    )
    .sort((p, q) => byTone(p.t, q.t) || p.x.name.localeCompare(q.x.name))
  return (
    <>
      <PageHeader
        title="Domains"
        badges={<Beta />}
        summary="Every app's domains, their DNS and certificates."
      />
      {reading ? (
        <Reading what="the domains" />
      ) : rows.length === 0 ? (
        <Nothing>
          No domains yet. An app's domain shows here once it has one.
        </Nothing>
      ) : (
        <Table aria-label="Domains">
          <TableHeader>
            <TableRow>
              <TableHead>State</TableHead>
              <TableHead>Domain</TableHead>
              <TableHead className="hidden sm:table-cell">App</TableHead>
              <TableHead className="hidden md:table-cell">Host</TableHead>
              <TableHead className="hidden lg:table-cell">
                Certificate
              </TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {rows.map(({ a, e, x, t }) => (
              <TableRow
                key={x.name}
                {...rowLink(appPath(a.name, "domains", e.name))}
              >
                <TableCell className="align-top">
                  {t === "ok" ? (
                    <State tone="ok">Works</State>
                  ) : t === "warn" ? (
                    <State tone="warn">DNS wrong</State>
                  ) : (
                    <State tone="bad">Renewal failed</State>
                  )}
                </TableCell>
                <TableCell className="align-top">
                  <span className="font-medium">{x.name}</span>
                  <Why
                    text={
                      x.dns === "wrong" && x.record
                        ? `Add ${x.record.type} ${x.record.name} ${x.record.value}`
                        : x.cert === "renew_failed"
                          ? `Ends in ${days(x.certUntil!)} days`
                          : undefined
                    }
                  />
                </TableCell>
                <TableCell className="hidden align-top sm:table-cell">
                  <Link
                    href={appPath(a.name, undefined, e.name)}
                    className="underline-offset-4 hover:underline"
                  >
                    {a.name}
                  </Link>
                  {a.envs.length > 1 && (
                    <span className="text-muted-foreground"> {e.name}</span>
                  )}
                </TableCell>
                <TableCell className="hidden align-top md:table-cell">
                  {e.hosts[0]}
                </TableCell>
                <TableCell className="hidden align-top text-muted-foreground lg:table-cell">
                  {x.cert === "ok"
                    ? `${days(x.certUntil!)} days left`
                    : x.cert === "renew_failed"
                      ? `${days(x.certUntil!)} days left`
                      : "None yet"}
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}
      <Section
        title="DNS zones"
        note="ferrybox changes only records it made"
        plain
        actions={
          <Button
            variant="outline"
            onClick={() =>
              toast(
                "Cloudflare: a token for the zones you pick. Route 53: your AWS sign-in."
              )
            }
          >
            <PlusIcon data-icon="inline-start" />
            Link a zone
          </Button>
        }
      >
        {d.zones.length === 0 ? (
          <Nothing>
            No zone linked. Without one, ferrybox tells you which record to add,
            and you add it yourself.
          </Nothing>
        ) : (
          <Table aria-label="DNS zones">
            <TableBody>
              {d.zones.map((z) => (
                <TableRow key={z.name}>
                  <TableCell className="font-medium">{z.name}</TableCell>
                  <TableCell>
                    {z.linked ? (
                      z.provider
                    ) : (
                      <span className="text-muted-foreground">Not linked</span>
                    )}
                  </TableCell>
                  <TableCell className="text-right text-muted-foreground tabular-nums">
                    {z.linked ? `${z.records} records` : ""}
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </Section>
      <MockupBar />
    </>
  )
}
