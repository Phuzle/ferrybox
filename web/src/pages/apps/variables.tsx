// An app's Variables tab. Secret values never come back from the daemon:
// Show asks for them on an unlocked page. A change is a new revision; it
// runs once deployed. Every change can be undone.

import * as React from "react"
import { EyeIcon, EyeOffIcon, PlusIcon, Trash2Icon, Undo2Icon } from "lucide-react"

import { Failed, Nothing, Reading, Section } from "@/components/page"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Field as FormField, FieldDescription, FieldGroup, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Spinner } from "@/components/ui/spinner"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { errorMessage, runAction } from "@/lib/actions"
import { timeAgo } from "@/lib/format"
import { navigate } from "@/lib/router"
import { useQuery } from "@/lib/use-query"
import { appPath, appsApi, appsKeys, isLocked, type App, type Environment, type VariableChange, type VariableRevision, type Variables } from "@/pages/apps/api"
import { NotRunning } from "@/pages/apps/bits"
import { UnlockRun } from "@/pages/docker/run-progress"

type Edit = { name: string; value: string; secret: boolean; isNew: boolean; remove?: boolean }

const diffWord = (c: VariableRevision["changes"][number]) => `${c.name} ${c.change}${!c.secret && c.change === "changed" && c.old !== undefined ? `: ${c.old} to ${c.new}` : ""}`

