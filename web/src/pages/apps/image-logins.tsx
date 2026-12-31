// The logins of image registries: the list on Code and images, the dialog
// that adds one, and what New app and the plan show when an image needs one.
// A token goes in once and is never shown again.

import * as React from "react"
import { LockIcon, PlusIcon } from "lucide-react"

import { Failed, Nothing, Reading, Section } from "@/components/page"
import { State } from "@/components/state"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Field, FieldDescription, FieldGroup, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Spinner } from "@/components/ui/spinner"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { errorMessage, runAction } from "@/lib/actions"
import { ApiError } from "@/lib/api"
import { useQuery } from "@/lib/use-query"
import { askThenGo, errorCode, isLocked } from "@/pages/apps/api"
import { Ask } from "@/pages/apps/bits"
import { codeApi, codeKeys, tokenHelp, type Login } from "@/pages/apps/code-api"
import { UnlockRun } from "@/pages/docker/run-progress"

const stateOf = { ok: ["ok", "Works"], soon: ["warn", "Ends soon"], ended: ["bad", "Ended"] } as const
const trouble = { ended: 0, soon: 1, ok: 2 }

export function ImageLogins() {
  const q = useQuery<{ logins: Login[] }>(codeKeys.logins, { pollMs: 300_000 })
  const [adding, setAdding] = React.useState<{ registry: string; username: string; replace: boolean }>()
  const [removing, setRemoving] = React.useState<Login>()
  const [busy, setBusy] = React.useState(false)
  const list = [...(q.data?.logins ?? [])].sort((a, b) => trouble[a.state] - trouble[b.state] || a.registry.localeCompare(b.registry))
  const remove = async () => {
    if (!removing) return
    setBusy(true)
    await runAction(() => askThenGo(() => codeApi.removeLogin(removing.id), (t) => codeApi.removeLoginYes(removing.id, t)), {
      success: `Removed the login for ${removing.registry}`,
      error: `Could not remove the login for ${removing.registry}`,
      invalidate: [codeKeys.logins],
    })
    setBusy(false)
    setRemoving(undefined)
  }
  return (
    <Section
      title="Image logins"
      plain
      actions={
        <Button variant="outline" onClick={() => setAdding({ registry: "", username: "", replace: false })}>
          <PlusIcon data-icon="inline-start" />
          Add login
        </Button>
      }
    >
      {q.error && !q.data ? (
        <Failed title="Could not read the image logins" error={q.error} onRetry={() => void q.refresh()} />
      ) : q.loading ? (
        <Reading what="the image logins" rows={2} />
      ) : list.length === 0 ? (
        <Nothing>No logins. Public images need none; add one for a registry with private images, such as ghcr.io.</Nothing>
      ) : (
        <Table aria-label="Image logins">
          <TableHeader>
            <TableRow>
              <TableHead>State</TableHead>
              <TableHead>Registry</TableHead>
              <TableHead className="hidden sm:table-cell">User</TableHead>
              <TableHead className="hidden sm:table-cell">Ends</TableHead>
              <TableHead>
                <span className="sr-only">Actions</span>
              </TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {list.map((l) => (
              <TableRow key={l.id}>
                <TableCell>
                  <State tone={stateOf[l.state][0]}>{stateOf[l.state][1]}</State>
                </TableCell>
                <TableCell className="font-medium wrap-anywhere">{l.registry}</TableCell>
                <TableCell className="hidden wrap-anywhere sm:table-cell">{l.username}</TableCell>
                <TableCell className="hidden text-muted-foreground sm:table-cell">{l.expires ?? "Not told"}</TableCell>
                <TableCell className="text-right whitespace-nowrap">
                  <Button variant="ghost" size="sm" aria-label={`New token for ${l.registry}`} onClick={() => setAdding({ registry: l.registry, username: l.username, replace: true })}>
                    New token
                  </Button>
                  <Button variant="ghost" size="sm" aria-label={`Remove the login for ${l.registry}`} onClick={() => setRemoving(l)}>
                    Remove
                  </Button>
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}
      <LoginDialog start={adding} onClose={() => setAdding(undefined)} />
      <Ask
        open={!!removing}
        title={`Remove the login for ${removing?.registry ?? ""}?`}
        body="Its private images can't be deployed until you save another. What runs goes on running."
        action="Remove"
        destructive
        busy={busy}
        onYes={() => void remove()}
        onClose={() => setRemoving(undefined)}
      />
    </Section>
  )
}

// LoginDialog saves a login. ferrybox asks the registry first, so a login
// that is here has worked. start is what it opens with; undefined is shut.
export function LoginDialog({ start, onClose, onSaved }: { start?: { registry: string; username: string; replace: boolean }; onClose: () => void; onSaved?: () => void }) {
  return (
    <Dialog open={!!start} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-lg">
        {start && (
          <LoginForm
            start={start}
            onClose={onClose}
            onSaved={() => {
              onClose()
              onSaved?.()
            }}
          />
        )}
      </DialogContent>
    </Dialog>
  )
}

function LoginForm({ start, onClose, onSaved }: { start: { registry: string; username: string; replace: boolean }; onClose: () => void; onSaved: () => void }) {
  const [draft, setDraft] = React.useState({ registry: start.registry, username: start.username, token: "", expires: "" })
  const [replace, setReplace] = React.useState(start.replace)
  const [locked, setLocked] = React.useState(false)
  const [busy, setBusy] = React.useState(false)
  const [problem, setProblem] = React.useState<string>()
  const set = (x: Partial<typeof draft>) => setDraft({ ...draft, ...x })
  const save = async () => {
    setBusy(true)
    setProblem(undefined)
    const r = await runAction(() => codeApi.addLogin({ registry: draft.registry, username: draft.username, token: draft.token, expires: draft.expires || undefined, replace: replace || undefined }), {
      success: (l) => `Saved the login for ${l.registry}`,
      error: "Could not save the login",
      invalidate: [codeKeys.logins],
      quiet: true,
    })
    setBusy(false)
    if (r.ok) return onSaved()
    if (isLocked(r.error)) return setLocked(true)
    if (errorCode(r.error) === "exists") setReplace(true)
    setProblem(errorMessage(r.error))
  }
  if (locked)
    return (
      <UnlockRun
        why={{ title: "Unlock to save a token", body: "Tokens go in only on an unlocked page. Type the dashboard password." }}
        action="Unlock"
        onBack={() => setLocked(false)}
        onUnlocked={() => {
          setLocked(false)
          void save()
        }}
      />
    )
  return (
    <form
      className="contents"
      onSubmit={(ev) => {
        ev.preventDefault()
        void save()
      }}
    >
      <DialogHeader>
        <DialogTitle>{start.replace ? `New token for ${start.registry}` : "Add an image login"}</DialogTitle>
        <DialogDescription>ferrybox tries it first, then keeps it in this Mac's secret store. A host gets it only while it fetches the images, and never on its disk.</DialogDescription>
      </DialogHeader>
      <FieldGroup>
        <Field>
          <FieldLabel htmlFor="lreg">Registry</FieldLabel>
          <Input id="lreg" value={draft.registry} readOnly={start.replace} placeholder="ghcr.io" autoComplete="off" onChange={(ev) => set({ registry: ev.target.value })} />
        </Field>
        <Field>
          <FieldLabel htmlFor="luser">User name</FieldLabel>
          <Input id="luser" value={draft.username} autoComplete="off" onChange={(ev) => set({ username: ev.target.value })} />
        </Field>
        <Field>
          <FieldLabel htmlFor="ltoken">Token</FieldLabel>
          <Input id="ltoken" type="password" value={draft.token} autoComplete="new-password" onChange={(ev) => set({ token: ev.target.value })} />
          <FieldDescription>{tokenHelp(draft.registry)}</FieldDescription>
        </Field>
        <Field>
          <FieldLabel htmlFor="lends">Ends on</FieldLabel>
          <Input id="lends" type="date" className="w-44" value={draft.expires} onChange={(ev) => set({ expires: ev.target.value })} />
          <FieldDescription>The token's last day, if it has one: ferrybox tells you 14 days before.</FieldDescription>
        </Field>
      </FieldGroup>
      {problem && (
        <p role="alert" className="text-bad-text">
          {problem}
        </p>
      )}
      <DialogFooter>
        <Button type="button" variant="outline" onClick={onClose}>
          Cancel
        </Button>
        <Button type="submit" disabled={busy || !draft.registry.trim() || !draft.username.trim() || !draft.token.trim()}>
          {busy && <Spinner data-icon="inline-start" />}
          {replace && !start.replace ? "Replace the login" : "Save"}
        </Button>
      </DialogFooter>
    </form>
  )
}

// neededRegistry is the registry an image_login error names.
export const neededRegistry = (e: unknown) => (e instanceof ApiError ? (e.body as { registry?: string } | undefined)?.registry : undefined) ?? ""

// NeedsLogin says that an image needs a login and takes one, then goes on
// with what was asked.
export function NeedsLogin({ error, onSaved }: { error: unknown; onSaved: () => void }) {
  const logins = useQuery<{ logins: Login[] }>(codeKeys.logins)
  const [adding, setAdding] = React.useState<{ registry: string; username: string; replace: boolean }>()
  const registry = neededRegistry(error)
  const has = logins.data?.logins.find((l) => l.registry === registry)
  return (
    <Alert>
      <LockIcon />
      <AlertTitle>Private image</AlertTitle>
      <AlertDescription>
        <p>{errorMessage(error)}</p>
        <Button variant="outline" className="mt-2" onClick={() => setAdding({ registry, username: has?.username ?? "", replace: !!has })}>
          {has ? "New token" : "Add login"}
        </Button>
        <LoginDialog start={adding} onClose={() => setAdding(undefined)} onSaved={onSaved} />
      </AlertDescription>
    </Alert>
  )
}
