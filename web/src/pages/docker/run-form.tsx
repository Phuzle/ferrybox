// The form of "Run a container": an image with its name and ports, and the
// rest behind one fold.

import * as React from "react"
import { ChevronRightIcon, CopyIcon } from "lucide-react"

import { Button } from "@/components/ui/button"
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible"
import { DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Field, FieldDescription, FieldError, FieldGroup, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { cores, GB, size } from "@/lib/docker"
import { looksCompose } from "@/lib/docker-compose"
import { imageOf, notesOf, type Filled } from "@/lib/docker-run-draft"
import { inTerminal } from "@/lib/docker-run-safety"
import { plural } from "@/lib/format"
import { placeName } from "@/lib/docker-place"
import { Ports } from "@/pages/docker/run-fields"
import { More } from "@/pages/docker/run-more"
import type { RunFormState } from "@/pages/docker/use-run-form"

export function RunFormView({ form, like, choice, onCompose, onRun, onClose }: { form: RunFormState; like?: string; choice?: React.ReactNode; onCompose: (text: string) => void; onRun: (d: Filled) => void; onClose: () => void }) {
  const { id, f, d, draft, look, pasted, here: known } = form
  const why = known.why
  const here = form.imageFine && !!imageOf(look, known)
  const imageProblem = form.unread ?? f.problem("image")
  const nameProblem = f.problem("name")
  const notes = pasted ? notesOf(pasted) : []
  const unsafe = pasted?.unsafe ?? []
  const submit = (e: React.FormEvent) => {
    e.preventDefault()
    const now = !why && unsafe.length === 0 && form.checked()
    if (now) onRun(now)
  }
  return (
    <form id={`${id}-form`} onSubmit={submit} className="contents" noValidate>
      <DialogHeader>
        <DialogTitle className="pr-8 leading-snug wrap-anywhere">{like ? `Run another like ${like}` : "Run a container"}</DialogTitle>
        <DialogDescription>{like ? "It gets a name, ports and volumes of its own, and runs the command of its image." : "Name an image, or paste a docker run command."}</DialogDescription>
      </DialogHeader>
      {choice}

      <div className="-mx-4 min-h-0 flex-auto overflow-y-auto px-4 py-1">
        <FieldGroup>
          <Field data-invalid={!!imageProblem}>
            <FieldLabel htmlFor={`${id}-image`}>Image</FieldLabel>
            <Input
              id={`${id}-image`}
              list={`${id}-images`}
              placeholder="postgres:17"
              autoFocus={!like}
              autoComplete="off"
              autoCapitalize="none"
              spellCheck={false}
              value={draft.image}
              onChange={(e) => form.typeImage(e.target.value)}
              onPaste={(e) => {
                const text = e.clipboardData.getData("text")
                if (!like && looksCompose(text)) onCompose(text)
                else if (!form.readImage(text)) return
                e.preventDefault()
              }}
              onBlur={form.leaveImage}
              aria-invalid={!!imageProblem || undefined}
              aria-describedby={`${id}-image-help`}
            />
            <datalist id={`${id}-images`}>
              {known.images.map((i) => (
                <option key={i.name} value={i.name} />
              ))}
            </datalist>
            <div id={`${id}-image-help`} className="min-h-5">
              {imageProblem ? <FieldError>{imageProblem}</FieldError> : form.imageFine && <FieldDescription role="status">{here ? "Already here" : "Will be downloaded"}</FieldDescription>}
            </div>
          </Field>

          {unsafe.length > 0 && (
            <div role="alert" className="flex flex-col items-start gap-3 border-l-3 border-bad bg-bad-soft px-4 py-3">
              <div className="min-w-0">
                <p className="font-medium">This command asks for too much</p>
                <ul className="mt-1 flex flex-col gap-1 text-muted-foreground">
                  {unsafe.map((u) => (
                    <li key={u.option} className="wrap-anywhere">
                      <code className="font-mono text-xs text-foreground">{u.option}</code> {u.why}
                    </li>
                  ))}
                </ul>
                <p className="mt-1 text-muted-foreground">{inTerminal}</p>
              </div>
              <Button type="button" variant="outline" size="sm" onClick={form.goOnWithoutUnsafe}>
                Go on without {unsafe.length === 1 ? "it" : "them"}
              </Button>
            </div>
          )}
          {notes.length > 0 && (
            <div role="status">
              <p>Filled in from the command.</p>
              <ul className="mt-1 flex list-disc flex-col gap-1 pl-4 text-muted-foreground">
                {notes.map((n) => (
                  <li key={n} className="wrap-anywhere">{n}</li>
                ))}
              </ul>
            </div>
          )}

          <Field data-invalid={!!nameProblem}>
            <FieldLabel htmlFor={`${id}-name`}>Name</FieldLabel>
            <Input id={`${id}-name`} placeholder={form.ownName || "Optional"} autoComplete="off" autoCapitalize="none" spellCheck={false} value={draft.name} onChange={(e) => f.set({ name: e.target.value })} onBlur={() => f.leave("name")} aria-invalid={!!nameProblem || undefined} aria-describedby={nameProblem && `${id}-name-error`} />
            {nameProblem && <FieldError id={`${id}-name-error`}>{nameProblem}</FieldError>}
          </Field>

          <Ports f={f} none={form.imageFine && !here ? "Which ones it uses is not known before the download." : `None: nothing on ${placeName()} can connect to it.`} />

          <Collapsible open={form.more} onOpenChange={form.setMore} className="border-t pt-2">
            <CollapsibleTrigger asChild>
              <button type="button" className="group flex min-h-9 w-full items-start gap-2 rounded py-2 text-left outline-none focus-visible:ring-2 focus-visible:ring-ring">
                <ChevronRightIcon aria-hidden className="mt-0.5 size-4 shrink-0 text-muted-foreground transition-transform group-data-[state=open]:rotate-90" />
                <span className="min-w-0">
                  <span className="font-medium">More options</span>
                  <span className="ml-2 text-muted-foreground">{inShort(d)}</span>
                </span>
              </button>
            </CollapsibleTrigger>
            <CollapsibleContent className="pt-3 pb-1">
              <More f={f} look={look} />
            </CollapsibleContent>
          </Collapsible>
        </FieldGroup>
      </div>

      <DialogFooter className="flex-row flex-wrap justify-end max-sm:rounded-none">
        {why && <p role="status" className="basis-full text-muted-foreground">{why}</p>}
        <Button type="button" variant="ghost" className="mr-auto -ml-2 text-muted-foreground" onClick={form.copy}>
          <CopyIcon data-icon="inline-start" />
          Copy as a command
        </Button>
        <Button type="button" variant="outline" onClick={onClose}>
          Cancel
        </Button>
        <Button type="submit" disabled={!!why || unsafe.length > 0} title={why}>
          Run
        </Button>
      </DialogFooter>
    </form>
  )
}

// inShort is what "More options" holds, for as long as it is closed too.
function inShort(d: Filled): string {
  const values = d.env.filter((e) => e.name.trim()).length
  const stored = d.mounts.filter((m) => m.to.trim()).length
  const memory = Number(d.memory)
  return [
    d.memory.trim() && memory > 0 ? size(memory * GB) : "no memory limit",
    d.cpus.trim() && Number(d.cpus) > 0 ? cores(Number(d.cpus)) : "no CPU limit",
    values > 0 && plural(values, "value"),
    stored > 0 && `${stored} stored`,
    d.network && (d.network === "none" ? "no network" : `in ${d.network}`),
    d.temporary && "test container",
  ]
    .filter(Boolean)
    .join(", ")
}
