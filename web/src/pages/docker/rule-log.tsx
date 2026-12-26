import { useNow } from "@/components/aws-bits"
import { Nothing, Section } from "@/components/page"
import { State } from "@/components/state"
import { Table, TableBody, TableCell, TableRow } from "@/components/ui/table"
import { clock } from "@/lib/chart"
import type { RuleDetail } from "@/lib/docker-rules"
import { sentence } from "@/lib/format"

// DidLog is what a rule did, and why it did not.
export function DidLog({ r }: { r: RuleDetail }) {
  const now = useNow()
  return (
    <Section title="What it did" plain>
      {r.log.length ? (
        <Table aria-label="What it did" className="border-t">
          <TableBody>
            {r.log.map((l, i) => (
              <TableRow key={`${l.at}${i}`}>
                <TableCell className="w-28 align-top text-muted-foreground tabular-nums sm:w-36">{sentence(clock(Date.parse(l.at), now))}</TableCell>
                <TableCell className={l.result === "skipped" ? "align-top wrap-anywhere whitespace-normal text-muted-foreground" : "align-top wrap-anywhere whitespace-normal"}>
                  {l.result === "failed" && (
                    <State tone="bad" className="mr-3">
                      Failed
                    </State>
                  )}
                  {l.text}
                </TableCell>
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
