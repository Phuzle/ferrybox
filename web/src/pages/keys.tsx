import * as React from "react"
import {
  ArrowDownIcon,
  ArrowUpDownIcon,
  ArrowUpIcon,
  CheckCircle2Icon,
  CopyIcon,
  EllipsisIcon,
  EyeIcon,
  EyeOffIcon,
  FileUpIcon,
  KeyRoundIcon,
  PlusIcon,
  SearchIcon,
  ServerIcon,
  Trash2Icon,
  TriangleAlertIcon,
  UploadIcon,
  XIcon,
} from "lucide-react"
import { toast } from "sonner"

import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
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
import { SelectAllCheckbox } from "@/components/select-all-checkbox"
import { Checkbox } from "@/components/ui/checkbox"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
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
import { Skeleton } from "@/components/ui/skeleton"
import { Spinner } from "@/components/ui/spinner"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group"
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip"
import { useSSHFolder } from "@/hooks/use-ssh-folder"
import { runAction } from "@/lib/actions"
import { ApiError, type HostsResponse } from "@/lib/api"
import { plural, sentence, timeAgo } from "@/lib/format"
import {
  baseName,
  hiddenCount,
  hideKey,
  keyPath,
  keysKeys,
  setShowHiddenKeys,
  showHiddenKeys,
  subscribeShowHidden,
  typeLabel,
  typeText,
} from "@/lib/keys"
import {
  keysApi,
  promptFor,
  type FoundKey,
  type KeyDetail,
  type KeyJob,
  type KeyList,
  type KeyLocation,
  type KeyType,
  type Prompt,
  type SecretStore,
} from "@/lib/keys-api"
import { queryCache } from "@/lib/query"
import { Link, rowLink, setSearchParams, useSearchParam } from "@/lib/router"
import { type Poll } from "@/lib/use-poll"
import { useQuery } from "@/lib/use-query"
import { cn } from "@/lib/utils"

// A row of the table: a ferrybox key, or a key file found in ~/.ssh that
// is not imported (shown so the table is the whole picture; it can only be
// copied or imported).
// href is the row's own page (/keys/:id); hidden rows show only with
// "Show hidden" on.
type RowBase = { id: string; name: string; type: KeyType; bits: number; fingerprint: string; where: Where; hosts: string[]; created?: string; hidden: boolean; href: string }
type Row = (RowBase & { kind: "key"; key: KeyDetail }) | (RowBase & { kind: "found"; found: FoundKey })

export type Where = KeyLocation | "ssh-dir"

export const whereLabel: Record<Where, string> = {
  store: "Secret store",
  file: "File",
  "security-key": "Security key",
  "public-only": "Public only",
  "ssh-dir": "~/.ssh",
}

export const whereHelp: Record<Where, string> = {
  store: "The private key is in ferrybox's secret store, not in ~/.ssh.",
  file: "The private key is a 0600 file in the keys folder of ferrybox's folder in ~/.ssh.",
  "security-key": "The private key never leaves the security key; using it needs a touch.",
  "public-only": "Only the public half is known: ferrybox can install it but not log in with it.",
  "ssh-dir": "A key file in ~/.ssh that ferrybox has not imported. Drop it on Import, or run ferrybox keys import.",
}

// How the screen names the daemon's secret store (GET /v1/keys says which
// it is): a badge, the place in a sentence, and the badge's tooltip.
// files is the folder key files (location "file") are kept in: the
// namespace's ~/.ssh folder's keys (useSSHFolder).
export type StoreWords = { label: string; place: string; help: string; files: string }

export function storeWords(s: SecretStore | undefined, sshFolder = "~/.ssh/ferrybox"): StoreWords {
  const files = `${sshFolder}/keys`
  switch (s) {
    case "keychain":
      return { label: "Keychain", place: "the Keychain", help: "The private key is in the macOS Keychain, not on disk.", files }
    case "file":
      return {
        label: "Secret file",
        place: "ferrybox's secret files",
        help: "The private key is in a 0600 file in ferrybox's workspace, not encrypted (FERRYBOX_SECRET_STORE=file).",
        files,
      }
    case "memory":
      return { label: "Memory", place: "memory", help: "The private key is kept in memory only: it is gone when ferrybox stops.", files }
  }
  return { label: whereLabel.store, place: "ferrybox's secret store", help: whereHelp.store, files }
}

export const whereText = (w: Where, store: StoreWords) => (w === "store" ? store.label : whereLabel[w])
export const whereTip = (w: Where, store: StoreWords) =>
  w === "store" ? store.help : w === "file" ? `The private key is a 0600 file in ${store.files}.` : whereHelp[w]

// message is an API error for people: without the "bad request: " the
// daemon puts in front.
export function message(e: Error) {
  return sentence(e.message.replace(/^bad request: /i, ""))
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

export async function copyPublic(rows: ({ kind: "key"; id: string; key: KeyDetail } | { kind: "found" })[]) {
  const lines: string[] = []
  for (const r of rows) {
    if (r.kind === "key") lines.push(r.key.public_key || (await keysApi.pub(r.id)).public_key)
  }
  if (lines.length === 0) {
    toast.error("Nothing to copy", { description: "Keys found in ~/.ssh are copied from their .pub file." })
    return
  }
  const what = lines.length === 1 ? "public key" : `${lines.length} public keys`
  if (await copyText(lines.join("\n") + "\n")) toast.success(`Copied the ${what}`)
  else toast.error("The browser did not allow copying.")
}

type SortKey = "name" | "type" | "hosts" | "age"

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
    <TableHead className={className}>
      <Button variant="ghost" size="sm" className="-ml-2.5" onClick={() => onSort(k)}>
        {children}
        <Icon data-icon="inline-end" />
      </Button>
    </TableHead>
  )
}

// ---------- Generate ----------

const bitsFor: Partial<Record<KeyType, number[]>> = { rsa: [3072, 4096], ecdsa: [256, 384, 521] }

