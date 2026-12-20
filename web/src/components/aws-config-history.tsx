import * as React from "react"
import {
  ChevronRightIcon,
  CircleXIcon,
  OctagonAlertIcon,
  RotateCcwIcon,
  Trash2Icon,
  TriangleAlertIcon,
  XIcon,
} from "lucide-react"
import { toast } from "sonner"

import { DiffView } from "@/components/aws-sso-dialogs"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Skeleton } from "@/components/ui/skeleton"
import { Spinner } from "@/components/ui/spinner"
import { runAction } from "@/lib/actions"
import { ApiError } from "@/lib/api"
import { awsApi, awsKeys } from "@/lib/aws"
import {
  canDelete,
  canRevert,
  deleteNeedsName,
  fieldText,
  groupChanges,
  historyApi,
  historyKeys,
  previewOf409,
  revertPath,
  sectionLabel,
  type AWSNotice,
  type AWSRevertPreview,
  type AWSSectionChange,
  type SSODeletePreview,
} from "@/lib/aws-history"
import { sentence } from "@/lib/format"
import { navigate } from "@/lib/router"

// Deleting an SSO session and reverting a change to ~/.aws/config
// (convention 4): both dialogs are built from the daemon's preview, and
// act only with the preview's confirm token. If anything changed since,
// the daemon answers 409 with a fresh preview, which the dialog shows
// instead.

function errorText(e: unknown) {
  return e instanceof Error ? e.message : String(e)
}

// What a delete or a revert touches: every AWS answer, the tunnels and
// what the daemon runs in the background.
const touched = [awsKeys.all, "/v1/forwards", "/v1/activity"]

function NoticeList({ notices }: { notices: AWSNotice[] }) {
  return (
    <ul className="flex list-disc flex-col gap-1.5 pl-5 text-sm">
      {notices.map((n) => (
        <li key={n.code}>
          {n.message}
          {n.items && n.items.length > 0 && (
            <ul className="mt-1 list-[circle] pl-5 text-muted-foreground">
              {n.items.map((it) => (
                <li key={it} className="break-words">
                  {it}
                </li>
              ))}
            </ul>
          )}
        </li>
      ))}
    </ul>
  )
}

