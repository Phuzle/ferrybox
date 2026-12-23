// The strip above the mockup: which direction, which example data, light
// or dark. It is not part of either design. All of it is in the address.

import { cn } from "cn"
import { MoonIcon, SunIcon } from "lucide-react"

import { useTheme } from "@/components/theme-provider"
import { navigate } from "@/lib/router"

import { address, directionsPath, to, useRoute, type DirectionID } from "./route"

export const directions: Record<DirectionID, { letter: string; name: string }> = {
  a: { letter: "A", name: "Timetable" },
  b: { letter: "B", name: "Places" },
}

export const datas = [
  { id: "mockup-busy", name: "Busy" },
  { id: "mockup-small", name: "Almost empty" },
  { id: "empty", name: "Nothing yet" },
  { id: "mockup-loading", name: "Loading" },
  { id: "mockup-error", name: "Errors" },
]

// Every fixture has other data under the same keys, and requests of the
// loading one never end: a real page load starts clean.
export function openWith(params: Record<string, string>) {
  const q = new URLSearchParams(window.location.search)
  for (const [k, v] of Object.entries(params)) q.set(k, v)
  window.location.assign(`${window.location.pathname}?${q}`)
}

const option = "flex h-7 cursor-pointer items-center gap-1.5 rounded-[3px] px-1.5 text-[13px] sm:px-2.5 font-medium whitespace-nowrap outline-none focus-visible:ring-2 focus-visible:ring-white"
const on = "bg-white text-black"
const off = "text-white hover:bg-white/15"

export function Switcher() {
  const { direction, path, search, params } = useRoute()
  const { theme, setTheme } = useTheme()
  const dark = theme === "dark"
  const fixture = params.get("fixture") ?? datas[0].id
  const link = (href: string, current: boolean, label: React.ReactNode) => (
    <a
      href={href}
      aria-current={current ? "page" : undefined}
      onClick={(e) => {
        if (e.metaKey || e.ctrlKey || e.shiftKey) return
        e.preventDefault()
        navigate(href)
      }}
      className={cn(option, current ? on : off)}
    >
      {label}
    </a>
  )
  return (
    <div role="region" aria-label="Mockup: what to look at" className="sticky top-0 z-40 flex h-10 items-center gap-0.5 overflow-x-auto bg-black px-1.5 sm:gap-1 sm:px-2 text-white [scrollbar-width:none]">
      {link(directionsPath + search, !direction, <>About</>)}
      {(["a", "b"] as const).map((d) => (
        <span key={d}>
          {link(
            address(d, direction ? path : to.home, search),
            direction === d,
            <>
              <span aria-hidden>{directions[d].letter}</span>
              <span className="sr-only">Direction {directions[d].letter}:</span>
              {directions[d].name}
            </>
          )}
        </span>
      ))}
      <a href={`/today?fixture=${fixture}`} className={cn(option, off)}>
        Today
      </a>
      <span className="min-w-2 flex-1" />
      <label className="flex items-center gap-1.5 text-[13px]">
        <span className="hidden text-white/75 sm:inline">Example data</span>
        <select aria-label="Example data" value={fixture} onChange={(e) => openWith({ fixture: e.target.value })} className={cn("h-7 max-w-16 rounded-[3px] sm:max-w-none border border-white/40 bg-black px-1.5 text-[13px] text-white outline-none focus-visible:ring-2 focus-visible:ring-white")}>
          {datas.map((d) => (
            <option key={d.id} value={d.id}>
              {d.name}
            </option>
          ))}
        </select>
      </label>
      <button type="button" className={cn(option, off)} onClick={() => setTheme(dark ? "light" : "dark")} aria-label={dark ? "Show it light" : "Show it dark"}>
        {dark ? <SunIcon className="size-3.5" aria-hidden /> : <MoonIcon className="size-3.5" aria-hidden />}
        <span className="hidden sm:inline">{dark ? "Light" : "Dark"}</span>
      </button>
    </div>
  )
}
