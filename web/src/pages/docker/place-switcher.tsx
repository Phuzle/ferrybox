// The place switcher at the top of every Docker page: which Docker this is
// about, how each of them is, and "Add a server".

import * as React from "react"
import { CheckIcon, ChevronsUpDownIcon, PlusIcon, SearchIcon } from "lucide-react"

import { Light } from "@/components/state"
import { Button } from "@/components/ui/button"
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover"
import { useListKeys } from "@/hooks/use-list-keys"
import { switched } from "@/lib/docker-place"
import { findPlaces, manyPlaces, placeLine, placeState, placeTitle, type PlaceInfo } from "@/lib/docker-places"
import { Link, navigate, plainClick, setSearchParams } from "@/lib/router"
import { usePlace } from "@/lib/use-place"
import { usePlaces } from "@/lib/use-places"
import { cn } from "@/lib/utils"

// Another place mounts the page anew, this too: the focus goes on to the new
// one.
let picked = false

export function PlaceSwitcher() {
  const trigger = React.useRef<HTMLButtonElement>(null)
  React.useEffect(() => {
    if (picked) trigger.current?.focus()
    picked = false
  }, [])
  const { at } = usePlace()
  const { places } = usePlaces()
  const [open, setOpen] = React.useState(false)
  const list = React.useRef<HTMLDivElement>(null)
  if (!places) return at ? <div className="-mb-2 flex h-8 items-center font-medium wrap-anywhere">{at}</div> : null
  const mine = places.find((p) => p.at === at)
  const name = mine ? placeTitle(mine) : at
  const line = mine && placeLine(mine)
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <Button ref={trigger} variant="ghost" className="-mb-3 -ml-2.5 max-w-full self-start px-2.5 has-[>svg]:px-2.5" aria-label={`Docker on ${name}${line ? `, ${line}` : ""}. Switch`}>
          <Light tone={mine ? placeState(mine).tone : "idle"} />
          <span className="truncate font-medium">{name}</span>
          {line && <span className="truncate font-normal text-muted-foreground max-sm:hidden">{line}</span>}
          <ChevronsUpDownIcon className="text-muted-foreground" />
        </Button>
      </PopoverTrigger>
      <PopoverContent
        align="start"
        className="w-88 max-w-[calc(100vw-2rem)] p-0"
        onOpenAutoFocus={(e) => {
          e.preventDefault()
          list.current?.querySelector<HTMLElement>("[data-focus]")?.focus()
        }}
      >
        <div ref={list}>
          <Places places={places} at={at} onDone={() => setOpen(false)} />
        </div>
      </PopoverContent>
    </Popover>
  )
}

const add = "add a server"

function Places({ places, at, onDone }: { places: PlaceInfo[]; at: string; onDone: () => void }) {
  const [query, setQuery] = React.useState("")
  const search = places.length >= manyPlaces
  const shown = findPlaces(places, query)
  const hrefOf = (to: string) => (to === at ? window.location.pathname + window.location.search : switched(window.location.pathname, window.location.search, to))
  const pick = (id: string) => {
    onDone()
    if (id === add) setSearchParams({ new: "server", host: undefined, like: undefined })
    else {
      picked = id !== `=${at}`
      navigate(hrefOf(id.slice(1)))
      window.scrollTo(0, 0)
    }
  }
  // A place's name may be anything, so it is told from "add".
  const { active, keys, list, option } = useListKeys([...shown.map((p) => `=${p.at}`), add], `=${at}`, pick)
  const look = (id: string) => cn("flex min-h-9 cursor-default items-center gap-2.5 rounded-sm px-2 py-1.5 outline-none", id === active && "bg-accent text-accent-foreground")
  return (
    <>
      {search && (
        <div className="flex items-center gap-2 border-b px-3">
          <SearchIcon aria-hidden className="size-4 shrink-0 text-muted-foreground" />
          <input data-focus role="combobox" aria-expanded="true" aria-label="Search places" placeholder="Search" value={query} onChange={(e) => setQuery(e.target.value)} className="h-10 w-full bg-transparent text-sm outline-none placeholder:text-muted-foreground" autoComplete="off" spellCheck={false} {...keys} />
        </div>
      )}
      <div {...list} aria-label="Where Docker runs" className="rounded-md p-1 text-sm outline-none" {...(!search && { ...keys, "data-focus": true, tabIndex: 0 })}>
        {/* Only the places scroll: adding one stays in sight. */}
        <div role="presentation" tabIndex={-1} className="-m-1 max-h-[min(22rem,50vh)] overflow-y-auto p-1">
          {shown.map((p) => {
            const id = `=${p.at}`
            return (
              <Link
                key={id}
                {...option(id)}
                href={hrefOf(p.at)}
                tabIndex={-1}
                aria-selected={p.at === at}
                className={look(id)}
                onClick={(e) => {
                  onDone()
                  picked = plainClick(e) && p.at !== at
                }}
              >
                <Light tone={placeState(p).tone} />
                <span className="min-w-0 flex-1">
                  <span className="block truncate font-medium">{placeTitle(p)}</span>
                  <span className="block truncate text-xs text-muted-foreground">{placeLine(p) || placeState(p).word}</span>
                </span>
                {p.at === at && <CheckIcon aria-hidden className="size-4 shrink-0" />}
              </Link>
            )
          })}
          {shown.length === 0 && <p className="px-2 py-3 text-muted-foreground">No place has this name</p>}
        </div>
        <div role="presentation" className="-mx-1 my-1 h-px bg-border" />
        <div {...option(add)} aria-selected={false} className={look(add)} onClick={() => pick(add)}>
          <PlusIcon aria-hidden className="-mx-1 size-4 shrink-0 text-muted-foreground" />
          Add a server…
        </div>
      </div>
    </>
  )
}
