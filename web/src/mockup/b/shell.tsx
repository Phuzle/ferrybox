// Direction B's frame: the column lists your own places, not ferrybox's
// features: this Mac, each server, each AWS sign-in, with how each is. On a
// phone the first screen is that list, and every place leads back to it.

import * as React from "react"
import { cn } from "cn"
import { ArchiveIcon, CableIcon, CloudIcon, KeyRoundIcon, LaptopIcon, LayoutListIcon, PlusIcon, SearchIcon, ServerIcon, SlidersHorizontalIcon, type LucideIcon } from "lucide-react"

import { BrandMark } from "@/components/brand-mark"
import { isMac } from "@/components/header-actions"

import { toneIcon, toneText } from "../bits"
import { useOpen } from "../dialogs"
import { proposed } from "../proposed"
import { Go, to, useRoute } from "../route"
import { hostTone, hostWords, needs, servers, signIns, tunnelList, tunnelTone, useWorld, type Tone } from "../world"

export function Shell({ children }: { children: React.ReactNode }) {
  const open = useOpen()
  return (
    <div className="flex min-h-[calc(100svh-2.5rem)]">
      <aside className="sticky top-10 hidden h-[calc(100svh-2.5rem)] w-64 shrink-0 flex-col border-r border-border bg-card md:flex">
        <div className="flex h-14 shrink-0 items-center gap-2 px-4">
          <BrandMark className="size-6" />
          <span className="font-semibold">ferrybox</span>
        </div>
        <button
          type="button"
          onClick={() => open({ kind: "find" })}
          className="mx-3 mb-2 flex h-9 shrink-0 cursor-pointer items-center gap-2 rounded border border-input bg-background px-2.5 text-sm text-muted-foreground outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring"
        >
          <SearchIcon className="size-4" aria-hidden />
          <span className="flex-1 text-left">Find a place</span>
          <kbd className="text-xs">{isMac ? "⌘K" : "Ctrl K"}</kbd>
        </button>
        <Places />
      </aside>
      <div className="flex min-w-0 flex-1 flex-col">
        <header className="sticky top-10 z-30 flex h-13 items-center gap-1 border-b border-border bg-card px-3 md:hidden">
          <Go to={to.home} className="flex h-10 items-center gap-2 rounded px-1 font-semibold outline-none focus-visible:ring-2 focus-visible:ring-ring">
            <BrandMark className="size-6" />
            All places
          </Go>
          <span className="flex-1" />
          <button type="button" aria-label="Find a place" onClick={() => open({ kind: "find" })} className="grid size-10 cursor-pointer place-items-center rounded outline-none focus-visible:ring-2 focus-visible:ring-ring">
            <SearchIcon className="size-5" aria-hidden />
          </button>
          <Go to={to.settings} aria-label="Settings" className="grid size-10 place-items-center rounded outline-none focus-visible:ring-2 focus-visible:ring-ring">
            <SlidersHorizontalIcon className="size-5" aria-hidden />
          </Go>
        </header>
        <main id="content" tabIndex={-1} className="flex-1 outline-none">
          {children}
        </main>
      </div>
    </div>
  )
}

