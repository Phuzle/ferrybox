// MOCKUP (T-109): Domains (/apps/domains), all apps' domains on all hosts,
// then the DNS zones ferrybox may change.

import * as React from "react"
import { PencilLineIcon, PlusIcon } from "lucide-react"
import { toast } from "sonner"

import { BrandIcon } from "@/components/brand-icon"
import { Nothing, PageHeader, Reading, Section } from "@/components/page"
import { State, Why } from "@/components/state"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import {
  Field as FormField,
  FieldDescription,
  FieldGroup,
  FieldLabel,
} from "@/components/ui/field"
import { Input } from "@/components/ui/input"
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
import { store, useApps, type Domain, type Zone } from "@/pages/apps/data"

export function ZoneMark({ provider }: { provider: Zone["provider"] }) {
  return provider === "Cloudflare" ? (
    <BrandIcon brand="cloudflare" />
  ) : provider === "Route 53" ? (
    <BrandIcon brand="aws" label="Route 53" />
  ) : (
    <PencilLineIcon className="size-4 text-muted-foreground" aria-hidden />
  )
}

const providers: {
  id: Exclude<Zone["provider"], "None">
  what: string
  ask: string
  hint: string
}[] = [
  {
    id: "Cloudflare",
    what: "A token that may edit DNS, only in the zones you pick.",
    ask: "API token",
    hint: "Kept in this Mac's secret store. Never sent to a host.",
  },
  {
    id: "Route 53",
    what: "Uses your AWS sign-in on this Mac (aws login or a profile).",
    ask: "AWS profile",
    hint: "Needs route53:ChangeResourceRecordSets on this zone only.",
  },
]

function tone(x: Domain): Tone {
  if (x.cert === "renew_failed" && !x.http) return "bad"
  if (x.dns === "wrong") return "warn"
  return "ok"
}

export function DomainsPage() {
  const d = useApps()
  const reading = useReading()
  const [linking, setLinking] = React.useState(false)
  const [provider, setProvider] =
    React.useState<(typeof providers)[number]["id"]>("Cloudflare")
  const [zone, setZone] = React.useState("")
  const [secret, setSecret] = React.useState("")
  const p = providers.find((x) => x.id === provider)!
  const link = () => {
    store.set((x) => ({
      ...x,
      zones: [
        ...x.zones.filter((z) => z.name !== zone),
        { name: zone, provider, records: 0, linked: true },
      ],
    }))
    setLinking(false)
    toast.success(`${zone} linked through ${provider}`)
  }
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
                  {x.http
                    ? "HTTP only"
                    : x.cert === "ok"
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
            onClick={() => {
              setZone(d.zones.find((z) => !z.linked)?.name ?? "")
              setSecret("")
              setLinking(true)
            }}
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
                      <span className="inline-flex items-center gap-2">
                        <ZoneMark provider={z.provider} />
                        {z.provider}
                      </span>
                    ) : (
                      <span className="inline-flex items-center gap-2 text-muted-foreground">
                        <ZoneMark provider="None" />
                        Not linked: you add records yourself
                      </span>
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
      <Dialog open={linking} onOpenChange={setLinking}>
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle>Link a DNS zone</DialogTitle>
            <DialogDescription>
              ferrybox then adds and fixes the records for your domains itself.
              It changes only records it made.
            </DialogDescription>
          </DialogHeader>
          <FieldGroup>
            <div className="grid gap-3 sm:grid-cols-2">
              {providers.map((x) => (
                <button
                  key={x.id}
                  type="button"
                  aria-pressed={provider === x.id}
                  onClick={() => setProvider(x.id)}
                  className={
                    "flex min-w-0 flex-col items-start gap-1 rounded-lg border p-3 text-left outline-none hover:bg-accent/50 focus-visible:ring-2 focus-visible:ring-ring" +
                    (provider === x.id
                      ? " border-primary ring-1 ring-primary"
                      : "")
                  }
                >
                  <span className="inline-flex items-center gap-2 font-medium">
                    {x.id === "Cloudflare" ? (
                      <BrandIcon brand="cloudflare" color />
                    ) : (
                      <BrandIcon brand="aws" label="Route 53" />
                    )}
                    {x.id}
                  </span>
                  <span className="text-muted-foreground">{x.what}</span>
                </button>
              ))}
            </div>
            <FormField>
              <FieldLabel htmlFor="zname">Zone</FieldLabel>
              <Input
                id="zname"
                value={zone}
                onChange={(e) => setZone(e.target.value.toLowerCase())}
                placeholder="example.com"
              />
            </FormField>
            <FormField>
              <FieldLabel htmlFor="zsecret">{p.ask}</FieldLabel>
              <Input
                id="zsecret"
                type={provider === "Cloudflare" ? "password" : "text"}
                value={secret}
                onChange={(e) => setSecret(e.target.value)}
                placeholder={provider === "Cloudflare" ? "" : "default"}
                autoComplete="off"
              />
              <FieldDescription>{p.hint}</FieldDescription>
            </FormField>
          </FieldGroup>
          <DialogFooter>
            <Button variant="outline" onClick={() => setLinking(false)}>
              Cancel
            </Button>
            <Button
              disabled={!zone || (provider === "Cloudflare" && !secret)}
              onClick={link}
            >
              Link
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
      <MockupBar />
    </>
  )
}
