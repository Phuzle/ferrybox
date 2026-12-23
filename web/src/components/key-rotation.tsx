// Rotating a key (T-90): the dialog that picks the new key, previews every
// server and starts, and the progress on the key's own page.

import * as React from "react"
import { PlayIcon, SearchIcon, SquareIcon, TriangleAlertIcon } from "lucide-react"

import { useConfirm } from "@/components/sync-bits"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Field, FieldDescription, FieldGroup, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Select, SelectContent, SelectGroup, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { Separator } from "@/components/ui/separator"
import { Spinner } from "@/components/ui/spinner"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { errorMessage, runAction } from "@/lib/actions"
import { plural, sentence, timeAgo } from "@/lib/format"
import {
  askText,
  canRotateTo,
  isClosed,
  pollFor,
  otherNames,
  previewGroup,
  progress,
  rotationApi,
  rotationKeys,
  rotationOf,
  serverState,
  shortAddress,
  splitServers,
  type Rotation,
  type RotationAsk,
  type RotationPreview,
  type RotationServer,
  type Tone,
} from "@/lib/key-rotation"
import { hostPath, keyPath, keysKeys, typeLabel } from "@/lib/keys"
import type { KeyDetail, KeyType } from "@/lib/keys-api"
import { queryCache } from "@/lib/query"
import { Link } from "@/lib/router"
import { useQuery } from "@/lib/use-query"

const touched = [rotationKeys.list, keysKeys.list, "/v1/hosts", "/v1/prompts", "/v1/activity"]

function ToneBadge({ label, tone }: { label: string; tone: Tone }) {
  return (
    <Badge
      variant={tone === "bad" ? "destructive" : tone === "busy" ? "secondary" : "outline"}
      className={tone === "good" ? "text-status-up" : tone === "you" ? "text-status-slow" : tone === "plain" ? "text-muted-foreground" : undefined}
    >
      {tone === "busy" && <Spinner className="size-3" />}
      {label}
    </Badge>
  )
}

// useRotation is the rotation a key's page shows, kept fresh (pollFor).
export function useRotation(key: string | undefined): Rotation | undefined {
  const cached = queryCache.state<{ rotations: Rotation[] }>(rotationKeys.list).data
  const pollMs = pollFor(cached?.rotations)
  const q = useQuery<{ rotations: Rotation[] }>(key ? rotationKeys.list : null, { pollMs, staleMs: pollMs / 2 })
  const rot = key ? rotationOf(q.data?.rotations, key) : undefined
  // The keys' hosts change as servers finish.
  const step = rot ? `${rot.id} ${rot.running} ${progress(rot).done}` : undefined
  const was = React.useRef(step)
  React.useEffect(() => {
    if (was.current && step && was.current !== step) queryCache.invalidate([keysKeys.list, "/v1/hosts"])
    was.current = step
  }, [step])
  return rot
}

// ---- starting one

const makeNew = "+new"