export function AppVariables({ a, e }: { a: App; e: Environment }) {
  const vars = useQuery<Variables>(appsKeys.variables(a.name, e.name))
  const history = useQuery<{ revisions: VariableRevision[] }>(appsKeys.history(a.name, e.name))
  const [shown, setShown] = React.useState<Record<string, string>>({})
  const [editing, setEditing] = React.useState<Edit>()
  const [locked, setLocked] = React.useState<{ then: () => void; title: string }>()
  const [busy, setBusy] = React.useState(false)
  const [problem, setProblem] = React.useState<string>()

  const deployToast = (rev: number) => ({
    title: `Saved as revision ${rev}`,
    description: "It runs once deployed.",
    undo: { label: "Deploy", undo: () => navigate(appPath(a.name, "plan", e.name)) },
  })

  const reveal = async (name: string) => {
    try {
      const r = await appsApi.reveal(a.name, e.name, [name])
      setShown((s) => ({ ...s, ...r.values }))
    } catch (err) {
      if (isLocked(err)) setLocked({ title: `Unlock to show ${name}`, then: () => void reveal(name) })
      else void runAction(() => Promise.reject(err), { error: `Could not show ${name}` })
    }
  }

  const save = async () => {
    if (!editing || !vars.data) return
    const change: VariableChange = editing.remove ? { name: editing.name, remove: true } : { name: editing.name, value: editing.value, secret: editing.secret || undefined }
    setBusy(true)
    setProblem(undefined)
    try {
      const r = await runAction(() => appsApi.saveVariables(a.name, e.name, vars.data!.revision, [change]), { success: (x) => deployToast(x.revision), error: "Could not save", invalidate: ["/v1/apps"], quiet: true })
      if (r.ok) setEditing(undefined)
      else if (isLocked(r.error)) setLocked({ title: "Unlock to save a secret", then: () => void save() })
      else setProblem(errorMessage(r.error))
    } finally {
      setBusy(false)
    }
  }

  const undo = (to: number) =>
    vars.data &&
    runAction(() => appsApi.undoVariables(a.name, e.name, vars.data!.revision, to), { success: (x) => deployToast(x.revision), error: "Could not undo", invalidate: ["/v1/apps"] })

  if (vars.error && !vars.data) return <Failed title="Could not read the variables" error={vars.error} onRetry={() => void vars.refresh()} />
  if (vars.loading) return <Reading what="the variables" />
  const list = vars.data!.variables
  const revisions = history.data?.revisions ?? []
  // A secret now that was once saved as plain text: the history hides that
  // value, and says once that it was there (T-113).
  const wasPlain = list.filter((v) => v.secret && revisions.some((r) => r.changes.some((c) => c.name === v.name && !c.secret && c.change !== "removed"))).map((v) => v.name)

  return (
    <>
      <NotRunning a={a} e={e} />
      <Section
        title="Variables"
        note={`revision ${vars.data!.revision}`}
        plain
        actions={
          <Button variant="outline" onClick={() => setEditing({ name: "", value: "", secret: false, isNew: true })}>
            <PlusIcon data-icon="inline-start" />
            Add
          </Button>
        }
      >
        {list.length === 0 ? (
          <Nothing>No variables yet.</Nothing>
        ) : (
          <Table aria-label="Variables">
            <TableHeader>
              <TableRow>
                <TableHead>Name</TableHead>
                <TableHead>Value</TableHead>
                <TableHead className="hidden sm:table-cell">Changed</TableHead>
                <TableHead className="w-10">
                  <span className="sr-only">Actions</span>
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {list.map((v) => (
                <TableRow key={v.name}>
                  <TableCell className="font-mono text-xs">
                    <button type="button" className="rounded-xs text-left underline-offset-4 outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring" onClick={() => setEditing({ name: v.name, value: v.secret ? "" : (v.value ?? ""), secret: v.secret, isNew: false })}>
                      {v.name}
                    </button>
                  </TableCell>
                  <TableCell className="max-w-64">
                    <span className="flex items-center gap-1">
                      <span className="truncate font-mono text-xs">{v.secret ? (shown[v.name] ?? "••••••••") : v.value}</span>
                      {v.secret && (
                        <Button
                          variant="ghost"
                          size="icon-xs"
                          aria-label={shown[v.name] !== undefined ? `Hide ${v.name}` : `Show ${v.name}`}
                          onClick={() =>
                            shown[v.name] !== undefined
                              ? setShown((s) => {
                                  const n = { ...s }
                                  delete n[v.name]
                                  return n
                                })
                              : void reveal(v.name)
                          }
                        >
                          {shown[v.name] !== undefined ? <EyeOffIcon /> : <EyeIcon />}
                        </Button>
                      )}
                    </span>
                  </TableCell>
                  <TableCell className="hidden text-muted-foreground sm:table-cell">{timeAgo(v.changed)}</TableCell>
                  <TableCell className="text-right">
                    <Button variant="ghost" size="icon-xs" aria-label={`Remove ${v.name}`} onClick={() => setEditing({ name: v.name, value: "", secret: v.secret, isNew: false, remove: true })}>
                      <Trash2Icon />
                    </Button>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </Section>
      <Section title="History" plain>
        {wasPlain.length > 0 && (
          <p className="text-muted-foreground">
            Earlier values of {wasPlain.join(", ")} were saved as plain text. Change {wasPlain.length > 1 ? "them if they are real secrets" : "it if it is a real secret"}.
          </p>
        )}
        {revisions.length === 0 ? (
          <Nothing>No changes yet.</Nothing>
        ) : (
          <Table aria-label="History">
            <TableBody>
              {revisions.map((h) => (
                <TableRow key={h.revision}>
                  <TableCell className="w-28 tabular-nums">Revision {h.revision}</TableCell>
                  <TableCell className="whitespace-normal">
                    <span className="wrap-anywhere">{h.changes.map(diffWord).join("; ")}</span>
                  </TableCell>
                  <TableCell className="hidden text-muted-foreground sm:table-cell">{timeAgo(h.made)}</TableCell>
                  <TableCell className="text-right">
                    {/* Undo goes back to the revision before; Go says whether it can (undo: false: its secrets are gone). */}
                    {h.revision > 1 && revisions.find((x) => x.revision === h.revision - 1)?.undo !== false && (
                      <Button variant="ghost" size="sm" aria-label={`Undo revision ${h.revision}`} onClick={() => void undo(h.revision - 1)}>
                        <Undo2Icon data-icon="inline-start" />
                        Undo
                      </Button>
                    )}
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </Section>
      <Dialog
        open={!!editing}
        onOpenChange={(o) => {
          if (!o) {
            setEditing(undefined)
            setProblem(undefined)
          }
        }}
      >
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle>{editing?.remove ? `Remove ${editing.name}?` : editing?.isNew ? "Add a variable" : `Change ${editing?.name}`}</DialogTitle>
            <DialogDescription>{editing?.remove ? "A new revision without it. It runs once deployed, and you can undo it." : `Saved in this Mac's secret store. On ${e.hosts[0]?.host} it is in a file only root can read.`}</DialogDescription>
          </DialogHeader>
          {editing && !editing.remove && (
            <FieldGroup>
              {editing.isNew && (
                <FormField>
                  <FieldLabel htmlFor="vkey">Name</FieldLabel>
                  <Input id="vkey" value={editing.name} onChange={(ev) => setEditing({ ...editing, name: ev.target.value.toUpperCase().replace(/[^A-Z0-9_]/g, "") })} className="font-mono" autoComplete="off" />
                  {filledName(editing.name) && <FieldDescription className="text-destructive">{editing.name} can't be a variable: ferrybox fills it from the app's domain.</FieldDescription>}
                </FormField>
              )}
              <FormField>
                <FieldLabel htmlFor="vval">Value</FieldLabel>
                <Input id="vval" type={editing.secret ? "password" : "text"} value={editing.value} onChange={(ev) => setEditing({ ...editing, value: ev.target.value })} className="font-mono" autoComplete="off" />
                <FieldDescription>{editing.secret && !editing.isNew ? "Type the new value: the old one is not shown here." : "Never written to logs or the timeline."}</FieldDescription>
              </FormField>
              <div className="flex items-center gap-2">
                <Checkbox id="vsecret" checked={editing.secret} onCheckedChange={(c) => setEditing({ ...editing, secret: c === true })} />
                <Label htmlFor="vsecret">Secret: hide it here too</Label>
              </div>
            </FieldGroup>
          )}
          {problem && <p className="text-bad-text">{problem}</p>}
          <DialogFooter>
            <Button variant="outline" onClick={() => setEditing(undefined)}>
              Cancel
            </Button>
            <Button variant={editing?.remove ? "destructive" : "default"} onClick={() => void save()} disabled={busy || !editing?.name || (!editing.remove && ((editing.secret && !editing.value) || filledName(editing.name)))}>
              {busy && <Spinner data-icon="inline-start" />}
              {editing?.remove ? "Remove" : "Save"}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
      <Dialog open={!!locked} onOpenChange={(o) => !o && setLocked(undefined)}>
        <DialogContent className="sm:max-w-lg">
          {locked && (
            <UnlockRun
              why={{ title: locked.title, body: "Secrets go in and out only on an unlocked page. Type the dashboard password." }}
              action="Unlock"
              onBack={() => setLocked(undefined)}
              onUnlocked={() => {
                const then = locked.then
                setLocked(undefined)
                then()
              }}
            />
          )}
        </DialogContent>
      </Dialog>
    </>
  )
}

// filledName: a name ferrybox fills from the app's domain, never a variable
// (T-122 third; Go refuses it too).
const filledName = (n: string) => n === "FERRYBOX_DOMAIN" || n === "FERRYBOX_URL"
