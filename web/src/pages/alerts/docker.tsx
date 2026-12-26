// What is told about Docker: ferrybox sees it by itself, for each place, so
// there is one line for each.

import * as React from "react"
import { ChevronRightIcon } from "lucide-react"

import { Section } from "@/components/page"
import { Table, TableBody, TableCell, TableRow } from "@/components/ui/table"
import { alertKeys, alertKinds, type AlertSettings } from "@/lib/docker-alerts"
import { placeTitle, sortPlaces } from "@/lib/docker-places"
import { PlaceContext } from "@/lib/use-place"
import { usePlaces } from "@/lib/use-places"
import { useQuery } from "@/lib/use-query"
import { TellingDialog } from "@/pages/docker/alert-telling"

export function DockerTelling() {
  const { places } = usePlaces()
  const list = sortPlaces(places ?? []).filter((p) => p.status.health !== "absent")
  if (!list.length) return null
  return (
    <Section title="About Docker" note="its connection, containers and disk" plain>
      <Table aria-label="What is told about Docker" className="border-t">
        <TableBody>
          {list.map((p) => (
            <Row key={p.at} at={p.at} title={placeTitle(p)} />
          ))}
        </TableBody>
      </Table>
    </Section>
  )
}

function Row({ at, title }: { at: string; title: string }) {
  const settings = useQuery<AlertSettings>(alertKeys(at).settings)
  const [open, setOpen] = React.useState(false)
  const s = settings.data
  const on = alertKinds.filter((k) => s?.kinds[k.id])
  const off = alertKinds.length - on.length
  const text = !s ? (settings.error ? "Could not be read" : "Reading") : [off === 0 ? "All that ferrybox sees is told." : on.length === 0 ? "Nothing is told." : `${on.length} of ${alertKinds.length} things are told.`, s.muted.length > 0 && `${s.muted.length} never.`].filter(Boolean).join(" ")
  return (
    <TableRow className="cursor-pointer" onClick={() => setOpen(true)}>
      <TableCell className="whitespace-normal">
        <button type="button" aria-label={`What to tell me about Docker on ${title}`} className="text-left font-medium wrap-anywhere underline-offset-4 outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring">
          {title}
        </button>
        <span className="mt-0.5 block text-xs text-pretty text-muted-foreground">{text}</span>
      </TableCell>
      <TableCell className="w-0">
        <ChevronRightIcon className="size-4 text-muted-foreground" aria-hidden />
        {/* The dialog's clicks reach the row through React's tree. */}
        <span onClick={(e) => e.stopPropagation()}>
          <PlaceContext value={at}>
            <TellingDialog settings={settings} open={open} onOpenChange={setOpen} />
          </PlaceContext>
        </span>
      </TableCell>
    </TableRow>
  )
}
