// "New rule": pick a kind, fill in its sentence, see what it would have done.

import * as React from "react"

import { Segments } from "@/components/segments"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { draftOf, settingsOf, sparedBy, wrong, type OwnKind } from "@/lib/docker-rules"
import { onPlace } from "@/lib/docker-place"
import type { Docker } from "@/lib/use-docker"
import { addRule } from "@/pages/docker/rule-actions"
import { DryRun, RuleSentence, Spared } from "@/pages/docker/rule-fields"

const kinds: { id: OwnKind; name: string }[] = [
  { id: "schedule", name: "At set times" },
  { id: "threshold", name: "When busy" },
  { id: "idle", name: "When idle" },
]

export function NewRule({ v, open, onOpenChange }: { v: Docker; open: boolean; onOpenChange: (open: boolean) => void }) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-h-[calc(100svh-2rem)] overflow-y-auto sm:max-w-xl">
        <NewRuleForm v={v} onDone={() => onOpenChange(false)} />
      </DialogContent>
    </Dialog>
  )
}

function NewRuleForm({ v, onDone }: { v: Docker; onDone: () => void }) {
  const [kind, setKind] = React.useState<OwnKind>("schedule")
  const [d, setD] = React.useState(() => draftOf())
  const [busy, setBusy] = React.useState(false)
  const settings = settingsOf(kind, d)
  const by = sparedBy(kind, settings, v.containers)
  const why = wrong(kind, d, v.machine)
  const save = async (e: React.FormEvent) => {
    e.preventDefault()
    if (by.all || why || busy) return
    setBusy(true)
    if (await addRule(v.place, kind, settings)) onDone()
    else setBusy(false)
  }
  return (
    <form onSubmit={(e) => void save(e)} className="flex min-w-0 flex-col gap-5">
      <DialogHeader>
        <DialogTitle className="pr-8 leading-snug wrap-anywhere">New rule{onPlace(v.place)}</DialogTitle>
        <DialogDescription>When should ferrybox do something by itself?</DialogDescription>
      </DialogHeader>
      <Segments label="Kind of rule" value={kind} options={kinds} onPick={setKind} />
      <RuleSentence key={kind} kind={kind} d={d} set={(c) => setD({ ...d, ...c })} containers={v.containers} cpus={v.machine?.cpus} />
      {why ? <p role="alert">{why}</p> : <Spared about={settings.project ?? "it"} by={by} />}
      {!by.all && !why && (
        <div className="border-t pt-4">
          <DryRun kind={kind} settings={settings} />
        </div>
      )}
      <DialogFooter>
        <Button type="button" variant="outline" onClick={onDone}>
          Cancel
        </Button>
        <Button type="submit" disabled={by.all || !!why || busy}>
          Add rule
        </Button>
      </DialogFooter>
    </form>
  )
}