export function GenerateDialog({
  open,
  onOpenChange,
  onDone,
  store,
}: {
  open: boolean
  onOpenChange: (o: boolean) => void
  onDone: (k: KeyDetail) => void
  store: StoreWords
}) {
  const [name, setName] = React.useState("")
  const [type, setType] = React.useState<KeyType>("ed25519")
  const [bits, setBits] = React.useState<number>()
  const [comment, setComment] = React.useState("")
  const [pass, setPass] = React.useState("")
  const [pass2, setPass2] = React.useState("")
  const [file, setFile] = React.useState(false)
  const [busy, setBusy] = React.useState(false)
  const [error, setError] = React.useState<string>()

  const mismatch = pass !== pass2
  // Say so once "Again" has something in it, not while the first is typed.
  const showMismatch = mismatch && pass2 !== ""
  const sizes = bitsFor[type]

  const submit = (e: React.FormEvent) => {
    e.preventDefault()
    if (mismatch) return
    setBusy(true)
    setError(undefined)
    // onDone toasts the new key; the dialog shows a failure.
    runAction(
      () =>
        keysApi.create({ name: name.trim(), type, bits: sizes ? (bits ?? sizes[0]) : undefined, comment: comment.trim() || undefined, passphrase: pass || undefined, file }),
      { error: "The key was not generated", quiet: true, invalidate: keysKeys.list }
    ).then((r) => {
      if (r.ok) {
        setPass("")
        setPass2("")
        onOpenChange(false)
        onDone(r.value)
      } else {
        setBusy(false)
        setError(message(r.error as Error))
      }
    })
  }

  return (
    <Dialog
      open={open}
      onOpenChange={(o) => {
        if (busy) return
        // The dialog stays mounted while closed: forget the passphrase.
        if (!o) {
          setPass("")
          setPass2("")
        }
        onOpenChange(o)
      }}
    >
      <DialogContent className="sm:max-w-lg">
        <form onSubmit={submit} className="flex flex-col gap-6">
          <DialogHeader>
            <DialogTitle>Generate a key</DialogTitle>
            <DialogDescription>
              A new key pair. The private key stays in ferrybox; you only ever copy the public half.
            </DialogDescription>
          </DialogHeader>
          <FieldGroup>
            <Field>
              <FieldLabel htmlFor="key-name">Name</FieldLabel>
              <Input id="key-name" value={name} onChange={(e) => setName(e.target.value)} placeholder="laptop-2026" required autoComplete="off" spellCheck={false} />
            </Field>
            <div className="grid grid-cols-2 gap-4">
              <Field>
                <FieldLabel htmlFor="key-type">Type</FieldLabel>
                <Select
                  value={type}
                  onValueChange={(v) => {
                    setType(v as KeyType)
                    setBits(undefined)
                  }}
                >
                  <SelectTrigger id="key-type" className="w-full">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectGroup>
                      <SelectItem value="ed25519">Ed25519 (recommended)</SelectItem>
                      <SelectItem value="rsa">RSA</SelectItem>
                      <SelectItem value="ecdsa">ECDSA</SelectItem>
                    </SelectGroup>
                  </SelectContent>
                </Select>
              </Field>
              <Field data-disabled={sizes ? undefined : true}>
                <FieldLabel htmlFor="key-bits">Size</FieldLabel>
                <Select value={String(bits ?? sizes?.[0] ?? 256)} onValueChange={(v) => setBits(Number(v))} disabled={!sizes}>
                  <SelectTrigger id="key-bits" className="w-full">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectGroup>
                      {(sizes ?? [256]).map((b) => (
                        <SelectItem key={b} value={String(b)}>
                          {b} bits
                        </SelectItem>
                      ))}
                    </SelectGroup>
                  </SelectContent>
                </Select>
              </Field>
            </div>
            <Field>
              <FieldLabel htmlFor="key-comment">Comment</FieldLabel>
              <Input id="key-comment" value={comment} onChange={(e) => setComment(e.target.value)} placeholder="you@laptop" autoComplete="off" />
              <FieldDescription>Shown at the end of the public key, e.g. in a server's authorized_keys.</FieldDescription>
            </Field>
            <div className="grid grid-cols-2 gap-4">
              <Field>
                <FieldLabel htmlFor="key-pass">Passphrase</FieldLabel>
                <Input id="key-pass" type="password" value={pass} onChange={(e) => setPass(e.target.value)} autoComplete="new-password" placeholder="optional" />
              </Field>
              <Field data-invalid={showMismatch || undefined}>
                <FieldLabel htmlFor="key-pass2">Again</FieldLabel>
                <Input id="key-pass2" type="password" value={pass2} onChange={(e) => setPass2(e.target.value)} autoComplete="new-password" aria-invalid={showMismatch || undefined} />
              </Field>
            </div>
            {showMismatch && <FieldError>The passphrases differ.</FieldError>}
            <Field orientation="horizontal">
              <Checkbox id="key-file" checked={file} onCheckedChange={(v) => setFile(v === true)} />
              <FieldLabel htmlFor="key-file" className="font-normal">
                Keep the private key as a file in {store.files} instead of {store.place}
              </FieldLabel>
            </Field>
            <p className="text-xs text-muted-foreground">Security keys (-sk) need a touch: make them with ferrybox keys new -type ed25519-sk.</p>
            {error && (
              <Alert variant="destructive">
                <TriangleAlertIcon />
                <AlertTitle>Not generated</AlertTitle>
                <AlertDescription>{error}</AlertDescription>
              </Alert>
            )}
          </FieldGroup>
          <DialogFooter>
            <Button type="submit" disabled={busy || mismatch || !name.trim()}>
              {busy && <Spinner data-icon="inline-start" />}
              Generate
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

// ---------- Import ----------

const maxUpload = 64 << 10

type Dropped = { data: string; filename: string; pub?: string }

// readDrop picks the key out of dropped files: a private key and, if it
// came along, its .pub; or a .pub alone.
async function readDrop(files: File[]): Promise<Dropped> {
  if (files.length === 0) throw new Error("No file was dropped.")
  if (files.length > 2) throw new Error("Drop one key: the private key file, with its .pub if you like.")
  for (const f of files) if (f.size > maxUpload) throw new Error(`${f.name} is larger than 64 KiB: not a key file.`)
  const pubs = files.filter((f) => f.name.endsWith(".pub"))
  const others = files.filter((f) => !f.name.endsWith(".pub"))
  if (others.length > 1) throw new Error("Drop one private key at a time.")
  if (others.length === 1) {
    return { data: await others[0].text(), filename: others[0].name, pub: pubs[0] ? await pubs[0].text() : undefined }
  }
  if (pubs.length > 1) throw new Error("Drop one public key at a time.")
  return { data: await pubs[0].text(), filename: pubs[0].name }
}

export function ImportDialog({
  open,
  onOpenChange,
  onDone,
  store,
}: {
  open: boolean
  onOpenChange: (o: boolean) => void
  onDone: (k: KeyDetail) => void
  store: StoreWords
}) {
  const [dropped, setDropped] = React.useState<Dropped>()
  const [name, setName] = React.useState("")
  const [pass, setPass] = React.useState("")
  const [needPass, setNeedPass] = React.useState(false)
  const [over, setOver] = React.useState(false)
  const [busy, setBusy] = React.useState(false)
  const [error, setError] = React.useState<string>()
  const input = React.useRef<HTMLInputElement>(null)

  const take = (files: File[]) => {
    setError(undefined)
    readDrop(files).then(
      (d) => {
        setDropped(d)
        setNeedPass(false)
        setPass("")
      },
      (e: Error) => setError(e.message)
    )
  }

  const close = (o: boolean) => {
    if (busy) return
    if (!o) {
      setDropped(undefined)
      setPass("")
    }
    onOpenChange(o)
  }

  const submit = (e: React.FormEvent) => {
    e.preventDefault()
    if (!dropped) return
    setBusy(true)
    setError(undefined)
    // onDone toasts the imported key; the dialog shows a failure.
    runAction(
      () => keysApi.import({ data: dropped.data, pub: dropped.pub, filename: dropped.filename, name: name.trim() || undefined, passphrase: pass || undefined }),
      { error: "The key was not imported", quiet: true, invalidate: keysKeys.list }
    ).then((r) => {
      setBusy(false)
      if (r.ok) {
        setDropped(undefined)
        setPass("")
        onOpenChange(false)
        onDone(r.value)
        return
      }
      const err = r.error as Error
      // The first answer for an encrypted key just asks for its
      // passphrase: show the field, not a failure.
      if (/passphrase/i.test(err.message)) {
        setNeedPass(true)
        if (!pass) return
      }
      setError(message(err))
    })
  }

  return (
    <Dialog open={open} onOpenChange={close}>
      <DialogContent className="sm:max-w-lg">
        <form onSubmit={submit} className="flex flex-col gap-6">
          <DialogHeader>
            <DialogTitle>Import a key</DialogTitle>
            <DialogDescription>
              Drop a private key (OpenSSH or PEM), with its .pub if you have it, or a public key alone. The private key moves into {store.place};
              the file you dropped is left as it is.
            </DialogDescription>
          </DialogHeader>
          <FieldGroup>
            <button
              type="button"
              onClick={() => input.current?.click()}
              onDragOver={(e) => {
                e.preventDefault()
                setOver(true)
              }}
              onDragLeave={() => setOver(false)}
              onDrop={(e) => {
                e.preventDefault()
                setOver(false)
                take(Array.from(e.dataTransfer.files))
              }}
              className={`flex flex-col items-center gap-2 rounded-lg border border-dashed p-6 text-center text-sm transition-colors ${over ? "border-primary bg-primary/5" : "hover:bg-muted/50"}`}
            >
              <FileUpIcon className="size-6 text-muted-foreground" />
              {dropped ? (
                <span>
                  <span className="font-medium">{dropped.filename}</span>
                  {dropped.pub && <span className="text-muted-foreground"> and its .pub</span>}
                </span>
              ) : (
                <span className="text-muted-foreground">Drop the key file here, or click to choose it</span>
              )}
              <span className="text-xs text-muted-foreground">Tip: in the file picker, ⌘⇧. shows hidden folders such as ~/.ssh</span>
            </button>
            <input
              ref={input}
              type="file"
              multiple
              className="hidden"
              onChange={(e) => {
                take(Array.from(e.target.files ?? []))
                e.target.value = ""
              }}
            />
            <Field>
              <FieldLabel htmlFor="import-name">Name</FieldLabel>
              <Input id="import-name" value={name} onChange={(e) => setName(e.target.value)} placeholder={dropped ? baseName(dropped.filename).replace(/\.pub$/, "") : "the file's name"} autoComplete="off" spellCheck={false} />
            </Field>
            {needPass && (
              <Field>
                <FieldLabel htmlFor="import-pass">Passphrase</FieldLabel>
                <Input id="import-pass" type="password" value={pass} onChange={(e) => setPass(e.target.value)} autoComplete="off" autoFocus />
                <FieldDescription>The key file is encrypted. The passphrase is used once to read it and not kept.</FieldDescription>
              </Field>
            )}
            {error && (
              <Alert variant="destructive">
                <TriangleAlertIcon />
                <AlertTitle>Not imported</AlertTitle>
                <AlertDescription>{error}</AlertDescription>
              </Alert>
            )}
          </FieldGroup>
          <DialogFooter>
            <Button type="submit" disabled={busy || !dropped}>
              {busy && <Spinner data-icon="inline-start" />}
              Import
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

// ---------- Install ----------

// minSec is a short wait as "1 min 59 s" (format.countdown would round 119 s
// down to "1 min").
function minSec(seconds: number): string {
  const s = Math.ceil(seconds)
  const m = Math.floor(s / 60)
  return m === 0 ? `${s} s` : s % 60 ? `${m} min ${s % 60} s` : `${m} min`
}

// PromptBox shows the question an install's ssh waits on. A password is
// answered here (sent once to that ssh; never saved or shown again);
// anything else is answered in the terminal.
function PromptBox({
  prompt,
  now,
  onAnswered,
  autoFocus = true,
}: {
  prompt: Prompt
  now: number
  onAnswered: () => void
  // autoFocus: off where the question can appear while you type elsewhere.
  autoFocus?: boolean
}) {
  const [answer, setAnswer] = React.useState("")
  const [busy, setBusy] = React.useState(false)
  const [error, setError] = React.useState<string>()
  const left = (new Date(prompt.expires).getTime() - now) / 1000

  const send = (e: React.FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError(undefined)
    runAction(() => keysApi.answer(prompt.id, answer), {
      success: "Answered ssh",
      error: "ssh did not get the answer",
      quiet: true,
      invalidate: "/v1/prompts",
    }).then((r) => {
      setAnswer("")
      setBusy(false)
      if (r.ok) onAnswered()
      else setError(message(r.error as Error))
    })
  }
  const skip = () => {
    setAnswer("")
    setBusy(true)
    runAction(() => keysApi.dismiss(prompt.id), {
      success: "Skipped the question",
      error: "The question was not skipped",
      quiet: true,
      invalidate: "/v1/prompts",
    }).then((r) => {
      if (r.ok) onAnswered()
      else {
        setBusy(false)
        setError(message(r.error as Error))
      }
    })
  }

  return (
    <Alert>
      <KeyRoundIcon />
      <AlertTitle>ssh asks: {prompt.text.trim() || prompt.kind}</AlertTitle>
      <AlertDescription className="flex w-full flex-col gap-3">
        {prompt.kind === "password" ? (
          <form onSubmit={send} className="flex w-full flex-col gap-2">
            <div className="flex w-full gap-2">
              <Input
                type="password"
                value={answer}
                onChange={(e) => setAnswer(e.target.value)}
                autoComplete="off"
                autoFocus={autoFocus}
                aria-label={`Password for ${prompt.host}`}
                disabled={busy}
              />
              <Button type="submit" disabled={busy || !answer}>
                {busy && <Spinner data-icon="inline-start" />}
                Send
              </Button>
              <Button type="button" variant="outline" disabled={busy} onClick={skip}>
                Skip
              </Button>
            </div>
            <span className="text-xs">
              Sent once to this ssh and not saved. {left > 0 ? `${minSec(left)} left to answer here.` : "Answer in the terminal now."}
            </span>
          </form>
        ) : (
          <span>
            Answer it in a terminal: <code className="font-mono">ferrybox prompts answer {prompt.id}</code>
            {prompt.kind === "host_key" && " yes (after checking the fingerprint)"}.
          </span>
        )}
        {prompt.note && <span className="text-xs">{sentence(prompt.note)}</span>}
        {error && <span className="text-destructive">{error}</span>}
      </AlertDescription>
    </Alert>
  )
}

export function JobStatus({ job, prompts, now, onAnswered }: { job: KeyJob; prompts: Prompt[]; now: number; onAnswered: () => void }) {
  const p = promptFor(job, prompts)
  if (job.state === "done") {
    return (
      <Alert>
        <CheckCircle2Icon />
        <AlertTitle>{job.result === "present" ? `${job.key} was already on ${job.host}` : `Installed ${job.key} on ${job.host}`}</AlertTitle>
        <AlertDescription>{job.result === "present" ? "Nothing changed on the server." : "Its line was added to ~/.ssh/authorized_keys there."}</AlertDescription>
      </Alert>
    )
  }
  if (job.state === "failed") {
    const hk = job.host_key_changed
    return (
      <Alert variant="destructive">
        <TriangleAlertIcon />
        <AlertTitle>{hk ? `${job.host}'s host key changed: nothing was installed` : "Not installed"}</AlertTitle>
        <AlertDescription>
          {hk ? (
            <span>
              The server sent {hk.Now || "a key"}; known_hosts has {(hk.Known ?? []).join(", ") || "another one"}. If you expected this (a rebuilt
              server), remove the old entry with <code className="font-mono">ssh-keygen -R {hk.Name || job.host}</code> and try again.
            </span>
          ) : (
            sentence(job.error ?? "the install failed")
          )}
        </AlertDescription>
      </Alert>
    )
  }
  return (
    <div className="flex flex-col gap-3">
      <p className="flex items-center gap-2 text-sm text-muted-foreground">
        <Spinner />
        {job.state === "waiting-for-you" ? `ssh to ${job.host} waits for you` : `Connecting to ${job.host}…`}
      </p>
      {job.state === "waiting-for-you" &&
        (p ? (
          <PromptBox key={p.id} prompt={p} now={now} onAnswered={onAnswered} />
        ) : (
          <p className="text-sm text-muted-foreground">
            The question is older than 2 minutes, so only the terminal answers it: <code className="font-mono">ferrybox prompts</code>.
          </p>
        ))}
    </div>
  )
}

// useNow ticks every second while on.
export function useNow(on: boolean) {
  const [now, setNow] = React.useState(() => Date.now())
  React.useEffect(() => {
    if (!on) return
    const id = window.setInterval(() => setNow(Date.now()), 1000)
    return () => window.clearInterval(id)
  }, [on])
  return now
}

// useKeyJob starts an install of a key on a host and follows the job (and,
// while it waits, the held questions) once a second; onFinished gets the
// job once it is done or failed.
export function useKeyJob(onFinished: (job: KeyJob) => void) {
  const [job, setJob] = React.useState<KeyJob>()
  const [prompts, setPrompts] = React.useState<Prompt[]>([])
  const [busy, setBusy] = React.useState(false)
  const [error, setError] = React.useState<string>()
  const live = !!job && (job.state === "running" || job.state === "waiting-for-you")
  const now = useNow(live)
  const finishedRef = React.useRef(onFinished)
  React.useEffect(() => {
    finishedRef.current = onFinished
  })

  const jobID = job?.id
  React.useEffect(() => {
    if (!jobID || !live) return
    let stop = false
    const tick = async () => {
      try {
        const j = await keysApi.job(jobID)
        if (stop) return
        setJob(j)
        if (j.state === "waiting-for-you") {
          const ps = await keysApi.prompts()
          if (!stop) setPrompts(ps.prompts)
        }
        if (j.state === "done" || j.state === "failed") finishedRef.current(j)
      } catch (e) {
        if (!stop) setError(message(e as Error))
      }
    }
    const id = window.setInterval(tick, 1000)
    tick()
    return () => {
      stop = true
      window.clearInterval(id)
    }
  }, [jobID, live])

  const start = (keyID: string, host: string) => {
    setBusy(true)
    setError(undefined)
    // The job's end toasts the outcome; the dialog shows a failure to start.
    runAction(() => keysApi.install(keyID, host), {
      success: (j) => `Installing ${j.key} on ${j.host}`,
      error: "The install did not start",
      quiet: true,
      invalidate: "/v1/key-jobs",
    }).then((r) => {
      setBusy(false)
      if (r.ok) setJob(r.value)
      else setError(message(r.error as Error))
    })
  }

  return { job, prompts, busy, error, live, now, start, clearPrompts: () => setPrompts([]) }
}

export function InstallDialog({
  target,
  hosts,
  onOpenChange,
  onFinished,
}: {
  target?: KeyDetail
  hosts: string[]
  onOpenChange: (o: boolean) => void
  onFinished: (job: KeyJob) => void
}) {
  const [host, setHost] = React.useState<string>()
  const { job, prompts, busy, error, live, now, start: startJob, clearPrompts } = useKeyJob(onFinished)

  const start = (e: React.FormEvent) => {
    e.preventDefault()
    if (!target || !host) return
    startJob(target.id, host)
  }

  return (
    <Dialog open={!!target} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-lg">
        {/* The prompt box below has a form of its own, so this one wraps only
            the host field and is submitted by the footer button (forms must
            not nest). */}
        <div className="flex flex-col gap-6">
          <DialogHeader>
            <DialogTitle>Install {target?.name} on a server</DialogTitle>
            <DialogDescription>
              Adds the public key to ~/.ssh/authorized_keys on the server, over ssh. If ssh asks for a password, answer it here.
            </DialogDescription>
          </DialogHeader>
          <FieldGroup>
            <form id="install-key" onSubmit={start}>
              <Field data-disabled={job ? true : undefined}>
                <FieldLabel htmlFor="install-host">Host</FieldLabel>
                <Select value={host} onValueChange={setHost} disabled={!!job}>
                  <SelectTrigger id="install-host" className="w-full">
                    <SelectValue placeholder={hosts.length ? "Choose a host" : "No hosts yet"} />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectGroup>
                      {hosts.map((h) => (
                        <SelectItem key={h} value={h}>
                          {h}
                          {target?.hosts?.includes(h) && <span className="text-muted-foreground"> · uses this key</span>}
                        </SelectItem>
                      ))}
                    </SelectGroup>
                  </SelectContent>
                </Select>
                <FieldDescription>Hosts from your SSH config and ferrybox's. Add one on the Hosts screen.</FieldDescription>
              </Field>
            </form>
            {job && <JobStatus job={job} prompts={prompts} now={now} onAnswered={clearPrompts} />}
            {error && (
              <Alert variant="destructive">
                <TriangleAlertIcon />
                <AlertTitle>Not started</AlertTitle>
                <AlertDescription>{error}</AlertDescription>
              </Alert>
            )}
          </FieldGroup>
          <DialogFooter>
            {job && !live ? (
              <Button type="button" onClick={() => onOpenChange(false)}>
                Close
              </Button>
            ) : (
              <Button type="submit" form="install-key" disabled={busy || !host || !!job}>
                {(busy || live) && <Spinner data-icon="inline-start" />}
                {live ? "Installing" : "Install"}
              </Button>
            )}
          </DialogFooter>
        </div>
      </DialogContent>
    </Dialog>
  )
}

// ---------- Remove ----------

// again: the daemon refused the last confirmation (the key changed, or the
// question ran out), so this asks once more.
export type Removal = { keys: KeyDetail[]; tokens: Record<string, string>; again?: boolean }

export function RemoveDialog({
  removal,
  onClose,
  onRemoved,
  onStale,
}: {
  removal?: Removal
  onClose: () => void
  onRemoved: () => void
  // onStale asks again for keys whose confirmation the daemon refused (409).
  onStale: (ks: KeyDetail[]) => void
}) {
  const [busy, setBusy] = React.useState(false)
  const ks = removal?.keys ?? []
  const one = ks.length === 1 ? ks[0] : undefined
  const used = ks.filter((k) => (k.hosts ?? []).length > 0)
  const sks = ks.filter((k) => k.location === "security-key")
  return (
    <AlertDialog open={!!removal} onOpenChange={(o) => !o && !busy && onClose()}>
      <AlertDialogContent className="data-[size=default]:sm:max-w-lg">
        <AlertDialogHeader>
          <AlertDialogTitle>{one ? `Remove ${one.name}?` : `Remove ${ks.length} keys?`}</AlertDialogTitle>
          <AlertDialogDescription>
            {removal?.again && "It changed since you were asked, or the question ran out: confirm once more. "}
            {one
              ? one.location === "public-only"
                ? "ferrybox forgets this public key."
                : one.location === "security-key"
                  ? `The key itself stays on your security key: ferrybox removes only its record of it and its copy of the key handle${one.path ? ` (${one.path} is left as it is)` : ""}. Without a handle the key cannot log in, unless it is resident on the device (ssh-keygen -K gets the handle back).`
                  : "The private key is deleted from ferrybox: there is no undo, and no copy unless you exported one."
              : `${ks.map((k) => k.name).join(", ")}. Their private keys are deleted from ferrybox: there is no undo.${
                  sks.length > 0 ? ` ${sks.map((k) => k.name).join(", ")} stay${sks.length === 1 ? "s" : ""} on the security key: only ferrybox's record and key handle go.` : ""
                }`}{" "}
            {used.length > 0 && `Servers keep the public key in their authorized_keys; hosts that log in with it (${used.flatMap((k) => k.hosts ?? []).join(", ")}) stop working through ferrybox.`}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel disabled={busy}>Cancel</AlertDialogCancel>
          <AlertDialogAction
            variant="destructive"
            disabled={busy}
            onClick={(e) => {
              e.preventDefault()
              if (!removal) return
              setBusy(true)
              const run = async () => {
                const r = await runAction(
                  async () => {
                    const failed: string[] = []
                    const stale: KeyDetail[] = []
                    for (const k of removal.keys) {
                      try {
                        await keysApi.remove(k.id, removal.tokens[k.id])
                      } catch (err) {
                        if (err instanceof ApiError && err.status === 409) stale.push(k)
                        else failed.push(`${k.name}: ${message(err as Error)}`)
                      }
                    }
                    return { failed, stale, done: removal.keys.length - failed.length - stale.length }
                  },
                  {
                    success: ({ done }) => (done > 0 ? (done === 1 && one ? `Removed ${one.name}` : `Removed ${plural(done, "key")}`) : undefined),
                    error: "The keys were not removed",
                    invalidate: keysKeys.list,
                  }
                )
                if (!r.ok) return
                if (r.value.stale.length) onStale(r.value.stale)
                if (r.value.failed.length) toast.error("Some keys were not removed", { description: r.value.failed.join("; ") })
              }
              run().finally(() => {
                setBusy(false)
                onRemoved()
                onClose()
              })
            }}
          >
            {busy && <Spinner data-icon="inline-start" />}
            Remove
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}

// ---------- Page ----------

function rowsOf(list?: KeyList): Row[] {
  if (!list) return []
  const keys: Row[] = list.keys.map((k) => ({
    kind: "key",
    id: k.id,
    name: k.name,
    type: k.type,
    bits: k.bits,
    fingerprint: k.fingerprint,
    where: k.location,
    hosts: k.hosts ?? [],
    created: k.created,
    hidden: !!k.hidden,
    href: keyPath(k.id),
    key: k,
  }))
  const found: Row[] = (list.ssh_dir ?? [])
    .filter((f) => !f.imported)
    .map((f) => ({
      kind: "found",
      id: "found:" + f.Path,
      name: baseName(f.Path),
      type: f.Type,
      bits: f.Bits,
      fingerprint: f.Fingerprint,
      where: "ssh-dir",
      hosts: [],
      hidden: !!f.hidden,
      href: keyPath(f.ID),
      found: f,
    }))
  return [...keys, ...found]
}

type WhereFilter = "all" | "ferrybox" | "ssh-dir"

// WaitingPrompts lists the password questions ssh waits on (from Home's
// "Needs you" or after the install dialog was closed), to answer here.
export function WaitingPrompts({ prompts }: { prompts: Poll<{ prompts: Prompt[] }> }) {
  const list = prompts.data?.prompts ?? []
  const now = useNow(list.length > 0)
  if (list.length === 0) return null
  return (
    <section className="flex flex-col gap-3" aria-label="ssh is waiting for you">
      {list.map((p) => (
        <div key={p.id} className="flex flex-col gap-1">
          <p className="text-sm text-muted-foreground">
            {p.host} · {p.job}
          </p>
          <PromptBox prompt={p} now={now} onAnswered={prompts.refresh} autoFocus={false} />
        </div>
      ))}
    </section>
  )
}

// useShowHidden is the "Show hidden" preference (lib/keys): kept in this
// browser, shared with the command box.
export function useShowHidden(): [boolean, (on: boolean) => void] {
  const on = React.useSyncExternalStore(subscribeShowHidden, showHiddenKeys)
  return [on, setShowHiddenKeys]
}

// HiddenNote says what hiding means, wherever a key can be hidden.
export const hiddenNote = "Hidden keys still work: the agent signs with them and hosts keep using them. Hiding only keeps them out of lists."

export function KeysPage({ hosts, prompts }: { hosts: Poll<HostsResponse>; prompts: Poll<{ prompts: Prompt[] }> }) {
  const list = useQuery<KeyList>(keysKeys.list, { pollMs: 30_000 })
  const [query, setQuery] = React.useState("")
  const [where, setWhere] = React.useState<WhereFilter>("all")
  const [type, setType] = React.useState<"all" | KeyType>("all")
  const [showHidden, setShowHidden] = useShowHidden()
  const [sort, setSort] = React.useState<{ key: SortKey; desc: boolean }>({ key: "name", desc: false })
  const [selected, setSelected] = React.useState<Set<string>>(new Set())
  const [dialog, setDialog] = React.useState<{ kind?: "generate" | "import"; n: number }>({ n: 0 })
  const [installing, setInstalling] = React.useState<{ key?: KeyDetail; n: number }>({ n: 0 })
  const [removal, setRemoval] = React.useState<Removal>()

  // ?new=generate|import opens that dialog (the command box's actions).
  // The dialog opens while rendering (React's "adjust state when a prop
  // changes"); the effect then takes the parameter out of the address.
  const asked = useSearchParam("new")
  const [seen, setSeen] = React.useState<string>()
  if (asked !== seen) {
    setSeen(asked)
    if (asked === "generate" || asked === "import") setDialog((d) => ({ kind: asked, n: d.n + 1 }))
  }
  React.useEffect(() => {
    if (asked) setSearchParams({ new: undefined }, { replace: true })
  }, [asked])

  const everything = React.useMemo(() => rowsOf(list.data), [list.data])
  const hidden = hiddenCount(list.data)
  // Hidden keys are left out unless "Show hidden" is on (T-67).
  const all = React.useMemo(() => everything.filter((r) => showHidden || !r.hidden), [everything, showHidden])
  const store = storeWords(list.data?.secret_store, useSSHFolder())
  const hostNames = React.useMemo(
    () => (hosts.data?.hosts ?? []).filter((h) => !h.shadowed).map((h) => h.name).sort((a, b) => a.localeCompare(b)),
    [hosts.data]
  )
  const types = React.useMemo(() => Array.from(new Set(all.map((r) => r.type))).sort(), [all])

  const rows = React.useMemo(() => {
    const q = query.trim().toLowerCase()
    const cmp = (a: Row, b: Row) => {
      switch (sort.key) {
        case "type":
          return typeText(a.type, a.bits).localeCompare(typeText(b.type, b.bits))
        case "hosts":
          return a.hosts.length - b.hosts.length
        case "age":
          // Oldest first when ascending; ~/.ssh files (no date) last.
          return (a.created ? new Date(a.created).getTime() : Infinity) - (b.created ? new Date(b.created).getTime() : Infinity)
        default:
          return a.name.localeCompare(b.name)
      }
    }
    return all
      .filter((r) => where === "all" || (where === "ssh-dir" ? r.kind === "found" : r.kind === "key"))
      .filter((r) => type === "all" || r.type === type)
      .filter((r) => !q || [r.name, r.fingerprint, r.type, ...r.hosts].some((v) => v.toLowerCase().includes(q)))
      .sort((a, b) => cmp(a, b) * (sort.desc ? -1 : 1))
  }, [all, query, where, type, sort])

  const counts = { all: all.length, ferrybox: all.filter((r) => r.kind === "key").length, ssh: all.filter((r) => r.kind === "found").length }
  const visibleIDs = rows.filter((r) => r.kind === "key").map((r) => r.id)
  const chosen = rows.filter((r): r is Extract<Row, { kind: "key" }> => r.kind === "key" && selected.has(r.id))
  const allChosen = visibleIDs.length > 0 && visibleIDs.every((id) => selected.has(id))

  const onSort = (k: SortKey) => setSort((s) => ({ key: k, desc: s.key === k ? !s.desc : false }))
  const toggle = (id: string, on: boolean) =>
    setSelected((s) => {
      const n = new Set(s)
      if (on) n.add(id)
      else n.delete(id)
      return n
    })

  const askRemove = (ks: KeyDetail[], again = false) => {
    // Only a failure toasts: the confirm dialog opens.
    runAction(() => Promise.all(ks.map((k) => keysApi.askRemove(k.id).then((c) => [k.id, c.confirm] as const))), { error: "Not removed" }).then(
      (r) => r.ok && setRemoval({ keys: ks, tokens: Object.fromEntries(r.value), again })
    )
  }

  const added = (verb: string) => (k: KeyDetail) => {
    toast.success(`${verb} ${k.name}`, {
      description: `${typeText(k.type, k.bits)} · ${k.fingerprint}`,
      action: { label: "Copy public key", onClick: () => void copyPublic([{ kind: "key", id: k.id, key: k }]) },
    })
    queryCache.invalidate(keysKeys.list)
  }

  const anyKey = (r: Row) => (r.kind === "key" ? { kind: "key" as const, key: r.key } : { kind: "found" as const, found: r.found })

  return (
    <div className="flex flex-col gap-6">
      <header className="flex flex-wrap items-end justify-between gap-4">
        <div className="flex flex-col gap-1">
          <h1 className="text-3xl font-semibold tracking-tight">Keys</h1>
          <p className="text-muted-foreground">Your SSH keys: kept in {store.place}, installed on servers, used by your hosts.</p>
        </div>
        <div className="flex gap-2">
          <Button variant="outline" onClick={() => setDialog((d) => ({ kind: "import", n: d.n + 1 }))}>
            <UploadIcon data-icon="inline-start" />
            Import
          </Button>
          <Button onClick={() => setDialog((d) => ({ kind: "generate", n: d.n + 1 }))}>
            <PlusIcon data-icon="inline-start" />
            Generate key
          </Button>
        </div>
      </header>

      {/* The install dialog shows its own job's question. */}
      {!installing.key && <WaitingPrompts prompts={prompts} />}

      <Card>
        <CardContent className="flex flex-col gap-4">
          <div className="flex flex-wrap items-center gap-2">
            <div className="relative min-w-48 flex-1">
              <SearchIcon className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" />
              <Input value={query} onChange={(e) => setQuery(e.target.value)} placeholder="Search name, fingerprint or host" className="pl-8" aria-label="Search keys" />
            </div>
            <ToggleGroup type="single" variant="outline" size="sm" value={where} onValueChange={(v) => v && setWhere(v as WhereFilter)} aria-label="Which keys">
              <ToggleGroupItem value="all">All {counts.all}</ToggleGroupItem>
              <ToggleGroupItem value="ferrybox">ferrybox {counts.ferrybox}</ToggleGroupItem>
              <ToggleGroupItem value="ssh-dir">In ~/.ssh {counts.ssh}</ToggleGroupItem>
            </ToggleGroup>
            <Select value={type} onValueChange={(v) => setType(v as "all" | KeyType)}>
              <SelectTrigger size="sm" className="w-36" aria-label="Key type">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectGroup>
                  <SelectItem value="all">All types</SelectItem>
                  {types.map((t) => (
                    <SelectItem key={t} value={t}>
                      {typeLabel[t]}
                    </SelectItem>
                  ))}
                </SelectGroup>
              </SelectContent>
            </Select>
            {(hidden > 0 || showHidden) && (
              <Tooltip>
                <TooltipTrigger asChild>
                  <Button variant={showHidden ? "secondary" : "outline"} size="sm" aria-pressed={showHidden} onClick={() => setShowHidden(!showHidden)}>
                    {showHidden ? <EyeIcon data-icon="inline-start" /> : <EyeOffIcon data-icon="inline-start" />}
                    {showHidden ? `Showing hidden (${hidden})` : `Show hidden (${hidden})`}
                  </Button>
                </TooltipTrigger>
                <TooltipContent className="max-w-xs">{hiddenNote}</TooltipContent>
              </Tooltip>
            )}
          </div>

          {chosen.length > 0 && (
            <div className="flex flex-wrap items-center gap-2 rounded-md border bg-muted/50 px-3 py-2 text-sm">
              <span className="font-medium">{plural(chosen.length, "key")} selected</span>
              <Button size="sm" variant="outline" onClick={() => void copyPublic(chosen)}>
                <CopyIcon data-icon="inline-start" />
                Copy public keys
              </Button>
              <Button size="sm" variant="outline" className="text-destructive" onClick={() => askRemove(chosen.map((r) => r.key))}>
                <Trash2Icon data-icon="inline-start" />
                Remove
              </Button>
              <Button size="sm" variant="ghost" className="ml-auto" onClick={() => setSelected(new Set())}>
                <XIcon data-icon="inline-start" />
                Clear
              </Button>
            </div>
          )}

          {!list.data ? (
            list.error ? (
              <Alert variant="destructive">
                <TriangleAlertIcon />
                <AlertTitle>Could not read your keys</AlertTitle>
                <AlertDescription>{sentence(list.error.message)}</AlertDescription>
              </Alert>
            ) : (
              <div className="flex flex-col gap-2">
                <Skeleton className="h-9 w-full" />
                <Skeleton className="h-9 w-full" />
                <Skeleton className="h-9 w-full" />
              </div>
            )
          ) : everything.length === 0 ? (
            <Empty>
              <EmptyHeader>
                <EmptyMedia variant="icon">
                  <KeyRoundIcon />
                </EmptyMedia>
                <EmptyTitle>No keys yet</EmptyTitle>
                <EmptyDescription>Generate one, or import a key you already use.</EmptyDescription>
              </EmptyHeader>
              <EmptyContent className="flex-row justify-center">
                <Button onClick={() => setDialog((d) => ({ kind: "generate", n: d.n + 1 }))}>
                  <PlusIcon data-icon="inline-start" />
                  Generate key
                </Button>
                <Button variant="outline" onClick={() => setDialog((d) => ({ kind: "import", n: d.n + 1 }))}>
                  <UploadIcon data-icon="inline-start" />
                  Import
                </Button>
              </EmptyContent>
            </Empty>
          ) : rows.length === 0 ? (
            <Empty>
              <EmptyHeader>
                <EmptyTitle>{all.length === 0 ? "Every key is hidden" : "No keys match"}</EmptyTitle>
                <EmptyDescription>
                  {all.length === 0 ? hiddenNote : query.trim() ? `Nothing matches “${query.trim()}”.` : "No key of this kind."}
                </EmptyDescription>
              </EmptyHeader>
              <EmptyContent>
                <Button
                  variant="outline"
                  onClick={() => {
                    setQuery("")
                    setWhere("all")
                    setType("all")
                    if (all.length === 0) setShowHidden(true)
                  }}
                >
                  {all.length === 0 ? `Show hidden (${hidden})` : "Show all keys"}
                </Button>
              </EmptyContent>
            </Empty>
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead className="w-0">
                    <SelectAllCheckbox
                      all={allChosen}
                      some={chosen.length > 0}
                      onCheckedChange={(v) => setSelected(v === true ? new Set(visibleIDs) : new Set())}
                      disabled={visibleIDs.length === 0}
                      aria-label="Select all keys"
                    />
                  </TableHead>
                  <SortHead k="name" sort={sort} onSort={onSort}>
                    Key
                  </SortHead>
                  <SortHead k="type" sort={sort} onSort={onSort} className="hidden lg:table-cell">
                    Type
                  </SortHead>
                  <TableHead className="hidden lg:table-cell">Where</TableHead>
                  <TableHead className="hidden xl:table-cell">Fingerprint</TableHead>
                  <SortHead k="hosts" sort={sort} onSort={onSort} className="hidden lg:table-cell">
                    Used on
                  </SortHead>
                  <SortHead k="age" sort={sort} onSort={onSort} className="hidden lg:table-cell">
                    Age
                  </SortHead>
                  <TableHead className="w-0">
                    <span className="sr-only">Actions</span>
                  </TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {rows.map((r) => {
                  const link = rowLink(r.href)
                  return (
                    <TableRow
                      key={r.id}
                      data-state={selected.has(r.id) ? "selected" : undefined}
                      data-hidden={r.hidden || undefined}
                      {...link}
                      className={cn(link.className, r.hidden && "text-muted-foreground [&>td]:opacity-75")}
                    >
                      <TableCell>
                        {r.kind === "key" && <Checkbox checked={selected.has(r.id)} onCheckedChange={(v) => toggle(r.id, v === true)} aria-label={`Select ${r.name}`} />}
                      </TableCell>
                      <TableCell className="font-medium">
                        <span className="flex items-center gap-2">
                          <Link href={r.href} className="max-w-[40vw] truncate underline-offset-4 hover:underline lg:max-w-none">
                            {r.name}
                          </Link>
                          {r.hidden && (
                            <Tooltip>
                              <TooltipTrigger asChild>
                                <Badge variant="outline" className="text-muted-foreground">
                                  <EyeOffIcon data-icon="inline-start" />
                                  hidden
                                </Badge>
                              </TooltipTrigger>
                              <TooltipContent className="max-w-xs">{hiddenNote}</TooltipContent>
                            </Tooltip>
                          )}
                          {r.kind === "key" && r.key.encrypted && (
                            <Tooltip>
                              <TooltipTrigger asChild>
                                <Badge variant="outline">passphrase</Badge>
                              </TooltipTrigger>
                              <TooltipContent>Stored encrypted: using it asks for the passphrase.</TooltipContent>
                            </Tooltip>
                          )}
                        </span>
                        <span className="text-xs font-normal text-muted-foreground lg:hidden">
                          {typeText(r.type, r.bits)} · {whereText(r.where, store)}
                        </span>
                      </TableCell>
                      <TableCell className="hidden text-muted-foreground lg:table-cell">{typeText(r.type, r.bits)}</TableCell>
                      <TableCell className="hidden lg:table-cell">
                        <Tooltip>
                          <TooltipTrigger asChild>
                            <Badge variant={r.kind === "found" || r.hidden ? "secondary" : "default"}>{whereText(r.where, store)}</Badge>
                          </TooltipTrigger>
                          <TooltipContent className="max-w-xs">
                            {whereTip(r.where, store)}
                            {r.kind === "found" && ` (${r.found.Path})`}
                          </TooltipContent>
                        </Tooltip>
                      </TableCell>
                      <TableCell className="hidden xl:table-cell">
                        <Tooltip>
                          <TooltipTrigger asChild>
                            <span className="block max-w-48 cursor-default truncate font-mono text-xs text-muted-foreground">{r.fingerprint}</span>
                          </TooltipTrigger>
                          <TooltipContent className="font-mono">{r.fingerprint}</TooltipContent>
                        </Tooltip>
                      </TableCell>
                      <TableCell className="hidden lg:table-cell">
                        {r.hosts.length === 0 ? (
                          <span className="text-muted-foreground">{r.kind === "found" ? "–" : "no hosts"}</span>
                        ) : (
                          <Tooltip>
                            <TooltipTrigger asChild>
                              <span className="cursor-default">{plural(r.hosts.length, "host")}</span>
                            </TooltipTrigger>
                            <TooltipContent>{r.hosts.join(", ")}</TooltipContent>
                          </Tooltip>
                        )}
                      </TableCell>
                      <TableCell className="hidden text-muted-foreground lg:table-cell">
                        {r.created ? (
                          <Tooltip>
                            <TooltipTrigger asChild>
                              <span className="cursor-default">{timeAgo(r.created).replace(/ ago$/, "")}</span>
                            </TooltipTrigger>
                            <TooltipContent>Added {new Date(r.created).toLocaleString()}</TooltipContent>
                          </Tooltip>
                        ) : (
                          "–"
                        )}
                      </TableCell>
                      <TableCell>
                        <div className="flex items-center justify-end gap-1">
                          {r.hidden ? (
                            <Tooltip>
                              <TooltipTrigger asChild>
                                <Button variant="ghost" size="icon-sm" className="text-foreground" aria-label={`Unhide ${r.name}`} onClick={() => void hideKey(anyKey(r), false)}>
                                  <EyeIcon />
                                </Button>
                              </TooltipTrigger>
                              <TooltipContent>Unhide: list it again</TooltipContent>
                            </Tooltip>
                          ) : r.kind === "key" ? (
                            <Tooltip>
                              <TooltipTrigger asChild>
                                <Button variant="ghost" size="icon-sm" className="hidden sm:inline-flex" aria-label={`Copy ${r.name}'s public key`} onClick={() => void copyPublic([r])}>
                                  <CopyIcon />
                                </Button>
                              </TooltipTrigger>
                              <TooltipContent>Copy public key</TooltipContent>
                            </Tooltip>
                          ) : (
                            <Tooltip>
                              <TooltipTrigger asChild>
                                <Button variant="ghost" size="icon-sm" className="hidden sm:inline-flex" aria-label={`Import ${r.name}`} onClick={() => setDialog((d) => ({ kind: "import", n: d.n + 1 }))}>
                                  <UploadIcon />
                                </Button>
                              </TooltipTrigger>
                              <TooltipContent className="max-w-xs">
                                Drop {r.found.Path} on the Import dialog, or run ferrybox keys import {r.found.Path}
                              </TooltipContent>
                            </Tooltip>
                          )}
                          <DropdownMenu>
                            <DropdownMenuTrigger asChild>
                              <Button variant="ghost" size="icon-sm" aria-label={`More for ${r.name}`} className="text-foreground">
                                <EllipsisIcon />
                              </Button>
                            </DropdownMenuTrigger>
                            <DropdownMenuContent align="end" className="w-auto min-w-44 max-w-64">
                              <DropdownMenuGroup>
                                {r.kind === "key" ? (
                                  <>
                                    <DropdownMenuItem onSelect={() => void copyPublic([r])}>
                                      <CopyIcon />
                                      Copy public key
                                    </DropdownMenuItem>
                                    <DropdownMenuItem onSelect={() => setInstalling((s) => ({ key: r.key, n: s.n + 1 }))}>
                                      <ServerIcon />
                                      Install on a server…
                                    </DropdownMenuItem>
                                  </>
                                ) : (
                                  <DropdownMenuItem onSelect={() => setDialog((d) => ({ kind: "import", n: d.n + 1 }))}>
                                    <UploadIcon />
                                    Import…
                                  </DropdownMenuItem>
                                )}
                                <DropdownMenuItem onSelect={() => void hideKey(anyKey(r), !r.hidden)}>
                                  {r.hidden ? <EyeIcon /> : <EyeOffIcon />}
                                  {r.hidden ? "Unhide" : "Hide"}
                                </DropdownMenuItem>
                              </DropdownMenuGroup>
                              {r.kind === "key" && (
                                <>
                                  <DropdownMenuSeparator />
                                  <DropdownMenuGroup>
                                    <DropdownMenuItem variant="destructive" onSelect={() => askRemove([r.key])}>
                                      <Trash2Icon />
                                      Remove
                                    </DropdownMenuItem>
                                  </DropdownMenuGroup>
                                </>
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

      <GenerateDialog key={`g${dialog.n}`} open={dialog.kind === "generate"} onOpenChange={(o) => !o && setDialog((d) => ({ n: d.n }))} onDone={added("Generated")} store={store} />
      <ImportDialog key={`i${dialog.n}`} open={dialog.kind === "import"} onOpenChange={(o) => !o && setDialog((d) => ({ n: d.n }))} onDone={added("Imported")} store={store} />
      <InstallDialog
        key={`s${installing.n}`}
        target={installing.key}
        hosts={hostNames}
        onOpenChange={(o) => !o && setInstalling((s) => ({ n: s.n }))}
        onFinished={(j) => {
          queryCache.invalidate(keysKeys.list)
          if (!installing.key) {
            if (j.state === "done") toast.success(`Installed ${j.key} on ${j.host}`)
            else toast.error(`${j.key} was not installed on ${j.host}`, { description: j.error })
          }
        }}
      />
      <RemoveDialog
        removal={removal}
        onClose={() => setRemoval(undefined)}
        onRemoved={() => {
          setSelected(new Set())
          queryCache.invalidate(keysKeys.list)
        }}
        onStale={(ks) => askRemove(ks, true)}
      />
    </div>
  )
}
