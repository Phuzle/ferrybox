import * as React from "react"
import {
  ArrowLeftIcon,
  CheckIcon,
  CopyIcon,
  EyeIcon,
  EyeOffIcon,
  KeyRoundIcon,
  RefreshCcwDotIcon,
  ServerIcon,
  Trash2Icon,
  TriangleAlertIcon,
  UploadIcon,
} from "lucide-react"
import { toast } from "sonner"

import { RotateDialog, RotationSection, useRotation } from "@/components/key-rotation"
import { Alert, AlertAction, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty"
import { Separator } from "@/components/ui/separator"
import { Skeleton } from "@/components/ui/skeleton"
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip"
import { useSSHFolder } from "@/hooks/use-ssh-folder"
import { copyText, runAction } from "@/lib/actions"
import type { HostsResponse } from "@/lib/api"
import { sentence, timeAgo } from "@/lib/format"
import {
  baseName,
  findAnyKey,
  hideKey,
  hostPath,
  hostsUsing,
  hostsWithKeyPath,
  keysKeys,
  typeText,
  type AnyKey,
} from "@/lib/keys"
import { keysApi, type KeyDetail, type KeyList, type Prompt } from "@/lib/keys-api"
import { queryCache } from "@/lib/query"
import { Link, navigate } from "@/lib/router"
import type { Poll } from "@/lib/use-poll"
import { useQuery } from "@/lib/use-query"
import {
  hiddenNote,
  InstallDialog,
  RemoveDialog,
  storeWords,
  WaitingPrompts,
  whereText,
  whereTip,
  type Removal,
  type StoreWords,
} from "@/pages/keys"

// KeyPage is one key's own page (/keys/:id, convention 2): what it is, its
// public key, where its private half lives, the hosts that use it, and
// its actions (install, hide, remove). A key file in ~/.ssh that is not
// imported has a page too, with what ferrybox can read of it.
export function KeyPage({ id, hosts, prompts }: { id: string; hosts: Poll<HostsResponse>; prompts: Poll<{ prompts: Prompt[] }> }) {
  const list = useQuery<KeyList>(keysKeys.list, { pollMs: 30_000 })
  const [installing, setInstalling] = React.useState<{ key?: KeyDetail; n: number }>({ n: 0 })
  const [removal, setRemoval] = React.useState<Removal>()
  const [rotating, setRotating] = React.useState(false)
  const k = findAnyKey(list.data, id)
  const rotation = useRotation(k?.kind === "key" ? k.key.id : undefined)
  const store = storeWords(list.data?.secret_store, useSSHFolder())
  const allHosts = React.useMemo(() => hosts.data?.hosts ?? [], [hosts.data])
  const hostNames = React.useMemo(
    () => allHosts.filter((h) => !h.shadowed).map((h) => h.name).sort((a, b) => a.localeCompare(b)),
    [allHosts]
  )

  if (!list.data) {
    return list.error ? (
      <Alert variant="destructive">
        <TriangleAlertIcon />
        <AlertTitle>Could not read your keys</AlertTitle>
        <AlertDescription>{sentence(list.error.message)}</AlertDescription>
      </Alert>
    ) : (
      <div className="flex flex-col gap-4">
        <Skeleton className="h-10 w-64" />
        <Skeleton className="h-48 w-full" />
      </div>
    )
  }
  if (!k) {
    return (
      <Empty className="flex-1">
        <EmptyHeader>
          <EmptyMedia variant="icon">
            <KeyRoundIcon />
          </EmptyMedia>
          <EmptyTitle>No key {id}</EmptyTitle>
          <EmptyDescription>ferrybox has no such key, and none like it is in ~/.ssh. It may have been removed.</EmptyDescription>
        </EmptyHeader>
        <EmptyContent>
          <Button variant="outline" asChild>
            <Link href="/keys">
              <ArrowLeftIcon data-icon="inline-start" />
              All keys
            </Link>
          </Button>
        </EmptyContent>
      </Empty>
    )
  }

  const askRemove = (target: KeyDetail, again = false) => {
    // Only a failure toasts: the confirm dialog opens.
    runAction(() => keysApi.askRemove(target.id), { error: `${target.name} was not removed` }).then(
      (r) => r.ok && setRemoval({ keys: [target], tokens: { [target.id]: r.value.confirm }, again })
    )
  }

  const v = view(k, store)
  const using = hostsUsing(k, allHosts)
  const installed = k.kind === "key" ? (k.key.hosts ?? []) : []

  return (
    <div className="flex max-w-4xl flex-col gap-8">
      <header className="flex flex-wrap items-start justify-between gap-4">
        <div className="flex min-w-0 flex-col gap-1">
          <div className="flex flex-wrap items-center gap-2">
            <h1 className="truncate text-3xl font-semibold tracking-tight">{v.name}</h1>
            <Badge variant="outline">{typeText(v.type, v.bits)}</Badge>
            {v.hidden && (
              <Badge variant="secondary">
                <EyeOffIcon data-icon="inline-start" />
                hidden
              </Badge>
            )}
          </div>
          <p className="text-muted-foreground">{v.summary}</p>
        </div>
        <div className="flex flex-wrap gap-2">
          {k.kind === "key" ? (
            <Button variant="outline" onClick={() => setInstalling((s) => ({ key: k.key, n: s.n + 1 }))}>
              <ServerIcon data-icon="inline-start" />
              Install on a server
            </Button>
          ) : (
            <Button variant="outline" asChild>
              <Link href="/keys?new=import">
                <UploadIcon data-icon="inline-start" />
                Import
              </Link>
            </Button>
          )}
          {k.kind === "key" && rotation?.state !== "active" && (
            <Button variant="outline" onClick={() => setRotating(true)}>
              <RefreshCcwDotIcon data-icon="inline-start" />
              Rotate
            </Button>
          )}
          <Button variant="outline" onClick={() => void hideKey(k, !v.hidden)}>
            {v.hidden ? <EyeIcon data-icon="inline-start" /> : <EyeOffIcon data-icon="inline-start" />}
            {v.hidden ? "Unhide" : "Hide"}
          </Button>
          {k.kind === "key" && (
            <Button variant="outline" className="text-destructive" onClick={() => askRemove(k.key)}>
              <Trash2Icon data-icon="inline-start" />
              Remove
            </Button>
          )}
        </div>
      </header>

      {v.hidden && (
        <Alert>
          <EyeOffIcon />
          <AlertTitle>Hidden from lists</AlertTitle>
          <AlertDescription>{hiddenNote} The Keys list shows it with “Show hidden”.</AlertDescription>
          <AlertAction>
            <Button size="sm" variant="outline" onClick={() => void hideKey(k, false)}>
              Unhide
            </Button>
          </AlertAction>
        </Alert>
      )}

      {/* The install dialog shows its own job's question. */}
      {!installing.key && <WaitingPrompts prompts={prompts} />}

      {rotation && <RotationSection keyID={v.id} rotation={rotation} />}

      <Section title="Key">
        <Field label="Name">{v.name}</Field>
        <Field label="Type">{typeText(v.type, v.bits)}</Field>
        <Field label="Fingerprint">
          <span className="flex min-w-0 items-center gap-1">
            <span className="truncate font-mono text-xs">{v.fingerprint}</span>
            <CopyButton text={v.fingerprint} label="Copy the fingerprint" what="the fingerprint" />
          </span>
        </Field>
        {v.comment && <Field label="Comment">{v.comment}</Field>}
        {k.kind === "key" && (
          <Field label="Created">
            <Tooltip>
              <TooltipTrigger asChild>
                <span className="cursor-default">{timeAgo(k.key.created)}</span>
              </TooltipTrigger>
              <TooltipContent>{new Date(k.key.created).toLocaleString()}</TooltipContent>
            </Tooltip>
          </Field>
        )}
        <Field label="ID">
          <span className="font-mono text-xs">{v.id}</span>
        </Field>
      </Section>

      <Section title="Public key">
        <Field label="authorized_keys line">
          {v.publicKey ? (
            <span className="flex min-w-0 items-start gap-1">
              <code className="min-w-0 rounded-md bg-muted px-2 py-1 font-mono text-xs break-all">{v.publicKey}</code>
              <CopyButton text={v.publicKey} label="Copy the public key" what="the public key" />
            </span>
          ) : (
            <span className="text-muted-foreground">
              In {k.kind === "found" ? (k.found.PubPath || k.found.Path) : "the key"}: ferrybox does not hold it until you import the key.
            </span>
          )}
        </Field>
      </Section>

      <Section title="Where it lives">
        <Field label="Private key">
          <Tooltip>
            <TooltipTrigger asChild>
              <span className="cursor-default">{v.where}</span>
            </TooltipTrigger>
            <TooltipContent className="max-w-xs">{v.whereHelp}</TooltipContent>
          </Tooltip>
        </Field>
        {v.path && (
          <Field label={k.kind === "found" ? "File" : k.kind === "key" && k.key.location === "file" ? "File" : "Imported from"}>
            <span className="flex min-w-0 items-center gap-1">
              <span className="truncate font-mono text-xs">{v.path}</span>
              <CopyButton text={v.path} label="Copy the path" what="the path" />
            </span>
          </Field>
        )}
        {v.passphrase && <Field label="Passphrase">{v.passphrase}</Field>}
      </Section>

      <Section title="Hosts">
        <Field label="Logs in to">
          {using.length === 0 ? (
            <span className="text-muted-foreground">
              No host in your SSH config uses this key{k.kind === "key" ? ": pick it when you add or edit a host" : ""}.
            </span>
          ) : (
            <span className="flex flex-col gap-1">
              <HostLinks names={using.map((h) => h.name)} known={hostNames} />
              <Link href={hostsWithKeyPath(v.id)} className="w-fit text-muted-foreground underline underline-offset-4">
                See them in Hosts
              </Link>
            </span>
          )}
        </Field>
        {k.kind === "key" && (
          <Field label="Installed on">
            {installed.length === 0 ? (
              <span className="text-muted-foreground">Not installed on a server by ferrybox yet.</span>
            ) : (
              <HostLinks names={installed} known={hostNames} />
            )}
          </Field>
        )}
      </Section>

      {rotating && k.kind === "key" && <RotateDialog target={k.key} keys={list.data.keys} onClose={() => setRotating(false)} />}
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
          queryCache.invalidate(keysKeys.list)
          navigate("/keys")
        }}
        onStale={(ks) => askRemove(ks[0], true)}
      />
    </div>
  )
}

