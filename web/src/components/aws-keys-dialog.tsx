import * as React from "react"
import { ChevronRightIcon, CircleXIcon, KeyRoundIcon, OctagonAlertIcon, TriangleAlertIcon, UndoIcon } from "lucide-react"
import { toast } from "sonner"

import { DiffView } from "@/components/aws-sso-dialogs"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Skeleton } from "@/components/ui/skeleton"
import { Spinner } from "@/components/ui/spinner"
import { runAction } from "@/lib/actions"
import { ApiError } from "@/lib/api"
import { awsKeys } from "@/lib/aws"
import { historyKeys, previewOf409, revertPath } from "@/lib/aws-history"
import { canApplyKeys, keysApi, keysToast, shortPath, storeLabel, type KeysAction, type KeysPreview } from "@/lib/aws-keys"
import { sentence } from "@/lib/format"
import { navigate } from "@/lib/router"

function errorText(e: unknown) {
  return e instanceof Error ? e.message : String(e)
}

function Row({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="grid grid-cols-[8rem_1fr] gap-2 text-sm">
      <span className="text-muted-foreground">{label}</span>
      <span className="min-w-0 break-all">{children}</span>
    </div>
  )
}

// KeysDialog moves a profile's static access keys into the Keychain
// ("move") or puts them back into the file ("restore"), from the daemon's
// preview: what is written where, the backup, and what to know first. It
// acts only with the preview's confirm token; a 409 brings a fresh preview,
// shown instead.
export function KeysDialog({
  profile,
  action,
  onClose,
}: {
  profile: string
  action: KeysAction
  onClose: () => void
}) {
  const [preview, setPreview] = React.useState<KeysPreview>()
  const [loadError, setLoadError] = React.useState<string>()
  const [error, setError] = React.useState<string>()
  const [busy, setBusy] = React.useState(false)

  React.useEffect(() => {
    let live = true
    keysApi.preview(profile, action).then(
      (p) => live && setPreview(p),
      (e) => live && setLoadError(errorText(e))
    )
    return () => {
      live = false
    }
  }, [profile, action])

  const apply = async () => {
    if (!preview?.confirm) return
    setBusy(true)
    setError(undefined)
    const r = await runAction(() => keysApi.apply(profile, action, preview.confirm!), {
      error: action === "move" ? `Could not move the keys of ${profile}` : `Could not put the keys of ${profile} back`,
      quiet: true,
      invalidate: [awsKeys.all, historyKeys.list],
    })
    setBusy(false)
    if (r.ok) {
      const res = r.value
      const t = keysToast(res)
      toast.success(t.title, {
        description: t.description,
        action: res.history ? { label: "Undo", onClick: () => navigate(revertPath(res.history!)) } : undefined,
        duration: 10_000,
      })
      for (const w of res.warnings ?? []) toast.warning(sentence(w))
      onClose()
      return
    }
    const fresh = r.error instanceof ApiError && r.error.status === 409 ? previewOf409<KeysPreview>(r.error.body) : undefined
    if (fresh) {
      setPreview(fresh)
      setError(
        fresh.blocked
          ? errorText(r.error)
          : "Something changed since this opened: this is what it does now. Look again, then confirm."
      )
    } else {
      setError(errorText(r.error))
    }
  }

  const store = storeLabel(preview?.store)
  const moving = action === "move"
  return (
    <Dialog open onOpenChange={(o) => !o && !busy && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{moving ? `Move the keys of ${profile} to the Keychain?` : `Put the keys of ${profile} back?`}</DialogTitle>
          <DialogDescription>
            {moving
              ? "ferrybox keeps the access key pair in the Keychain, and the profile asks ferrybox for it each time (credential_process). The file no longer holds the secret."
              : "ferrybox writes the access key pair back into the file in plaintext, then deletes it from the Keychain."}
          </DialogDescription>
        </DialogHeader>
        {loadError ? (
          <Alert variant="destructive">
            <CircleXIcon />
            <AlertTitle>Could not look at {profile}</AlertTitle>
            <AlertDescription>{sentence(loadError)}</AlertDescription>
          </Alert>
        ) : !preview ? (
          <div className="flex flex-col gap-2">
            <Skeleton className="h-5 w-3/4" />
            <Skeleton className="h-20" />
          </div>
        ) : preview.blocked ? (
          <Alert variant="destructive">
            <OctagonAlertIcon />
            <AlertTitle>It cannot be done now</AlertTitle>
            <AlertDescription>{sentence(preview.blocked)}</AlertDescription>
          </Alert>
        ) : (
          <div className="flex max-h-[60vh] flex-col gap-4 overflow-y-auto">
            <div className="flex flex-col gap-1.5">
              <Row label="Profile">{preview.profile}</Row>
              <Row label="Access key">
                <span className="font-mono">{preview.access_key_id}</span>
                {preview.session_token && <span className="text-muted-foreground"> (with a session token)</span>}
              </Row>
              <Row label={moving ? "From" : "Into"}>
                <span className="font-mono text-xs">{shortPath(preview.file)}</span>
              </Row>
              <Row label={moving ? "Into" : "From"}>
                {store}
                {preview.reuse && <span className="text-muted-foreground"> (already holds this pair)</span>}
              </Row>
              {preview.credential_process && (
                <Row label={moving ? "Writes" : "Removes"}>
                  <span className="font-mono text-xs">credential_process = {preview.credential_process}</span>
                </Row>
              )}
              <Row label="Backup in">
                <span className="font-mono text-xs">{shortPath(preview.backup_dir)}</span>
              </Row>
            </div>
            {preview.warnings.length > 0 && (
              <Alert>
                <TriangleAlertIcon />
                <AlertTitle>Before you {moving ? "move them" : "put them back"}</AlertTitle>
                <AlertDescription>
                  <ul className="flex list-disc flex-col gap-1 pl-5">
                    {preview.warnings.map((w) => (
                      <li key={w}>{w}</li>
                    ))}
                  </ul>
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
                    Show the change to {shortPath(preview.file)}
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
          <Button onClick={apply} disabled={busy || !canApplyKeys(preview)}>
            {busy ? (
              <Spinner data-icon="inline-start" />
            ) : moving ? (
              <KeyRoundIcon data-icon="inline-start" />
            ) : (
              <UndoIcon data-icon="inline-start" />
            )}
            {moving ? "Move to Keychain" : "Put back"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
