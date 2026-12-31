// Add or change a record: the form, then the question with old and new.

import * as React from "react"

import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Field, FieldDescription, FieldGroup, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { Switch } from "@/components/ui/switch"
import { changeBody, dnsApi, type DNSRecord, type Zone } from "@/pages/domains/api"
import { Review, type Job } from "@/pages/domains/review"
import { canProxy, fullName, recordTypes, shortName, ttlChoices, ttlText, typeHint, valuesOf } from "@/pages/domains/words"

export function RecordDialog({ zone, was, onClose }: { zone: Zone; was?: DNSRecord; onClose: () => void }) {
  const [name, setName] = React.useState(was ? shortName(was.name, zone.name) : "")
  const [type, setType] = React.useState(was?.type ?? "A")
  const [typed, setTyped] = React.useState(was?.values.join("\n") ?? "")
  const [ttl, setTTL] = React.useState(was?.ttl ?? 300)
  const [proxied, setProxied] = React.useState(!!was?.proxied)
  const [job, setJob] = React.useState<Job>()
  const cloudflare = zone.kind === "cloudflare"
  const full = was?.name ?? fullName(name, zone.name)
  const values = valuesOf(typed)
  const named = !!was || !!name.trim()
  const go = () => {
    const viaProxy = cloudflare && proxied && canProxy(type)
    const body = changeBody(was, { name: full, type, values, ttl: viaProxy ? 1 : ttl, proxied: viaProxy })
    setJob({ title: was ? `Change ${full}` : `Add ${full}`, send: (token) => dnsApi.change(zone.id, body, token) })
  }
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-lg">
        {job ? (
          <Review job={job} onBack={() => setJob(undefined)} onClose={onClose} />
        ) : (
          <form
            className="contents"
            onSubmit={(e) => {
              e.preventDefault()
              if (named && values.length) go()
            }}
          >
            <DialogHeader>
              <DialogTitle className="wrap-anywhere">{was ? `Change ${was.name}` : "Add a record"}</DialogTitle>
              <DialogDescription>You see old and new before anything changes.</DialogDescription>
            </DialogHeader>
            <FieldGroup>
              <div className="grid gap-4 sm:grid-cols-[8rem_minmax(0,1fr)]">
                <Field>
                  <FieldLabel htmlFor="rtype">Type</FieldLabel>
                  <Select value={type} onValueChange={setType}>
                    <SelectTrigger id="rtype" className="w-full">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      {recordTypes.map((t) => (
                        <SelectItem key={t} value={t}>
                          {t}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </Field>
                <Field>
                  <FieldLabel htmlFor="rname">Name</FieldLabel>
                  <Input id="rname" value={name} onChange={(e) => setName(e.target.value)} disabled={!!was} placeholder="shop" autoComplete="off" spellCheck={false} />
                  {!was && <FieldDescription className="wrap-anywhere">{named ? full : `@ is ${zone.name} itself`}</FieldDescription>}
                </Field>
              </div>
              <Field>
                <FieldLabel htmlFor="rvalues">{type === "CNAME" ? "Value" : "Values, one per line"}</FieldLabel>
                <textarea
                  id="rvalues"
                  value={typed}
                  onChange={(e) => setTyped(e.target.value)}
                  rows={Math.min(8, Math.max(type === "CNAME" ? 1 : 2, typed.split("\n").length))}
                  spellCheck={false}
                  className="w-full rounded-md border bg-transparent px-3 py-2 font-mono text-xs shadow-xs outline-none focus-visible:ring-2 focus-visible:ring-ring"
                />
                <FieldDescription>{typeHint[type]}</FieldDescription>
              </Field>
              {cloudflare && canProxy(type) && (
                <Field orientation="horizontal">
                  <Switch id="rproxy" checked={proxied} onCheckedChange={setProxied} />
                  <FieldLabel htmlFor="rproxy">Through Cloudflare's proxy</FieldLabel>
                </Field>
              )}
              {!(cloudflare && proxied && canProxy(type)) && (
                <Field>
                  <FieldLabel htmlFor="rttl">TTL</FieldLabel>
                  <Select value={String(ttl)} onValueChange={(v) => setTTL(Number(v))}>
                    <SelectTrigger id="rttl" className="w-full">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      {ttlChoices(zone.kind, was?.ttl).map((t) => (
                        <SelectItem key={t} value={String(t)}>
                          {ttlText(t)}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </Field>
              )}
            </FieldGroup>
            <DialogFooter>
              <Button type="button" variant="outline" onClick={onClose}>
                Cancel
              </Button>
              <Button type="submit" disabled={!named || values.length === 0}>
                Continue
              </Button>
            </DialogFooter>
          </form>
        )}
      </DialogContent>
    </Dialog>
  )
}
