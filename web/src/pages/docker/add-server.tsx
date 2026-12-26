// "Add a server" (?new=server on any Docker page, with &host= to begin with
// one): pick one of ssh's hosts, ferrybox looks at its Docker, and adds it
// only when that answers. Whatever is in the way is told with what to do.

import * as React from "react"
import { CheckIcon, PlusIcon, SearchIcon } from "lucide-react"
import { toast } from "sonner"

import { Failed, Reading } from "@/components/page"
import { Command } from "@/components/pull-bits"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Input } from "@/components/ui/input"
import { Spinner } from "@/components/ui/spinner"
import { useListKeys } from "@/hooks/use-list-keys"
import type { HostsResponse, HostStatus } from "@/lib/api"
import { overviewPath } from "@/lib/docker-api"
import { atPlace } from "@/lib/docker-place"
import { addFailure, hostsToAdd, placesApi, placesKey, type AddFailure, type PlaceInfo, type PlaceList } from "@/lib/docker-places"
import { hostsKeys } from "@/lib/hosts"
import { queryCache } from "@/lib/query"
import { Link, navigate, setSearchParams, useSearchParam } from "@/lib/router"
import { usePlaces } from "@/lib/use-places"
import { useQuery } from "@/lib/use-query"
import { cn } from "@/lib/utils"

const newHost = "/ssh/hosts?new=1"

export function AddServer() {
  const open = useSearchParam("new") === "server"
  const asked = useSearchParam("host")
  // Each opening begins anew, with the host it was asked for; that stays while
  // it closes.
  const [shown, setShown] = React.useState({ open, asked, n: 0 })
  if (open !== shown.open) setShown(open ? { open, asked, n: shown.n + 1 } : { ...shown, open })
  const close = () => setSearchParams({ new: undefined, host: undefined }, { replace: true })
  return (
    <Dialog open={open} onOpenChange={(o) => !o && close()}>
      <DialogContent className="max-h-[calc(100svh-2rem)] overflow-y-auto sm:max-w-lg"><AddForm key={shown.n} asked={shown.asked} onClose={close} /></DialogContent>
    </Dialog>
  )
}

function AddForm({ asked, onClose }: { asked?: string; onClose: () => void }) {
  const hosts = useQuery<HostsResponse>(hostsKeys.list)
  const { places } = usePlaces()
  const [picked, setPicked] = React.useState(asked)
  const [looking, setLooking] = React.useState(false)
  const [failed, setFailed] = React.useState<AddFailure>()
  const here = React.useRef(true)
  React.useEffect(() => {
    here.current = true
    return () => void (here.current = false)
  }, [])

  const all = hostsToAdd(hosts.data?.hosts ?? [], places ?? [])
  const choice = all.find((h) => h.host.name === picked)
  const host = choice?.host
  const pick = (name: string) => {
    if (looking) return
    setPicked(name)
    setFailed(undefined)
  }

  // It goes on when this is closed: then a toast tells how it went.
  const add = async (h: HostStatus) => {
    setLooking(true)
    setFailed(undefined)
    try {
      const p = await queryCache.track(placesApi.add(h.name))
      if (queryCache.state<PlaceList>(placesKey).data) queryCache.set<PlaceList>(placesKey, (l) => ({ places: [...l!.places.filter((x: PlaceInfo) => x.at !== p.at), p] }))
      queryCache.invalidate([placesKey])
      const to = atPlace(p.at, overviewPath)
      if (!here.current) return void toast.success(`Added ${p.at} to Docker`, { action: { label: "Open", onClick: () => navigate(to) }, duration: 10_000 })
      toast.success(`Added ${p.at} to Docker`)
      navigate(to)
    } catch (e) {
      const no = addFailure(e, h)
      if (!here.current) return void toast.error(no.title, { description: no.text })
      setLooking(false)
      setFailed(no)
    }
  }

  return (
    <form
      className="flex min-w-0 flex-col gap-5"
      onSubmit={(e) => {
        e.preventDefault()
        if (choice?.added) navigate(atPlace(choice.host.name, overviewPath))
        else if (host && !looking) void add(host)
      }}
    >
      <DialogHeader>
        <DialogTitle>Add a server</DialogTitle>
        <DialogDescription>ferrybox reaches its Docker over ssh, as you log in there. Nothing is installed on the server, and no port is opened.</DialogDescription>
      </DialogHeader>
      {!hosts.data ? (
        hosts.error ? (
          <Failed title="Could not read your ssh hosts" error={hosts.error} onRetry={() => void hosts.refresh()} />
        ) : (
          <Reading what="your ssh hosts" rows={3} />
        )
      ) : all.length === 0 ? (
        <p className="text-muted-foreground">There is no ssh host yet. Add the server there first, then come back.</p>
      ) : (
        <Hosts hosts={hosts.data.hosts} places={places ?? []} picked={picked} disabled={looking} onPick={pick} />
      )}
      {asked && hosts.data && picked === asked && !host && <p role="alert">There is no ssh host named {asked} that can have a Docker.</p>}
      {looking && host && (
        <p role="status" className="flex items-start gap-2 text-muted-foreground">
          <Spinner className="mt-0.5" />
          <span className="min-w-0 wrap-anywhere">Logging in to {host.name} and looking at its Docker. You can close this, it goes on.</span>
        </p>
      )}
      {failed && <WhatNow no={failed} />}
      <DialogFooter className="sm:justify-between">
        <Button asChild variant="ghost" className="text-muted-foreground sm:-ml-2.5">
          <Link href={newHost}>
            <PlusIcon data-icon="inline-start" />
            New ssh host
          </Link>
        </Button>
        <div className="flex flex-col-reverse gap-2 sm:flex-row">
          <Button type="button" variant="outline" onClick={onClose}>
            {looking ? "Close" : "Cancel"}
          </Button>
          <Button type="submit" disabled={!host || looking} className="max-w-full sm:max-w-56">
            <span className="truncate">{!host ? "Add" : choice?.added ? `Open ${host.name}` : failed ? "Try again" : `Add ${host.name}`}</span>
          </Button>
        </div>
      </DialogFooter>
    </form>
  )
}

