import * as React from "react"
import { EllipsisIcon, PlusIcon, ServerIcon, UploadIcon } from "lucide-react"
import { toast } from "sonner"

import { RotateDialog, RotationSection, useRotation } from "@/components/key-rotation"
import { Button } from "@/components/ui/button"
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdown-menu"
import { useSSHFolder } from "@/hooks/use-ssh-folder"
import { runAction } from "@/lib/actions"
import { plural, timeAgo } from "@/lib/format"
import { baseName, findAnyKey, hideKey, hostsUsing, keysKeys, typeText } from "@/lib/keys"
import { keysApi, type KeyDetail } from "@/lib/keys-api"
import { queryCache } from "@/lib/query"
import { setSearchParams, useSearchParam } from "@/lib/router"
import { GenerateDialog, ImportDialog, InstallDialog, RemoveDialog, storeWords, WaitingPrompts, whereText, type Removal } from "@/pages/keys"

import { CopyButton } from "../actions"
import { Failed } from "../bits"
import { to, useGo } from "../route"
import { stateWord } from "../views"
import { anyLoading, firstError, hostTone, servers, useWorld } from "../world"
import { act, Cell, Facts, Line, List, more, Nothing, Quiet, Reading, RowLink, Section, wide, Word } from "./parts"
import { Page } from "./shell"

const keysChanged = () => queryCache.invalidate(keysKeys.list)

export function KeysScreen() {
  const w = useWorld()
  // ?new=generate and ?new=import open a dialog, as on today's page.
  const adding = useSearchParam("new")
  const add = (kind?: "generate" | "import") => setSearchParams({ new: kind }, { replace: true })
  const store = storeWords(w.keys.data?.secret_store, useSSHFolder())
  const error = firstError(w.keys)
  const all = servers(w)
  const keys = (w.keys.data?.keys ?? []).filter((k) => !k.hidden)
  const loose = (w.keys.data?.ssh_dir ?? []).filter((f) => !f.hidden && !f.imported)
  const used = (n: number) => (n ? plural(n, "host") : "")
  const done = (verb: string) => (k: KeyDetail) => {
    toast.success(`${verb} ${k.name}`)
    keysChanged()
  }
  return (
    <Page
      title="Keys"
      actions={
        <>
          <Button variant="outline" className={more} onClick={() => add("import")}><UploadIcon data-icon="inline-start" />Import</Button>
          <Button className={act} onClick={() => add("generate")}><PlusIcon data-icon="inline-start" />New key</Button>
        </>
      }
    >
      <WaitingPrompts prompts={w.prompts} />
      {error ? <Failed what="keys" error={error} /> : anyLoading(w.keys, w.hosts) ? <Reading what="keys" /> : keys.length + loose.length === 0 ? <Nothing>No keys yet</Nothing> : (
        <List label="Keys" head={[{ name: "Name" }, { name: "Type", className: "max-sm:hidden" }, { name: "Kept in" }, { name: "Used by", className: "text-right max-sm:hidden" }]}>
          {keys.map((k) => (
            <Line key={k.id}>
              <Cell><RowLink to={to.key(k.id)}>{k.name}</RowLink></Cell>
              <Cell className={wide.sm}>{typeText(k.type, k.bits)}</Cell>
              <Cell className="text-muted-foreground">{whereText(k.location, store)}</Cell>
              <Cell className="text-right max-sm:hidden">{used(hostsUsing({ kind: "key", key: k }, all).length)}</Cell>
            </Line>
          ))}
          {loose.map((f) => (
            <Line key={f.ID}>
              <Cell><RowLink to={to.key(f.ID)}>{baseName(f.Path)}</RowLink></Cell>
              <Cell className={wide.sm}>{typeText(f.Type, f.Bits)}</Cell>
              <Cell className="text-muted-foreground">~/.ssh</Cell>
              <Cell className="text-right max-sm:hidden">{used(hostsUsing({ kind: "found", found: f }, all).length)}</Cell>
            </Line>
          ))}
        </List>
      )}
      {adding === "generate" && <GenerateDialog open onOpenChange={(o) => !o && add()} onDone={done("Made")} store={store} />}
      {adding === "import" && <ImportDialog open onOpenChange={(o) => !o && add()} onDone={done("Imported")} store={store} />}
    </Page>
  )
}

