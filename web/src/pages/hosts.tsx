import * as React from "react"
import {
  ArrowDownIcon,
  ArrowUpDownIcon,
  ArrowUpIcon,
  CheckIcon,
  CopyIcon,
  EllipsisIcon,
  PanelBottomIcon,
  KeyRoundIcon,
  LinkIcon,
  PencilIcon,
  PlusIcon,
  SearchIcon,
  ServerCogIcon,
  TerminalIcon,
  ServerIcon,
  Trash2Icon,
  TriangleAlertIcon,
  XIcon,
} from "lucide-react"
import { toast } from "sonner"

import { UseCells, UseHeads, UseLine } from "@/components/host-use"
import { EmptyPage, Learn, LearnMore } from "@/components/learn"
import { Failed, PageHeader, Reading, ShowRest } from "@/components/page"
import { State, Why, healthLabel, healthTone } from "@/components/state"
import { keepInDock } from "@/components/terminal-dock"
import { answerText } from "@/lib/history"
import { answerMs, byHealth, shownHealth } from "@/lib/overview"
import { folded } from "@/lib/tone"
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
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyTitle } from "@/components/ui/empty"
import { Field, FieldDescription, FieldError, FieldGroup, FieldLabel, FieldLegend, FieldSet } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Select, SelectContent, SelectGroup, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { Spinner } from "@/components/ui/spinner"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group"
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip"
import { useAsked } from "@/hooks/use-asked"
import { useSSHFolder } from "@/hooks/use-ssh-folder"
import { copyText, runAction } from "@/lib/actions"
import { api, ApiError, type Confirm, type HostStatus, type HostsResponse } from "@/lib/api"
import { plural, sentence } from "@/lib/format"
import { address, addressProblem, copySSH, editRequest, fileName, findHost, hostPath, hostsKeys, invalidateHostsSoon, nameProblem, openTerminal, sameLogin, suggestKeyName, userProblem } from "@/lib/hosts"
import { findAnyKey, hostsUsing, keyIDOf, keyOf, keyPath, keysKeys, typeLabel } from "@/lib/keys"
import { keysApi, type KeyDetail, type KeyJob, type KeyList, type KeyType } from "@/lib/keys-api"
import { monitored, monitorKeys, type MonitorList } from "@/lib/monitor"
import { queryCache } from "@/lib/query"
import { canSetUp, setupPath } from "@/lib/server-setup"
import { Link, navigate, rowLink, setSearchParams, useSearchParam } from "@/lib/router"
import { removeHostPath, removeIncludePath, undoIf, type Undo } from "@/lib/undo"
import { terminals } from "@/lib/terminals"
import { useQuery } from "@/lib/use-query"
import { cn } from "@/lib/utils"
import { JobStatus, message, storeWords, toastInstall, UndoInstall, useKeyJob, type StoreWords } from "@/pages/keys"

type SortKey = "state" | "name" | "address"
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
    <TableHead className={className} aria-sort={sort.key !== k ? undefined : sort.desc ? "descending" : "ascending"}>
      <Button variant="ghost" size="sm" className="-ml-2.5" onClick={() => onSort(k)}>
        {children}
        <Icon data-icon="inline-end" />
      </Button>
    </TableHead>
  )
}

// ---------- the inline "Create a new key" (T-68) ----------

const bitsFor: Partial<Record<KeyType, number[]>> = {
  rsa: [3072, 4096],
  ecdsa: [256, 384, 521],
}

