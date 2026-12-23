import { Section } from "@/components/page"
import { State } from "@/components/state"
import { Table, TableBody, TableCell, TableRow } from "@/components/ui/table"
import { timeAgo } from "@/lib/format"
import { historyKeys, type Timeline } from "@/lib/history"
import { useQuery } from "@/lib/use-query"

const tones = { ok: "ok", failed: "bad", info: "idle" } as const

// Changes is what the timeline has about one thing, newest first. Nothing
// shows while there is nothing: the page is about how it is now.
export function Changes({ kind, object }: { kind: string; object: string }) {
  const { data } = useQuery<Timeline>(historyKeys.timeline({ kind, object, limit: 5 }), { pollMs: 60_000 })
  if (!data?.events.length) return null
  return (
    <Section plain title="Changes">
      <Table aria-label="Changes">
        <TableBody>
          {data.events.map((e) => (
            <TableRow key={e.id}>
              <TableCell>
                <State tone={tones[e.result] ?? "idle"}>
                  {e.text}
                  {e.count > 1 && `, ${e.count} times`}
                </State>
                {e.detail && <span className="ml-2 text-muted-foreground">{e.detail}</span>}
              </TableCell>
              <TableCell className="text-right text-muted-foreground" title={new Date(e.at).toLocaleString()}>
                {timeAgo(e.at)}
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
    </Section>
  )
}
