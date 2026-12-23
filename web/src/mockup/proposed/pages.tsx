// The proposed features as pages. They are not in the side panel: the strip
// above the mockup and the search lead to them.

import { Proposed } from "../bits"
import { Page } from "../night/shell"
import { Go, to } from "../route"
import { proposed } from "./index"

export function Proposals() {
  return (
    <Page title="Proposed" crumbs={[{ label: "Proposed" }]}>
      <ul className="divide-y divide-border border-y border-border text-[13px]">
        {proposed.map((p) => (
          <li key={p.id}>
            <Go to={to.proposed(p.id)} className="flex min-h-12 flex-wrap items-center gap-x-4 py-2.5 outline-none hover:bg-secondary/40 focus-visible:ring-2 focus-visible:ring-ring">
              <span className="w-48 font-medium">{p.title}</span>
              <span className="min-w-0 flex-1 basis-60 text-muted-foreground">{p.summary}</span>
            </Go>
          </li>
        ))}
      </ul>
    </Page>
  )
}

export function Feature({ feature: f }: { feature: (typeof proposed)[number] }) {
  return (
    <Page title={f.title} crumbs={[{ label: "Proposed", href: to.proposals }, { label: f.title }]} lead={<span className="flex flex-wrap items-center gap-x-3 gap-y-1"><Proposed />{f.summary}</span>}>
      <f.component />
    </Page>
  )
}