// NewKeySection makes a key without leaving the host dialog: a compact part
// of the same form (not a form of its own: forms must not nest), so Enter
// in it makes the key rather than saving the host. The passphrase is never
// shown and is forgotten on Cancel, after the key is made, and when the
// section closes (it unmounts).
export function NewKeySection({
  defaultName,
  store,
  what = "this host",
  onCreated,
  onCancel,
}: {
  defaultName: string
  store: StoreWords
  // what the key is picked for, and may be cancelled without it.
  what?: string
  onCreated: (k: KeyDetail) => void
  onCancel: () => void
}) {
  const [name, setName] = React.useState(defaultName)
  const [type, setType] = React.useState<KeyType>("ed25519")
  const [bits, setBits] = React.useState<number>()
  const [where, setWhere] = React.useState<"store" | "file">("store")
  const [pass, setPass] = React.useState("")
  const [pass2, setPass2] = React.useState("")
  const [busy, setBusy] = React.useState(false)
  const [error, setError] = React.useState<string>()
  const sizes = bitsFor[type]
  const mismatch = pass !== pass2
  const showMismatch = mismatch && pass2 !== ""
  const can = !busy && !mismatch && !!name.trim()

  const create = async () => {
    if (!can) return
    setBusy(true)
    setError(undefined)
    const r = await runAction(
      () =>
        keysApi.create({
          name: name.trim(),
          type,
          bits: sizes ? (bits ?? sizes[0]) : undefined,
          passphrase: pass || undefined,
          file: where === "file",
        }),
      {
        success: (k) => ({
          title: `Created ${k.name}`,
          description: `Picked for ${what}. The key stays in Keys even if you cancel ${what === "this host" ? "the host" : "it"}.`,
        }),
        error: "The key was not created",
        invalidate: keysKeys.list,
        // The section shows the daemon's message itself.
        quiet: true,
      }
    )
    setPass("")
    setPass2("")
    setBusy(false)
    if (r.ok) onCreated(r.value)
    else setError(message(r.error as Error))
  }

  // Enter in a field makes the key, not the host.
  const onKeyDown = (e: React.KeyboardEvent) => {
    if (e.key === "Enter" && (e.target as HTMLElement).tagName === "INPUT") {
      e.preventDefault()
      void create()
    }
  }

  return (
    <FieldSet className="gap-4 rounded-lg border p-3" onKeyDown={onKeyDown} aria-busy={busy || undefined}>
      <FieldLegend variant="label" className="mb-0">
        Create a new key
      </FieldLegend>
      <Field>
        <FieldLabel htmlFor="new-key-name">Key name</FieldLabel>
        <Input id="new-key-name" value={name} onChange={(e) => setName(e.target.value)} autoComplete="off" spellCheck={false} autoFocus disabled={busy} />
      </Field>
      <div className="grid grid-cols-2 gap-3">
        <Field>
          <FieldLabel htmlFor="new-key-type">Type</FieldLabel>
          <Select
            value={type}
            onValueChange={(v) => {
              setType(v as KeyType)
              setBits(undefined)
            }}
            disabled={busy}
          >
            <SelectTrigger id="new-key-type" className="w-full">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectGroup>
                <SelectItem value="ed25519">Ed25519</SelectItem>
                <SelectItem value="rsa">RSA</SelectItem>
                <SelectItem value="ecdsa">ECDSA</SelectItem>
              </SelectGroup>
            </SelectContent>
          </Select>
        </Field>
        {sizes ? (
          <Field>
            <FieldLabel htmlFor="new-key-bits">Size</FieldLabel>
            <Select value={String(bits ?? sizes[0])} onValueChange={(v) => setBits(Number(v))} disabled={busy}>
              <SelectTrigger id="new-key-bits" className="w-full">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectGroup>
                  {sizes.map((b) => (
                    <SelectItem key={b} value={String(b)}>
                      {b} bits
                    </SelectItem>
                  ))}
                </SelectGroup>
              </SelectContent>
            </Select>
          </Field>
        ) : (
          <Field>
            <FieldLabel htmlFor="new-key-where">Private key in</FieldLabel>
            <WhereSelect where={where} setWhere={setWhere} store={store} disabled={busy} />
          </Field>
        )}
      </div>
      {sizes && (
        <Field>
          <FieldLabel htmlFor="new-key-where">Private key in</FieldLabel>
          <WhereSelect where={where} setWhere={setWhere} store={store} disabled={busy} />
        </Field>
      )}
      <div className="grid grid-cols-2 gap-3">
        <Field>
          <FieldLabel htmlFor="new-key-pass">Passphrase</FieldLabel>
          <Input
            id="new-key-pass"
            type="password"
            value={pass}
            onChange={(e) => setPass(e.target.value)}
            autoComplete="new-password"
            placeholder="optional"
            disabled={busy}
          />
        </Field>
        <Field data-invalid={showMismatch || undefined}>
          <FieldLabel htmlFor="new-key-pass2">Again</FieldLabel>
          <Input
            id="new-key-pass2"
            type="password"
            value={pass2}
            onChange={(e) => setPass2(e.target.value)}
            autoComplete="new-password"
            aria-invalid={showMismatch || undefined}
            aria-describedby={showMismatch ? "new-key-mismatch" : undefined}
            disabled={busy}
          />
        </Field>
      </div>
      {showMismatch && <FieldError id="new-key-mismatch">The passphrases differ.</FieldError>}
      {error && (
        <Alert variant="destructive">
          <TriangleAlertIcon />
          <AlertTitle>Not created</AlertTitle>
          <AlertDescription>{error}</AlertDescription>
        </Alert>
      )}
      <div className="flex flex-wrap items-center justify-end gap-2">
        <Button
          type="button"
          variant="ghost"
          size="sm"
          disabled={busy}
          onClick={() => {
            setPass("")
            setPass2("")
            onCancel()
          }}
        >
          Cancel
        </Button>
        <Button type="button" size="sm" disabled={!can} onClick={() => void create()}>
          {busy ? <Spinner data-icon="inline-start" /> : <KeyRoundIcon data-icon="inline-start" />}
          Create key
        </Button>
      </div>
    </FieldSet>
  )
}

function WhereSelect({
  where,
  setWhere,
  store,
  disabled,
}: {
  where: "store" | "file"
  setWhere: (w: "store" | "file") => void
  store: StoreWords
  disabled?: boolean
}) {
  return (
    <Select value={where} onValueChange={(v) => setWhere(v as "store" | "file")} disabled={disabled}>
      <SelectTrigger id="new-key-where" className="w-full">
        <SelectValue />
      </SelectTrigger>
      <SelectContent>
        <SelectGroup>
          <SelectItem value="store">{store.label}</SelectItem>
          <SelectItem value="file">A file in {store.files}</SelectItem>
        </SelectGroup>
      </SelectContent>
    </Select>
  )
}

// ---------- after saving: put the new key on the server ----------

