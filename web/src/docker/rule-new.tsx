// "New rule": pick a kind, fill in its sentence, see what it would have done.

import * as React from "react"
import { toast } from "sonner"

import { Segments } from "@/components/segments"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { DryRun, RuleSentence, Spared, useSpared } from "@/docker/rule-fields"
import { defaults, kindNames, rules, sentenceOf, type Kind, type Settings } from "@/docker/rule-store"
import { navigate } from "@/lib/router"

const kinds = (["schedule", "threshold", "idle"] as const).map((id) => ({ id, name: kindNames[id] }))

export function NewRule({ open, onOpenChange }: { open: boolean; onOpenChange: (open: boolean) => void }) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-h-[calc(100svh-2rem)] overflow-y-auto sm:max-w-xl">
        <NewRuleForm onDone={() => onOpenChange(false)} />
      </DialogContent>
    </Dialog>
  )
}

function NewRuleForm({ onDone }: { onDone: () => void }) {
  const [kind, setKind] = React.useState<Exclude<Kind, "tests" | "repair">>("schedule")
  const [s, setS] = React.useState<Settings>(defaults)
  const { all } = useSpared(kind, s)
  const save = (e: React.FormEvent) => {
    e.preventDefault()
    if (all) return
    const id = `rule-${Date.now()}`
    rules.set((list) => [{ id, kind, on: true, settings: s, log: [], made: true }, ...list])
    onDone()
    toast.success("Rule added", { description: sentenceOf(kind, s), action: { label: "Open", onClick: () => navigate(`/docker/rules/${id}`) } })
  }
  return (
    <form onSubmit={save} className="flex min-w-0 flex-col gap-5">
      <DialogHeader>
        <DialogTitle>New rule</DialogTitle>
        <DialogDescription>When should ferrybox do something by itself?</DialogDescription>
      </DialogHeader>
      <Segments label="Kind of rule" value={kind} options={kinds} onPick={setKind} />
      <RuleSentence key={kind} kind={kind} s={s} set={(c) => setS({ ...s, ...c })} />
      <Spared kind={kind} s={s} />
      {!all && (
        <div className="border-t pt-4">
          <DryRun kind={kind} s={s} />
        </div>
      )}
      <DialogFooter>
        <Button type="button" variant="outline" onClick={onDone}>
          Cancel
        </Button>
        <Button type="submit" disabled={all}>
          Add rule
        </Button>
      </DialogFooter>
    </form>
  )
}
