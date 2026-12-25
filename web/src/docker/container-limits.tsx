// How much CPU and memory a container may use: the suggestion, and the
// dialog that changes it.

import * as React from "react"
import { toast } from "sonner"

import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Field, FieldDescription, FieldError, FieldGroup, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { size } from "@/docker/bits"
import { cpuPeak, usualMem } from "@/docker/container-history"
import { GB, MB, type Container } from "@/docker/data"
import { changeContainer, useDocker } from "@/docker/store"
import { plural } from "@/lib/format"

const smallMem = [128 * MB, 256 * MB, 512 * MB, 768 * MB, 1 * GB]
const roundCpu = [0.5, 1, 1.5, 2, 3, 4, 6]
const upTo = (steps: number[], v: number) => steps.find((s) => s >= v) ?? steps[steps.length - 1]

export const cores = (n: number) => plural(n, "core")

// memFor: a quarter over the most it used. Never less than it uses now, which
// would end it at once.
export const memFor = (peak: number) => smallMem.find((v) => v >= peak * 1.25) ?? Math.ceil((peak * 1.25) / (GB / 2) - 0.01) * (GB / 2)

export function suggest(c: Container): { mem: number; cpu: number; why: string } {
  const usual = usualMem(c)
  const cpu = cpuPeak(c) / 100
  return {
    mem: memFor(Math.max(c.memPeak, c.mem)),
    cpu: upTo(roundCpu, cpu * 1.5),
    why: usual
      ? `The most it used in 30 days is ${size(c.memPeak)} and ${cpu.toFixed(1)} cores. Before its memory began to climb it needed ${size(usual)}: a limit protects the others, and does not fix the climb.`
      : `The most it used in 30 days is ${size(c.memPeak)} and ${cpu.toFixed(1)} cores, so this leaves room for a busy moment.`,
  }
}

export const inGB = (bytes: number) => String(Number((bytes / GB).toFixed(3)))

export function LimitsDialog({ c, open, onOpenChange }: { c: Container; open: boolean; onOpenChange: (open: boolean) => void }) {
  const { vm } = useDocker()
  const id = React.useId()
  const s = suggest(c)
  const [mem, setMem] = React.useState(inGB(c.memLimit ?? s.mem))
  const [cpu, setCpu] = React.useState(String(c.cpuLimit ?? s.cpu))
  const memBytes = mem.trim() ? Number(mem) * GB : undefined
  const cpuCores = cpu.trim() ? Number(cpu) : undefined
  const memBad = memBytes !== undefined && !(memBytes >= 16 * MB && memBytes <= vm.memory)
  const cpuBad = cpuCores !== undefined && !(cpuCores >= 0.1 && cpuCores <= vm.cpus)
  const suggested = mem === inGB(s.mem) && cpu === String(s.cpu)
  const note =
    memBytes === undefined || memBad ? undefined
    : c.mem > memBytes ? `It uses ${size(c.mem)} now, more than this. Docker will end it, and it starts again only if its restart rule says so.`
    : memBytes < (usualMem(c) ?? c.memPeak) ? "Less than it has needed before: Docker may end it at a busy moment."
    : undefined

  const save = (e: React.FormEvent) => {
    e.preventDefault()
    if (memBad || cpuBad) return
    const before = { memLimit: c.memLimit, cpuLimit: c.cpuLimit }
    changeContainer(c.name, { memLimit: memBytes, cpuLimit: cpuCores })
    toast.success(`Changed the limits of ${c.name}`, {
      description: `${memBytes ? size(memBytes) : "No limit on"} memory, ${cpuCores ? cores(cpuCores) : "no limit on CPU"}`,
      action: { label: "Undo", onClick: () => changeContainer(c.name, before) },
    })
    onOpenChange(false)
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-lg">
        <form onSubmit={save} className="contents" noValidate>
          <DialogHeader>
            <DialogTitle className="pr-8 leading-snug wrap-anywhere">Limits of {c.name}</DialogTitle>
            <DialogDescription>They work at once, without a restart. Leave one empty for no limit.</DialogDescription>
          </DialogHeader>
          <FieldGroup>
            <div className="grid gap-4 sm:grid-cols-2">
              <Field data-invalid={memBad}>
                <FieldLabel htmlFor={`${id}-mem`}>Memory, in GB</FieldLabel>
                <Input id={`${id}-mem`} type="number" inputMode="decimal" step="any" min="0" placeholder="No limit" value={mem} onChange={(e) => setMem(e.target.value)} aria-invalid={memBad} aria-describedby={`${id}-help`} />
                {memBad && <FieldError>Between 0.02 and {size(vm.memory)}</FieldError>}
              </Field>
              <Field data-invalid={cpuBad}>
                <FieldLabel htmlFor={`${id}-cpu`}>CPU, in cores</FieldLabel>
                <Input id={`${id}-cpu`} type="number" inputMode="decimal" step="any" min="0" placeholder="No limit" value={cpu} onChange={(e) => setCpu(e.target.value)} aria-invalid={cpuBad} aria-describedby={`${id}-help`} />
                {cpuBad && <FieldError>Between 0.1 and {vm.cpus}</FieldError>}
              </Field>
            </div>
            <div id={`${id}-help`} className="flex flex-col items-start gap-2">
              <FieldDescription>
                <span className="text-foreground">Suggested: {size(s.mem)} and {cores(s.cpu)}.</span> {s.why}
              </FieldDescription>
              {!suggested && (
                <Button type="button" variant="outline" size="sm" onClick={() => { setMem(inGB(s.mem)); setCpu(String(s.cpu)) }}>
                  Use the suggestion
                </Button>
              )}
              {note && <p role="status" className="text-warn-text">{note}</p>}
            </div>
          </FieldGroup>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={() => onOpenChange(false)}>
              Cancel
            </Button>
            <Button type="submit" disabled={memBad || cpuBad}>
              Save
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
