// The note in CLAUDE.md: shows the exact change, and asks first.

import * as React from "react"
import { toast } from "sonner"

import { Section } from "@/components/page"
import { State } from "@/components/state"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { inFile, newSection, oldSection } from "@/docker/agent-store"

const block = "max-h-56 min-w-0 overflow-auto rounded-md bg-muted p-3 font-mono text-xs leading-relaxed whitespace-pre-wrap outline-none focus-visible:ring-2 focus-visible:ring-ring"

export function ClaudeFile() {
  const there = inFile.use()
  const [open, setOpen] = React.useState(false)
  const change = (on: boolean) => {
    inFile.set(on)
    setOpen(false)
    toast.success(on ? "Added the note to CLAUDE.md" : "Took the note out of CLAUDE.md", { description: on ? "New sessions read it. The Colima section is replaced." : "The Colima section is back.", action: { label: "Undo", onClick: () => inFile.set(!on) } })
  }
  return (
    <Section title="Note in CLAUDE.md" plain>
      <div className="flex flex-wrap items-center justify-between gap-x-6 gap-y-3 border-t pt-3">
        <div className="min-w-0 flex-1 basis-64">
          <State tone={there ? "ok" : "idle"}>{there ? "Added" : "Not added"}</State>
          <p className="mt-0.5 text-muted-foreground">It tells Claude to ask ferrybox about Docker, and never to restart Docker itself.</p>
        </div>
        <Button variant="outline" onClick={() => setOpen(true)}>
          {there ? "See the note" : "Add a note to CLAUDE.md"}
        </Button>
      </div>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent className="max-h-[calc(100svh-2rem)] overflow-y-auto sm:max-w-xl">
          <DialogHeader>
            <DialogTitle>{there ? "The note in CLAUDE.md" : "Add a note to CLAUDE.md?"}</DialogTitle>
            <DialogDescription>
              {there ? "ferrybox changes only what is between its two markers." : "This changes ~/.claude/CLAUDE.md, which Claude reads in every project. The rest of the file stays as it is."}
            </DialogDescription>
          </DialogHeader>
          {!there && (
            <div className="flex min-w-0 flex-col gap-2">
              <h3 className="font-medium">Goes away</h3>
              <p className="text-muted-foreground">The file already has rules about Docker. Two sets would contradict each other, so this one is replaced.</p>
              <pre tabIndex={0} aria-label="The section that goes away" className={block}>
                {oldSection}
              </pre>
            </div>
          )}
          <div className="flex min-w-0 flex-col gap-2">
            {!there && <h3 className="font-medium">Takes its place</h3>}
            <pre tabIndex={0} aria-label="The note" className={block}>
              {newSection}
            </pre>
          </div>
          <DialogFooter>
            {there ? (
              <>
                <Button variant="outline" onClick={() => change(false)}>
                  Take it out
                </Button>
                <Button onClick={() => setOpen(false)}>Close</Button>
              </>
            ) : (
              <>
                <Button variant="outline" onClick={() => setOpen(false)}>
                  Cancel
                </Button>
                <Button onClick={() => change(true)}>Replace and add</Button>
              </>
            )}
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </Section>
  )
}
