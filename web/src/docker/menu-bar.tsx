// A picture of the menu bar app (plan section 2), drawn in the page: the real
// one is a Mac app. It holds a quick look and a few actions, nothing else.

import * as React from "react"
import { BatteryFullIcon, ChevronRightIcon, SearchIcon, WifiIcon } from "lucide-react"
import { toast } from "sonner"

import { PageHeader } from "@/components/page"
import { Light } from "@/components/state"
import { Button } from "@/components/ui/button"
import { BrandMark } from "@/components/brand-mark"
import { fullTone, Meter, percent, size } from "@/docker/bits"
import { endAlert, live, restartContainer, setDocker, showDemo, stopContainer, useDocker } from "@/docker/store"
import { Link } from "@/lib/router"
import type { Tone } from "@/lib/tone"

export function MenuBarPage() {
  const s = useDocker()
  const open = live(s) ? s.alerts.filter((a) => !a.ended) : []
  const tone: Tone = s.demo === "loading" || s.demo === "stopped" ? "idle" : !live(s) ? "bad" : open.length > 0 ? "warn" : "ok"
  const says = s.demo === "loading" ? "Looking at Docker" : s.demo === "stopped" ? "Docker is off" : s.demo === "unreachable" ? "Docker can't be reached" : s.demo === "fault" ? "Docker has stopped working" : open.length ? `${open.length} need a look` : "Docker is fine"
  const biggest = [...s.containers].filter((c) => c.state !== "stopped").sort((a, b) => b.mem - a.mem).slice(0, 3)
  return (
    <>
      <PageHeader title="Menu bar" summary="How it looks at the top of your Mac's screen. The real one is a small Mac app." />
      <div className="overflow-hidden rounded-xl border bg-gradient-to-br from-secondary via-muted to-secondary">
        <div className="flex h-7 items-center justify-end gap-4 bg-background/70 px-4 text-xs">
          <span className="relative inline-flex rounded bg-foreground/10 px-1.5 py-0.5"><BrandMark className="size-3.5" />{tone !== "ok" && <Light tone={tone} className="absolute -top-px -right-px size-1.5" />}</span>
          <WifiIcon className="size-3.5" aria-hidden /><BatteryFullIcon className="size-4" aria-hidden /><SearchIcon className="size-3.5" aria-hidden />
          <span className="tabular-nums">Sat 26 Dec 09:41</span>
        </div>
        <div className="flex justify-center px-4 pt-2 pb-12 sm:justify-end sm:pr-16">
          <div className="w-80 max-w-full rounded-xl border bg-popover p-1.5 text-popover-foreground shadow-2xl">
            <div className="flex items-center justify-between gap-3 px-2.5 pt-2 pb-3">
              <span className="flex items-center gap-2 font-medium"><Light tone={tone} />{says}</span>
              {(s.demo === "unreachable" || s.demo === "fault") && <Button size="sm" onClick={() => setDocker({ repairOpen: true })}>Repair</Button>}
              {s.demo === "stopped" && <Button size="sm" onClick={() => showDemo("calm")}>Turn on</Button>}
            </div>
            {live(s) && (
              <dl className="grid grid-cols-3 gap-3 border-t px-2.5 py-3 text-xs">
                {([["Memory", percent(s.vm.memoryUsed, s.vm.memory), size(s.vm.memoryUsed)], ["Processor", s.vm.cpu, `${s.vm.cpu}%`], ["Disk", percent(s.vm.diskUsed, s.vm.disk), size(s.vm.diskUsed)]] as [string, number, string][]).map(([label, p, words]) => (
                  <div key={label}><dt className="text-muted-foreground">{label}</dt><dd className="mt-0.5 mb-1.5 tabular-nums">{words}</dd><Meter value={p} label={label} tone={fullTone(p)} /></div>
                ))}
              </dl>
            )}
            {open.length > 0 && (
              <ul className="border-t py-1.5">
                {open.slice(0, 3).map((a) => (
                  <li key={a.id} className="flex items-center gap-2 rounded-md px-2.5 py-1.5 hover:bg-accent">
                    <Light tone={a.tone} />
                    <Link href={`/docker/alerts/${a.id}`} className="min-w-0 flex-1 truncate">{a.title}</Link>
                    <button type="button" className="shrink-0 rounded text-xs text-muted-foreground outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring" onClick={() => endAlert(a.id, "Quiet for an hour")}>Snooze</button>
                  </li>
                ))}
              </ul>
            )}
            {live(s) && biggest.length > 0 && (
              <ul className="border-t py-1.5">
                <li className="px-2.5 pt-1 pb-0.5 text-xs text-muted-foreground">Most memory</li>
                {biggest.map((c) => (
                  <li key={c.name} className="group flex items-center gap-2 rounded-md px-2.5 py-1.5 focus-within:bg-accent hover:bg-accent">
                    <span className="min-w-0 flex-1 truncate">{c.name}</span>
                    <span className="text-xs text-muted-foreground tabular-nums">{size(c.mem)}</span>
                    <span className="flex gap-2 text-xs">
                      <button type="button" aria-label={`Restart ${c.name}`} className="rounded text-muted-foreground outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring" onClick={() => restartContainer(c.name)}>Restart</button>
                      <button type="button" aria-label={`Stop ${c.name}`} className="rounded text-muted-foreground outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring" onClick={() => stopContainer(c.name)}>Stop</button>
                    </span>
                  </li>
                ))}
              </ul>
            )}
            <ul className="border-t pt-1.5">
              {live(s) && <Item href="/docker/cleanup">Free up space<span className="text-xs text-muted-foreground">14.2 GB</span></Item>}
              <li><button type="button" className="flex w-full items-center rounded-md px-2.5 py-1.5 outline-none hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring" onClick={() => toast.info("The dashboard opens in the browser")}>Open ferrybox</button></li>
            </ul>
          </div>
        </div>
      </div>
      <p className="text-muted-foreground">The mark gets a small light when something needs a look: amber or red, grey while Docker is off. Later the same menu can hold your hosts and tunnels.</p>
    </>
  )
}

function Item({ href, children }: { href: string; children: React.ReactNode }) {
  return (
    <li>
      <Link href={href} className="flex items-center justify-between gap-2 rounded-md px-2.5 py-1.5 outline-none hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring">
        <span className="flex flex-1 items-center justify-between">{children}</span>
        <ChevronRightIcon className="size-4 text-muted-foreground" aria-hidden />
      </Link>
    </li>
  )
}
