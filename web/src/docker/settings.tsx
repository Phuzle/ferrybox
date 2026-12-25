// Settings > Docker: what ferrybox keeps, and what watching costs.

import * as React from "react"
import { toast } from "sonner"

import { Section } from "@/components/page"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { Switch } from "@/components/ui/switch"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"

function Row({ id, title, note, children }: { id: string; title: string; note: string; children: React.ReactNode }) {
  return (
    <div className="flex flex-wrap items-center justify-between gap-x-6 gap-y-2 border-b py-3 first:border-t">
      <div className="min-w-0 flex-1 basis-56">
        <label htmlFor={id} className="font-medium">{title}</label>
        <p className="text-muted-foreground">{note}</p>
      </div>
      {children}
    </div>
  )
}

function Pick({ id, value, options }: { id: string; value: string; options: string[] }) {
  const [v, setV] = React.useState(value)
  return (
    <Select value={v} onValueChange={(n) => { setV(n); toast.success("Saved") }}>
      <SelectTrigger id={id} className="w-44"><SelectValue /></SelectTrigger>
      <SelectContent>{options.map((o) => <SelectItem key={o} value={o}>{o}</SelectItem>)}</SelectContent>
    </Select>
  )
}

export function DockerSettingsPage() {
  const [on, setOn] = React.useState(true)
  return (
    <>
      <Section title="Watching" plain>
        <div>
          <Row id="watch" title="Watch Docker" note="Off, the Docker pages disappear and ferrybox stops measuring.">
            <Switch id="watch" checked={on} onCheckedChange={(v) => { setOn(v); toast.success(v ? "Watching Docker" : "Not watching Docker") }} />
          </Row>
          <Row id="profile" title="Which Colima" note="ferrybox found one on this Mac.">
            <Pick id="profile" value="default" options={["default"]} />
          </Row>
          <Row id="keep" title="Keep history for" note="Every 10 seconds for a day, every minute for 30 days, then by the hour.">
            <Pick id="keep" value="1 year" options={["30 days", "6 months", "1 year"]} />
          </Row>
          <Row id="cap" title="Log size for new containers" note="Docker sets this when a container is made. Those you have keep theirs.">
            <Pick id="cap" value="50 MB" options={["10 MB", "50 MB", "200 MB", "No limit"]} />
          </Row>
        </div>
      </Section>
      <Section title="What ferrybox itself uses" note="last 24 hours" plain>
        <Table aria-label="What ferrybox itself uses">
          <TableHeader>
            <TableRow><TableHead>What</TableHead><TableHead className="text-right">Usually</TableHead><TableHead className="text-right">At most</TableHead><TableHead className="hidden text-right sm:table-cell">Aim</TableHead></TableRow>
          </TableHeader>
          <TableBody>
            {[["Processor", "0.4%", "2.1%", "Under 1%"], ["Memory", "71 MB", "88 MB", "Under 100 MB"], ["History on disk", "64 MB", "64 MB", "Under 200 MB"], ["Battery", "Low", "Low", "Low"]].map((r) => (
              <TableRow key={r[0]}>
                <TableCell className="font-medium">{r[0]}</TableCell>
                <TableCell className="text-right tabular-nums">{r[1]}</TableCell>
                <TableCell className="text-right tabular-nums">{r[2]}</TableCell>
                <TableCell className="hidden text-right text-muted-foreground sm:table-cell">{r[3]}</TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
        <p className="text-xs text-muted-foreground">Example figures: nothing has been measured yet.</p>
      </Section>
    </>
  )
}