// view is what the page shows of either kind of key.
function view(k: AnyKey, store: StoreWords) {
  if (k.kind === "key") {
    const key = k.key
    const noPassphrase = key.location === "public-only" || key.location === "security-key"
    return {
      id: key.id,
      name: key.name,
      type: key.type,
      bits: key.bits,
      fingerprint: key.fingerprint,
      comment: key.comment,
      publicKey: key.public_key,
      hidden: !!key.hidden,
      where: whereText(key.location, store),
      whereHelp: whereTip(key.location, store),
      path: key.path,
      passphrase: noPassphrase ? undefined : key.encrypted ? `Yes, kept in ${store.place}` : "None",
      summary: `${whereText(key.location, store)} · ${key.comment || "no comment"}`,
    }
  }
  const f = k.found
  return {
    id: f.ID,
    name: baseName(f.Path),
    type: f.Type,
    bits: f.Bits,
    fingerprint: f.Fingerprint,
    comment: f.Comment,
    publicKey: undefined,
    hidden: !!f.hidden,
    where: f.HasPrivate ? "A file in ~/.ssh, not imported" : "Not here: only the public key is in ~/.ssh",
    whereHelp: f.HasPrivate ? whereTip("ssh-dir", store) : "Only the .pub file is on this Mac: the private key is somewhere else (another machine, an agent, a security key).",
    path: f.Path,
    passphrase: f.HasPrivate ? (f.Encrypted ? "Yes (the file is encrypted)" : "None") : undefined,
    summary: `~/.ssh · not in ferrybox${f.Comment ? ` · ${f.Comment}` : ""}`,
  }
}

