// The strip above the mockup: the new design or today's, light or dark, which
// example data. It is plain on purpose, in the system's own font, so that
// nobody takes it for a part of the design. All of it is in the address.

import { cn } from "cn"

import { useTheme } from "@/components/theme-provider"
import { Go, to, useRoute } from "./route"

export const datas = [
  { id: "mockup-busy", name: "Busy" },
  { id: "mockup-small", name: "Almost empty" },
  { id: "empty", name: "Nothing yet" },
  { id: "mockup-loading", name: "Loading" },
  { id: "mockup-error", name: "Errors" },
]

// Every fixture has other data under the same keys, and requests of the
// loading one never end: a real page load starts clean.
function openWith(params: Record<string, string>) {
  const q = new URLSearchParams(window.location.search)
  for (const [k, v] of Object.entries(params)) q.set(k, v)
  window.location.assign(`${window.location.pathname}?${q}`)
}

const option = "max-sm:px-1 flex h-6 cursor-pointer items-center rounded-[3px] px-1.5 whitespace-nowrap outline-none focus-visible:outline-2 focus-visible:outline-white sm:px-2"
const off = "text-white hover:bg-white/15"

export function Switcher() {
  const { path, params } = useRoute()
  const { theme, setTheme } = useTheme()
  const dark = theme === "dark"
  const fixture = params.get("fixture") ?? datas[0].id
  const ideas = path.startsWith(to.proposals)
  // The same page of today's dashboard; these two have none.
  const todays = path === "/" || path === "/about" || ideas ? "/today" : path
  return (
    <div role="region" aria-label="Mockup: what to look at" className="sticky top-0 z-40 flex h-8 items-center gap-0.5 overflow-x-auto bg-[#4b4b52] px-1.5 max-sm:gap-0 max-sm:px-1 text-[12px] text-white [font-family:system-ui] [scrollbar-width:none]">
      <Go to={ideas ? to.home : path} aria-current={ideas ? undefined : "page"} className={cn(option, ideas ? off : "bg-white text-black")}>Night</Go>
      <a href={`${todays}?fixture=${fixture}`} className={cn(option, off)}>Today's</a>
      <Go to={to.proposals} aria-current={ideas ? "page" : undefined} className={cn(option, ideas ? "bg-white text-black" : off)}>Proposed</Go>
      <span className="min-w-2 flex-1" />
      <select aria-label="Example data" value={fixture} onChange={(e) => openWith({ fixture: e.target.value })} className="h-6 max-w-13 cursor-pointer rounded-[3px] border border-white/40 bg-[#4b4b52] px-1 outline-none focus-visible:outline-2 focus-visible:outline-white sm:max-w-none">
        {datas.map((d) => (
          <option key={d.id} value={d.id}>{d.name}</option>
        ))}
      </select>
      <button type="button" className={cn(option, off)} onClick={() => setTheme(dark ? "light" : "dark")} aria-label={dark ? "Show it light" : "Show it dark"}>
        {dark ? "Light" : "Dark"}
      </button>
    </div>
  )
}
