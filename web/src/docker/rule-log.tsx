// What a rule did, and turning one on or off.

import { toast } from "sonner"

import { Nothing, Section } from "@/components/page"
import { Table, TableBody, TableCell, TableRow } from "@/components/ui/table"
import { now } from "@/docker/data"
import { changeRule, sentenceOf, type Rule } from "@/docker/rule-store"
import { clock } from "@/lib/chart"
import { sentence } from "@/lib/format"

export function flipRule(r: Rule, on: boolean) {
  changeRule(r.id, { on })
  toast.success(on ? "Rule turned on" : "Rule turned off", { description: sentenceOf(r.kind, r.settings), action: { label: "Undo", onClick: () => changeRule(r.id, { on: !on }) } })
}

export function DidLog({ r }: { r: Rule }) {
  return (
    <Section title="What it did" plain>
      {r.log.length ? (
        <Table aria-label="What it did" className="border-t">
          <TableBody>
            {r.log.map((l) => (
              <TableRow key={`${l.at}${l.text}`}>
                <TableCell className="w-28 align-top text-muted-foreground sm:w-36">{sentence(clock(l.at, now))}</TableCell>
                <TableCell className="align-top whitespace-normal">{l.text}</TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      ) : (
        <Nothing>Nothing yet</Nothing>
      )}
    </Section>
  )
}
