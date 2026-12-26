// "What to tell me": which alerts are told, and when to be quiet.

import * as React from "react"

import { Failed, Reading } from "@/components/page"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Spinner } from "@/components/ui/spinner"
import { Switch } from "@/components/ui/switch"
import { errorMessage, runAction } from "@/lib/actions"
import { alertApi, alertKeys, alertsChanged, kindsAt, kindTitle, type AlertSettings } from "@/lib/docker-alerts"
import { queryCache } from "@/lib/query"
import { Link } from "@/lib/router"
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
            Alerts that are off still show up here in the dashboard. How they reach you is in{" "}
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
  const [d, setD] = React.useState(saved)
  const [before] = React.useState(saved)
  const [busy, setBusy] = React.useState(false)
  const [failed, setFailed] = React.useState<string>()
  const id = React.useId()
  const change = (x: Partial<AlertSettings>) => {
    setD({ ...d, ...x })
    setFailed(undefined)
  }
  const quiet = (x: Partial<AlertSettings["quiet"]>) => change({ quiet: { ...d.quiet, ...x } })
  const same = d.quiet.on && d.quiet.from === d.quiet.to
  const submit = async (e: React.FormEvent) => {
    e.preventDefault()
    if (busy || same) return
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
      <fieldset className="flex flex-col gap-3">
        <legend className="sr-only">Quiet hours</legend>
        <div className="flex items-center justify-between gap-4">
          <div className="min-w-0">
            <Label htmlFor={`${id}q`}>Quiet hours</Label>
            <p id={`${id}qd`} className="mt-0.5 text-xs text-muted-foreground">
              What still goes on when they end is told then.
            </p>
          </div>
          <Switch id={`${id}q`} aria-describedby={`${id}qd`} checked={d.quiet.on} onCheckedChange={(on) => quiet({ on })} />
        </div>
        {d.quiet.on && (
          <>
            <div className="grid grid-cols-2 gap-3 sm:max-w-72">
              {(["from", "to"] as const).map((end) => (
                <div key={end} className="flex min-w-0 flex-col gap-1.5">
                  <Label htmlFor={`${id}${end}`} className="font-normal">
                    {end === "from" ? "From" : "To"}
                  </Label>
                  <Input id={`${id}${end}`} type="time" required className="dark:scheme-dark" value={d.quiet[end]} aria-invalid={same} onChange={(e) => quiet({ [end]: e.target.value })} />
                </div>
              ))}
            </div>
            {same && (
              <p role="alert" className="text-bad-text">
                They cannot begin and end at the same time
              </p>
            )}
            <div className="flex items-center gap-2">
              <Checkbox id={`${id}u`} checked={d.quiet.urgent} onCheckedChange={(v) => quiet({ urgent: v === true })} />
              <Label htmlFor={`${id}u`} className="font-normal">
                Tell me about urgent ones anyway
              </Label>
            </div>
          </>
        )}
      </fieldset>
      {failed && (
        <p role="alert" className="wrap-anywhere text-bad-text">
          {failed}
        </p>
      )}
      <DialogFooter>
        <Button type="button" variant="outline" disabled={busy} onClick={onDone}>
          Cancel
        </Button>
        <Button type="submit" disabled={busy || same}>
          {busy && <Spinner data-icon="inline-start" />}
          Save
        </Button>
      </DialogFooter>
    </form>
  )
}