// DeleteSSODialog deletes an SSO session: what blocks it (with what
// unblocks it), what else it does, and the session's name to type when
// it stops tunnels or signs out. onDeleted runs after (the session's page
// goes back to the list).
export function DeleteSSODialog({
  session,
  onClose,
  onDeleted,
}: {
  session: string
  onClose: () => void
  onDeleted?: () => void
}) {
  const [preview, setPreview] = React.useState<SSODeletePreview>()
  const [loadError, setLoadError] = React.useState<string>()
  const [error, setError] = React.useState<string>()
  const [typed, setTyped] = React.useState("")
  const [busy, setBusy] = React.useState(false)

  // version asks for the preview again (after Cancel sign-in).
  const [version, setVersion] = React.useState(0)
  React.useEffect(() => {
    let live = true
    historyApi.deletePreview(session).then(
      (p) => {
        if (!live) return
        setPreview(p)
        setLoadError(undefined)
      },
      (e) => live && setLoadError(errorText(e))
    )
    return () => {
      live = false
    }
  }, [session, version])

  const cancelSignIn = async () => {
    setBusy(true)
    await runAction(() => awsApi.cancelLogin(session), {
      success: `Cancelled the sign-in to ${session}`,
      error: `Could not cancel the sign-in to ${session}`,
      invalidate: touched,
    })
    setVersion((v) => v + 1)
    setBusy(false)
  }

  const remove = async () => {
    if (!preview) return
    setBusy(true)
    setError(undefined)
    const r = await runAction(() => historyApi.deleteSession(session, preview.confirm), {
      error: `Could not delete ${session}`,
      quiet: true,
      invalidate: [...touched, historyKeys.list],
    })
    setBusy(false)
    if (r.ok) {
      const res = r.value
      toast.success(`Deleted SSO session ${session}`, {
        description: res.backup ? `Backup: ${res.backup}` : undefined,
        action: res.history ? { label: "Undo", onClick: () => navigate(revertPath(res.history!)) } : undefined,
        duration: 10_000,
      })
      for (const w of res.warnings ?? []) toast.warning(sentence(w))
      onClose()
      onDeleted?.()
      return
    }
    const fresh = r.error instanceof ApiError && r.error.status === 409 ? previewOf409<SSODeletePreview>(r.error.body) : undefined
    if (fresh) {
      setPreview(fresh)
      setError("Something changed since this opened: this is what deleting it does now. Look again, then delete.")
    } else {
      setError(errorText(r.error))
    }
  }

  const needsName = preview ? deleteNeedsName(preview) : false
  const blocked = (preview?.blocked.length ?? 0) > 0
  return (
    <Dialog open onOpenChange={(o) => !o && !busy && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>Delete SSO session {session}?</DialogTitle>
          <DialogDescription>
            ferrybox removes it and its profiles from ~/.aws/config. Nothing is revoked at AWS.
          </DialogDescription>
        </DialogHeader>
        {loadError ? (
          <Alert variant="destructive">
            <CircleXIcon />
            <AlertTitle>Could not look at {session}</AlertTitle>
            <AlertDescription>{sentence(loadError)}</AlertDescription>
          </Alert>
        ) : !preview ? (
          <div className="flex flex-col gap-2">
            <Skeleton className="h-5 w-3/4" />
            <Skeleton className="h-20" />
          </div>
        ) : (
          <div className="flex max-h-[60vh] flex-col gap-4 overflow-y-auto">
            {blocked && (
              <Alert variant="destructive">
                <OctagonAlertIcon />
                <AlertTitle>It cannot be deleted now</AlertTitle>
                <AlertDescription>
                  <NoticeList notices={preview.blocked} />
                  {preview.blocked.some((b) => b.action === "cancel_sign_in") && (
                    <Button size="sm" variant="outline" className="mt-2" disabled={busy} onClick={cancelSignIn}>
                      <XIcon data-icon="inline-start" />
                      Cancel sign-in
                    </Button>
                  )}
                </AlertDescription>
              </Alert>
            )}
            {!blocked && (
              <div className="flex flex-col gap-2">
                <p className="text-sm font-medium">These will be stopped / removed</p>
                <NoticeList notices={preview.effects} />
              </div>
            )}
            {!blocked && needsName && (
              <div className="flex flex-col gap-2">
                <Label htmlFor="sso-delete-name">
                  Type <span className="font-mono">{preview.session}</span> to delete it
                </Label>
                <Input
                  id="sso-delete-name"
                  value={typed}
                  autoComplete="off"
                  spellCheck={false}
                  onChange={(e) => setTyped(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === "Enter" && canDelete(preview, typed) && !busy) void remove()
                  }}
                />
              </div>
            )}
          </div>
        )}
        {error && (
          <Alert variant="destructive">
            <CircleXIcon />
            <AlertDescription>{sentence(error)}</AlertDescription>
          </Alert>
        )}
        <DialogFooter>
          <Button variant="outline" onClick={onClose} disabled={busy}>
            Cancel
          </Button>
          <Button variant="destructive" onClick={remove} disabled={busy || !preview || !canDelete(preview, typed)}>
            {busy ? <Spinner data-icon="inline-start" /> : <Trash2Icon data-icon="inline-start" />}
            Delete
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

function ChangeGroup({ title, changes }: { title: string; changes: AWSSectionChange[] }) {
  if (changes.length === 0) return null
  return (
    <div className="flex flex-col gap-1.5">
      <p className="text-sm font-medium">{title}</p>
      <ul className="flex list-disc flex-col gap-1 pl-5 text-sm">
        {changes.map((c) => (
          <li key={c.kind + " " + c.name}>
            {sectionLabel(c)}
            {c.change === "changed" && c.fields && (
              <ul className="mt-0.5 list-[circle] pl-5 font-mono text-xs text-muted-foreground">
                {c.fields.map((f) => (
                  <li key={f.key} className="break-all">
                    {fieldText(f)}
                  </li>
                ))}
              </ul>
            )}
          </li>
        ))}
      </ul>
    </div>
  )
}

// RevertDialog reverts one change: what comes back, goes or changes in
// ~/.aws/config, the tunnels it switches back on (optional), what it
// cannot undo, and the later changes it loses too (to acknowledge).
export function RevertDialog({ id, onClose }: { id: string; onClose: () => void }) {
  const [preview, setPreview] = React.useState<AWSRevertPreview>()
  const [loadError, setLoadError] = React.useState<string>()
  const [error, setError] = React.useState<string>()
  const [restore, setRestore] = React.useState(true)
  const [ack, setAck] = React.useState(false)
  const [busy, setBusy] = React.useState(false)

  React.useEffect(() => {
    let live = true
    historyApi.revertPreview(id).then(
      (p) => live && setPreview(p),
      (e) => live && setLoadError(errorText(e))
    )
    return () => {
      live = false
    }
  }, [id])

  const revert = async () => {
    if (!preview) return
    setBusy(true)
    setError(undefined)
    const r = await runAction(
      () => historyApi.revert(id, { confirm: preview.confirm, restore_forwards: restore, acknowledge: ack }),
      {
        success: (res) => ({
          title: res.summary,
          description: [
            res.restored_forwards.length ? `Switched ${res.restored_forwards.length} tunnel(s) back on.` : "",
            res.backup ? `Backup: ${res.backup}` : "",
          ]
            .filter(Boolean)
            .join(" ") || undefined,
        }),
        error: "Could not revert the change",
        quiet: true,
        invalidate: [...touched, historyKeys.list],
      }
    )
    setBusy(false)
    if (r.ok) {
      for (const w of r.value.warnings ?? []) toast.warning(sentence(w))
      onClose()
      return
    }
    const fresh = r.error instanceof ApiError && r.error.status === 409 ? previewOf409<AWSRevertPreview>(r.error.body) : undefined
    if (fresh) {
      setPreview(fresh)
      setAck(false)
      setError(`${preview.entry.file} changed since this opened: this is what reverting does now. Look again, then revert.`)
    } else {
      setError(errorText(r.error))
    }
  }

  const groups = groupChanges(preview?.changes ?? [])
  const tunnels = preview?.tunnels ?? []
  const back = tunnels.filter((t) => t.restore)
  return (
    <Dialog open onOpenChange={(o) => !o && !busy && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>Revert this change?</DialogTitle>
          <DialogDescription>
            {preview ? `“${preview.entry.summary}”, ${new Date(preview.entry.time).toLocaleString()}.` : "Loading…"}
          </DialogDescription>
        </DialogHeader>
        {loadError ? (
          <Alert variant="destructive">
            <CircleXIcon />
            <AlertTitle>Could not look at this change</AlertTitle>
            <AlertDescription>{sentence(loadError)}</AlertDescription>
          </Alert>
        ) : !preview ? (
          <div className="flex flex-col gap-2">
            <Skeleton className="h-5 w-3/4" />
            <Skeleton className="h-20" />
          </div>
        ) : preview.unavailable ? (
          <Alert variant="destructive">
            <CircleXIcon />
            <AlertTitle>It cannot be reverted</AlertTitle>
            <AlertDescription>{sentence(preview.unavailable)}</AlertDescription>
          </Alert>
        ) : (
          <div className="flex max-h-[60vh] flex-col gap-4 overflow-y-auto">
            {preview.changes.length === 0 ? (
              <p className="text-sm">{preview.entry.file} is already as it was before this change.</p>
            ) : (
              <>
                <ChangeGroup title="These will be restored" changes={groups.restored} />
                <ChangeGroup title="These will be removed" changes={groups.removed} />
                <ChangeGroup title="These will be changed" changes={groups.changed} />
              </>
            )}
            {tunnels.length > 0 && (
              <div className="flex flex-col gap-1.5">
                <p className="text-sm font-medium">Also undone</p>
                {back.length > 0 && (
                  <Label className="items-start gap-2 font-normal leading-snug">
                    <Checkbox checked={restore} onCheckedChange={(v) => setRestore(v === true)} className="mt-0.5" />
                    <span>
                      Switch {back.length === 1 ? "tunnel" : "tunnels"} {back.map((t) => t.title).join(", ")} back on (
                      {[...new Set(back.map((t) => t.profile))].map((p) => `profile ${p}`).join(", ")})
                    </span>
                  </Label>
                )}
                {tunnels
                  .filter((t) => !t.restore)
                  .map((t) => (
                    <p key={t.id} className="text-sm text-muted-foreground">
                      Tunnel {t.title} stays off: {t.reason}.
                    </p>
                  ))}
              </div>
            )}
            {preview.cannot_undo.length > 0 && (
              <div className="flex flex-col gap-1.5">
                <p className="text-sm font-medium">Can't be undone</p>
                <ul className="flex list-disc flex-col gap-1 pl-5 text-sm text-muted-foreground">
                  {preview.cannot_undo.map((c) => (
                    <li key={c}>{c}</li>
                  ))}
                </ul>
              </div>
            )}
            {(preview.notes ?? []).length > 0 && (
              <div className="flex flex-col gap-1.5">
                <p className="text-sm font-medium">Good to know</p>
                <ul className="flex list-disc flex-col gap-1 pl-5 text-sm text-muted-foreground">
                  {(preview.notes ?? []).map((n) => (
                    <li key={n}>{n}</li>
                  ))}
                </ul>
              </div>
            )}
            {preview.conflicts.length > 0 && (
              <Alert>
                <TriangleAlertIcon />
                <AlertTitle>Later changes are lost too</AlertTitle>
                <AlertDescription>
                  <ul className="flex list-disc flex-col gap-1 pl-5">
                    {preview.conflicts.map((c, i) => (
                      <li key={i}>{c.message}</li>
                    ))}
                  </ul>
                  <Label className="mt-2 items-start gap-2 font-normal leading-snug text-foreground">
                    <Checkbox checked={ack} onCheckedChange={(v) => setAck(v === true)} className="mt-0.5" />
                    <span>I understand these are undone too</span>
                  </Label>
                </AlertDescription>
              </Alert>
            )}
            {preview.diff && (
              <Collapsible>
                <CollapsibleTrigger asChild>
                  <Button variant="ghost" size="sm" className="group -ml-2 w-fit">
                    <ChevronRightIcon
                      data-icon="inline-start"
                      className="transition-transform group-data-[state=open]:rotate-90"
                    />
                    Show the change to {preview.entry.file}
                  </Button>
                </CollapsibleTrigger>
                <CollapsibleContent className="pt-2">
                  <DiffView diff={preview.diff} />
                </CollapsibleContent>
              </Collapsible>
            )}
          </div>
        )}
        {error && (
          <Alert variant="destructive">
            <CircleXIcon />
            <AlertDescription>{sentence(error)}</AlertDescription>
          </Alert>
        )}
        <DialogFooter>
          <Button variant="outline" onClick={onClose} disabled={busy}>
            Cancel
          </Button>
          <Button onClick={revert} disabled={busy || !preview || !canRevert(preview, ack)}>
            {busy ? <Spinner data-icon="inline-start" /> : <RotateCcwIcon data-icon="inline-start" />}
            Revert
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