// InstallStep is the host dialog once a host was saved with a key made in
// it: install the key over ssh (the existing install route) while the
// server still lets you in another way, or copy the public key.
function InstallStep({ host, k, onLeave }: { host: HostStatus; k: KeyDetail; onLeave: () => void }) {
  const [copied, setCopied] = React.useState(false)
  const { job, prompts, busy, error, live, now, start, clearPrompts } = useKeyJob((j: KeyJob) => {
    // The key now lists the host it is on.
    queryCache.invalidate(keysKeys.list)
    toastInstall(j)
  })
  // A host that does not answer cannot be installed on now.
  const reachable = host.health.state !== "down"
  return (
    <div className="flex flex-col gap-4">
      {reachable ? (
        <div className="flex flex-col gap-3 rounded-lg border p-3">
          <p className="text-sm">
            ferrybox logs in to <span className="font-medium">{host.name}</span> once more and adds the key to ~/.ssh/authorized_keys there. ssh offers {k.name}{" "}
            first, which the host does not have yet, so it needs another way in for this login: a password (asked here) or another key in your SSH config.
          </p>
          {job && <JobStatus job={job} prompts={prompts} now={now} onAnswered={clearPrompts} />}
          {job?.state === "done" && (
            <div>
              <UndoInstall job={job} onLeave={onLeave} />
            </div>
          )}
          {error && (
            <Alert variant="destructive">
              <TriangleAlertIcon />
              <AlertTitle>Not started</AlertTitle>
              <AlertDescription>{error}</AlertDescription>
            </Alert>
          )}
          {(!job || job.state === "failed") && (
            <Button type="button" className="self-start" disabled={busy || live} onClick={() => start(k, host.name)}>
              {busy ? <Spinner data-icon="inline-start" /> : <ServerIcon data-icon="inline-start" />}
              {job ? "Try again" : `Install on ${host.name}`}
            </Button>
          )}
        </div>
      ) : (
        <Alert>
          <TriangleAlertIcon />
          <AlertTitle>{host.name} does not answer now</AlertTitle>
          <AlertDescription>
            So ferrybox cannot install the key over ssh. Add the line below yourself, or install it later from{" "}
            <Link href={keyPath(k.id)} className="underline underline-offset-4">
              {k.name}'s page
            </Link>
            .
          </AlertDescription>
        </Alert>
      )}
      {job?.state !== "done" && (
        <Field>
          <FieldLabel htmlFor="new-key-public">{reachable ? "Or add it yourself" : "The public key"}</FieldLabel>
          <div className="flex items-start gap-1">
            <code id="new-key-public" className="min-w-0 flex-1 rounded-md bg-muted px-2 py-1 font-mono text-xs break-all">
              {k.public_key}
            </code>
            <Button
              type="button"
              variant="ghost"
              size="icon-sm"
              aria-label="Copy the public key"
              onClick={async () => {
                const r = await copyText(k.public_key, "the public key")
                if (!r.ok) return
                setCopied(true)
                window.setTimeout(() => setCopied(false), 1500)
              }}
            >
              {copied ? <CheckIcon /> : <CopyIcon />}
            </Button>
          </div>
          <FieldDescription>
            One line for ~/.ssh/authorized_keys on the host
            {host.user ? ` (user ${host.user})` : ""}. The private key stays in ferrybox.
          </FieldDescription>
        </Field>
      )}
    </div>
  )
}

// ---------- the host dialog ----------

// undoEdit puts a host's address, user, port and key back as they were, if
// they are still what the edit made them. A host that logged in with a key
// file of its own has no such undo: the edit took that line out, and only a
// ferrybox key can be written back.
function undoEdit(old: HostStatus, key: string | undefined, saved: HostStatus): Undo | undefined {
  const before = editRequest(old, key)
  if (!before) return undefined
  return {
    undo: () =>
      void undoIf({
        unchanged: async () => {
          const h = findHost(await api.hosts(), old.name)
          return !!h && sameLogin(h, saved)
        },
        undo: () => api.editHost(old.name, before),
        success: `Put ${old.name} back as it was`,
        error: `${old.name} was not put back`,
        invalidate: hostsKeys.list,
      }),
  }
}

