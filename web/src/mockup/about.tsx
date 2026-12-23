// The first page: the looks side by side, each drawn by itself in a small
// window, and what to know before picking one.

import * as React from "react"
import { ArrowRightIcon } from "lucide-react"

import { useTheme } from "@/components/theme-provider"
import { navigate, plainClick } from "@/lib/router"

import { useWidth } from "./charts"
import { looks, lookNames } from "./looks"
import { address, lookIDs, useRoute, type LookID } from "./route"

const words: Record<LookID, { idea: string; good: string; cost: string }> = {
  ledger: { idea: "One ruled sheet of figures, in ink.", good: "Most on one screen, calm, prints well.", cost: "Little colour. Needs a better mono font." },
  night: { idea: "A dark control room with one light.", good: "Trouble stands out first.", cost: "Weaker in daylight." },
  workspace: { idea: "Pick on the left, everything about it on the right.", good: "Fastest from server to server.", cost: "Less overview. Tight below 1200 px." },
}

function Preview({ look }: { look: LookID }) {
  const { params } = useRoute()
  const { theme } = useTheme()
  const [ref, width] = useWidth<HTMLDivElement>(400)
  const src = `/${look}?fixture=${params.get("fixture") ?? "mockup-busy"}&theme=${theme === "dark" ? "dark" : "light"}&bare=1`
  return (
    <div ref={ref} className="relative aspect-[1440/900] overflow-hidden" aria-hidden>
      <iframe key={src} src={src} title="" tabIndex={-1} loading="lazy" className="pointer-events-none absolute top-0 left-0 h-[900px] w-[1440px] origin-top-left border-0" style={{ transform: `scale(${width / 1440})` }} />
    </div>
  )
}

export function AboutPage() {
  const { search } = useRoute()
  React.useEffect(() => {
    document.title = "ferrybox mockup"
  }, [])
  return (
    <main id="content" className="mx-auto flex max-w-[1360px] flex-col gap-8 px-5 py-8 lg:px-8 lg:py-10">
      <h1 className="text-[26px] font-semibold tracking-[-0.02em]">Three looks for ferrybox</h1>
      <ul className="grid gap-6 lg:grid-cols-3">
        {lookIDs.filter((l) => looks[l]).map((l) => {
          const href = address(l, "/", search)
          return (
            <li key={l}>
              <a
                href={href}
                onClick={(e) => {
                  if (!plainClick(e)) return
                  e.preventDefault()
                  navigate(href)
                }}
                className="group flex h-full flex-col overflow-hidden rounded-lg border border-input bg-card outline-none transition-colors hover:border-foreground focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2"
              >
                <Preview look={l} />
                <span className="flex flex-1 flex-col gap-3 border-t border-input p-5 text-[13px]">
                  <span className="flex items-center text-[16px] font-semibold">
                    {lookNames[l]}
                    <ArrowRightIcon className="ml-auto size-4 text-muted-foreground transition-transform group-hover:translate-x-0.5" aria-hidden />
                  </span>
                  <span>{words[l].idea}</span>
                  <span className="grid grid-cols-[2.75rem_1fr] gap-y-1 text-muted-foreground">
                    <span>Good</span><span className="text-foreground">{words[l].good}</span>
                    <span>Cost</span><span className="text-foreground">{words[l].cost}</span>
                  </span>
                </span>
              </a>
            </li>
          )
        })}
      </ul>
      <dl className="grid gap-x-10 gap-y-4 border-t border-input pt-6 text-[13px] sm:grid-cols-3">
        <div><dt className="font-medium">Drawn in each</dt><dd className="mt-1 text-muted-foreground">Home, Servers, one server, Backups, one app, Tunnels.</dd></div>
        <div><dt className="font-medium">Needs from the daemon</dt><dd className="mt-1 text-muted-foreground">One new read route: 7 days of states and answer times, and 30 days of sizes. Nothing new to write.</dd></div>
        <div><dt className="font-medium">Example data</dt><dd className="mt-1 text-muted-foreground">All made up. Change it, and the theme, in the grey strip.</dd></div>
      </dl>
    </main>
  )
}
