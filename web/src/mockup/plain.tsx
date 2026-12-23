// The screens that no look draws yet: they open, say so, and lead on.

import { ArrowUpRightIcon } from "lucide-react"

import { buttonVariants } from "@/components/ui/button"

import { Nothing } from "./bits"
import { useParts } from "./parts"
import { proposed } from "./proposed"
import { Go, to } from "./route"

const todays = { aws: { title: "AWS", path: "/aws/sso" }, keys: { title: "Keys", path: "/keys" }, settings: { title: "Settings", path: "/settings/notifications" } }

export function NotDrawn({ id }: { id: keyof typeof todays }) {
  const { Page } = useParts()
  return (
    <Page title={todays[id].title}>
      <Nothing
        title="Not drawn yet"
        action={
          <a href={`${todays[id].path}?fixture=mockup-busy`} className={buttonVariants({ variant: "outline" })}>
            Open today's page
            <ArrowUpRightIcon data-icon="inline-end" />
          </a>
        }
      >
        It follows once you have picked a look.
      </Nothing>
    </Page>
  )
}

export function Proposals() {
  const { Page } = useParts()
  return (
    <Page title="Proposed" lead="Five features ferrybox does not have. Each works on example data.">
      <ul className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
        {proposed.map((p) => (
          <li key={p.id}>
            <Go to={to.proposed(p.id)} className="flex h-full flex-col gap-1.5 rounded-lg border border-border bg-card p-4 text-[13px] outline-none transition-colors hover:border-ring focus-visible:ring-2 focus-visible:ring-ring">
              <span className="flex items-center gap-2 font-medium">
                <p.icon className="size-4 text-muted-foreground" aria-hidden />
                {p.title}
              </span>
              <span className="text-muted-foreground">{p.summary}</span>
            </Go>
          </li>
        ))}
      </ul>
    </Page>
  )
}
