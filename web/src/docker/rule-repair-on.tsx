// Turning automatic repair on: the tradeoff first, in plain words.

import * as React from "react"
import { toast } from "sonner"

import { Segments } from "@/components/segments"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { changeRule, rules } from "@/docker/rule-store"

export const howFar = [
  { id: "gentle", name: "Gentle fix only" },
  { id: "restart", name: "Restart if needed" },
] as const
export type HowFar = (typeof howFar)[number]["id"]

export function TurnOnRepair({ open, onOpenChange }: { open: boolean; onOpenChange: (open: boolean) => void }) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-h-[calc(100svh-2rem)] overflow-y-auto sm:max-w-lg">
        <Tradeoff onDone={() => onOpenChange(false)} />
      </DialogContent>
    </Dialog>
  )
}

function Tradeoff({ onDone }: { onDone: () => void }) {
  const r = rules.use().find((x) => x.id === "repair")!
  const [far, setFar] = React.useState<HowFar>(r.settings.restart ? "restart" : "gentle")
  const turnOn = () => {
    changeRule("repair", { on: true, settings: { ...r.settings, restart: far === "restart" } })
    onDone()
    toast.success("Automatic repair is on", {
      description: far === "restart" ? "It counts down 60 seconds before any restart." : "It never restarts Docker.",
      action: { label: "Undo", onClick: () => changeRule("repair", { on: false }) },
    })
  }
  return (
    <>
      <DialogHeader>
        <DialogTitle>Turn on automatic repair?</DialogTitle>
        <DialogDescription>When the connection to Docker breaks, ferrybox fixes it, even when you are away.</DialogDescription>
      </DialogHeader>
      <Segments<HowFar> label="How far it may go" value={far} options={[...howFar]} onPick={setFar} />
      <p aria-live="polite">
        {far === "restart"
          ? "The price: if the gentle fix does not help, Docker restarts. That stops every container for about a minute, databases and other protected ones too. What they had not saved yet is lost. You get 60 seconds to cancel."
          : "Nothing is ever stopped. The price: if the gentle fix does not help, Docker stays out of reach until you repair it yourself."}
      </p>
      <DialogFooter>
        <Button variant="outline" onClick={onDone}>
          Cancel
        </Button>
        <Button onClick={turnOn}>Turn on</Button>
      </DialogFooter>
    </>
  )
}