function Places() {
  const w = useWorld()
  const open = useOpen()
  const groups = new Map<string, ReturnType<typeof servers>>()
  for (const h of servers(w)) groups.set(h.group ?? "Other", [...(groups.get(h.group ?? "Other") ?? []), h])
  const count = needs(w).length
  const on = tunnelList(w).filter((f) => tunnelTone(f) === "ok").length
  return (
    <nav aria-label="Places" className="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto px-2 pt-1 pb-4">
      <ul>
        <Item to={to.home} icon={LayoutListIcon} label="All places" end={count > 0 ? `${count} need you` : undefined} />
      </ul>
      <Group title="This Mac" icon={LaptopIcon}>
        <Item to={to.tunnels} icon={CableIcon} label="Open ports" end={w.tunnels.data ? String(on) : undefined} />
        <Item to={to.backups} icon={ArchiveIcon} label="Stored backups" end={w.apps.data ? String(w.apps.data.tenants.length) : undefined} under="/backups/" />
        <Item to={to.keys} icon={KeyRoundIcon} label="Keys" end={w.keys.data ? String(w.keys.data.keys.length) : undefined} />
      </Group>
      <Group title="Servers" icon={ServerIcon} to={to.servers} add={{ label: "Add a server", run: () => open({ kind: "server" }) }}>
        {w.hosts.loading && <Note>Reading…</Note>}
        {w.hosts.error && !w.hosts.data && <Note>Could not read them</Note>}
        {w.hosts.data && groups.size === 0 && <Note>None yet</Note>}
        {[...groups].flatMap(([group, hosts]) => [
          groups.size > 1 && (
            <li key={`g-${group}`} className="px-2 pt-2.5 pb-1 text-xs text-muted-foreground first:pt-1.5">
              {group[0].toUpperCase() + group.slice(1)}
            </li>
          ),
          ...hosts.map((h) => <Item key={h.name} to={to.server(h.name)} tone={hostTone(h)} label={h.name} end={hostWords(h, w).replace(/^(Up|Slow), /, "").replace(/^Down for /, "down ").toLowerCase()} />),
        ])}
      </Group>
      <Group title="AWS" icon={CloudIcon} to={to.aws}>
        {w.signIns.loading && <Note>Reading…</Note>}
        {w.signIns.error && !w.signIns.data && <Note>Could not read them</Note>}
        {w.signIns.data?.sessions.length === 0 && <Note>None yet</Note>}
        {signIns(w).map((s) => (
          <Item key={s.session.name} to={to.signIn(s.session.name)} tone={s.tone} label={s.session.name} end={s.words.toLowerCase().replace(/ago$/, "").replace(/ left$/, "")} />
        ))}
      </Group>
      {proposed.length > 0 && (
        <Group title="Proposed">
          {proposed.map((p) => (
            <Item key={p.id} to={to.proposed(p.id)} icon={p.icon} label={p.title} dashed />
          ))}
        </Group>
      )}
      <ul className="mt-auto">
        <Item to={to.settings} icon={SlidersHorizontalIcon} label="Settings" />
      </ul>
    </nav>
  )
}

const Note = ({ children }: { children: React.ReactNode }) => <li className="px-2 py-1 text-sm text-muted-foreground">{children}</li>

function Group({ title, icon: Icon, to: path, add, children }: { title: string; icon?: LucideIcon; to?: string; add?: { label: string; run: () => void }; children: React.ReactNode }) {
  const id = React.useId()
  const name = (
    <>
      {Icon && <Icon className="size-3.5" aria-hidden />}
      {title}
    </>
  )
  const look = "flex items-center gap-1.5 text-[13px] font-semibold"
  return (
    <section aria-labelledby={id}>
      <div className="flex h-7 items-center justify-between px-2">
        <h2 id={id}>
          {path ? (
            <Go to={path} className={cn(look, "rounded underline-offset-4 outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring")}>
              {name}
            </Go>
          ) : (
            <span className={look}>{name}</span>
          )}
        </h2>
        {add && (
          <button type="button" aria-label={add.label} title={add.label} onClick={add.run} className="grid size-6 cursor-pointer place-items-center rounded text-muted-foreground outline-none hover:bg-accent hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring">
            <PlusIcon className="size-4" aria-hidden />
          </button>
        )}
      </div>
      <ul>{children}</ul>
    </section>
  )
}

function Item({ to: path, icon, tone, label, end, under, dashed }: { to: string; icon?: LucideIcon; tone?: Tone; label: string; end?: string; under?: string; dashed?: boolean }) {
  const here = useRoute().path
  const current = here === path || decodeURIComponent(here) === decodeURIComponent(path) || (!!under && here.startsWith(under))
  const Icon = icon ?? toneIcon[tone ?? "idle"]
  return (
    <li>
      <Go
        to={path}
        aria-current={current ? "page" : undefined}
        className={cn(
          "flex h-8 items-center gap-2 rounded px-2 text-sm outline-none hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring",
          current && "bg-hull text-hull-foreground hover:bg-hull",
          dashed && !current && "border border-dashed border-input"
        )}
      >
        <Icon className={cn("size-4 shrink-0", !current && (tone ? toneText[tone] : "text-muted-foreground"))} aria-hidden />
        <span className="min-w-0 flex-1 truncate font-medium">{label}</span>
        {end && <span className={cn("shrink-0 text-xs tabular-nums", current ? "text-hull-muted" : tone === "bad" || tone === "warn" ? toneText[tone] : "text-muted-foreground")}>{end}</span>}
      </Go>
    </li>
  )
}
