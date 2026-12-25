// "What to tell me": which alerts are on, and when to be quiet.

import * as React from "react"
import { toast } from "sonner"

import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Switch } from "@/components/ui/switch"
import { telling } from "@/docker/alert-store"
import { Link } from "@/lib/router"

export function TellingDialog({ open, onOpenChange }: { open: boolean; onOpenChange: (open: boolean) => void }) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-h-[calc(100svh-2rem)] overflow-y-auto sm:max-w-lg">
        <TellingForm onDone={() => onOpenChange(false)} />
      </DialogContent>
    </Dialog>
  )
}

// Its own part, so that it starts from what is saved each time it opens.
function TellingForm({ onDone }: { onDone: () => void }) {
  const [d, setD] = React.useState(telling.get)
  const id = React.useId()
  const save = (e: React.FormEvent) => {
    e.preventDefault()
    const before = telling.get()
    telling.set(d)
    toast.success("Saved what to tell you", { action: { label: "Undo", onClick: () => telling.set(before) } })
    onDone()
  }
  return (
    <form onSubmit={save} className="flex min-w-0 flex-col gap-5">
      <DialogHeader>
        <DialogTitle>What to tell me</DialogTitle>
        <DialogDescription>
          Alerts that are off still show up here in the dashboard. How they reach you is in{" "}
          <Link href="/settings/notifications" onClick={onDone}>
            Settings
          </Link>
          .
        </DialogDescription>
      </DialogHeader>
      <ul className="flex flex-col">
        {d.kinds.map((k) => (
          <li key={k.id} className="flex items-center justify-between gap-4 border-b py-2 last:border-b-0">
            <div className="min-w-0">
              <Label htmlFor={`${id}${k.id}`}>{k.title}</Label>
              <p id={`${id}${k.id}d`} className="mt-0.5 text-xs text-muted-foreground">
                {k.description}
              </p>
            </div>
            <Switch id={`${id}${k.id}`} aria-describedby={`${id}${k.id}d`} checked={k.on} onCheckedChange={(on) => setD({ ...d, kinds: d.kinds.map((x) => (x.id === k.id ? { ...x, on } : x)) })} />
          </li>
        ))}
      </ul>
      <fieldset className="flex flex-col gap-3">
        <legend className="sr-only">Quiet hours</legend>
        <div className="flex items-center justify-between gap-4">
          <Label htmlFor={`${id}q`}>Quiet hours</Label>
          <Switch id={`${id}q`} checked={d.quiet} onCheckedChange={(quiet) => setD({ ...d, quiet })} />
        </div>
        {d.quiet && (
          <>
            <div className="flex flex-wrap items-center gap-2">
              From
              <Input type="time" required aria-label="Quiet from" className="w-30" value={d.from} onChange={(e) => setD({ ...d, from: e.target.value })} />
              to
              <Input type="time" required aria-label="Quiet until" className="w-30" value={d.to} onChange={(e) => setD({ ...d, to: e.target.value })} />
            </div>
            <div className="flex items-center gap-2">
              <Checkbox id={`${id}u`} checked={d.urgent} onCheckedChange={(v) => setD({ ...d, urgent: v === true })} />
              <Label htmlFor={`${id}u`} className="font-normal">
                Tell me about urgent ones anyway
              </Label>
            </div>
          </>
        )}
      </fieldset>
      <DialogFooter>
        <Button type="button" variant="outline" onClick={onDone}>
          Cancel
        </Button>
        <Button type="submit">Save</Button>
      </DialogFooter>
    </form>
  )
}
