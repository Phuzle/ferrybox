// The DNS part of Domains: the zones ferrybox may change, and the
// providers they come from.

import * as React from "react"
import { PlusIcon, Trash2Icon } from "lucide-react"

import { Failed, Nothing, Reading, Section } from "@/components/page"
import { Segments } from "@/components/segments"
import { State, Why } from "@/components/state"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Field, FieldDescription, FieldGroup, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { Spinner } from "@/components/ui/spinner"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { errorMessage, runAction } from "@/lib/actions"
import { awsKeys, profilePath, type AWSProfiles } from "@/lib/aws"
import { Link, rowLink } from "@/lib/router"
import { useQuery } from "@/lib/use-query"
import { isLocked } from "@/pages/apps/api"
import { Ask, link } from "@/pages/apps/bits"
import { UnlockRun } from "@/pages/docker/run-progress"
import { dnsApi, dnsKeys, zonePath, type Provider, type ProviderKind, type ProviderProblem, type Zone } from "@/pages/domains/api"
import { kindName } from "@/pages/domains/words"

export function Zones() {
  const providers = useQuery<{ providers: Provider[] }>(dnsKeys.providers)
  const some = !!providers.data?.providers.length
  const zones = useQuery<{ zones: Zone[]; errors: ProviderProblem[] }>(some ? dnsKeys.zones : null)
  const [connecting, setConnecting] = React.useState(false)
  const [removing, setRemoving] = React.useState<{ p: Provider; confirm: string; text: string }>()
  const [busy, setBusy] = React.useState(false)
  const problems = zones.data?.errors ?? []

  const askRemove = async (p: Provider) => {
    const r = await runAction(() => dnsApi.removeProvider(p.id), { error: `Could not remove ${p.name}` })
    if (r.ok && r.value) setRemoving({ p, confirm: r.value.confirm, text: r.value.error })
  }
  const remove = async () => {
    if (!removing) return
    setBusy(true)
    const r = await runAction(() => dnsApi.removeProvider(removing.p.id, removing.confirm), { success: (again) => (again ? undefined : `Removed ${removing.p.name}`), error: `Could not remove ${removing.p.name}`, invalidate: [dnsKeys.all] })
    setBusy(false)
    if (r.ok && r.value) return setRemoving({ ...removing, confirm: r.value.confirm, text: r.value.error })
    setRemoving(undefined)
  }
  const connect = (
    <Button variant="outline" onClick={() => setConnecting(true)}>
      <PlusIcon data-icon="inline-start" />
      Connect DNS
    </Button>
  )
  return (
    <>
      <Section title="DNS zones" plain actions={connect}>
        {providers.error && !providers.data ? (
          <Failed title="Could not read the DNS providers" error={providers.error} onRetry={() => void providers.refresh()} />
        ) : providers.loading || (some && zones.loading) ? (
          <Reading what="the DNS zones" rows={2} />
        ) : !some ? (
          <Nothing>Connect Cloudflare or Route 53, and ferrybox can add and change records for you.</Nothing>
        ) : zones.error && !zones.data ? (
          <Failed title="Could not read the DNS zones" error={zones.error} onRetry={() => void zones.refresh()} />
        ) : (
          <Table aria-label="DNS zones">
            <TableHeader>
              <TableRow>
                <TableHead>Zone</TableHead>
                <TableHead>Provider</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {(zones.data?.zones ?? []).map((z) => (
                <TableRow key={z.id} {...rowLink(zonePath(z.id))}>
                  <TableCell className="align-top">
                    <Link href={zonePath(z.id)} className={`font-medium wrap-anywhere ${link}`}>
                      {z.name}
                    </Link>
                    <Why text={z.note} />
                  </TableCell>
                  <TableCell className="align-top text-muted-foreground">{z.provider_name}</TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </Section>
      {some && (
        <Section title="DNS providers" plain>
          <Table aria-label="DNS providers">
            <TableHeader>
              <TableRow>
                <TableHead>State</TableHead>
                <TableHead>Provider</TableHead>
                <TableHead className="hidden sm:table-cell">Kind</TableHead>
                <TableHead className="w-10">
                  <span className="sr-only">Remove</span>
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {providers.data?.providers.map((p) => {
                const bad = problems.find((x) => x.provider === p.id)
                return (
                  <TableRow key={p.id}>
                    <TableCell className="align-top">
                      <State tone={bad ? "bad" : zones.data ? "ok" : "idle"}>{bad ? (bad.code === "signed_out" ? "Signed out" : bad.code === "token" ? "Token refused" : "No answer") : zones.data ? "Works" : "Not checked"}</State>
                    </TableCell>
                    <TableCell className="align-top">
                      <span className="font-medium wrap-anywhere">{p.name}</span>
                      <Why text={bad?.error} />
                    </TableCell>
                    <TableCell className="hidden align-top text-muted-foreground sm:table-cell">
                      {kindName[p.kind]}
                      {p.profile && (
                        <>
                          {", "}
                          <Link href={profilePath(p.profile)} className={link}>
                            {p.profile}
                          </Link>
                        </>
                      )}
                    </TableCell>
                    <TableCell className="align-top">
                      <Button variant="ghost" size="icon" className="-my-1.5" aria-label={`Remove ${p.name}`} onClick={() => void askRemove(p)}>
                        <Trash2Icon />
                      </Button>
                    </TableCell>
                  </TableRow>
                )
              })}
            </TableBody>
          </Table>
        </Section>
      )}
      {connecting && <Connect onClose={() => setConnecting(false)} />}
      <Ask open={!!removing} title={`Remove ${removing?.p.name ?? ""}?`} body={removing?.text ?? ""} action="Remove" destructive busy={busy} onYes={() => void remove()} onClose={() => setRemoving(undefined)} />
    </>
  )
}

function Connect({ onClose }: { onClose: () => void }) {
  const [kind, setKind] = React.useState<ProviderKind>("cloudflare")
  const [name, setName] = React.useState("")
  const [token, setToken] = React.useState("")
  const [profile, setProfile] = React.useState("")
  const [busy, setBusy] = React.useState(false)
  const [locked, setLocked] = React.useState(false)
  const [problem, setProblem] = React.useState<string>()
  const profiles = useQuery<AWSProfiles>(kind === "route53" ? awsKeys.profiles : null)
  const add = async () => {
    setBusy(true)
    setProblem(undefined)
    const r = await runAction(() => dnsApi.addProvider({ kind, name: name.trim() || kindName[kind], ...(kind === "cloudflare" ? { token: token.trim() } : { profile }) }), {
      success: ({ provider, zones }) => ({ title: `Connected ${provider.name}`, description: zones.length === 1 ? zones[0].name : `${zones.length} zones` }),
      error: "Could not connect it",
      invalidate: [dnsKeys.all],
      quiet: true,
    })
    setBusy(false)
    if (r.ok) onClose()
    else if (isLocked(r.error)) setLocked(true)
    else setProblem(errorMessage(r.error))
  }
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-lg">
        {locked ? (
          <UnlockRun
            why={{ title: "Unlock to add a token", body: "Tokens go in only on an unlocked page. Type the dashboard password." }}
            action="Unlock"
            onBack={() => setLocked(false)}
            onUnlocked={() => {
              setLocked(false)
              void add()
            }}
          />
        ) : (
          <form
            className="contents"
            onSubmit={(e) => {
              e.preventDefault()
              void add()
            }}
          >
            <DialogHeader>
              <DialogTitle>Connect DNS</DialogTitle>
              <DialogDescription>ferrybox reads the zones once to check it. It changes a record only after you say yes to it.</DialogDescription>
            </DialogHeader>
            <FieldGroup>
              <Field>
                <FieldLabel>Provider</FieldLabel>
                <Segments
                  label="Provider"
                  value={kind}
                  options={[
                    { id: "cloudflare", name: "Cloudflare" },
                    { id: "route53", name: "Route 53" },
                  ]}
                  onPick={(k) => {
                    setKind(k)
                    setProblem(undefined)
                  }}
                />
              </Field>
              {kind === "cloudflare" ? (
                <Field>
                  <FieldLabel htmlFor="dtoken">API token</FieldLabel>
                  <Input id="dtoken" type="password" autoComplete="off" value={token} onChange={(e) => setToken(e.target.value)} />
                  <FieldDescription>
                    At Cloudflare: My Profile, API Tokens, Create Custom Token. Permissions: Zone, Zone, Read and Zone, DNS, Edit. Zone resources: only the zones ferrybox may change. The token stays in this computer's secret store.
                  </FieldDescription>
                </Field>
              ) : (
                <Field>
                  <FieldLabel htmlFor="dprofile">AWS profile</FieldLabel>
                  <Select value={profile} onValueChange={setProfile}>
                    <SelectTrigger id="dprofile" className="w-full">
                      <SelectValue placeholder={profiles.data?.profiles.length === 0 ? "No AWS profile yet" : "Pick a profile"} />
                    </SelectTrigger>
                    <SelectContent>
                      {(profiles.data?.profiles ?? []).map((p) => (
                        <SelectItem key={p.name} value={p.name}>
                          {p.name}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                  <FieldDescription>It has to be allowed to list hosted zones, and to list and change their record sets.</FieldDescription>
                </Field>
              )}
              <Field>
                <FieldLabel htmlFor="dpname">Name</FieldLabel>
                <Input id="dpname" value={name} onChange={(e) => setName(e.target.value)} placeholder={kindName[kind]} maxLength={60} autoComplete="off" />
              </Field>
            </FieldGroup>
            {problem && <p className="wrap-anywhere text-bad-text">{problem}</p>}
            <DialogFooter>
              <Button type="button" variant="outline" onClick={onClose}>
                Cancel
              </Button>
              <Button type="submit" disabled={busy || (kind === "cloudflare" ? !token.trim() : !profile)}>
                {busy && <Spinner data-icon="inline-start" />}
                Connect
              </Button>
            </DialogFooter>
          </form>
        )}
      </DialogContent>
    </Dialog>
  )
}