export function RotateDialog({ target, keys, onClose }: { target: KeyDetail; keys: KeyDetail[]; onClose: () => void }) {
  const [to, setTo] = React.useState(makeNew)
  const [type, setType] = React.useState<KeyType>("ed25519")
  const [scan, setScan] = React.useState(false)
  const [on, setOn] = React.useState("")
  const [preview, setPreview] = React.useState<RotationPreview>()
  const [busy, setBusy] = React.useState(false)
  const [error, setError] = React.useState<string>()
  // Closed or gone back: a preview still on its way is not for us.
  const turn = React.useRef(0)
  React.useEffect(() => () => void turn.current++, [])

  const back = () => {
    turn.current++
    setPreview(undefined)
    setBusy(false)
    setError(undefined)
  }

  const look = async () => {
    const mine = ++turn.current
    setBusy(true)
    setError(undefined)
    setPreview(undefined)
    const r = await runAction(
      async () => {
        let p = await rotationApi.preview(target.id, {
          ...(to === makeNew ? { type } : { new: to }),
          on: splitServers(on),
          scan,
        })
        while (p.state === "running" && mine === turn.current) {
          await new Promise((ok) => setTimeout(ok, 600))
          p = await rotationApi.getPreview(p.id)
        }
        if (p.state === "failed") throw new Error(p.error || "the preview failed")
        return p
      },
      { error: "Could not look at the servers", quiet: true }
    )
    if (mine !== turn.current) return
    setBusy(false)
    if (r.ok) setPreview(r.value)
    else setError(errorMessage(r.error))
  }

  const start = async () => {
    if (!preview) return
    setBusy(true)
    setError(undefined)
    const r = await runAction(
      // Asking again first: the token may have run out while reading.
      async () => rotationApi.start(target.id, await rotationApi.getPreview(preview.id)),
      { success: (rot) => `Rotating ${rot.old_name} to ${rot.new_name}`, error: "The rotation did not start", quiet: true, invalidate: touched }
    )
    setBusy(false)
    if (r.ok) onClose()
    else setError(errorMessage(r.error))
  }

  const choices = keys.filter((k) => canRotateTo(k, target.id))
  const newName = to === makeNew ? `a new ${typeLabel[type]} key` : (choices.find((k) => k.id === to)?.name ?? "the new key")
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className={`max-h-[calc(100svh-2rem)] overflow-y-auto ${preview ? "sm:max-w-3xl" : "sm:max-w-lg"}`}>
        <DialogHeader>
          <DialogTitle>{preview ? `Rotate ${target.name} to ${newName}?` : `Rotate ${target.name}`}</DialogTitle>
          <DialogDescription>
            {preview
              ? "Nothing has changed yet. The old key keeps working on a server until a login with only the new key has worked there."
              : "Replaces this key on every server that uses it. First ferrybox looks at the servers and shows you what it would do."}
          </DialogDescription>
        </DialogHeader>
        {preview ? (
          <PreviewView preview={preview} />
        ) : (
          <form
            id="rotate-key"
            onSubmit={(e) => {
              e.preventDefault()
              void look()
            }}
          >
            <FieldGroup>
              <div className="grid gap-4 sm:grid-cols-2">
                <Field>
                  <FieldLabel htmlFor="rotate-to">New key</FieldLabel>
                  <Select value={to} onValueChange={setTo} disabled={busy}>
                    <SelectTrigger id="rotate-to" className="w-full">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectGroup>
                        <SelectItem value={makeNew}>Make a new key</SelectItem>
                        {choices.map((k) => (
                          <SelectItem key={k.id} value={k.id}>
                            {k.name}
                          </SelectItem>
                        ))}
                      </SelectGroup>
                    </SelectContent>
                  </Select>
                </Field>
                {to === makeNew && (
                  <Field>
                    <FieldLabel htmlFor="rotate-type">Type</FieldLabel>
                    <Select value={type} onValueChange={(v) => setType(v as KeyType)} disabled={busy}>
                      <SelectTrigger id="rotate-type" className="w-full">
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
                )}
              </div>
              <Field>
                <FieldLabel htmlFor="rotate-on">Other servers (optional)</FieldLabel>
                <Input id="rotate-on" value={on} onChange={(e) => setOn(e.target.value)} placeholder="me@203.0.113.20 backup" autoComplete="off" spellCheck={false} disabled={busy} />
                <FieldDescription>ferrybox already includes where it installed the key and every host in your SSH config that names it.</FieldDescription>
              </Field>
              <Field orientation="horizontal">
                <Checkbox id="rotate-scan" checked={scan} onCheckedChange={(v) => setScan(v === true)} disabled={busy} />
                <FieldLabel htmlFor="rotate-scan" className="font-normal">
                  Also look for it on every other host in my SSH config
                </FieldLabel>
              </Field>
            </FieldGroup>
          </form>
        )}
        {error && (
          <Alert variant="destructive">
            <TriangleAlertIcon />
            <AlertTitle>{preview ? "Not started" : "Could not look at the servers"}</AlertTitle>
            <AlertDescription>{error}</AlertDescription>
          </Alert>
        )}
        <DialogFooter>
          {preview ? (
            <>
              <Button variant="outline" onClick={back} disabled={busy}>
                Back
              </Button>
              {error || preview.servers.length === 0 ? (
                <Button onClick={() => void look()} disabled={busy}>
                  Look again
                </Button>
              ) : (
                <Button onClick={() => void start()} disabled={busy}>
                  {busy && <Spinner data-icon="inline-start" />}
                  Rotate on {plural(preview.servers.length, "server")}
                </Button>
              )}
            </>
          ) : (
            <>
              <Button variant="outline" onClick={onClose}>
                Cancel
              </Button>
              <Button type="submit" form="rotate-key" disabled={busy}>
                {busy ? <Spinner data-icon="inline-start" /> : <SearchIcon data-icon="inline-start" />}
                {busy ? "Looking at the servers" : "Look at the servers"}
              </Button>
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

function PreviewView({ preview }: { preview: RotationPreview }) {
  return (
    <div className="flex min-w-0 flex-col gap-4">
      {preview.servers.length === 0 ? (
        <p className="text-sm">ferrybox knows no server that uses this key. Go back to name one, or to look on every host.</p>
      ) : (
        <ServerTable>
          {preview.servers.map((s) => (
            <TableRow key={s.id} className={stacked}>
              <ServerName server={s} />
              <TableCell className="min-w-0 align-top whitespace-normal">
                <ToneBadge {...previewGroup(s.group)} />
                {s.detail && <Detail text={s.detail} />}
              </TableCell>
            </TableRow>
          ))}
        </ServerTable>
      )}
      {preview.warnings.length > 0 && (
        <Alert>
          <TriangleAlertIcon className="text-status-slow" />
          <AlertTitle>Before you start</AlertTitle>
          <AlertDescription>
            {preview.warnings.map((w) => (
              <p key={w} className="break-words">
                {sentence(w)}
              </p>
            ))}
          </AlertDescription>
        </Alert>
      )}
      <p className="text-sm text-muted-foreground">
        ferrybox cannot know about other computers or people that use the old key, or tools with their own path to it. The old key stays in ferrybox.
      </p>
    </div>
  )
}

// ---- progress

export function RotationSection({ keyID, rotation: r }: { keyID: string; rotation: Rotation }) {
  const [busy, setBusy] = React.useState(false)
  const { done, total } = progress(r)
  const old = r.old === keyID
  const act = async (fn: () => Promise<Rotation>, success: string, error: string) => {
    setBusy(true)
    await runAction(fn, { success, error, invalidate: touched })
    setBusy(false)
  }
  const cancel = useConfirm({
    ask: async () => ({ confirm: "" }),
    run: () => rotationApi.cancel(r.id),
    title: "Cancel this rotation?",
    body: () => <p>Finished servers stay on {r.new_name}. The others keep the old key; some may have both. A server being worked on is finished first.</p>,
    action: "Cancel rotation",
    success: "Cancelled the rotation",
    error: "The rotation was not cancelled",
    invalidate: touched,
  })
  const edited = r.servers.some((s) => s.edited)
  return (
    <section className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 className="text-lg font-semibold tracking-tight">Rotation</h2>
        {r.state === "active" && (
          <div className="flex gap-2">
            {!r.running && (
              <Button size="sm" variant={edited ? "default" : "outline"} disabled={busy} onClick={() => void act(() => rotationApi.resume(r.id), "Resumed the rotation", "The rotation did not resume")}>
                {busy ? <Spinner data-icon="inline-start" /> : <PlayIcon data-icon="inline-start" />}
                Resume
              </Button>
            )}
            <Button size="sm" variant="outline" disabled={busy || cancel.busy} onClick={cancel.open}>
              <SquareIcon data-icon="inline-start" />
              Cancel
            </Button>
          </div>
        )}
      </div>
      <Separator />
      <p className="flex flex-wrap items-center gap-x-2 gap-y-1 text-sm" aria-live="polite">
        {r.running ? (
          <ToneBadge label={r.waiting ? "Waiting for you" : "Working"} tone={r.waiting ? "you" : "busy"} />
        ) : (
          <ToneBadge
            label={r.state === "active" ? "Not finished" : r.state === "finished" ? "Finished" : "Cancelled"}
            tone={r.state === "finished" ? "good" : r.state === "active" ? "you" : "plain"}
          />
        )}
        <span>
          {old ? "To " : "From "}
          <Link href={keyPath(old ? r.new : r.old)} className="font-medium underline-offset-4 hover:underline">
            {old ? r.new_name : r.old_name}
          </Link>
          , {done} of {plural(total, "server")} done
          {r.ended ? `, ${timeAgo(r.ended)}` : ""}
        </span>
      </p>
      {r.waiting && <p className="text-sm text-muted-foreground">ssh asked a question. Answer it above, or with fbx prompts in a terminal.</p>}
      <ServerTable actions={r.state === "active"}>
        {r.servers.map((s) => (
          <ServerRow key={s.id} rotation={r} server={s} />
        ))}
      </ServerTable>
      {r.state === "finished" && old && (
        <p className="text-sm text-muted-foreground">The old key is still in ferrybox. When nothing else needs it, you can remove it.</p>
      )}
      {cancel.dialog}
    </section>
  )
}

function ServerRow({ rotation: r, server: s }: { rotation: Rotation; server: RotationServer }) {
  const change = (what: "skip" | "undo") => ({
    ask: () => rotationApi.ask(r.id, what, s.id),
    run: (token: string) => rotationApi.change(r.id, what, s.id, token),
    body: (a: RotationAsk) => <p>{askText(a)}</p>,
    invalidate: touched,
  })
  const skip = useConfirm<RotationAsk>({
    ...change("skip"),
    title: `Skip ${s.dest}?`,
    action: "Skip",
    success: `Skipped ${s.dest}`,
    error: `${s.dest} was not skipped`,
  })
  const undo = useConfirm<RotationAsk>({
    ...change("undo"),
    title: `Undo on ${s.dest}?`,
    action: "Undo",
    success: `Undoing on ${s.dest}`,
    error: `Nothing was undone on ${s.dest}`,
  })
  const idle = r.state === "active" && !r.running
  return (
    <TableRow className={stacked}>
      <ServerName server={s} />
      <TableCell className="min-w-0 align-top whitespace-normal">
        <ToneBadge {...serverState(s)} />
        {s.edited ? <Detail text="Your SSH config no longer names the old key. Resume to finish here." /> : s.detail && <Detail text={s.detail} />}
        {s.warning && <Detail text={s.warning} warn />}
      </TableCell>
      {r.state === "active" && (
        <TableCell className="align-top max-sm:empty:hidden">
          {idle && !isClosed(s) && (
            <div className="flex justify-end gap-1">
              {s.can_undo && (
                <Button size="sm" variant="ghost" disabled={undo.busy} onClick={undo.open}>
                  Undo
                </Button>
              )}
              <Button size="sm" variant="ghost" disabled={skip.busy} onClick={skip.open}>
                Skip
              </Button>
            </div>
          )}
          {skip.dialog}
          {undo.dialog}
        </TableCell>
      )}
    </TableRow>
  )
}

// ---- parts of both tables

// On a phone a server's cells are under each other: its reason needs the
// width.
const stacked = "max-sm:flex max-sm:flex-col"

function ServerTable({ actions, children }: { actions?: boolean; children: React.ReactNode }) {
  return (
    <div className="min-w-0 rounded-lg border">
      <Table className="max-sm:block">
        <TableHeader className="max-sm:hidden">
          <TableRow>
            <TableHead>Server</TableHead>
            <TableHead className="w-full">Status</TableHead>
            {actions && (
              <TableHead>
                <span className="sr-only">Actions</span>
              </TableHead>
            )}
          </TableRow>
        </TableHeader>
        <TableBody className="max-sm:block">{children}</TableBody>
      </Table>
    </div>
  )
}

function ServerName({ server: s }: { server: RotationServer }) {
  const others = otherNames(s)
  return (
    <TableCell className="align-top sm:max-w-56 whitespace-normal">
      <div className="font-medium break-words">{s.kind === "address" ? s.dest : <HostLink name={s.dest} />}</div>
      <div className="text-xs break-words text-muted-foreground">{shortAddress(s.address)}</div>
      {others.length > 0 && (
        <div className="text-xs text-muted-foreground">
          also{" "}
          {others.map((n, i) => (
            <React.Fragment key={n}>
              {i > 0 && ", "}
              <HostLink name={n} />
            </React.Fragment>
          ))}
        </div>
      )}
    </TableCell>
  )
}

function HostLink({ name }: { name: string }) {
  // A name with an address in it is not a host of the SSH config.
  if (/[@:/]/.test(name)) return <>{name}</>
  return (
    <Link href={hostPath(name)} className="underline-offset-4 hover:underline">
      {name}
    </Link>
  )
}

// Detail is the daemon's text: its first line says why, the rest are lines
// for the user's ssh config.
function Detail({ text, warn }: { text: string; warn?: boolean }) {
  const lines = text.split("\n")
  const code = lines.filter((l) => l.startsWith("  "))
  const words = lines.filter((l) => !l.startsWith("  "))
  const after = code.length > 0 ? words.slice(1) : []
  return (
    <div className={`mt-1 flex min-w-0 flex-col gap-1 text-xs wrap-anywhere ${warn ? "text-status-slow" : "text-muted-foreground"}`}>
      <p>{sentence((code.length > 0 ? words.slice(0, 1) : words).join(" "))}</p>
      {/* w-0 min-w-full: a long line scrolls in here, and does not widen the table. */}
      {code.length > 0 && <pre className="w-0 min-w-full overflow-x-auto rounded-md bg-muted p-2 font-mono">{code.map((l) => l.trim()).join("\n")}</pre>}
      {after.map((l) => (
        <p key={l}>{sentence(l)}</p>
      ))}
    </div>
  )
}