export function KeyScreen({ name: id }: { name: string }) {
  const w = useWorld()
  const go = useGo()
  const store = storeWords(w.keys.data?.secret_store, useSSHFolder())
  const [open, setOpen] = React.useState<"install" | "rotate">()
  const [round, setRound] = React.useState(0)
  const [removal, setRemoval] = React.useState<Removal>()
  const found = findAnyKey(w.keys.data, id)
  const key = found?.kind === "key" ? found.key : undefined
  const rotation = useRotation(key?.id)
  const error = firstError(w.keys)
  if (!found || w.hosts.loading)
    return <Page title={error ? "Key" : id}>{error ? <Failed what="this key" error={error} /> : anyLoading(w.keys, w.hosts) ? <Reading what="this key" /> : <Quiet>No such key</Quiet>}</Page>

  const all = servers(w)
  const using = hostsUsing(found, all)
  const loose = found.kind === "found" ? found.found : undefined
  const hidden = !!(key?.hidden ?? loose?.hidden)
  const print = key?.fingerprint ?? loose!.Fingerprint
  const askRemove = (k: KeyDetail, again = false) =>
    void runAction(() => keysApi.askRemove(k.id), { error: `${k.name} was not removed` }).then((r) => r.ok && setRemoval({ keys: [k], tokens: { [k.id]: r.value.confirm }, again }))
  const facts: [string, React.ReactNode][] = [
    ["Type", key ? typeText(key.type, key.bits) : typeText(loose!.Type, loose!.Bits)],
    ["Kept in", key ? whereText(key.location, store) : "~/.ssh"],
  ]
  if (key) facts.push(["Made", timeAgo(key.created, w.now)])
  facts.push(["Fingerprint", <span key="f" className="flex min-w-0 items-center gap-1"><span className="min-w-0 font-mono text-[12px] break-all">{print}</span><CopyButton text={print} label="the fingerprint" /></span>])
  return (
    <Page
      title={key?.name ?? baseName(loose!.Path)}
      lead={hidden ? "Hidden" : undefined}
      actions={
        <>
          <DropdownMenu>
            <DropdownMenuTrigger asChild><Button variant="outline" size="icon" className="size-8 rounded-lg bg-transparent shadow-none" aria-label="More"><EllipsisIcon /></Button></DropdownMenuTrigger>
            <DropdownMenuContent align="end" className="min-w-36">
              {key && rotation?.state !== "active" && <DropdownMenuItem onSelect={() => setOpen("rotate")}>Rotate</DropdownMenuItem>}
              <DropdownMenuItem onSelect={() => void hideKey(found, !hidden)}>{hidden ? "Show in lists" : "Hide from lists"}</DropdownMenuItem>
              {key && <DropdownMenuItem variant="destructive" onSelect={() => askRemove(key)}>Remove</DropdownMenuItem>}
            </DropdownMenuContent>
          </DropdownMenu>
          {key ? <Button className={act} onClick={() => { setRound(round + 1); setOpen("install") }}><ServerIcon data-icon="inline-start" />Install on a host</Button> : <Button className={act} onClick={() => go(`${to.keys}?new=import`)}><UploadIcon data-icon="inline-start" />Import</Button>}
        </>
      }
    >
      {open !== "install" && <WaitingPrompts prompts={w.prompts} />}
      {rotation && key && <RotationSection keyID={key.id} rotation={rotation} />}
      <Facts items={facts} />
      {key && (
        <Section title="Public key" action={<CopyButton text={key.public_key} label="the public key" size="sm" className="-mr-2 text-[12.5px] text-muted-foreground">Copy</CopyButton>}>
          <code className="border-y border-border py-3 font-mono text-[12px] leading-5 break-all text-muted-foreground">{key.public_key}</code>
        </Section>
      )}
      <Section title="Hosts">
        {using.length === 0 ? <Nothing>None</Nothing> : (
          <List label="Hosts that use it">
            {using.map((h) => (
              <Line key={h.name}>
                <Cell><RowLink to={to.server(h.name)}>{h.name}</RowLink></Cell>
                <Cell className={wide.sm}>{h.user}@{h.hostname}</Cell>
                <Cell className="text-right"><Word tone={hostTone(h)}>{stateWord[h.health.state]}</Word></Cell>
              </Line>
            ))}
          </List>
        )}
      </Section>

      {key && open === "rotate" && <RotateDialog target={key} keys={w.keys.data!.keys} onClose={() => setOpen(undefined)} />}
      <InstallDialog
        key={round}
        target={open === "install" ? key : undefined}
        hosts={all.map((h) => h.name).sort()}
        onOpenChange={(o) => !o && setOpen(undefined)}
        onFinished={(j) => {
          keysChanged()
          if (open === "install") return
          if (j.state === "done") toast.success(`Installed ${j.key} on ${j.host}`)
          else toast.error(`${j.key} was not installed on ${j.host}`, { description: j.error })
        }}
      />
      <RemoveDialog
        removal={removal}
        onClose={() => setRemoval(undefined)}
        onRemoved={() => {
          keysChanged()
          go(to.keys)
        }}
        onStale={(ks) => askRemove(ks[0], true)}
      />
    </Page>
  )
}
