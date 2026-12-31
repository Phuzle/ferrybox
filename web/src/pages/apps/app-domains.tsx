// An app's Domains tab, grouped by web service: DNS, certificate, the
// password in front. ferrybox checks the DNS and the ports before it asks
// for a certificate (Let's Encrypt allows few failures).

import * as React from "react"
import { ArrowUpRightIcon, CircleAlertIcon, KeyRoundIcon, PlusIcon, RefreshCwIcon, Trash2Icon } from "lucide-react"

import { Nothing, Section } from "@/components/page"
import { Segments } from "@/components/segments"
import { State } from "@/components/state"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Field as FormField, FieldDescription, FieldGroup, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { Spinner } from "@/components/ui/spinner"
import { errorMessage, runAction } from "@/lib/actions"
import { dayText } from "@/lib/format"
import { Link } from "@/lib/router"
import { useQuery } from "@/lib/use-query"
import { appsApi, appsKeys, askThenGo, domainHref, isLocked, type App, type Domain, type Environment, type FirstAnswer } from "@/pages/apps/api"
import { Ask, AskAgain, link } from "@/pages/apps/bits"
import type { AppDomain } from "@/pages/apps/domains"
import { AddRecord, wantsRecord } from "@/pages/domains/add-record"
import { UnlockRun } from "@/pages/docker/run-progress"
import { daysLeft, domainTone, domainWord, record } from "@/pages/apps/words"

function DomainRow({ a, e, d, advice, onPassword, onRemove }: { a: App; e: Environment; d: Domain; advice?: string; onPassword: () => void; onRemove: () => void }) {
  const tone = domainTone(d)
  const check = () => runAction(() => appsApi.checkDomain(a.name, e.name, d.name), { success: `Looked at ${d.name} again`, error: `Could not check ${d.name}`, invalidate: ["/v1/apps"] })
  return (
    <div className="flex flex-col gap-2 border-t py-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <a href={domainHref(d)} target="_blank" rel="noreferrer" className={`inline-flex items-center gap-1 font-medium wrap-anywhere ${link}`}>
          {d.name}
          <ArrowUpRightIcon className="size-3.5" aria-hidden />
        </a>
        <div className="flex items-center gap-1">
          <Button variant="ghost" size="sm" onClick={() => void check()}>
            <RefreshCwIcon data-icon="inline-start" />
            Check again
          </Button>
          <Button variant="ghost" size="icon" aria-label={d.password ? `Change the password of ${d.name}` : `Ask for a password on ${d.name}`} onClick={onPassword}>
            <KeyRoundIcon />
          </Button>
          <Button variant="ghost" size="icon" aria-label={`Remove ${d.name}`} onClick={onRemove}>
            <Trash2Icon />
          </Button>
        </div>
      </div>
      <div className="flex flex-wrap gap-x-8 gap-y-1">
        <State tone={tone}>{domainWord(d)}</State>
        {d.redirect_to && <span className="text-muted-foreground">Leads to {d.redirect_to}</span>}
        {d.certificate && !d.http && !d.certificate.renew_error && <span className="text-muted-foreground">Certificate until {dayText(d.certificate.not_after)}</span>}
        {d.password && <span className="text-muted-foreground">Password in front</span>}
      </div>
      {wantsRecord(d) && (
        <>
          <p className="text-muted-foreground">
            Add <code className="font-mono wrap-anywhere text-foreground">{record(d)}</code> at your DNS provider.{d.dns.have?.length ? ` Now it points to ${d.dns.have.join(", ")}.` : ""}
          </p>
          <AddRecord app={a.name} env={e.name} domain={d.name} />
        </>
      )}
      {d.certificate?.renew_error && !d.http && (
        <p className="text-muted-foreground">
          {d.certificate.renew_error} The certificate ends in {daysLeft(d.certificate.not_after)} days; Caddy tries again by itself.
        </p>
      )}
      {(d.dns.state === "no_ports" || d.dns.state === "no_address" || (d.dns.state === "ok" && !d.dns.ports)) && <p className="text-muted-foreground">{advice ?? "The DNS is right, but ports 80 and 443 do not reach the host. Look at its firewall."}</p>}
    </div>
  )
}

