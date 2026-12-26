// Every Docker there is, on the overview: how each is, and what fills up.

import { State } from "@/components/state"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { asOf, cpuText, fullTone, percent, size } from "@/lib/docker"
import { overviewPath } from "@/lib/docker-api"
import { atPlace } from "@/lib/docker-place"
import { countText, placeState, placeTitle, type PlaceInfo } from "@/lib/docker-places"
import { Link, rowLink } from "@/lib/router"

// Full is how full something is, in words: coloured once it matters.
function Full({ used, of }: { used: number; of: number }) {
  const p = percent(used, of)
  const tone = fullTone(p)
  return (
    <span className={tone === "bad" ? "text-bad-text" : tone === "warn" ? "text-warn-text" : undefined} title={`${size(used)} of ${size(of)}`}>
      {p}%
    </span>
  )
}

export function PlacesTable({ places }: { places: PlaceInfo[] }) {
  return (
    <Table aria-label="Where Docker runs">
      <TableHeader>
        <TableRow>
          <TableHead>Where</TableHead>
          <TableHead className="hidden sm:table-cell">State</TableHead>
          <TableHead className="hidden md:table-cell">Containers</TableHead>
          <TableHead className="hidden text-right sm:table-cell">CPU</TableHead>
          <TableHead className="text-right">Memory</TableHead>
          <TableHead className="text-right">Disk</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {places.map((p) => {
          // This computer's own is the rest of this page.
          const href = p.at ? atPlace(p.at, overviewPath) : "#here"
          const s = placeState(p)
          // Figures from before are not how it is.
          const m = p.status.health === "healthy" ? p.status.machine : undefined
          const state = <State tone={s.tone}>{s.word}</State>
          const since = p.status.health !== "healthy" && p.status.health !== "checking" && p.at ? `Since ${asOf(p.status.since)}` : ""
          return (
            <TableRow key={p.at} {...(p.at ? rowLink(href) : {})}>
              <TableCell className="align-top whitespace-normal">
                {p.at ? (
                  <Link href={href} className="font-medium wrap-anywhere underline-offset-4 hover:underline">
                    {placeTitle(p)}
                  </Link>
                ) : (
                  <span className="font-medium">{placeTitle(p)}</span>
                )}
                <span className="mt-0.5 block sm:hidden">{state}</span>
                <span className="mt-0.5 block text-xs text-muted-foreground md:hidden">{countText(p) || since}</span>
              </TableCell>
              <TableCell className="hidden align-top sm:table-cell">{state}</TableCell>
              <TableCell className="hidden align-top text-muted-foreground md:table-cell">{countText(p) || since}</TableCell>
              <TableCell className="hidden text-right align-top tabular-nums sm:table-cell">{m && cpuText(m.cpu)}</TableCell>
              <TableCell className="text-right align-top tabular-nums">{m && <Full used={m.memory_used} of={m.memory} />}</TableCell>
              <TableCell className="text-right align-top tabular-nums">{m?.disk && m.disk_used !== undefined ? <Full used={m.disk_used} of={m.disk} /> : null}</TableCell>
            </TableRow>
          )
        })}
      </TableBody>
    </Table>
  )
}
