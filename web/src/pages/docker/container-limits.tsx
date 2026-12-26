// The dialog that changes how much memory and CPU a container may use.

import * as React from "react"

import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Field, FieldDescription, FieldError, FieldGroup, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Spinner } from "@/components/ui/spinner"
import { runAction } from "@/lib/actions"
import { cores, cpusFit, cpusRange, GB, inGB, memNow, memoryFits, memoryRange, size, suggestMemory } from "@/lib/docker"
import { type Container, type DockerStatus } from "@/lib/docker-api"
import { onPlace } from "@/lib/docker-place"
import { refusal } from "@/lib/docker-run"
import { sentence } from "@/lib/format"
import { usePlace } from "@/lib/use-place"
import { useQuery } from "@/lib/use-query"
import { took } from "@/pages/docker/container-actions"

export function LimitsDialog({ c, open, onOpenChange }: { c: Container; open: boolean; onOpenChange: (open: boolean) => void }) {
  const p = usePlace()
  const machine = useQuery<DockerStatus>(p.keys.status).data?.machine ?? undefined
  const id = React.useId()
  const suggested = suggestMemory(c, machine)
  const [mem, setMem] = React.useState(c.mem_limit ? inGB(c.mem_limit) : suggested ? inGB(suggested) : "")
  const [cpu, setCpu] = React.useState(c.cpu_limit ? String(c.cpu_limit) : "")
  const [busy, setBusy] = React.useState(false)
  // failed is what the daemon said; below: it asks before it sets a limit
  // that ends the container.
  const [failed, setFailed] = React.useState<{ text: string; below?: number }>()

  const memory = mem.trim() ? Math.round(Number(mem) * GB) : 0
  const cpus = cpu.trim() ? Number(cpu) : 0
  const memBad = memory !== 0 && !memoryFits(memory, machine)
  const cpuBad = cpus !== 0 && !cpusFit(cpus, machine)
  const used = failed?.below ?? memNow(c)
  const note =
    memory === 0 || memBad ? undefined
    : used > memory ? `It uses ${size(used)} now, more than this. Docker will end it, and it starts again only if its restart rule says so.`
    : memory < c.mem_peak ? "Less than it has needed before: Docker may end it at a busy moment."
    : undefined

  const save = async (e: React.FormEvent) => {
    e.preventDefault()
    if (memBad || cpuBad || busy) return
    const before = { memory: c.mem_limit ?? 0, cpus: c.cpu_limit ?? 0 }
    // What was not touched is not sent: it may be rounded here.
    const change = { ...(mem !== inGB(before.memory) && memory !== before.memory && { memory }), ...(cpus !== before.cpus && { cpus }) }
    if (Object.keys(change).length === 0) return onOpenChange(false)
    setBusy(true)
    const r = await runAction(() => p.api.limits(c.name, { ...change, ...(failed?.below && { force: true }) }), {
      success: (a) => ({
        title: `Changed the limits of ${c.name}${onPlace(p.at)}`,
        description: [`${memory ? size(memory) : "No limit on"} memory, ${cpus ? cores(cpus) : "no limit on CPU"}`, ...a.notes.map(sentence)].join(". "),
        undo: {
          undo: () =>
            void runAction(async () => took(p, await p.api.limits(c.name, { ...before, force: true })), { success: `The limits of ${c.name}${onPlace(p.at)} are as before`, error: `Could not change the limits of ${c.name}${onPlace(p.at)}`, invalidate: p.changed }),
        },
      }),
      error: `Could not change the limits of ${c.name}${onPlace(p.at)}`,
      quiet: true,
    })
    setBusy(false)
    if (r.ok) {
      took(p, r.value)
      return onOpenChange(false)
    }
    const no = refusal(r.error)
    setFailed({ text: sentence(no.error), below: no.code === "below_use" ? (no.memory_used ?? memNow(c)) : undefined })
  }
  const edit = (set: (v: string) => void) => (e: React.ChangeEvent<HTMLInputElement>) => {
    set(e.target.value)
    setFailed(undefined)
  }

  return (
    <Dialog open={open} onOpenChange={(o) => !busy && onOpenChange(o)}>
      <DialogContent className="sm:max-w-lg">
        <form onSubmit={(e) => void save(e)} className="contents" noValidate>
          <DialogHeader>
            <DialogTitle className="pr-8 leading-snug wrap-anywhere">Limits of {c.name}{onPlace(p.at)}</DialogTitle>
            <DialogDescription>They work at once, without a restart. Leave one empty for no limit.</DialogDescription>
          </DialogHeader>
          <FieldGroup>
            <div className="grid gap-4 sm:grid-cols-2">
              <Field data-invalid={memBad}>
                <FieldLabel htmlFor={`${id}-mem`}>Memory, in GB</FieldLabel>
                <Input id={`${id}-mem`} type="number" inputMode="decimal" step="any" min="0" placeholder="No limit" value={mem} onChange={edit(setMem)} aria-invalid={memBad} aria-describedby={`${id}-help`} />
                {memBad && <FieldError>{memoryRange(machine)}</FieldError>}
              </Field>
              <Field data-invalid={cpuBad}>
                <FieldLabel htmlFor={`${id}-cpu`}>CPU, in cores</FieldLabel>
                <Input id={`${id}-cpu`} type="number" inputMode="decimal" step="any" min="0" placeholder="No limit" value={cpu} onChange={edit(setCpu)} aria-invalid={cpuBad} />
                {cpuBad && <FieldError>{cpusRange(machine)}</FieldError>}
              </Field>
            </div>
            <div id={`${id}-help`} className="flex flex-col items-start gap-2">
              {suggested && (
                <FieldDescription>
                  <span className="text-foreground">Suggested: {size(suggested)} memory.</span> The most it used in 30 days is {size(Math.max(c.mem_peak, memNow(c)))}, so this leaves room for a busy moment.
                </FieldDescription>
              )}
              {suggested && mem !== inGB(suggested) && (
                <Button type="button" variant="outline" size="sm" onClick={() => { setMem(inGB(suggested)); setFailed(undefined) }}>
                  Use the suggestion
                </Button>
              )}
              {note && <p role="status" className="text-warn-text">{note}</p>}
              {failed && failed.below === undefined && <p role="alert" className="wrap-anywhere text-bad-text">{failed.text}</p>}
            </div>
          </FieldGroup>
          <DialogFooter>
            <Button type="button" variant="outline" disabled={busy} onClick={() => onOpenChange(false)}>
              Cancel
            </Button>
            <Button type="submit" variant={failed?.below ? "destructive" : "default"} disabled={memBad || cpuBad || busy}>
              {busy && <Spinner data-icon="inline-start" />}
              {failed?.below ? "Set it anyway" : "Save"}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