// HostDialog adds a host to ferrybox's file, or changes one of its hosts
// (convention 4: a Dialog). Its key can be made right here; once saved
// with such a key, it stays open to put the key on the server.
export function HostDialog({ open, onOpenChange, editing }: { open: boolean; onOpenChange: (open: boolean) => void; editing?: HostStatus }) {
  const keysQuery = useQuery<KeyList>(keysKeys.list, { pollMs: 60_000 })
  const listed = React.useMemo(() => keysQuery.data?.keys ?? [], [keysQuery.data])
  const keysError = keysQuery.data ? undefined : keysQuery.error?.message
  const folder = useSSHFolder()
  const store = storeWords(keysQuery.data?.secret_store, folder)
  const [name, setName] = React.useState(editing?.name ?? "")
  const [addr, setAddr] = React.useState(editing?.hostname ?? "")
  const [user, setUser] = React.useState(editing?.user ?? "")
  const [port, setPort] = React.useState(editing?.port && editing.port !== 22 ? String(editing.port) : "")
  // The key the host has now: an edit sends it back unless changed, as a
  // PUT without a key removes the host's IdentityFile lines.
  const current = editing && (keyOf(editing, listed)?.id ?? keyIDOf(editing))
  const [key, setKey] = React.useState(current ?? "none")
  // Keys made in this dialog, until the list has them.
  const [made, setMade] = React.useState<KeyDetail[]>([])
  const [making, setMaking] = React.useState(false)
  const [saved, setSaved] = React.useState<{
    host: HostStatus
    key: KeyDetail
  }>()
  const [error, setError] = React.useState<string>()
  const [busy, setBusy] = React.useState(false)
  const keyTrigger = React.useRef<HTMLButtonElement>(null)

  const keys = React.useMemo(() => [...listed, ...made.filter((m) => !listed.some((k) => k.id === m.id))], [listed, made])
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

  // close: Cancel, Escape, the X. What was saved stays; a key made here
  // stays too, and the toast says so.
  const close = () => {
    if (busy) return
    setMaking(false)
    if (!saved && made.length > 0) {
      toast.info(`Kept ${made.map((k) => k.name).join(", ")}`, {
        description: `The ${made.length === 1 ? "key you made stays" : "keys you made stay"} in Keys; the host was not ${editing ? "changed" : "added"}.`,
      })
    }
    onOpenChange(false)
  }

  const submit = async (e: React.FormEvent) => {
    e.preventDefault()
    if (invalid || making) return
    setBusy(true)
    setError(undefined)
    const hostName = editing ? editing.name : name.trim()
    const body = {
      address: addr.trim(),
      user: user.trim() || undefined,
      port: portNum,
      key: key === "none" ? undefined : key,
    }
    const r = await runAction(() => (editing ? api.editHost(editing.name, body) : api.addHost({ name: hostName, ...body })), {
      success: (res) => ({
        title: editing ? `Saved ${res.host.name}` : `Added ${res.host.name}`,
        description: res.link.linked ? `ssh ${res.host.name} connects to it.` : "Plain ssh sees it once the Include line is added.",
        undo: editing ? undoEdit(editing, current, res.host) : { undo: () => navigate(removeHostPath(res.host.name)) },
      }),
      error: editing ? `${hostName} was not saved` : `${hostName} was not added`,
      quiet: true,
    })
    setBusy(false)
    if (!r.ok) {
      setError(message(r.error as Error))
      return
    }
    invalidateHostsSoon()
    const fresh = made.find((k) => k.id === key)
    if (fresh)
      setSaved({
        host: {
          ...r.value.host,
          health: editing?.health ?? { state: "unknown" },
        },
        key: fresh,
      })
    else onOpenChange(false)
  }

  return (
    <Dialog open={open} onOpenChange={(o) => (o ? onOpenChange(true) : close())}>
      <DialogContent className="max-h-[calc(100svh-2rem)] overflow-y-auto sm:max-w-lg">
        {saved ? (
          <div className="flex flex-col gap-6">
            <DialogHeader>
              <DialogTitle>
                Put {saved.key.name} on {saved.host.name}
              </DialogTitle>
              <DialogDescription>
                {saved.host.name} is saved and logs in with {saved.key.name}, which the host does not know yet.
              </DialogDescription>
            </DialogHeader>
            <InstallStep host={saved.host} k={saved.key} onLeave={() => onOpenChange(false)} />
            <DialogFooter>
              <Button variant="outline" asChild>
                <Link href={hostPath(saved.host.name)} onClick={() => onOpenChange(false)}>
                  Open {saved.host.name}
                </Link>
              </Button>
              <Button type="button" onClick={() => onOpenChange(false)}>
                Done
              </Button>
            </DialogFooter>
          </div>
        ) : (
          <form onSubmit={submit} className="flex flex-col gap-6">
            <DialogHeader>
              <DialogTitle>{editing ? `Edit ${editing.name}` : "Add host"}</DialogTitle>
              <DialogDescription>
                {editing
                  ? `Changes its address, user, port and key in ${folder}/config. Its other settings stay.`
                  : `Written to ${folder}/config, so ssh <name> connects to it.`}
              </DialogDescription>
            </DialogHeader>
            <FieldGroup>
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
                <div className="flex items-center justify-between gap-2">
                  <FieldLabel htmlFor="host-key">Key</FieldLabel>
                  {!making && (
                    <Button type="button" variant="link" size="sm" className="h-auto p-0" onClick={() => setMaking(true)}>
                      <PlusIcon data-icon="inline-start" />
                      Create a new key
                    </Button>
                  )}
                </div>
                <Select value={key} onValueChange={setKey} disabled={making}>
                  <SelectTrigger id="host-key" ref={keyTrigger} className="w-full">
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
                          {k.name}{" "}
                          <span className="text-muted-foreground">
                            {typeLabel[k.type] ?? k.type}
                            {made.some((m) => m.id === k.id) ? " · new" : ""}
                          </span>
                        </SelectItem>
                      ))}
                    </SelectGroup>
                  </SelectContent>
                </Select>
                {!making && (
                  <FieldDescription>
                    {otherIdentity && key === "none"
                      ? `Saving with no ferrybox key removes this host's IdentityFile line (${editing.identity_files!.join(", ")}), if it is in ferrybox's file. `
                      : ""}
                    {made.some((m) => m.id === key)
                      ? "A new key: once the host is saved, you can put it on the host."
                      : keysError
                        ? `Your keys could not be read (${keysError}), so none are listed here.`
                        : usable.length === 0
                          ? "No ferrybox keys yet: create one here."
                          : "With a key, ssh offers only that key, through the ferrybox agent."}
                  </FieldDescription>
                )}
              </Field>
              {making && (
                <NewKeySection
                  defaultName={suggestKeyName(
                    editing?.name ?? name,
                    keys.map((k) => k.name)
                  )}
                  store={store}
                  onCreated={(k) => {
                    setMade((m) => [...m, k])
                    setKey(k.id)
                    setMaking(false)
                    window.setTimeout(() => keyTrigger.current?.focus(), 0)
                  }}
                  onCancel={() => {
                    setMaking(false)
                    window.setTimeout(() => keyTrigger.current?.focus(), 0)
                  }}
                />
              )}
              {error && (
                <Alert variant="destructive">
                  <TriangleAlertIcon />
                  <AlertTitle>{editing ? "Not saved" : "Not added"}</AlertTitle>
                  <AlertDescription>{error}</AlertDescription>
                </Alert>
              )}
            </FieldGroup>
            <DialogFooter>
              <Button type="button" variant="outline" onClick={close} disabled={busy}>
                Cancel
              </Button>
              <Button type="submit" disabled={busy || invalid || making}>
                {busy && <Spinner data-icon="inline-start" />}
                {editing ? "Save" : "Add host"}
              </Button>
            </DialogFooter>
          </form>
        )}
      </DialogContent>
    </Dialog>
  )
}

