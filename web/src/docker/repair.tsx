// Repairing Docker (plan section 5): what is wrong, the gentle fix first,
// then a restart that says which containers stop and which come back.

import * as React from "react"
import { CheckIcon, CircleIcon, XIcon } from "lucide-react"
import { toast } from "sonner"

import { Meter } from "@/docker/bits"
import { setDocker, showDemo, useDocker } from "@/docker/store"
import { State } from "@/components/state"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Label } from "@/components/ui/label"
import { Spinner } from "@/components/ui/spinner"
import { cn } from "@/lib/utils"

type Stage = "ask" | "gentle" | "gentle-failed" | "countdown" | "restarting" | "done"
const steps = ["Write down what is running", "Stop Docker's virtual machine", "Start it again", "Wait until Docker answers", "Start your containers, databases first", "Check that they are healthy"]

export function RepairDialog() {
  const s = useDocker()
  return (
    <Dialog open={s.repairOpen} onOpenChange={(o) => setDocker({ repairOpen: o })}>
      <DialogContent className="sm:max-w-lg">{s.repairOpen && <Repair />}</DialogContent>
    </Dialog>
  )
}

function Repair() {
  const s = useDocker()
  // Docker itself broke: a new connection cannot help.
  const fault = s.demo === "fault"
  const [stage, setStage] = React.useState<Stage>("ask")
  const [left, setLeft] = React.useState(60)
  const [step, setStep] = React.useState(0)
  const [all, setAll] = React.useState(true)
  const running = s.containers.filter((c) => c.state !== "stopped")
  const alone = running.filter((c) => c.restart === "no")
  const close = () => setDocker({ repairOpen: false })

  React.useEffect(() => {
    if (stage === "gentle") {
      const id = window.setTimeout(() => setStage("gentle-failed"), 2200)
      return () => window.clearTimeout(id)
    }
    if (stage === "countdown") {
      const id = window.setInterval(() => setLeft((n) => n - 1), 1000)
      return () => window.clearInterval(id)
    }
    if (stage === "restarting") {
      const id = window.setInterval(() => setStep((n) => n + 1), 1100)
      return () => window.clearInterval(id)
    }
  }, [stage])
  if (stage === "countdown" && left <= 0) setStage("restarting")
  if (stage === "restarting" && step >= steps.length) setStage("done")

  if (stage === "done") {
    return (
      <>
        <DialogHeader>
          <DialogTitle>Docker works again</DialogTitle>
          <DialogDescription>{fault ? "It took 38 seconds." : `It took 38 seconds. All ${running.length} containers that were running are back.`}</DialogDescription>
        </DialogHeader>
        <State tone="ok">Docker answers, and its ports on this Mac work</State>
        <DialogFooter>
          <Button onClick={() => { close(); showDemo("calm"); toast.success("Docker works again") }}>Done</Button>
        </DialogFooter>
      </>
    )
  }
  if (stage === "restarting") {
    return (
      <>
        <DialogHeader>
          <DialogTitle>Restarting Docker</DialogTitle>
          <DialogDescription>You can close this. The repair goes on, and ferrybox tells you when it is done.</DialogDescription>
        </DialogHeader>
        <ol className="flex flex-col gap-2.5">
          {steps.map((t, i) => (
            <li key={t} className={cn("flex items-center gap-2.5", i > step && "text-muted-foreground")}>
              {i < step ? <CheckIcon className="size-4 text-ok-text" aria-label="Done" /> : i === step ? <Spinner /> : <CircleIcon className="size-4 opacity-40" aria-label="Later" />}
              {t}
            </li>
          ))}
        </ol>
      </>
    )
  }
  if (stage === "countdown") {
    return (
      <>
        <DialogHeader>
          <DialogTitle>Restarting Docker in {left} seconds</DialogTitle>
          <DialogDescription>{running.length} containers stop, then start again. Save what you are doing in them.</DialogDescription>
        </DialogHeader>
        <Meter value={(left / 60) * 100} label="Time left" tone="warn" />
        <DialogFooter>
          <Button variant="outline" onClick={() => { close(); toast.info("The repair was cancelled. Nothing was stopped.") }}>Cancel</Button>
          <Button onClick={() => setStage("restarting")}>Restart now</Button>
        </DialogFooter>
      </>
    )
  }
  if (stage === "gentle") {
    return (
      <>
        <DialogHeader>
          <DialogTitle>Trying the gentle fix</DialogTitle>
          <DialogDescription>ferrybox makes a new connection to Docker. Nothing stops.</DialogDescription>
        </DialogHeader>
        <div className="flex items-center gap-2.5" role="status"><Spinner /> Connecting again</div>
      </>
    )
  }
  if (stage === "ask" && !fault) {
    return (
      <>
        <DialogHeader>
          <DialogTitle>Repair the connection to Docker</DialogTitle>
          <DialogDescription>Docker runs, with {running.length} containers in it. The connection between it and this Mac is broken.</DialogDescription>
        </DialogHeader>
        <p>ferrybox first tries the gentle fix: a new connection. Nothing stops. If that is not enough, it asks you before it restarts Docker.</p>
        <Evidence />
        <DialogFooter>
          <Button variant="outline" onClick={close}>Not now</Button>
          <Button onClick={() => setStage("gentle")}>Try the gentle fix</Button>
        </DialogFooter>
      </>
    )
  }
  return (
    <>
      <DialogHeader>
        <DialogTitle>Restart Docker?</DialogTitle>
        <DialogDescription>{fault ? "Docker inside the virtual machine does not answer, so only a restart can help." : "The gentle fix was not enough. A restart repairs it."}</DialogDescription>
      </DialogHeader>
      {fault ? (
        <Alert>
          <AlertTitle>ferrybox can't see what is running</AlertTitle>
          <AlertDescription>The last list is from 2 minutes ago: {running.length} containers. It starts those again.</AlertDescription>
        </Alert>
      ) : (
        <p>All {running.length} running containers stop for about 40 seconds, databases too. Other work that uses them is interrupted.</p>
      )}
      <Label className="flex items-start gap-2.5 font-normal">
        <Checkbox checked={all} onCheckedChange={(v) => setAll(v === true)} className="mt-0.5" />
        <span>
          Start the same containers again afterwards
          {!all && alone.length > 0 && <span className="mt-1 block text-warn-text">Docker won't bring these back by itself: {alone.map((c) => c.name).join(", ")}</span>}
        </span>
      </Label>
      <Evidence fault={fault} />
      <DialogFooter>
        <Button variant="outline" onClick={close}>Not now</Button>
        <Button onClick={() => { setLeft(60); setStage("countdown") }}>Restart Docker</Button>
      </DialogFooter>
    </>
  )
}

// Evidence is why ferrybox thinks so, for who wants to know.
function Evidence({ fault }: { fault?: boolean }) {
  const lines: [boolean, string][] = [
    [false, "Docker answers this Mac"],
    [true, "Its virtual machine runs"],
    [!fault, fault ? "Docker answers inside the virtual machine" : "Docker answers inside it: 12 containers"],
  ]
  return (
    <details className="text-muted-foreground">
      <summary className="cursor-pointer rounded outline-none focus-visible:ring-2 focus-visible:ring-ring">How ferrybox knows</summary>
      <ul className="mt-2 flex flex-col gap-1.5">
        {lines.map(([ok, t]) => (
          <li key={t} className="flex items-center gap-2">
            {ok ? <CheckIcon className="size-4 text-ok-text" aria-label="Yes" /> : <XIcon className="size-4 text-bad-text" aria-label="No" />}
            {t}
          </li>
        ))}
      </ul>
    </details>
  )
}