export function AppDomains({ a, e }: { a: App; e: Environment }) {
  const web = a.services.filter((s) => s.kind === "web")
  const [adding, setAdding] = React.useState<{ service: string; name: string; http: boolean }>()
  const [password, setPassword] = React.useState<{ domain: string; value: string }>()
  const [locked, setLocked] = React.useState(false)
  const [busy, setBusy] = React.useState(false)
  const [problem, setProblem] = React.useState<string>()
  const taken = !!adding && e.domains.some((d) => d.name === adding.name)
  // Go's advice for each domain is in the list of all domains.
  const rows = useQuery<{ domains: AppDomain[] }>(appsKeys.domains)
  const adviceOf = (name: string) => rows.data?.domains.find((x) => x.app === a.name && x.environment === e.name && x.name === name)?.advice

  const add = async () => {
    if (!adding) return
    setBusy(true)
    setProblem(undefined)
    const r = await runAction(() => appsApi.addDomain(a.name, e.name, { name: adding.name, service: adding.service, http: adding.http || undefined }), { success: (d) => `Added ${d.name}: ${domainWord(d).toLowerCase()}`, error: "Could not add the domain", invalidate: ["/v1/apps"], quiet: true })
    setBusy(false)
    if (r.ok) setAdding(undefined)
    else setProblem(errorMessage(r.error))
  }
  const savePassword = async () => {
    if (!password) return
    setBusy(true)
    setProblem(undefined)
    const r = await runAction(() => appsApi.setPassword(a.name, e.name, password.domain, password.value), { success: password.value ? { title: `${password.domain} asks for a password now`, description: `The user name is ${a.name}.` } : `${password.domain} asks for no password now`, error: "Could not set the password", invalidate: ["/v1/apps"], quiet: true })
    setBusy(false)
    if (r.ok) setPassword(undefined)
    else if (isLocked(r.error)) setLocked(true)
    else setProblem(errorMessage(r.error))
  }
  const [removing, setRemoving] = React.useState<Domain>()
  const [again, setAgain] = React.useState<FirstAnswer>()
  const remove = async (token?: string) => {
    if (!removing) return
    const name = removing.name
    setBusy(true)
    const r = await runAction(() => askThenGo(() => appsApi.removeDomain(a.name, e.name, name), (t) => appsApi.removeDomain(a.name, e.name, name, t), token), {
      success: (x) => (x.asked ? undefined : `Removed ${name}`),
      error: `Could not remove ${name}`,
      invalidate: ["/v1/apps"],
    })
    setBusy(false)
    if (r.ok && r.value.asked) return setAgain(r.value.asked)
    setAgain(undefined)
    if (r.ok) setRemoving(undefined)
  }

  if (web.length === 0) return <Nothing>No web service, so no domain.</Nothing>
  return (
    <>
      {e.proxy_error && (
        <Alert variant="destructive">
          <CircleAlertIcon />
          <AlertTitle>Not loaded into Caddy yet</AlertTitle>
          <AlertDescription>{e.proxy_error} The host serves the site it had before; the next change or deployment loads it again.</AlertDescription>
        </Alert>
      )}
      {web.map((s) => {
        const list = e.domains.filter((d) => d.service === s.name || (!d.service && s === web[0]))
        return (
          <Section
            key={s.name}
            title={s.name}
            note={s.port ? `Port ${s.port}` : undefined}
            plain
            actions={
              <Button variant="outline" onClick={() => setAdding({ service: s.name, name: "", http: false })}>
                <PlusIcon data-icon="inline-start" />
                Add domain
              </Button>
            }
          >
            {list.length === 0 ? (
              <Nothing>No domain: only the app's other services reach {s.name}.</Nothing>
            ) : (
              <div className="flex flex-col">
                {list.map((d) => (
                  <DomainRow key={d.name} a={a} e={e} d={d} advice={adviceOf(d.name)} onPassword={() => setPassword({ domain: d.name, value: "" })} onRemove={() => setRemoving(d)} />
                ))}
              </div>
            )}
          </Section>
        )
      })}
      <p className="text-muted-foreground">
        All domains of all apps:{" "}
        <Link href="/apps/domains" className="underline underline-offset-4">
          Domains
        </Link>
      </p>
      <Ask open={!!removing && !again} title={`Remove ${removing?.name ?? ""}?`} body="Visitors of it reach nothing after this. Its certificate goes too." action="Remove" destructive busy={busy} onYes={() => void remove()} onClose={() => setRemoving(undefined)} />
      <AskAgain
        asked={again}
        title={`Remove ${removing?.name ?? ""}?`}
        action="Remove"
        busy={busy}
        onYes={() => void remove(again?.confirm)}
        onClose={() => {
          setAgain(undefined)
          setRemoving(undefined)
        }}
      />
      <Dialog open={!!adding} onOpenChange={(o) => !o && (setAdding(undefined), setProblem(undefined))}>
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle>Add a domain</DialogTitle>
            <DialogDescription>{adding?.http ? "Plain HTTP on port 80, no certificate. For a private network, or when a proxy in front does HTTPS." : "ferrybox checks the DNS and port 443 first, and asks for a certificate only when both are right."}</DialogDescription>
          </DialogHeader>
          {adding && (
            <FieldGroup>
              <FormField data-invalid={taken}>
                <FieldLabel htmlFor="dname">Domain</FieldLabel>
                <Input id="dname" value={adding.name} onChange={(ev) => setAdding({ ...adding, name: ev.target.value.toLowerCase().trim() })} placeholder={`${a.name}.example.com`} aria-invalid={taken} autoComplete="off" />
                {taken && <FieldDescription>This app has {adding.name} already.</FieldDescription>}
              </FormField>
              {web.length > 1 && (
                <FormField>
                  <FieldLabel htmlFor="dservice">Service</FieldLabel>
                  <Select value={adding.service} onValueChange={(v) => setAdding({ ...adding, service: v })}>
                    <SelectTrigger id="dservice" className="w-full">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      {web.map((s) => (
                        <SelectItem key={s.name} value={s.name}>
                          {s.name}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </FormField>
              )}
              <FormField>
                <FieldLabel>Protocol</FieldLabel>
                <Segments
                  label="Protocol"
                  value={adding.http ? "http" : "https"}
                  options={[
                    { id: "https", name: "HTTPS" },
                    { id: "http", name: "HTTP only" },
                  ]}
                  onPick={(v) => setAdding({ ...adding, http: v === "http" })}
                />
              </FormField>
            </FieldGroup>
          )}
          {problem && <p className="text-bad-text">{problem}</p>}
          <DialogFooter>
            <Button variant="outline" onClick={() => setAdding(undefined)}>
              Cancel
            </Button>
            <Button disabled={!adding?.name.includes(".") || taken || busy} onClick={() => void add()}>
              {busy && <Spinner data-icon="inline-start" />}
              Add
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
      <Dialog open={!!password} onOpenChange={(o) => !o && (setPassword(undefined), setLocked(false), setProblem(undefined))}>
        <DialogContent className="sm:max-w-lg">
          {password && locked ? (
            <UnlockRun
              why={{ title: "Unlock to set a password", body: "Passwords go in only on an unlocked page. Type the dashboard password." }}
              action="Unlock"
              onBack={() => setLocked(false)}
              onUnlocked={() => {
                setLocked(false)
                void savePassword()
              }}
            />
          ) : (
            password && (
              <>
                <DialogHeader>
                  <DialogTitle>Password for {password.domain}</DialogTitle>
                  <DialogDescription>Visitors type it before they see the site. Leave it empty to ask for none.</DialogDescription>
                </DialogHeader>
                <FormField>
                  <FieldLabel htmlFor="dpass">Password</FieldLabel>
                  <Input id="dpass" type="password" autoComplete="new-password" value={password.value} onChange={(ev) => setPassword({ ...password, value: ev.target.value })} />
                  <FieldDescription>The user name is the app's name, {a.name}.</FieldDescription>
                </FormField>
                {problem && <p className="text-bad-text">{problem}</p>}
                <DialogFooter>
                  <Button variant="outline" onClick={() => setPassword(undefined)}>
                    Cancel
                  </Button>
                  <Button disabled={busy} onClick={() => void savePassword()}>
                    {busy && <Spinner data-icon="inline-start" />}
                    Save
                  </Button>
                </DialogFooter>
              </>
            )
          )}
        </DialogContent>
      </Dialog>
    </>
  )
}
