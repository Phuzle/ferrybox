// One DNS zone (/apps/domains/:zone): its records, and what ferrybox
// changed there, with the way back.

import * as React from "react"
import { PencilIcon, PlusIcon, Trash2Icon } from "lucide-react"
import { toast } from "sonner"

import { Failed, Nothing, PageHeader, Reading, Section } from "@/components/page"
import { State, Why } from "@/components/state"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { runAction } from "@/lib/actions"
import { dateTime, sentence, timeAgo } from "@/lib/format"
import { useQuery } from "@/lib/use-query"
import { Beta } from "@/pages/apps/bits"
import { changeBody, dnsApi, dnsKeys, type DNSChange, type DNSRecord, type Zone } from "@/pages/domains/api"
import { RecordDialog } from "@/pages/domains/record-dialog"
import { ReviewDialog, type Job } from "@/pages/domains/review"
import { changeText, changeTone, changeWord, found, kindName, shortName, ttlText } from "@/pages/domains/words"

export function ZonePage({ id }: { id: string }) {
  const q = useQuery<{ zone: Zone; records: DNSRecord[] }>(dnsKeys.records(id))
  const [editing, setEditing] = React.useState<{ was?: DNSRecord }>()
  const [job, setJob] = React.useState<Job>()
  const [typed, setTyped] = React.useState("")
  const zone = q.data?.zone
  const all = q.data?.records ?? []
  const rows = found(all, typed)
  const remove = (r: DNSRecord) => {
    const body = changeBody(r)
    setJob({ title: `Delete the ${r.type} record of ${r.name}`, send: (token) => dnsApi.change(id, body, token) })
  }
  return (
    <>
      <PageHeader
        title={zone?.name ?? "DNS zone"}
        badges={<Beta />}
        summary={zone && (zone.note ?? `At ${kindName[zone.kind]}${zone.provider_name === kindName[zone.kind] ? "" : ` (${zone.provider_name})`}.`)}
        actions={
          zone && (
            <Button onClick={() => setEditing({})}>
              <PlusIcon data-icon="inline-start" />
              Add record
            </Button>
          )
        }
      />
      {q.error && !q.data ? (
        <Failed title="Could not read the records" error={q.error} onRetry={() => void q.refresh()} />
      ) : q.loading || !zone ? (
        <Reading what="the records" />
      ) : (
        <Section title="Records" note={String(all.length)} plain actions={all.length > 12 && <Input type="search" aria-label="Search records" placeholder="Search records" value={typed} onChange={(e) => setTyped(e.target.value)} className="w-56" />}>
          {rows.length === 0 ? (
            <Nothing>{typed ? `No record has "${typed}".` : "No records."}</Nothing>
          ) : (
            <Table aria-label="Records">
              <TableHeader>
                <TableRow>
                  <TableHead>Name</TableHead>
                  <TableHead>Type</TableHead>
                  <TableHead className="hidden sm:table-cell">Value</TableHead>
                  <TableHead className="hidden md:table-cell">TTL</TableHead>
                  <TableHead className="w-20">
                    <span className="sr-only">Change or delete</span>
                  </TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {rows.map((r, i) => (
                  // Routed records of Route 53 share name and type.
                  <TableRow key={`${r.name}/${r.type}/${r.sum ?? i}`}>
                    <TableCell className="max-w-64 align-top whitespace-normal">
                      <span className="font-medium wrap-anywhere" title={r.name}>
                        {shortName(r.name, zone.name)}
                      </span>
                      {/* On a phone the values are under the name. */}
                      <Values r={r} className="text-muted-foreground sm:hidden" />
                      <Why text={r.read_only ? sentence(r.read_only) : r.ours ? "Made by ferrybox" : undefined} />
                    </TableCell>
                    <TableCell className="align-top text-muted-foreground">{r.type}</TableCell>
                    <TableCell className="hidden max-w-96 align-top whitespace-normal sm:table-cell">
                      <Values r={r} />
                    </TableCell>
                    <TableCell className="hidden align-top text-muted-foreground md:table-cell">{r.values.length ? ttlText(r.ttl) : ""}</TableCell>
                    <TableCell className="align-top">
                      {!r.read_only && (
                        <div className="-my-1.5 flex justify-end">
                          <Button variant="ghost" size="icon" aria-label={`Change the ${r.type} record of ${r.name}`} onClick={() => setEditing({ was: r })}>
                            <PencilIcon />
                          </Button>
                          <Button variant="ghost" size="icon" aria-label={`Delete the ${r.type} record of ${r.name}`} onClick={() => remove(r)}>
                            <Trash2Icon />
                          </Button>
                        </div>
                      )}
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          )}
        </Section>
      )}
      <Changes zone={id} onUndo={setJob} />
      {editing && zone && <RecordDialog zone={zone} was={editing.was} onClose={() => setEditing(undefined)} />}
      <ReviewDialog job={job} onClose={() => setJob(undefined)} />
    </>
  )
}

const Values = ({ r, className = "" }: { r: DNSRecord; className?: string }) => (
  <div className={`text-xs leading-5 ${className}`}>
    <ul className="font-mono wrap-anywhere">
      {r.values.map((v) => (
        <li key={v}>{v}</li>
      ))}
    </ul>
    {r.proxied && <span className="text-muted-foreground">Through Cloudflare's proxy</span>}
  </div>
)

function Changes({ zone, onUndo }: { zone: string; onUndo: (j: Job) => void }) {
  const q = useQuery<{ changes: DNSChange[] }>(dnsKeys.changes(zone))
  const list = q.data?.changes ?? []
  if (q.error && !q.data) return <Failed title="Could not read the changes" error={q.error} onRetry={() => void q.refresh()} />
  if (list.length === 0) return null
  const look = async (c: DNSChange) => {
    const said = (x: DNSChange) => ({ title: `${x.name}: ${changeWord[x.state].toLowerCase()}`, description: x.error })
    const r = await runAction(() => dnsApi.check(c.id), {
      success: (x) => (x.state === "done" ? said(x) : undefined),
      error: `Could not look at ${c.name}`,
      invalidate: [dnsKeys.all],
    })
    if (r.ok && r.value.state !== "done") toast.warning(said(r.value).title, { description: r.value.error })
  }
  return (
    <Section title="Changes by ferrybox" plain>
      <Table aria-label="Changes by ferrybox">
        <TableHeader>
          <TableRow>
            <TableHead>State</TableHead>
            <TableHead>Change</TableHead>
            <TableHead className="hidden sm:table-cell">When</TableHead>
            <TableHead className="w-24">
              <span className="sr-only">Undo</span>
            </TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {list.map((c) => (
            <TableRow key={c.id}>
              <TableCell className="align-top">
                <State tone={changeTone(c)} spin={c.state === "writing"}>
                  {c.undone_by ? "Undone" : changeWord[c.state]}
                </State>
              </TableCell>
              <TableCell className="max-w-96 align-top whitespace-normal">
                <span className="font-medium wrap-anywhere">{c.name}</span>
                <span className="block text-xs wrap-anywhere text-muted-foreground">{sentence(changeText(c))}</span>
                <Why text={c.error} />
              </TableCell>
              <TableCell className="hidden align-top text-muted-foreground sm:table-cell" title={dateTime(c.made)}>
                {timeAgo(c.made)}
              </TableCell>
              <TableCell className="text-right align-top">
                {c.can_undo && (
                  <Button variant="ghost" size="sm" className="-my-1" onClick={() => onUndo({ title: `Undo the change of ${c.name}`, undo: true, send: (token) => dnsApi.undo(c.id, token) })}>
                    Undo<span className="sr-only">: {c.name}</span>
                  </Button>
                )}
                {c.state === "unknown" && (
                  <Button variant="outline" size="sm" className="-my-1" onClick={() => void look(c)}>
                    Look again<span className="sr-only">: {c.name}</span>
                  </Button>
                )}
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
    </Section>
  )
}
