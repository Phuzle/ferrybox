// "Ask Claude about this": shows exactly what would be sent before it goes.

import * as React from "react"
import { CopyIcon, SparklesIcon } from "lucide-react"
import { toast } from "sonner"

import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Field, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { copyText } from "@/lib/actions"
import { plural } from "@/lib/format"

export function AskClaude({ title, when, evidence }: { title: string; when: string; evidence: string }) {
  const [open, setOpen] = React.useState(false)
  const [question, setQuestion] = React.useState("Why did this happen, and what should I change?")
  const id = React.useId()
  const removed = evidence.split("[removed]").length - 1
  const text = `${question.trim()}\n\n${title} (${when})\n\n${evidence}`
  const send = (e: React.FormEvent) => {
    e.preventDefault()
    setOpen(false)
    toast.success("Sent to Claude", { description: "The answer opens in Claude Code." })
  }
  return (
    <>
      <Button variant="ghost" className="text-muted-foreground" onClick={() => setOpen(true)}>
        <SparklesIcon data-icon="inline-start" />
        Ask Claude about this
      </Button>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent className="max-h-[calc(100svh-2rem)] overflow-y-auto sm:max-w-lg">
          <form onSubmit={send} className="flex min-w-0 flex-col gap-5">
            <DialogHeader>
              <DialogTitle>Ask Claude about this</DialogTitle>
              <DialogDescription>Claude can only read this. It can&apos;t change anything. Nothing goes before you press Send.</DialogDescription>
            </DialogHeader>
            <Field>
              <FieldLabel htmlFor={`${id}q`}>Your question</FieldLabel>
              <Input id={`${id}q`} required value={question} onChange={(e) => setQuestion(e.target.value)} />
            </Field>
            <div className="flex min-w-0 flex-col gap-2">
              <div className="flex items-center justify-between gap-2">
                <span className="font-medium">All that is sent</span>
                <Button type="button" variant="ghost" size="sm" className="text-muted-foreground" onClick={() => void copyText(text, "what is sent")}>
                  <CopyIcon data-icon="inline-start" />
                  Copy
                </Button>
              </div>
              <pre tabIndex={0} aria-label="All that is sent" className="max-h-64 min-w-0 overflow-auto rounded-md bg-muted p-3 font-mono text-xs leading-relaxed outline-none focus-visible:ring-2 focus-visible:ring-ring">
                {text}
              </pre>
              {removed > 0 && <p className="text-xs text-muted-foreground">{plural(removed, "password or key", "passwords and keys")} taken out.</p>}
            </div>
            <DialogFooter>
              <Button type="button" variant="outline" onClick={() => setOpen(false)}>
                Cancel
              </Button>
              <Button type="submit">Send</Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
    </>
  )
}
