// The search box (Cmd-K): every host, tunnel, sign-in, backup and key by
// name, the pages, and the actions.

import * as React from "react"
import { cn } from "cn"
import { ArchiveIcon, CableIcon, CloudIcon, FlaskConicalIcon, KeyRoundIcon, PlusIcon, SearchIcon, ServerIcon, type LucideIcon } from "lucide-react"

import { Dialog, DialogContent, DialogDescription, DialogTitle } from "@/components/ui/dialog"
import { rankCommands, type CommandItem } from "@/lib/commands"
import { forwardHref } from "@/lib/links"
import { allPages, pageFor } from "@/lib/nav"

import { State } from "./bits"
import { useOpen } from "./dialogs"
import { proposed } from "./proposed"
import { to, useGo } from "./route"
import { backupApps, hostTone, hostWords, servers, signIns, tunnelList, tunnelTarget, tunnelTone, tunnelWords, useWorld, type Tone } from "./world"

type Found = CommandItem & { tone?: Tone; words?: string }

export function Finder({ open, onClose }: { open: boolean; onClose: () => void }) {
  return (
    <Dialog open={open} onOpenChange={(o) => !o && onClose()}>
      <DialogContent showCloseButton={false} className="top-[12vh] translate-y-0 gap-0 overflow-hidden p-0 sm:max-w-xl">
        <DialogTitle className="sr-only">Search</DialogTitle>
        <DialogDescription className="sr-only">Type a name. Arrow keys move, Enter opens, Escape closes.</DialogDescription>
        {open && <Results onClose={onClose} />}
      </DialogContent>
    </Dialog>
  )
}

function Results({ onClose }: { onClose: () => void }) {
  const w = useWorld()
  const go = useGo()
  const dialog = useOpen()
  const [query, setQuery] = React.useState("")
  const [active, setActive] = React.useState(0)
  const list = React.useRef<HTMLDivElement>(null)

  const item = (group: string, icon: LucideIcon, label: string, run: () => void, more: Partial<Found> = {}): Found => ({ id: `${group}:${label}`, group, icon, label, run, ...more })
  const items: Found[] = [
    ...servers(w).map((h) => item("Hosts", ServerIcon, h.name, () => go(to.server(h.name)), { tone: hostTone(h), words: hostWords(h, w), keywords: [h.hostname, h.user, h.group ?? ""] })),
    ...signIns(w).map((s) => item("AWS", CloudIcon, s.session.name, () => go(to.signIn(s.session.name)), { tone: s.tone, words: s.words, keywords: ["sign in", ...s.profiles.map((p) => p.profile)] })),
    ...backupApps(w).map((a) => item("Backups", ArchiveIcon, a.name, () => go(to.backup(a.name)), { tone: a.tone, words: a.words, keywords: ["backup", "restore"] })),
    ...tunnelList(w).map((f) => item("Tunnels", CableIcon, `${f.bindPort} to ${tunnelTarget(f).name}`, () => go(forwardHref(f)), { id: `tunnel:${f.id}`, tone: tunnelTone(f), words: tunnelWords(f, w.now), keywords: ["port"] })),
    ...(w.keys.data?.keys ?? []).map((k) => item("Keys", KeyRoundIcon, k.name, () => go(to.key(k.id)))),
    item("Do", PlusIcon, "New tunnel", () => dialog({ kind: "tunnel" }), { keywords: ["forward", "port"] }),
    item("Do", PlusIcon, "Add a host", () => dialog({ kind: "server" }), { keywords: ["server", "ssh"] }),
    ...signIns(w).map((s) => item("Do", CloudIcon, `Sign in to AWS ${s.session.name}`, () => dialog({ kind: "sign-in", session: s.session.name }), { keywords: ["sso", "login"] })),
    ...allPages.map((p) => item("Pages", p.icon, p.parent ? `${pageFor(p.parent)?.title}: ${p.title}` : p.title, () => go(p.path), { id: `page:${p.path}`, keywords: p.keywords })),
    ...proposed.map((p) => item("Proposed", FlaskConicalIcon, p.title, () => go(to.proposed(p.id)), { id: `proposed:${p.id}` })),
  ]
  const groups = rankCommands(items, query, { limit: 30, emptyLimit: 60 }) as { group: string; items: Found[] }[]
  const flat = groups.flatMap((g) => g.items)
  const at = Math.min(active, Math.max(0, flat.length - 1))
  React.useEffect(() => {
    list.current?.querySelector(`[data-at="${at}"]`)?.scrollIntoView({ block: "nearest" })
  }, [at])
  const pick = (i: Found | undefined) => {
    if (!i) return
    onClose()
    i.run?.()
  }
  return (
    <>
      <div className="flex items-center gap-3 border-b border-border px-4">
        <SearchIcon className="size-4 text-muted-foreground" aria-hidden />
        <input
          autoFocus
          role="combobox"
          aria-expanded
          aria-controls="finder-list"
          aria-activedescendant={flat[at] ? `finder-${at}` : undefined}
          aria-label="Search hosts, tunnels, sign-ins, backups and keys"
          placeholder="Search"
          className="h-12 flex-1 bg-transparent text-base outline-none placeholder:text-muted-foreground"
          value={query}
          onChange={(e) => {
            setQuery(e.target.value)
            setActive(0)
          }}
          onKeyDown={(e) => {
            if (e.key === "ArrowDown" || e.key === "ArrowUp") {
              e.preventDefault()
              if (flat.length) setActive((at + (e.key === "ArrowDown" ? 1 : flat.length - 1)) % flat.length)
            } else if (e.key === "Enter") {
              e.preventDefault()
              pick(flat[at])
            }
          }}
        />
      </div>
      <div ref={list} id="finder-list" role="listbox" aria-label="Results" className="max-h-[56vh] overflow-y-auto p-2">
        {flat.length === 0 && <p className="px-2 py-6 text-center text-sm text-muted-foreground">Nothing has that name.</p>}
        {groups.map((g) => (
          <div key={g.group} role="group" aria-label={g.group}>
            <div className="px-2 pt-2 pb-1 text-xs font-medium text-muted-foreground">{g.group}</div>
            {g.items.map((i) => {
              const n = flat.indexOf(i)
              const Icon = i.icon
              return (
                <div
                  key={i.id}
                  id={`finder-${n}`}
                  data-at={n}
                  role="option"
                  aria-selected={n === at}
                  onMouseMove={() => n !== at && setActive(n)}
                  onClick={() => pick(i)}
                  className={cn("flex h-9 cursor-pointer items-center gap-2.5 rounded px-2 text-sm", n === at && "bg-accent")}
                >
                  {Icon && <Icon className="size-4 text-muted-foreground" aria-hidden />}
                  <span className="min-w-0 flex-1 truncate">{i.label}</span>
                  {i.tone && <State tone={i.tone}>{i.words}</State>}
                </div>
              )
            })}
          </div>
        ))}
      </div>
    </>
  )
}
