// Where the proposed features show up in the screens they belong to.

import { ArrowRightIcon } from "lucide-react"

import { Proposed } from "../bits"
import { Go, to } from "../route"
import { proposed } from "./index"
import type { Area } from "./types"

/** ProposedLinks lists the features proposed for an area, at the end of its screen. */
export function ProposedLinks({ area }: { area: Area }) {
  const here = proposed.filter((p) => p.area === area)
  if (here.length === 0) return null
  return (
    <aside aria-label="Proposed features" className="flex flex-col gap-2">
      {here.map((p) => (
        <Go
          key={p.id}
          to={to.proposed(p.id)}
          className="group flex flex-wrap items-center gap-x-3 gap-y-1 rounded-md border border-dashed border-input px-4 py-3 text-sm outline-none hover:bg-card focus-visible:ring-2 focus-visible:ring-ring"
        >
          <p.icon className="size-4 text-muted-foreground" aria-hidden />
          <span className="font-medium">{p.title}</span>
          <Proposed className="text-muted-foreground" />
          <span className="min-w-0 flex-1 basis-64 text-muted-foreground">{p.summary}</span>
          <ArrowRightIcon className="size-4 text-muted-foreground" aria-hidden />
        </Go>
      ))}
    </aside>
  )
}
