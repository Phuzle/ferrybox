// "What to tell me": which of Docker's alerts are told.

import * as React from "react"

import { Failed, Reading } from "@/components/page"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Label } from "@/components/ui/label"
import { Spinner } from "@/components/ui/spinner"
import { Switch } from "@/components/ui/switch"
import { errorMessage, runAction } from "@/lib/actions"
import { alertApi, alertKeys, alertsChanged, kindsAt, kindTitle, type AlertSettings } from "@/lib/docker-alerts"
import { queryCache } from "@/lib/query"
import { Link } from "@/lib/router"
import { useAlerting } from "@/lib/use-alerts"
import { usePlace } from "@/lib/use-place"
import type { Query } from "@/lib/use-query"

export function TellingDialog({ settings, open, onOpenChange }: { settings: Query<AlertSettings>; open: boolean; onOpenChange: (open: boolean) => void }) {
  const { at } = usePlace()
  const done = () => onOpenChange(false)
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-h-[calc(100svh-2rem)] overflow-y-auto sm:max-w-lg">
        <DialogHeader>
          <DialogTitle className="pr-8 leading-snug wrap-anywhere">What to tell me{at && ` about ${at}`}</DialogTitle>
          <DialogDescription>
            What is off still shows up under Alerts. How the rest reaches you is in{" "}
            <Link href="/settings/notifications" onClick={done}>
              Settings
            </Link>
            .
          </DialogDescription>
        </DialogHeader>
        {settings.data ? (
          <TellingForm saved={settings.data} onDone={done} />
        ) : settings.error ? (
          <Failed title="Could not read these settings" error={settings.error} onRetry={() => void settings.refresh()} />
        ) : (
          <Reading what="these settings" />
        )}
      </DialogContent>
    </Dialog>
  )
}

const saveAt = async (at: string, s: AlertSettings) => queryCache.set<AlertSettings>(alertKeys(at).settings, await alertApi(at).save(s))

// Its own part, so that it starts from what is saved each time it opens.
function TellingForm({ saved, onDone }: { saved: AlertSettings; onDone: () => void }) {
  const { at } = usePlace()
  const save = (s: AlertSettings) => saveAt(at, s)
  const all = useAlerting().data
  const [d, setD] = React.useState(saved)
  const [before] = React.useState(saved)
  const [busy, setBusy] = React.useState(false)
  const [failed, setFailed] = React.useState<string>()
  const id = React.useId()
  const change = (x: Partial<AlertSettings>) => {
    setD({ ...d, ...x })
    setFailed(undefined)
  }
  const submit = async (e: React.FormEvent) => {
    e.preventDefault()
    if (busy) return
    setBusy(true)
    const r = await runAction(() => save(d), {
      success: {
        title: `Saved what to tell you${at && ` about ${at}`}`,
        undo: { undo: () => void runAction(() => save(before), { success: "What to tell you is as before", error: "Could not take it back", invalidate: alertsChanged }) },
      },
      error: "Could not save what to tell you",
      quiet: true,
      invalidate: alertsChanged,
    })
    setBusy(false)
    if (r.ok) return onDone()
    setFailed(errorMessage(r.error))
  }
  return (
    <form onSubmit={(e) => void submit(e)} className="flex min-w-0 flex-col gap-5">
      <ul className="flex flex-col">
        {kindsAt(at).map((k) => (
          <li key={k.id} className="flex items-center justify-between gap-4 border-b py-2 last:border-b-0">
            <div className="min-w-0">
              <Label htmlFor={`${id}${k.id}`}>{k.title}</Label>
              <p id={`${id}${k.id}d`} className="mt-0.5 text-xs text-muted-foreground">
                {k.text}
              </p>
            </div>
            <Switch id={`${id}${k.id}`} aria-describedby={`${id}${k.id}d`} checked={d.kinds[k.id]} onCheckedChange={(on) => change({ kinds: { ...d.kinds, [k.id]: on } })} />
          </li>
        ))}
      </ul>
      {d.muted.length > 0 && (
        <section aria-label="Never told" className="flex min-w-0 flex-col gap-1">
          <h3 className="font-medium">Never told</h3>
          <ul className="flex flex-col">
            {d.muted.map((m) => (
              <li key={`${m.kind} ${m.container}`} className="flex items-center justify-between gap-4 border-b py-1.5 last:border-b-0">
                <div className="min-w-0">
                  <div className="wrap-anywhere">{m.container}</div>
                  <div className="text-xs text-muted-foreground">{kindTitle(m.kind)}</div>
                </div>
                <Button type="button" variant="outline" size="sm" aria-label={`Tell again: ${kindTitle(m.kind)}, ${m.container}`} onClick={() => change({ muted: d.muted.filter((x) => x !== m) })}>
                  Tell again
                </Button>
              </li>
            ))}
          </ul>
        </section>
      )}
      <div className="flex items-start gap-2">
        <Checkbox id={`${id}u`} aria-describedby={`${id}ud`} className="mt-0.5" checked={d.quiet.urgent} onCheckedChange={(v) => change({ quiet: { ...d.quiet, urgent: v === true } })} />
        <div className="min-w-0">
          <Label htmlFor={`${id}u`} className="font-normal">
            Urgent ones in quiet hours too
          </Label>
          <p id={`${id}ud`} className="mt-0.5 text-xs text-muted-foreground">
            {!all ? "" : all.quiet.on ? `From ${all.quiet.from} to ${all.quiet.to}. ` : "They are off now. "}They are the same for all alerts: Quiet hours is on the page behind this.
          </p>
        </div>
      </div>
      {failed && (
        <p role="alert" className="wrap-anywhere text-bad-text">
          {failed}
        </p>
      )}
      <DialogFooter>
        <Button type="button" variant="outline" disabled={busy} onClick={onDone}>
          Cancel
        </Button>
        <Button type="submit" disabled={busy}>
          {busy && <Spinner data-icon="inline-start" />}
          Save
        </Button>
      </DialogFooter>
    </form>
  )
}