function Hosts({ hosts, places, picked, disabled, onPick }: { hosts: HostStatus[]; places: PlaceInfo[]; picked?: string; disabled: boolean; onPick: (name: string) => void }) {
  const [query, setQuery] = React.useState("")
  const shown = hostsToAdd(hosts, places, query)
  const { active, keys, list, option } = useListKeys(
    shown.map((h) => h.host.name),
    picked,
    onPick
  )
  return (
    <div className="flex min-w-0 flex-col gap-2">
      <div className="relative">
        <SearchIcon aria-hidden className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" />
        <Input autoFocus role="combobox" aria-expanded="true" aria-label="Search your ssh hosts" placeholder="Search your ssh hosts" autoComplete="off" spellCheck={false} className="pl-8" value={query} onChange={(e) => setQuery(e.target.value)} {...keys} />
      </div>
      <div {...list} aria-label="ssh hosts" className="max-h-56 overflow-y-auto rounded-md border p-1 text-sm">
        {shown.map(({ host: h, added }) => {
          const on = h.name === picked
          return (
            <div key={h.name} {...option(h.name)} aria-selected={on} aria-disabled={disabled} onClick={() => onPick(h.name)} className={cn("flex min-h-9 cursor-default items-center gap-3 rounded-sm px-2 py-1.5", h.name === active && "bg-accent text-accent-foreground", disabled && "opacity-60")}>
              <CheckIcon aria-hidden className={cn("size-4 shrink-0", !on && "invisible")} />
              <span className="min-w-0 flex-1">
                <span className="block truncate font-medium">{h.name}</span>
                <span className="block truncate text-xs text-muted-foreground">{[h.user, h.hostname].filter(Boolean).join("@")}</span>
              </span>
              {added && <span className="shrink-0 text-xs text-muted-foreground">Added</span>}
            </div>
          )
        })}
        {shown.length === 0 && <p className="px-2 py-3 text-muted-foreground">No host matches</p>}
      </div>
    </div>
  )
}

function WhatNow({ no }: { no: AddFailure }) {
  return (
    <div role="alert" className="flex min-w-0 flex-col gap-2 border-l-3 border-bad bg-bad-soft px-4 py-3">
      <p className="font-medium wrap-anywhere">{no.title}</p>
      <p className="wrap-anywhere text-muted-foreground">{no.text}</p>
      {no.command && <Command text={no.command} />}
      {no.said && no.said !== no.text && <p className="font-mono text-xs wrap-anywhere text-muted-foreground">{no.said}</p>}
      {no.link && (
        <Button asChild variant="outline" size="sm" className="self-start">
          <Link href={no.link.href}>{no.link.label}</Link>
        </Button>
      )}
    </div>
  )
}

