import * as React from "react"
import { CheckIcon, CopyIcon, EllipsisIcon, EyeIcon, EyeOffIcon, RefreshCcwDotIcon, ServerIcon, ServerOffIcon, Trash2Icon, UploadIcon } from "lucide-react"

import { RotateDialog, RotationSection, useRotation } from "@/components/key-rotation"
import { Learn } from "@/components/learn"
import { Details, Facts, Failed, Field, Nothing, PageHeader, Reading, Section } from "@/components/page"
import { useRemoveFromHost } from "@/components/remove-from-host"
import { State, healthLabel, healthTone } from "@/components/state"
import { Button } from "@/components/ui/button"
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu"
import { Table, TableBody, TableCell, TableRow } from "@/components/ui/table"
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip"
import { useAsked } from "@/hooks/use-asked"
import { useSSHFolder } from "@/hooks/use-ssh-folder"
import { copyText, runAction } from "@/lib/actions"
import type { HostsResponse } from "@/lib/api"
import { dateTime, timeAgo } from "@/lib/format"
import { keyHosts, onHostText, type KeyHost } from "@/lib/key-hosts"
import { baseName, findAnyKey, hideKey, hostPath, hostsUsing, keysKeys, typeText, type AnyKey } from "@/lib/keys"
import { keysApi, type KeyDetail, type KeyList, type Prompt } from "@/lib/keys-api"
import { shownHealth } from "@/lib/overview"
import { queryCache } from "@/lib/query"
import { Link, navigate, rowLink } from "@/lib/router"
import type { Poll } from "@/lib/use-poll"
import { useQuery } from "@/lib/use-query"
import {
  hiddenNote,
  InstallDialog,
  RemoveDialog,
  storeWords,
  toastInstall,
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

  const fromHost = useRemoveFromHost({ keys: list.data?.keys, hosts: hosts.data?.hosts })
  // An install's Undo and the timeline come with ?remove=<host>.
  useAsked("remove", k?.kind === "key" && !!hosts.data, (host) => k?.kind === "key" && fromHost.open(k.key, host))

  if (!k || !list.data) {
    return (
      <>
        <PageHeader title="Key" />
        {list.data ? (
          <Nothing>ferrybox has no such key, and none like it is in ~/.ssh. It may have been removed.</Nothing>
        ) : list.error ? (
          <Failed title="Could not read your keys" error={list.error} onRetry={() => void list.refresh()} />
        ) : (
          <Reading what="the key" />
        )}
      </>
    )
  }

  const askRemove = (target: KeyDetail, again = false) => {
    // Only a failure toasts: the confirm dialog opens.
    runAction(() => keysApi.askRemove(target.id), { error: `${target.name} was not removed` }).then(
      (r) => r.ok && setRemoval({ keys: [target], tokens: { [target.id]: r.value.confirm }, again })
    )
  }

  const v = view(k, store)
  const on: KeyHost[] =
    k.kind === "key" ? keyHosts(k.key, allHosts) : hostsUsing(k, allHosts).map((h) => ({ dest: h.name, host: h, installed: false, logsIn: true }))
  const facts: [string, React.ReactNode][] = [
    ["Type", typeText(v.type, v.bits)],
    ["Kept in", <span key="w" title={v.whereHelp}>{v.where}</span>],
  ]
  if (k.kind === "key") facts.push(["Made", <span key="m" title={dateTime(k.key.created)}>{timeAgo(k.key.created)}</span>])
  if (v.passphrase) facts.push(["Passphrase", v.passphrase])

  return (
    <>
      <PageHeader
        title={v.name}
        summary={v.hidden ? "Hidden from lists" : undefined}
        actions={
          <>
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button variant="ghost" size="icon" aria-label="More">
                  <EllipsisIcon />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end" className="min-w-44">
                {k.kind === "key" && rotation?.state !== "active" && (
                  <DropdownMenuItem onSelect={() => setRotating(true)}>
                    <RefreshCcwDotIcon />
                    Rotate
                  </DropdownMenuItem>
                )}
                <DropdownMenuItem title={hiddenNote} onSelect={() => void hideKey(k, !v.hidden)}>
                  {v.hidden ? <EyeIcon /> : <EyeOffIcon />}
                  {v.hidden ? "Show in lists" : "Hide from lists"}
                </DropdownMenuItem>
                {k.kind === "key" && (
                  <>
                    <DropdownMenuSeparator />
                    <DropdownMenuItem variant="destructive" onSelect={() => askRemove(k.key)}>
                      <Trash2Icon />
                      Remove
                    </DropdownMenuItem>
                  </>
                )}
              </DropdownMenuContent>
            </DropdownMenu>
            {k.kind === "key" ? (
              <Button onClick={() => setInstalling((s) => ({ key: k.key, n: s.n + 1 }))}>
                <ServerIcon data-icon="inline-start" />
                Install on a host
              </Button>
            ) : (
              <Button asChild>
                <Link href="/keys?new=import">
                  <UploadIcon data-icon="inline-start" />
                  Import
                </Link>
              </Button>
            )}
          </>
        }
      />

      {/* The dialogs show their own job's question. */}
      {!installing.key && !fromHost.shown && <WaitingPrompts prompts={prompts} />}

      {rotation && <RotationSection keyID={v.id} rotation={rotation} />}

      <Facts items={facts} />

      {v.publicKey && (
        <Section title="Public key" plain actions={<CopyButton text={v.publicKey} label="Copy the public key" what="the public key" />}>
          <code className="border-y py-3 font-mono text-xs leading-5 break-all text-muted-foreground">{v.publicKey}</code>
        </Section>
      )}

      <Section title="On these hosts" plain>
        {on.length === 0 ? (
          <Nothing>{k.kind === "key" ? "On no host yet. Install it on one, then log in there with it." : "No host logs in with this key"}</Nothing>
        ) : (
          <Table aria-label="On these hosts" className="border-t">
            <TableBody>
              {on.map((x) => (
                <OnHost key={x.dest} on={x} name={v.name} onRemove={k.kind === "key" ? () => fromHost.open(k.key, x.dest) : undefined} />
              ))}
            </TableBody>
          </Table>
        )}
      </Section>

      <Details>
        <Section title="Key">
          <Field label="Fingerprint">
            <span className="flex min-w-0 items-center gap-1">
              <span className="min-w-0 font-mono text-xs break-all">{v.fingerprint}</span>
              <CopyButton text={v.fingerprint} label="Copy the fingerprint" what="the fingerprint" />
            </span>
          </Field>
          {v.comment && <Field label="Comment">{v.comment}</Field>}
          {v.path && (
            <Field label={k.kind === "found" || k.key.location === "file" ? "File" : "Imported from"}>
              <span className="flex min-w-0 items-center gap-1">
                <span className="min-w-0 font-mono text-xs break-all">{v.path}</span>
                <CopyButton text={v.path} label="Copy the path" what="the path" />
              </span>
            </Field>
          )}
          <Field label="ID">
            <span className="font-mono text-xs break-all">{v.id}</span>
          </Field>
        </Section>
      </Details>

      <Learn page="key" count={Math.max(1, using.length)} />

      {rotating && k.kind === "key" && <RotateDialog target={k.key} keys={list.data.keys} onClose={() => setRotating(false)} />}
      <InstallDialog
        key={`s${installing.n}`}
        target={installing.key}
        hosts={hostNames}
        onOpenChange={(o) => !o && setInstalling((s) => ({ n: s.n }))}
        onFinished={(j) => {
          queryCache.invalidate(keysKeys.list)
          if (!installing.key) toastInstall(j)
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
      {fromHost.dialog}
    </>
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

// OnHost is one host of "On these hosts". One that ssh's config does not
// have (an address given by hand, or a host removed since) is text.
function OnHost({ on, name, onRemove }: { on: KeyHost; name: string; onRemove?: () => void }) {
  const h = on.host
  return (
    <TableRow {...(h ? rowLink(hostPath(h.name)) : {})}>
      <TableCell className="max-w-0 min-w-32 sm:w-1/4">
        {h ? (
          <Link href={hostPath(h.name)} className="block truncate font-medium underline-offset-4 hover:underline">
            {h.name}
          </Link>
        ) : (
          <span className="block truncate font-medium" title={on.dest}>
            {on.dest}
          </span>
        )}
      </TableCell>
      <TableCell className="hidden text-muted-foreground lg:table-cell">{h ? `${h.user ? `${h.user}@` : ""}${h.hostname}` : "Not in your SSH config"}</TableCell>
      <TableCell className="hidden text-muted-foreground sm:table-cell" title={on.installed ? "ferrybox put the key there" : "ferrybox did not put the key there: the host's entry names it"}>
        {onHostText(on)}
      </TableCell>
      <TableCell className="hidden md:table-cell">{h && <State tone={healthTone[shownHealth(h).state]}>{healthLabel[shownHealth(h).state]}</State>}</TableCell>
      <TableCell className="w-0 text-right">
        {onRemove && (
          <Button variant="ghost" size="sm" className="text-muted-foreground" onClick={onRemove} aria-label={`Remove ${name} from ${on.dest}`}>
            <ServerOffIcon data-icon="inline-start" />
            Remove from host
          </Button>
        )}
      </TableCell>
    </TableRow>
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