// HostLinks names hosts, each a link to its page; a name ssh's config does
// not have (an install to user@address, or a host removed since) is text.
function HostLinks({ names, known }: { names: string[]; known: string[] }) {
  return (
    <span className="flex flex-wrap gap-x-3 gap-y-1">
      {names.map((n) =>
        known.includes(n) ? (
          <Link key={n} href={hostPath(n)} className="font-medium underline-offset-4 hover:underline">
            {n}
          </Link>
        ) : (
          <span key={n} className="font-medium">
            {n}
          </span>
        )
      )}
    </span>
  )
}

// CopyButton copies with a toast (convention 8) and a tick.
function CopyButton({ text, label, what }: { text: string; label: string; what: string }) {
  const [copied, setCopied] = React.useState(false)
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <Button
          variant="ghost"
          size="icon-xs"
          aria-label={label}
          onClick={async () => {
            const r = await copyText(text, what)
            if (!r.ok) return
            setCopied(true)
            window.setTimeout(() => setCopied(false), 1500)
          }}
        >
          {copied ? <CheckIcon /> : <CopyIcon />}
        </Button>
      </TooltipTrigger>
      <TooltipContent>{label}</TooltipContent>
    </Tooltip>
  )
}

function Section({ title, children }: { title: string; children: React.ReactNode }) {
  return (
    <section className="flex flex-col gap-3">
      <h2 className="text-lg font-semibold tracking-tight">{title}</h2>
      <Separator />
      <dl className="grid grid-cols-1 gap-x-8 gap-y-3 text-sm sm:grid-cols-[10rem_minmax(0,1fr)]">{children}</dl>
    </section>
  )
}

function Field({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <>
      <dt className="text-muted-foreground">{label}</dt>
      <dd className="min-w-0">{children}</dd>
    </>
  )
}
