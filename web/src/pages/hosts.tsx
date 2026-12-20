import * as React from "react"
import {
  ArrowDownIcon,
  ArrowUpDownIcon,
  ArrowUpIcon,
  CopyIcon,
  EllipsisIcon,
  LinkIcon,
  PencilIcon,
  PlusIcon,
  SearchIcon,
  TerminalIcon,
  Trash2Icon,
  TriangleAlertIcon,
  XIcon,
} from "lucide-react"
import { toast } from "sonner"

import { Alert, AlertAction, AlertDescription, AlertTitle } from "@/components/ui/alert"
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Card, CardContent } from "@/components/ui/card"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty"
import { Field, FieldDescription, FieldError, FieldGroup, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Select, SelectContent, SelectGroup, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { Sheet, SheetContent, SheetDescription, SheetFooter, SheetHeader, SheetTitle } from "@/components/ui/sheet"
import { Skeleton } from "@/components/ui/skeleton"
import { Spinner } from "@/components/ui/spinner"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group"
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip"
import { api, ApiError, type Confirm, type HostStatus, type HostsResponse, type Key } from "@/lib/api"
import { plural, sentence } from "@/lib/format"
import { findAnyKey, hostsUsing, keyIDOf, keyOf, keyPath, keysKeys } from "@/lib/keys"
import type { KeyList } from "@/lib/keys-api"
import { Link, setSearchParams, useSearchParam } from "@/lib/router"
import { type Poll } from "@/lib/use-poll"
import { useQuery } from "@/lib/use-query"


function fileName(path: string) {
  return path.split("/").pop() ?? path
}

function address(h: HostStatus) {
  const host = h.hostname || h.name
  return h.port && h.port !== 22 ? `${host}:${h.port}` : host
}

type SortKey = "name" | "address" | "user"
type Source = "all" | "config" | "ferrybox"

function SortHead({
  k,
  sort,
  onSort,
  children,
  className,
}: {
  className?: string
  k: SortKey
  sort: { key: SortKey; desc: boolean }
  onSort: (k: SortKey) => void
  children: React.ReactNode
}) {
  const Icon = sort.key !== k ? ArrowUpDownIcon : sort.desc ? ArrowDownIcon : ArrowUpIcon
  return (
    <TableHead
      className={className}
      aria-sort={sort.key !== k ? undefined : sort.desc ? "descending" : "ascending"}
    >
      <Button variant="ghost" size="sm" className="-ml-2.5" onClick={() => onSort(k)}>
        {children}
        <Icon data-icon="inline-end" />
      </Button>
    </TableHead>
  )
}

// copyText uses the Clipboard API, or a hidden textarea where the browser
// refuses it (an http page, an embedded browser).
async function copyText(text: string) {
  try {
    await navigator.clipboard.writeText(text)
    return true
  } catch {
    const ta = document.createElement("textarea")
    ta.value = text
    ta.setAttribute("readonly", "")
    ta.style.position = "fixed"
    ta.style.opacity = "0"
    document.body.appendChild(ta)
    ta.select()
    const ok = document.execCommand("copy")
    ta.remove()
    return ok
  }
}

async function copySSH(name: string) {
  if (await copyText(`ssh ${name}`)) toast.success(`Copied ssh ${name}`)
  else toast.error("The browser did not allow copying.", { description: `The command is: ssh ${name}` })
}

// The daemon's checks (internal/sshm: plainWord, validAddr), so the form can
// say what is wrong before it sends. The daemon checks again either way.
// ssh puts the name, address and user into shell-run lines of the user's own
// config, so these stay plain: none may start with - or ".".
function plainWord(s: string, extra: string, max: number) {
  if (s === "" || s.length > max || s[0] === "-" || s[0] === ".") return false
  for (const c of s) {
    if (!/[A-Za-z0-9]/.test(c) && !extra.includes(c)) return false
  }
  return true
}

function nameProblem(s: string) {
  if (s === "") return undefined
  return plainWord(s, "._-", 253)
    ? undefined
    : "Use letters, digits and . _ - only, not starting with - or a dot."
}

function addressProblem(s: string) {
  if (s === "") return undefined
  // An IPv6 address; the daemon parses it properly.
  if (s.includes(":") && /^[0-9A-Fa-f:.]+$/.test(s)) return undefined
  return plainWord(s, "._-", 253)
    ? undefined
    : "Use an IP address or a host name (letters, digits and . _ -), not starting with - or a dot."
}

function userProblem(s: string) {
  if (s === "") return undefined
  return plainWord(s, "._-@+", 255)
    ? undefined
    : "Use letters, digits and . _ - @ + only, not starting with - or a dot."
}

// message is an API error for people: without the "bad request: " the
// daemon puts in front.
function message(e: Error) {
  return sentence(e.message.replace(/^bad request: /i, ""))
}

// HostSheet adds a host to ferrybox's file, or changes one of its hosts.
function HostSheet({
  open,
  onOpenChange,
  editing,
  keys,
  keysError,
  onSaved,
}: {
  open: boolean
  onOpenChange: (open: boolean) => void
  editing?: HostStatus
  keys: Omit<Key, "hosts">[]
  // keysError: the key list did not load, so "no keys" is not known.
  keysError?: string
  onSaved: (name: string, linked: boolean) => void
}) {
  const [name, setName] = React.useState(editing?.name ?? "")
  const [addr, setAddr] = React.useState(editing?.hostname ?? "")
  const [user, setUser] = React.useState(editing?.user ?? "")
  const [port, setPort] = React.useState(editing?.port && editing.port !== 22 ? String(editing.port) : "")
  // The key the host has now: an edit sends it back unless changed, as a
  // PUT without a key removes the host's IdentityFile lines.
  const current = editing && (keyOf(editing, keys)?.id ?? keyIDOf(editing))
  const [key, setKey] = React.useState(current ?? "none")
  const [error, setError] = React.useState<string>()
  const [busy, setBusy] = React.useState(false)

  const usable = keys.filter((k) => k.location !== "public-only")
  // The host's own IdentityFile lines that are not a ferrybox key (from
  // `ferrybox hosts add -i FILE` or an edit by hand).
  const otherIdentity = editing && !current && (editing.identity_files?.length ?? 0) > 0
  const portNum = port === "" ? undefined : Number(port)
  const portBad = portNum !== undefined && (!Number.isInteger(portNum) || portNum < 1 || portNum > 65535)
  const nameBad = editing ? undefined : nameProblem(name.trim())
  const addrBad = addressProblem(addr.trim())
  const userBad = userProblem(user.trim())
  const invalid = portBad || !!nameBad || !!addrBad || !!userBad

  const submit = (e: React.FormEvent) => {
    e.preventDefault()
    if (invalid) return
    setBusy(true)
    setError(undefined)
    const body = { address: addr.trim(), user: user.trim() || undefined, port: portNum, key: key === "none" ? undefined : key }
    const call = editing ? api.editHost(editing.name, body) : api.addHost({ name: name.trim(), ...body })
    call.then(
      (r) => {
        onOpenChange(false)
        onSaved(r.host.name, r.link.linked)
      },
      (err: Error) => {
        setBusy(false)
        setError(message(err))
      }
    )
  }

  return (
    <Sheet open={open} onOpenChange={onOpenChange}>
      <SheetContent className="flex flex-col gap-0">
        <form onSubmit={submit} className="flex min-h-0 flex-1 flex-col">
          <SheetHeader>
            <SheetTitle>{editing ? `Edit ${editing.name}` : "Add host"}</SheetTitle>
            <SheetDescription>
              {editing
                ? "Changes its address, user, port and key in ~/.ssh/ferrybox/config. Its other settings stay."
                : "Written to ~/.ssh/ferrybox/config, so ssh <name> connects to it."}
            </SheetDescription>
          </SheetHeader>
          <FieldGroup className="flex-1 overflow-y-auto px-4">
            <Field data-disabled={editing ? true : undefined} data-invalid={!!nameBad || undefined}>
              <FieldLabel htmlFor="host-name">Name</FieldLabel>
              <Input
                id="host-name"
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="vps"
                required
                disabled={!!editing}
                autoComplete="off"
                spellCheck={false}
                aria-invalid={!!nameBad || undefined}
                aria-describedby={nameBad ? "host-name-error" : undefined}
              />
              {nameBad ? (
                <FieldError id="host-name-error">{nameBad}</FieldError>
              ) : (
                <FieldDescription>What you type after ssh. Letters, digits, dots, dashes and underscores.</FieldDescription>
              )}
            </Field>
            <Field data-invalid={!!addrBad || undefined}>
              <FieldLabel htmlFor="host-address">Address</FieldLabel>
              <Input
                id="host-address"
                value={addr}
                onChange={(e) => setAddr(e.target.value)}
                placeholder="203.0.113.7 or vps.example.com"
                required
                autoComplete="off"
                spellCheck={false}
                aria-invalid={!!addrBad || undefined}
                aria-describedby={addrBad ? "host-address-error" : undefined}
              />
              {addrBad && <FieldError id="host-address-error">{addrBad}</FieldError>}
            </Field>
            <div className="grid grid-cols-[1fr_7rem] gap-4">
              <Field data-invalid={!!userBad || undefined}>
                <FieldLabel htmlFor="host-user">User</FieldLabel>
                <Input
                  id="host-user"
                  value={user}
                  onChange={(e) => setUser(e.target.value)}
                  placeholder="your login name"
                  autoComplete="off"
                  spellCheck={false}
                  aria-invalid={!!userBad || undefined}
                  aria-describedby={userBad ? "host-user-error" : undefined}
                />
              </Field>
              <Field data-invalid={portBad || undefined}>
                <FieldLabel htmlFor="host-port">Port</FieldLabel>
                <Input
                  id="host-port"
                  value={port}
                  onChange={(e) => setPort(e.target.value)}
                  placeholder="22"
                  inputMode="numeric"
                  aria-invalid={portBad || undefined}
                  aria-describedby={portBad ? "host-port-error" : undefined}
                />
              </Field>
            </div>
            {userBad && <FieldError id="host-user-error">{userBad}</FieldError>}
            {portBad && <FieldError id="host-port-error">Use a port from 1 to 65535.</FieldError>}
            <Field>
              <FieldLabel htmlFor="host-key">Key</FieldLabel>
              <Select value={key} onValueChange={setKey}>
                <SelectTrigger id="host-key" className="w-full">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectGroup>
                    <SelectItem value="none">No ferrybox key: ssh's own choice</SelectItem>
                    {current && !usable.some((k) => k.id === current) && (
                      <SelectItem value={current}>
                        Key {current} <span className="text-muted-foreground">(this host's)</span>
                      </SelectItem>
                    )}
                    {usable.map((k) => (
                      <SelectItem key={k.id} value={k.id}>
                        {k.name} <span className="text-muted-foreground">{k.type}</span>
                      </SelectItem>
                    ))}
                  </SelectGroup>
                </SelectContent>
              </Select>
              <FieldDescription>
                {otherIdentity && key === "none"
                  ? `Saving with no ferrybox key removes this host's IdentityFile line (${editing.identity_files!.join(", ")}), if it is in ferrybox's file. `
                  : ""}
                {keysError
                  ? `Your keys could not be read (${keysError}), so none are listed here.`
                  : usable.length === 0
                  ? "No ferrybox keys yet: make one with ferrybox keys new."
                  : "With a key, ssh offers only that key, through the ferrybox agent."}
              </FieldDescription>
            </Field>
            {error && (
              <Alert variant="destructive">
                <TriangleAlertIcon />
                <AlertTitle>{editing ? "Not saved" : "Not added"}</AlertTitle>
                <AlertDescription>{error}</AlertDescription>
              </Alert>
            )}
          </FieldGroup>
          <SheetFooter>
            <Button type="submit" disabled={busy || invalid}>
              {busy && <Spinner data-icon="inline-start" />}
              {editing ? "Save" : "Add host"}
            </Button>
          </SheetFooter>
        </form>
      </SheetContent>
    </Sheet>
  )
}

// ConfirmDialog shows what a confirm-token route would do and sends the
// token on yes.
type Pending = { title: string; description: string; action: string; destructive?: boolean; run: () => Promise<void> }

function ConfirmDialog({ pending, onClose }: { pending?: Pending; onClose: () => void }) {
  const [busy, setBusy] = React.useState(false)
  return (
    <AlertDialog open={!!pending} onOpenChange={(o) => !o && !busy && onClose()}>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{pending?.title}</AlertDialogTitle>
          <AlertDialogDescription>{pending?.description}</AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel disabled={busy}>Cancel</AlertDialogCancel>
          <AlertDialogAction
            variant={pending?.destructive ? "destructive" : "default"}
            disabled={busy}
            onClick={(e) => {
              e.preventDefault()
              if (!pending) return
              setBusy(true)
              pending.run().finally(() => {
                setBusy(false)
                onClose()
              })
            }}
          >
            {busy && <Spinner data-icon="inline-start" />}
            {pending?.action}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}

function IncludeBanner({ data, onAsk }: { data: HostsResponse; onAsk: () => void }) {
  const ours = data.hosts.filter((h) => h.source === "ferrybox").length
  if (data.link.problem) {
    return (
      <Alert>
        <TriangleAlertIcon />
        <AlertTitle>ssh reads ferrybox's hosts only in part</AlertTitle>
        <AlertDescription>{sentence(data.link.problem)}</AlertDescription>
      </Alert>
    )
  }
  if (data.link.linked) return null
  return (
    <Alert>
      <LinkIcon />
      <AlertTitle>ssh does not read ferrybox's hosts yet</AlertTitle>
      <AlertDescription>
        {ours > 0 ? `Plain ssh does not know your ${plural(ours, "ferrybox host")} until ` : "Hosts you add here work with plain ssh once "}
        ~/.ssh/config has one Include line for ~/.ssh/ferrybox/config.
      </AlertDescription>
      <AlertAction>
        <Button size="sm" onClick={onAsk}>
          Add the Include line
        </Button>
      </AlertAction>
    </Alert>
  )
}

export function HostsPage({ hosts }: { hosts: Poll<HostsResponse> }) {
  const keysPoll = useQuery<KeyList>(keysKeys.list, { pollMs: 60_000 })
  const keys = React.useMemo(() => keysPoll.data?.keys ?? [], [keysPoll.data])
  // The search and the key filter are in the address (convention 1): a
  // key's page links to the hosts that use it, ?key=<id>.
  const query = useSearchParam("q") ?? ""
  const setQuery = (q: string) => setSearchParams({ q: q || undefined }, { replace: true })
  const keyFilter = useSearchParam("key")
  const filterKey = keyFilter ? findAnyKey(keysPoll.data, keyFilter) : undefined
  const filterKeyName = filterKey ? (filterKey.kind === "key" ? filterKey.key.name : filterKey.found.Path.split("/").pop()) : keyFilter
  const [source, setSource] = React.useState<Source>("all")
  const [sort, setSort] = React.useState<{ key: SortKey; desc: boolean }>({ key: "name", desc: false })
  const [sheet, setSheet] = React.useState<{ open: boolean; editing?: HostStatus; n: number }>({ open: false, n: 0 })
  const [pending, setPending] = React.useState<Pending>()

  const all = React.useMemo(() => (hosts.data?.hosts ?? []).filter((h) => !h.shadowed), [hosts.data])
  const rows = React.useMemo(() => {
    const q = query.trim().toLowerCase()
    const value = (h: HostStatus) => (sort.key === "name" ? h.name : sort.key === "address" ? address(h) : h.user)
    const usingKey = filterKey ? new Set(hostsUsing(filterKey, all).map((h) => h.name)) : undefined
    return all
      .filter((h) => source === "all" || h.source === source)
      .filter((h) => !keyFilter || (usingKey ? usingKey.has(h.name) : keyIDOf(h) === keyFilter))
      .filter(
        (h) =>
          !q ||
          [h.name, h.hostname, h.user, keyOf(h, keys)?.name ?? ""].some((v) => v.toLowerCase().includes(q))
      )
      .sort((a, b) => value(a).localeCompare(value(b)) * (sort.desc ? -1 : 1))
  }, [all, query, source, sort, keys, keyFilter, filterKey])
  const counts = { all: all.length, config: all.filter((h) => h.source === "config").length, ferrybox: all.filter((h) => h.source === "ferrybox").length }

  // The daemon notices a config change on its next file poll (every 2 s), so
  // after a change reload now and once that has passed.
  const reload = () => {
    hosts.refresh()
    window.setTimeout(hosts.refresh, 2500)
  }

  const onSort = (k: SortKey) => setSort((s) => ({ key: k, desc: s.key === k ? !s.desc : false }))

  const fail = (what: string) => (e: Error) => {
    toast.error(what, { description: message(e) })
  }

  // stale: a 409 for a confirmation, i.e. the target changed or the
  // question ran out; the screen then asks once more.
  const stale = (e: Error) => e instanceof ApiError && e.status === 409 && !("confirm" in ((e.body as object | undefined) ?? {}))
  const again = "It changed since you were asked, or the question ran out: confirm once more. "

  const askRemove = (h: HostStatus, retry = false) => {
    api.removeHost(h.name).then((r) => {
      if ("done" in r) {
        reload()
        return
      }
      const c: Confirm = r.confirm
      setPending({
        title: `Remove ${h.name}?`,
        description: `${retry ? again : ""}This takes its Host block out of ~/.ssh/ferrybox/config, so ssh ${h.name} stops working. Its group and saved login go too. Your own ~/.ssh/config is not touched.`,
        action: "Remove",
        destructive: true,
        run: () =>
          api.confirmRemoveHost(h.name, c.confirm).then(
            () => {
              toast.success(`Removed ${h.name}`)
              reload()
            },
            (e: Error) => (stale(e) ? askRemove(h, true) : fail(`${h.name} was not removed`)(e))
          ),
      })
    }, fail(`${h.name} was not removed`))
  }

  const askInclude = (retry = false) => {
    api.addInclude().then((r) => {
      if ("done" in r) {
        reload()
        return
      }
      const c: Confirm = r.confirm
      setPending({
        title: "Add the Include line to ~/.ssh/config?",
        description: `${retry ? again : ""}ferrybox puts “${c.line ?? "Include ~/.ssh/ferrybox/config"}” at the top of ${c.file ?? "~/.ssh/config"}, after copying the file to a backup in ~/.ssh/ferrybox/backups. Nothing else in it changes.`,
        action: "Back up and add",
        run: () =>
          api.confirmAddInclude(c.confirm).then(
            (res) => {
              toast.success("ssh now reads ferrybox's hosts", {
                description: res.backup ? `Backup: ${res.backup}` : "There was no ~/.ssh/config before, so no backup.",
              })
              reload()
            },
            (e: Error) => (stale(e) ? askInclude(true) : fail("The Include line was not added")(e))
          ),
      })
    }, fail("The Include line was not added"))
  }

  return (
    <div className="flex flex-col gap-6">
      <header className="flex flex-wrap items-end justify-between gap-4">
        <div className="flex flex-col gap-1">
          <h1 className="text-3xl font-semibold tracking-tight">Hosts</h1>
          <p className="text-muted-foreground">Everything ssh knows: your ~/.ssh/config, and the hosts ferrybox adds.</p>
        </div>
        <Button onClick={() => setSheet((s) => ({ open: true, n: s.n + 1 }))}>
          <PlusIcon data-icon="inline-start" />
          Add host
        </Button>
      </header>

      {hosts.data && <IncludeBanner data={hosts.data} onAsk={() => askInclude()} />}
      {hosts.data && hosts.error && (
        <Alert variant="destructive">
          <TriangleAlertIcon />
          <AlertTitle>The list may be out of date</AlertTitle>
          <AlertDescription>{sentence(hosts.error.message).replace(/\.?$/, ".")} These are the hosts from the last answer.</AlertDescription>
        </Alert>
      )}
      {hosts.data?.config_error && (
        <Alert variant="destructive">
          <TriangleAlertIcon />
          <AlertTitle>Your SSH config does not parse</AlertTitle>
          <AlertDescription>{sentence(hosts.data.config_error)}. These are the hosts from the last version that did.</AlertDescription>
        </Alert>
      )}

      <Card>
        <CardContent className="flex flex-col gap-4">
          <div className="flex flex-wrap items-center gap-2">
            <div className="relative min-w-48 flex-1">
              <SearchIcon className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" />
              <Input
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                placeholder="Search name, address, user or key"
                className="pl-8"
                aria-label="Search hosts"
              />
            </div>
            <ToggleGroup
              type="single"
              variant="outline"
              size="sm"
              value={source}
              onValueChange={(v) => v && setSource(v as Source)}
              aria-label="Which hosts"
            >
              <ToggleGroupItem value="all">All {counts.all}</ToggleGroupItem>
              <ToggleGroupItem value="config">Yours {counts.config}</ToggleGroupItem>
              <ToggleGroupItem value="ferrybox">ferrybox {counts.ferrybox}</ToggleGroupItem>
            </ToggleGroup>
            {keyFilter && (
              <Button variant="secondary" size="sm" onClick={() => setSearchParams({ key: undefined })} aria-label={`Stop showing only hosts that use ${filterKeyName}`}>
                Key: {filterKeyName}
                <XIcon data-icon="inline-end" />
              </Button>
            )}
          </div>

          {!hosts.data ? (
            hosts.error ? (
              <Alert variant="destructive">
                <TriangleAlertIcon />
                <AlertTitle>Could not read your hosts</AlertTitle>
                <AlertDescription>{sentence(hosts.error.message)}</AlertDescription>
              </Alert>
            ) : (
              <div className="flex flex-col gap-2">
                <Skeleton className="h-9 w-full" />
                <Skeleton className="h-9 w-full" />
                <Skeleton className="h-9 w-full" />
              </div>
            )
          ) : all.length === 0 ? (
            <Empty>
              <EmptyHeader>
                <EmptyMedia variant="icon">
                  <TerminalIcon />
                </EmptyMedia>
                <EmptyTitle>No hosts yet</EmptyTitle>
                <EmptyDescription>Add one, and ssh connects to it by name.</EmptyDescription>
              </EmptyHeader>
              <EmptyContent>
                <Button onClick={() => setSheet((s) => ({ open: true, n: s.n + 1 }))}>
                  <PlusIcon data-icon="inline-start" />
                  Add host
                </Button>
              </EmptyContent>
            </Empty>
          ) : rows.length === 0 ? (
            <Empty>
              <EmptyHeader>
                <EmptyTitle>No hosts match</EmptyTitle>
                <EmptyDescription>
                  {keyFilter && !query.trim()
                    ? `No host logs in with ${filterKeyName}${source === "all" ? "" : source === "config" ? " in your config" : " in ferrybox's file"}.`
                    : query.trim()
                    ? `Nothing matches “${query.trim()}” in ${source === "all" ? "any host" : source === "config" ? "your hosts" : "ferrybox's hosts"}.`
                    : source === "config"
                      ? "Your ~/.ssh/config has no hosts."
                      : "ferrybox has no hosts yet. Add one, and ssh connects to it by name."}
                </EmptyDescription>
              </EmptyHeader>
              <EmptyContent>
                <Button
                  variant="outline"
                  onClick={() => {
                    setSearchParams({ q: undefined, key: undefined })
                    setSource("all")
                  }}
                >
                  {query.trim() && !keyFilter ? "Clear search" : "Show all hosts"}
                </Button>
              </EmptyContent>
            </Empty>
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <SortHead k="name" sort={sort} onSort={onSort}>
                    Host
                  </SortHead>
                  <SortHead k="address" sort={sort} onSort={onSort} className="hidden lg:table-cell">
                    Address
                  </SortHead>
                  <SortHead k="user" sort={sort} onSort={onSort} className="hidden lg:table-cell">
                    User
                  </SortHead>
                  <TableHead className="hidden lg:table-cell">Key</TableHead>
                  <TableHead className="w-0">
                    <span className="sr-only">Actions</span>
                  </TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {rows.map((h) => {
                  const k = keyOf(h, keys)
                  const ours = h.source === "ferrybox"
                  return (
                    <TableRow key={h.name}>
                      <TableCell className="font-medium">
                        <span className="flex items-center gap-2">
                          {h.name}
                          <Tooltip>
                            <TooltipTrigger asChild>
                              <Badge variant={ours ? "default" : "secondary"}>{ours ? "ferrybox" : "yours"}</Badge>
                            </TooltipTrigger>
                            <TooltipContent>
                              {ours ? "In ~/.ssh/ferrybox/config: ferrybox can edit it" : "In your config: ferrybox only reads it"} (
                              {fileName(h.file)}:{h.line})
                            </TooltipContent>
                          </Tooltip>
                        </span>
                        <span className="block max-w-[55vw] truncate font-mono text-xs font-normal text-muted-foreground lg:hidden">{address(h)}</span>
                      </TableCell>
                      <TableCell className="hidden font-mono text-xs lg:table-cell">{address(h)}</TableCell>
                      <TableCell className="hidden text-muted-foreground lg:table-cell">{h.user}</TableCell>
                      <TableCell className="hidden lg:table-cell">
                        {k ? (
                          <Tooltip>
                            <TooltipTrigger asChild>
                              <Link href={keyPath(k.id)} className="underline-offset-4 hover:underline">
                                {k.name}
                              </Link>
                            </TooltipTrigger>
                            <TooltipContent>
                              {k.type} · {k.fingerprint}
                            </TooltipContent>
                          </Tooltip>
                        ) : h.identity_files?.length ? (
                          <Tooltip>
                            <TooltipTrigger asChild>
                              <span className="cursor-default font-mono text-xs text-muted-foreground">
                                {fileName(h.identity_files[0])}
                                {h.identity_files.length > 1 && ` +${h.identity_files.length - 1}`}
                              </span>
                            </TooltipTrigger>
                            <TooltipContent>{h.identity_files.join(", ")}</TooltipContent>
                          </Tooltip>
                        ) : (
                          <span className="text-muted-foreground">ssh's default</span>
                        )}
                      </TableCell>
                      <TableCell>
                        <div className="flex items-center justify-end gap-1">
                          <Tooltip>
                            <TooltipTrigger asChild>
                              <Button variant="ghost" size="icon-sm" className="hidden sm:inline-flex" aria-label={`Copy ssh ${h.name}`} onClick={() => copySSH(h.name)}>
                                <CopyIcon />
                              </Button>
                            </TooltipTrigger>
                            <TooltipContent>Copy ssh {h.name}</TooltipContent>
                          </Tooltip>
                          <DropdownMenu>
                            <DropdownMenuTrigger asChild>
                              <Button variant="ghost" size="icon-sm" aria-label={`More for ${h.name}`}>
                                <EllipsisIcon />
                              </Button>
                            </DropdownMenuTrigger>
                            <DropdownMenuContent align="end" className="w-auto min-w-44 max-w-64">
                              <DropdownMenuGroup>
                                <DropdownMenuItem onSelect={() => copySSH(h.name)}>
                                  <CopyIcon />
                                  Copy ssh {h.name}
                                </DropdownMenuItem>
                              </DropdownMenuGroup>
                              <DropdownMenuSeparator />
                              <DropdownMenuGroup>
                                <DropdownMenuItem disabled={!ours} onSelect={() => setSheet((s) => ({ open: true, editing: h, n: s.n + 1 }))}>
                                  <PencilIcon />
                                  Edit
                                </DropdownMenuItem>
                                <DropdownMenuItem variant="destructive" disabled={!ours} onSelect={() => askRemove(h)}>
                                  <Trash2Icon />
                                  Remove
                                </DropdownMenuItem>
                              </DropdownMenuGroup>
                              {!ours && (
                                <p className="px-2 py-1.5 text-xs text-muted-foreground">
                                  In your own config: edit it there.
                                </p>
                              )}
                            </DropdownMenuContent>
                          </DropdownMenu>
                        </div>
                      </TableCell>
                    </TableRow>
                  )
                })}
              </TableBody>
            </Table>
          )}
        </CardContent>
      </Card>

      <HostSheet
        key={sheet.n}
        open={sheet.open}
        editing={sheet.editing}
        keys={keys}
        keysError={keysPoll.data ? undefined : keysPoll.error?.message}
        onOpenChange={(open) => setSheet((s) => ({ ...s, open }))}
        onSaved={(name, linked) => {
          toast.success(sheet.editing ? `Saved ${name}` : `Added ${name}`, {
            description: linked ? `ssh ${name} connects to it.` : "Plain ssh sees it once the Include line is added.",
          })
          reload()
        }}
      />
      <ConfirmDialog pending={pending} onClose={() => setPending(undefined)} />
    </div>
  )
}