// ---------- confirm-token routes: remove, the Include line ----------

type Pending = {
  title: string
  description: string
  action: string
  destructive?: boolean
  run: () => Promise<void>
}

function ConfirmDialog({ pending, onClose }: { pending?: Pending; onClose: () => void }) {
  const [busy, setBusy] = React.useState(false)
  return (
    <AlertDialog open={!!pending} onOpenChange={(o) => !o && !busy && onClose()}>
      <AlertDialogContent className="data-[size=default]:sm:max-w-lg">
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

// stale: a 409 for a confirmation, i.e. the target changed or the question
// ran out; the screen then asks once more.
const stale = (e: unknown) => e instanceof ApiError && e.status === 409 && !("confirm" in ((e.body as object | undefined) ?? {}))
const again = "It changed since you were asked, or the question ran out: confirm once more. "

// useHostConfirms asks for and sends the confirm tokens of removing a host
// and of adding the Include line; render its dialog once.
export function useHostConfirms({ onRemoved }: { onRemoved?: (name: string) => void } = {}) {
  const folder = useSSHFolder()
  const [pending, setPending] = React.useState<Pending>()

  const askRemove = (h: HostStatus, retry = false) => {
    void runAction(() => api.removeHost(h.name), {
      error: `${h.name} was not removed`,
    }).then((r) => {
      if (!r.ok) return
      if ("done" in r.value) {
        invalidateHostsSoon()
        onRemoved?.(h.name)
        return
      }
      const c: Confirm = r.value.confirm
      setPending({
        title: `Remove ${h.name}?`,
        description: `${retry ? again : ""}This takes its Host block out of ${folder}/config, so ssh ${h.name} stops working. Its group and saved login go too. Nothing changes on the host: keys you installed there stay. Your own ~/.ssh/config is not touched. There is no undo: to have it back, add it again as ${h.user ? `${h.user}@` : ""}${address(h)}.`,
        action: "Remove",
        destructive: true,
        run: async () => {
          const res = await runAction(() => api.confirmRemoveHost(h.name, c.confirm), {
            success: `Removed ${h.name}`,
            error: `${h.name} was not removed`,
            quiet: true,
          })
          if (res.ok) {
            invalidateHostsSoon()
            onRemoved?.(h.name)
          } else if (stale(res.error)) askRemove(h, true)
          else
            toast.error(`${h.name} was not removed`, {
              description: message(res.error as Error),
            })
        },
      })
    })
  }

  const askInclude = (retry = false) => {
    void runAction(() => api.addInclude(), {
      error: "The Include line was not added",
    }).then((r) => {
      if (!r.ok) return
      if ("done" in r.value) {
        invalidateHostsSoon()
        return
      }
      const c: Confirm = r.value.confirm
      setPending({
        title: "Add the Include line to ~/.ssh/config?",
        description: `${retry ? again : ""}ferrybox puts “${c.line ?? `Include ${folder}/config`}” at the top of ${c.file ?? "~/.ssh/config"}, after copying the file to a backup in ${folder}/backups. Nothing else in it changes.`,
        action: "Back up and add",
        run: async () => {
          const res = await runAction(() => api.confirmAddInclude(c.confirm), {
            success: (v) => ({
              title: "ssh now reads ferrybox's hosts",
              description: v.backup ? `Backup: ${v.backup}` : "There was no ~/.ssh/config before, so no backup.",
              undo: { undo: () => navigate(removeIncludePath) },
            }),
            error: "The Include line was not added",
            quiet: true,
          })
          if (res.ok) invalidateHostsSoon()
          else if (stale(res.error)) askInclude(true)
          else
            toast.error("The Include line was not added", {
              description: message(res.error as Error),
            })
        },
      })
    })
  }

  const askRemoveInclude = (retry = false) => {
    void runAction(() => api.removeInclude(), {
      success: (v) => ("done" in v ? "The Include line is not there: nothing to remove" : undefined),
      error: "The Include line was not removed",
    }).then((r) => {
      if (!r.ok || "done" in r.value) return
      const c: Confirm = r.value.confirm
      setPending({
        title: "Remove the Include line from ~/.ssh/config?",
        description: `${retry ? again : ""}ferrybox takes “${c.line ?? `Include ${folder}/config`}” out of ${c.file ?? "~/.ssh/config"}, after copying the file to a backup in ${folder}/backups. Nothing else in it changes. Plain ssh, scp and git then no longer know the hosts you added here. ferrybox keeps them, and adding the line again brings them back.`,
        action: "Back up and remove",
        destructive: true,
        run: async () => {
          const res = await runAction(() => api.confirmRemoveInclude(c.confirm), {
            success: (v) => ({ title: "ssh no longer reads ferrybox's hosts", description: v.backup ? `Backup: ${v.backup}` : undefined }),
            error: "The Include line was not removed",
            quiet: true,
          })
          if (res.ok) invalidateHostsSoon()
          else if (stale(res.error)) askRemoveInclude(true)
          else toast.error("The Include line was not removed", { description: message(res.error as Error) })
        },
      })
    })
  }

  const dialog = <ConfirmDialog pending={pending} onClose={() => setPending(undefined)} />
  return { askRemove, askInclude, askRemoveInclude, dialog }
}

// ---------- the list ----------

function IncludeBanner({ data, onAsk }: { data: HostsResponse; onAsk: () => void }) {
  const folder = useSSHFolder()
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
    <Alert className="sm:has-data-[slot=alert-action]:pr-44">
      <LinkIcon />
      <AlertTitle>ssh does not read ferrybox's hosts yet</AlertTitle>
      <AlertDescription>
        {ours > 0 ? `Plain ssh does not know your ${plural(ours, "ferrybox host")} until ` : "Hosts you add here work with plain ssh once "}
        ~/.ssh/config has one Include line for {folder}/config.
      </AlertDescription>
      <AlertAction>
        <Button size="sm" onClick={onAsk}>
          Add the Include line
        </Button>
      </AlertAction>
    </Alert>
  )
}

// healthText is that state in words.
export function healthText(h: HostStatus) {
  const s = h.health
  if (s.via && s.jump) return `Through ${s.via}: ${healthLabel[s.jump.state].toLowerCase()}`
  return healthLabel[s.state]
}

function healthTip(h: HostStatus) {
  const s = h.health
  if (s.error) return sentence(s.error)
  if (s.via) return `ferrybox checks ${s.via}, the host it is reached through.`
  if (answerMs(s) !== undefined) return `The SSH port answered in ${answerText(answerMs(s))}.`
  return "ferrybox has not checked it yet."
}

// HostsPage lists every host ssh knows (convention 7: a table; every row
// opens the host's page, convention 2). The search, the key and group
// filters are in the address (convention 1).
export function HostsPage() {
  const hosts = useQuery<HostsResponse>(hostsKeys.list, { pollMs: 15_000 })
  const keysQuery = useQuery<KeyList>(keysKeys.list, { pollMs: 60_000 })
  const keys = React.useMemo(() => keysQuery.data?.keys ?? [], [keysQuery.data])
  // How full the monitored ones are. Without one, or on an older daemon, the
  // table is as it was.
  const monitor = useQuery<MonitorList>(monitorKeys.list, { pollMs: 15_000 })
  const figuresOf = (name: string) => monitor.data?.hosts?.find((m) => m.host === name)
  const use = !!monitor.data?.hosts?.some((m) => monitored(m) && m.now)
  const query = useSearchParam("q") ?? ""
  const setQuery = (q: string) => setSearchParams({ q: q || undefined }, { replace: true })
  const keyFilter = useSearchParam("key")
  const groupFilter = useSearchParam("group")
  const filterKey = keyFilter ? findAnyKey(keysQuery.data, keyFilter) : undefined
  const filterKeyName = filterKey ? (filterKey.kind === "key" ? filterKey.key.name : fileName(filterKey.found.Path)) : keyFilter
  const [source, setSource] = React.useState<Source>("all")
  const [sort, setSort] = React.useState<{ key: SortKey; desc: boolean }>({
    key: "state",
    desc: false,
  })
  const [dialog, setDialog] = React.useState<{
    open: boolean
    editing?: HostStatus
    n: number
  }>({ open: false, n: 0 })
  const { askRemove, askInclude, askRemoveInclude, dialog: confirmDialog } = useHostConfirms()
  // The Undo of adding the Include line comes with ?include=remove.
  useAsked("include", !!hosts.data, () => askRemoveInclude())

  // ?new=1 opens the Add host dialog (the command box's action), as on
  // the Keys page.
  const asked = useSearchParam("new")
  const [seen, setSeen] = React.useState<string>()
  if (asked !== seen) {
    setSeen(asked)
    if (asked) setDialog((d) => ({ open: true, n: d.n + 1 }))
  }
  React.useEffect(() => {
    if (asked) setSearchParams({ new: undefined }, { replace: true })
  }, [asked])

  const all = React.useMemo(() => (hosts.data?.hosts ?? []).filter((h) => !h.shadowed), [hosts.data])
  const rows = React.useMemo(() => {
    const q = query.trim().toLowerCase()
    const by = (a: HostStatus, b: HostStatus) => (sort.key === "state" ? byHealth(a, b) : sort.key === "address" ? address(a).localeCompare(address(b)) : a.name.localeCompare(b.name))
    const usingKey = filterKey ? new Set(hostsUsing(filterKey, all).map((h) => h.name)) : undefined
    return all
      .filter((h) => source === "all" || h.source === source)
      .filter((h) => !keyFilter || (usingKey ? usingKey.has(h.name) : keyIDOf(h) === keyFilter))
      .filter((h) => !groupFilter || h.group === groupFilter)
      .filter((h) => !q || [h.name, h.hostname, h.user, h.group ?? "", keyOf(h, keys)?.name ?? ""].some((v) => v.toLowerCase().includes(q)))
      .sort((a, b) => by(a, b) * (sort.desc ? -1 : 1))
  }, [all, query, source, sort, keys, keyFilter, filterKey, groupFilter])
  const counts = {
    all: all.length,
    config: all.filter((h) => h.source === "config").length,
    ferrybox: all.filter((h) => h.source === "ferrybox").length,
  }
  const filtered = !!keyFilter || !!groupFilter || !!query.trim() || source !== "all"

  // Many hosts, in the order of their health: the healthy ones fold, and
  // those behind a healthy one.
  const [open, setOpen] = React.useState(false)
  const { shown, rest } = folded(rows, (h) => (h.health.jump ?? h.health).state === "up", open || filtered || sort.key !== "state")

  const onSort = (k: SortKey) => setSort((s) => ({ key: k, desc: s.key === k ? !s.desc : false }))
  const openAdd = () => setDialog((d) => ({ open: true, n: d.n + 1 }))
  const add = (
    <Button onClick={openAdd}>
      <PlusIcon data-icon="inline-start" />
      Add host
    </Button>
  )

  return (
    <>
      <PageHeader
        title="Hosts"
        summary={<>The servers that you reach with ssh, and whether they answer. <LearnMore slug="ssh/hosts" what="hosts" /></>}
        actions={!(hosts.data && all.length === 0) && add}
      />

      {hosts.data && <IncludeBanner data={hosts.data} onAsk={() => askInclude()} />}
      {hosts.data && hosts.error && (
        <Failed title="The list may be out of date" error={hosts.error} onRetry={() => void hosts.refresh()} />
      )}
      {hosts.data?.config_error && (
        <Alert variant="destructive">
          <TriangleAlertIcon />
          <AlertTitle>Your SSH config does not parse</AlertTitle>
          <AlertDescription>{sentence(hosts.data.config_error)}. These are the hosts from the last version that did.</AlertDescription>
        </Alert>
      )}

      {(all.length > 8 || filtered) && (
        <div className="flex flex-wrap items-center gap-2">
          <div className="relative max-w-sm min-w-48 flex-1">
            <SearchIcon className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" />
            <Input
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder="Search"
              className="pl-8"
              aria-label="Search hosts"
            />
          </div>
          <ToggleGroup type="single" variant="outline" size="sm" value={source} onValueChange={(v) => v && setSource(v as Source)} aria-label="Which hosts">
            <ToggleGroupItem value="all">All {counts.all}</ToggleGroupItem>
            <ToggleGroupItem value="config">Yours {counts.config}</ToggleGroupItem>
            <ToggleGroupItem value="ferrybox">ferrybox {counts.ferrybox}</ToggleGroupItem>
          </ToggleGroup>
          {keyFilter && (
            <Button
              variant="secondary"
              size="sm"
              onClick={() => setSearchParams({ key: undefined })}
              aria-label={`Stop showing only hosts that use ${filterKeyName}`}
            >
              Key: {filterKeyName}
              <XIcon data-icon="inline-end" />
            </Button>
          )}
          {groupFilter && (
            <Button
              variant="secondary"
              size="sm"
              onClick={() => setSearchParams({ group: undefined })}
              aria-label={`Stop showing only the group ${groupFilter}`}
            >
              Group: {groupFilter}
              <XIcon data-icon="inline-end" />
            </Button>
          )}
        </div>
      )}

      {!hosts.data ? (
        hosts.error ? (
          <Failed title="Could not read your hosts" error={hosts.error} onRetry={() => void hosts.refresh()} />
        ) : (
          <Reading what="hosts" />
        )
      ) : all.length === 0 ? (
        <EmptyPage
          illustration="hosts"
          title="Reach your servers by name"
          steps={["Add a host: a name you like, its address and your user there.", "Type ssh and that name in any terminal.", "ferrybox checks that it answers, and tells you when it goes down."]}
          action={add}
          guide="ssh/hosts"
        />
        ) : rows.length === 0 ? (
          <Empty>
            <EmptyHeader>
              <EmptyTitle>No hosts match</EmptyTitle>
              <EmptyDescription>
                {keyFilter && !query.trim()
                  ? `No host logs in with ${filterKeyName}${source === "all" ? "" : source === "config" ? " in your config" : " in ferrybox's file"}.`
                  : query.trim()
                    ? `Nothing matches “${query.trim()}” in ${source === "all" ? "any host" : source === "config" ? "your hosts" : "ferrybox's hosts"}.`
                    : groupFilter
                      ? `No host is in the group ${groupFilter}.`
                      : source === "config"
                        ? "Your ~/.ssh/config has no hosts."
                        : "ferrybox has no hosts yet. Add one, and ssh connects to it by name."}
              </EmptyDescription>
            </EmptyHeader>
            {filtered && (
              <EmptyContent>
                <Button
                  variant="outline"
                  onClick={() => {
                    setSearchParams({
                      q: undefined,
                      key: undefined,
                      group: undefined,
                    })
                    setSource("all")
                  }}
                >
                  {query.trim() && !keyFilter && !groupFilter ? "Clear search" : "Show all hosts"}
                </Button>
              </EmptyContent>
            )}
          </Empty>
        ) : (
          <Table>
            <TableHeader>
              <TableRow>
                <SortHead k="state" sort={sort} onSort={onSort}>
                  State
                </SortHead>
                <SortHead k="name" sort={sort} onSort={onSort}>
                  Name
                </SortHead>
                <SortHead k="address" sort={sort} onSort={onSort} className="hidden md:table-cell">
                  Address
                </SortHead>
                <TableHead className={cn("text-right", use && "hidden sm:table-cell md:pr-6")}>Answer</TableHead>
                {use && <UseHeads />}
                <TableHead className={cn("hidden", use ? "2xl:table-cell" : "lg:table-cell")}>Key</TableHead>
                {!use && <TableHead className="hidden xl:table-cell">Group</TableHead>}
                <TableHead className="w-0">
                  <span className="sr-only">Actions</span>
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {shown.map((h) => {
                const k = keyOf(h, keys)
                const ours = h.source === "ferrybox"
                const href = hostPath(h.name)
                const health = shownHealth(h)
                return (
                  <TableRow key={h.name} {...rowLink(href)}>
                    <TableCell title={healthTip(h)}>
                      <State tone={healthTone[health.state]}>{healthLabel[health.state]}</State>
                    </TableCell>
                    <TableCell>
                      <Link href={href} className="block max-w-[40vw] truncate font-medium underline-offset-4 hover:underline lg:max-w-none">
                        {h.name}
                      </Link>
                      <Why text={h.health.error && sentence(h.health.error)} />
                      <UseLine m={figuresOf(h.name)} />
                    </TableCell>
                    <TableCell className="hidden text-muted-foreground md:table-cell">{address(h)}</TableCell>
                    <TableCell className={cn("text-right", use && "hidden sm:table-cell md:pr-6")}>{h.health.via ? <span className="text-muted-foreground">through {h.health.via}</span> : answerMs(health) !== undefined && answerText(answerMs(health))}</TableCell>
                    {use && <UseCells m={figuresOf(h.name)} />}
                    <TableCell className={cn("hidden", use ? "2xl:table-cell" : "lg:table-cell")}>
                      {k ? (
                        <Link href={keyPath(k.id)} className="text-muted-foreground underline-offset-4 hover:text-foreground hover:underline">
                          {k.name}
                        </Link>
                      ) : (
                        <span className="text-muted-foreground" title={h.identity_files?.join(", ")}>
                          {h.identity_files?.length ? fileName(h.identity_files[0]) : "ssh's default"}
                        </span>
                      )}
                    </TableCell>
                    {!use && (
                      <TableCell className="hidden xl:table-cell">
                        {h.group && (
                          <Link href={`/ssh/hosts?group=${encodeURIComponent(h.group)}`} className="text-muted-foreground underline-offset-4 hover:text-foreground hover:underline">
                            {h.group}
                          </Link>
                        )}
                      </TableCell>
                    )}
                    <TableCell>
                      <div className="flex items-center justify-end gap-1">
                        <Tooltip>
                          <TooltipTrigger asChild>
                            <Button
                              variant="ghost"
                              size="icon-sm"
                              className="hidden sm:inline-flex"
                              aria-label={`Open ${h.name} in a terminal`}
                              onClick={() => void openTerminal(h.name)}
                            >
                              <TerminalIcon />
                            </Button>
                          </TooltipTrigger>
                          <TooltipContent>Open in terminal</TooltipContent>
                        </Tooltip>
                        <DropdownMenu>
                          <DropdownMenuTrigger asChild>
                            <Button variant="ghost" size="icon-sm" aria-label={`More for ${h.name}`}>
                              <EllipsisIcon />
                            </Button>
                          </DropdownMenuTrigger>
                          <DropdownMenuContent align="end" className="w-auto max-w-64 min-w-44" onCloseAutoFocus={keepInDock}>
                            <DropdownMenuGroup>
                              <DropdownMenuItem onSelect={() => void openTerminal(h.name)}>
                                <TerminalIcon />
                                Open in terminal
                              </DropdownMenuItem>
                              <DropdownMenuItem onSelect={() => void terminals.openHere(h.name)}>
                                <PanelBottomIcon />
                                Open here
                              </DropdownMenuItem>
                              <DropdownMenuItem onSelect={() => void copySSH(h.name)}>
                                <CopyIcon />
                                Copy ssh {h.name}
                              </DropdownMenuItem>
                              {canSetUp(h) && (
                                <DropdownMenuItem asChild>
                                  <Link href={setupPath(h.name)}>
                                    <ServerCogIcon />
                                    Server setup
                                  </Link>
                                </DropdownMenuItem>
                              )}
                            </DropdownMenuGroup>
                            <DropdownMenuSeparator />
                            <DropdownMenuGroup>
                              <DropdownMenuItem
                                disabled={!ours}
                                onSelect={() =>
                                  setDialog((d) => ({
                                    open: true,
                                    editing: h,
                                    n: d.n + 1,
                                  }))
                                }
                              >
                                <PencilIcon />
                                Edit
                              </DropdownMenuItem>
                              <DropdownMenuItem variant="destructive" disabled={!ours} onSelect={() => askRemove(h)}>
                                <Trash2Icon />
                                Remove
                              </DropdownMenuItem>
                            </DropdownMenuGroup>
                            {!ours && <p className="px-2 py-1.5 text-xs text-muted-foreground">In your own config: edit it there.</p>}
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
      <ShowRest rest={rest} what="hosts without trouble" onShow={() => setOpen(true)} />
      {hosts.data?.link.linked && hosts.data.link.at_top && !hosts.data.link.problem && (
        <p className="text-muted-foreground">
          Plain ssh knows the hosts you add here through one Include line in ~/.ssh/config.{" "}
          <button type="button" className="text-foreground underline underline-offset-4" onClick={() => askRemoveInclude()}>
            Remove the line
          </button>
        </p>
      )}
      {!filtered && <Learn page="hosts" count={all.length} />}

      <HostDialog key={dialog.n} open={dialog.open} editing={dialog.editing} onOpenChange={(open) => setDialog((d) => ({ ...d, open }))} />
      {confirmDialog}
    </>
  )
}
