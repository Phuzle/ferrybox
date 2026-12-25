// Cleanup (/docker/cleanup): what Docker keeps that can go, least risk
// first. Nothing goes without a list of exactly what, and a yes.

import * as React from "react"
import { ChevronRightIcon } from "lucide-react"
import { toast } from "sonner"

import { Nothing, PageHeader } from "@/components/page"
import { SelectAllCheckbox } from "@/components/select-all-checkbox"
import { AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent, AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle } from "@/components/ui/alert-dialog"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Spinner } from "@/components/ui/spinner"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { DockerPage } from "@/docker/bits"
import { amount, free, groupsOf, totalOf, type Group, type Item, type Picked } from "@/docker/cleanup-data"
import { blocked } from "@/docker/container-actions"
import { useDocker } from "@/docker/store"
import { plural, timeAgo } from "@/lib/format"
import { cn } from "@/lib/utils"

const usedAgo = (i: Item) => (i.used ? timeAgo(new Date(i.used).toISOString()) : "")

export function CleanupPage() {
  const s = useDocker()
  const why = blocked(s)
  const groups = groupsOf(s)
  // What was ticked or unticked by hand; the rest is as its group begins.
  const [ticks, setTicks] = React.useState<Record<string, boolean>>({})
  const [open, setOpen] = React.useState<string[]>([])
  const [volume, setVolume] = React.useState<Item>()
  const [asking, setAsking] = React.useState(false)
  // What the dialog is about stays the same while it is open.
  const [going, setGoing] = React.useState<Picked>([])

  const ticked = (g: Group, i: Item) => ticks[i.id] ?? g.safe
  const tick = (items: Item[], on: boolean) => setTicks((t) => ({ ...t, ...Object.fromEntries(items.map((i) => [i.id, on])) }))
  const picked: Picked = groups.map((g) => ({ group: g, items: g.items.filter((i) => ticked(g, i)) })).filter((p) => p.items.length > 0)
  const total = totalOf(picked)
  const flip = (g: Group, i: Item) => {
    if (ticked(g, i)) tick([i], false)
    else if (g.id === "volumes") setVolume(i)
    else tick([i], true)
  }

  return (
    <DockerPage
      what="what can be freed"
      header={
        <PageHeader
          title="Cleanup"
          summary={
            s.demo === "loading" ? undefined
            : why ? `Last known: Docker uses ${amount(s.vm.diskUsed)} of its ${amount(s.vm.disk)} disk. ${why}`
            : `Docker uses ${amount(s.vm.diskUsed)} of its ${amount(s.vm.disk)} disk`
          }
          actions={
            s.demo !== "loading" && groups.length > 0 && (
              <Button disabled={!!why || !picked.length} title={why} onClick={() => { setGoing(picked); setAsking(true) }}>
                {picked.length ? `Free ${amount(total)}` : "Tick what to free"}
              </Button>
            )
          }
        />
      }
    >
      {groups.length === 0 ? (
        <Nothing>Nothing to free. Old images, build leftovers and large logs show up here once there are any.</Nothing>
      ) : (
        <Table aria-label="What can be freed">
          <TableHeader>
            <TableRow>
              <TableHead className="w-7"><span className="sr-only">Free it</span></TableHead>
              <TableHead>What</TableHead>
              <TableHead className="hidden text-right sm:table-cell">Last used</TableHead>
              <TableHead className="text-right">Size</TableHead>
            </TableRow>
          </TableHeader>
          {groups.map((g) => (
            <GroupRows
              key={g.id}
              g={g}
              open={open.includes(g.id)}
              onOpen={() => setOpen((o) => (o.includes(g.id) ? o.filter((x) => x !== g.id) : [...o, g.id]))}
              disabled={!!why}
              ticked={(i) => ticked(g, i)}
              onAll={(on) => tick(g.items, on)}
              onFlip={(i) => flip(g, i)}
            />
          ))}
        </Table>
      )}

      <VolumeDialog volume={volume} onYes={(v) => tick([v], true)} onClose={() => setVolume(undefined)} />
      <FreeDialog going={going} open={asking} onClose={() => setAsking(false)} />
    </DockerPage>
  )
}

function GroupRows({ g, open, onOpen, disabled, ticked, onAll, onFlip }: { g: Group; open: boolean; onOpen: () => void; disabled: boolean; ticked: (i: Item) => boolean; onAll: (on: boolean) => void; onFlip: (i: Item) => void }) {
  const id = React.useId()
  const n = g.items.filter(ticked).length
  const all = n === g.items.length
  return (
    <TableBody>
      <TableRow>
        <TableCell className="py-3 align-top">
          {/* Volumes have no box for all: each is asked about by itself. */}
          {g.id !== "volumes" && <SelectAllCheckbox all={all} some={n > 0} disabled={disabled} onCheckedChange={() => onAll(!all)} aria-label={`All of ${g.name}`} />}
        </TableCell>
        <TableCell className="py-3 align-top whitespace-normal">
          <button type="button" aria-expanded={open} aria-controls={id} onClick={onOpen} className="group flex items-start gap-1.5 rounded text-left outline-none focus-visible:ring-2 focus-visible:ring-ring">
            <span className="font-medium group-hover:underline group-hover:underline-offset-4">{g.name}</span>
            <span className="text-muted-foreground tabular-nums">{g.items.length}</span>
            <ChevronRightIcon aria-hidden className={cn("mt-0.5 size-4 shrink-0 text-muted-foreground transition-transform", open && "rotate-90")} />
          </button>
          <span className="mt-0.5 block text-muted-foreground">{g.risk}</span>
          {g.id === "volumes" && n > 0 && !open && <span className="block text-muted-foreground">{n} ticked</span>}
        </TableCell>
        <TableCell className="hidden sm:table-cell" />
        <TableCell className="py-3 text-right align-top font-medium">{amount(g.items.reduce((m, i) => m + i.size, 0))}</TableCell>
      </TableRow>
      {/* The id has to be there for aria-controls while it is closed. */}
      {!open && <tr id={id} hidden />}
      {open &&
        g.items.map((i, at) => (
          <TableRow key={i.id} id={at === 0 ? id : undefined}>
            <TableCell className="align-top" />
            <TableCell className="align-top whitespace-normal">
              <label className="flex items-start gap-3">
                <Checkbox className="mt-0.5" checked={ticked(i)} disabled={disabled} onCheckedChange={() => onFlip(i)} aria-label={`${i.name}, ${amount(i.size)}`} />
                <span className="min-w-0">
                  <span className="wrap-anywhere">{i.name}</span>
                  <span className="mt-0.5 block text-xs text-muted-foreground">
                    {i.holds ? `Probably: ${i.holds}` : i.note}
                    {i.used && <span className="sm:hidden">, last used {usedAgo(i)}</span>}
                  </span>
                </span>
              </label>
            </TableCell>
            <TableCell className="hidden text-right align-top text-muted-foreground sm:table-cell">{usedAgo(i)}</TableCell>
            <TableCell className="text-right align-top">{amount(i.size)}</TableCell>
          </TableRow>
        ))}
    </TableBody>
  )
}

// VolumeDialog asks about one volume before it is ticked.
function VolumeDialog({ volume, onYes, onClose }: { volume?: Item; onYes: (v: Item) => void; onClose: () => void }) {
  // Its text stays while it closes.
  const [shown, setShown] = React.useState(volume)
  if (volume && volume !== shown) setShown(volume)
  const v = volume ?? shown
  return (
    <AlertDialog open={!!volume} onOpenChange={(o) => !o && onClose()}>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle className="wrap-anywhere">Include the volume {v?.name}?</AlertDialogTitle>
          <AlertDialogDescription>Once freed, its data cannot be brought back. Nothing goes yet: you see the whole list first.</AlertDialogDescription>
        </AlertDialogHeader>
        {v && (
          <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-6 gap-y-1.5 text-sm">
            <dt className="text-muted-foreground">Size</dt>
            <dd>{amount(v.size)}</dd>
            <dt className="text-muted-foreground">Last used</dt>
            <dd>{usedAgo(v)}</dd>
            <dt className="text-muted-foreground">Probably</dt>
            <dd>{v.holds}</dd>
          </dl>
        )}
        <AlertDialogFooter>
          <AlertDialogCancel>Keep it</AlertDialogCancel>
          <AlertDialogAction variant="destructive" onClick={() => v && onYes(v)}>
            Include it
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}

type Step = "ask" | "busy" | "done"

// FreeDialog lists exactly what goes, then says what came of it.
function FreeDialog({ going, open, onClose }: { going: Picked; open: boolean; onClose: () => void }) {
  const { vm } = useDocker()
  const [step, setStep] = React.useState<Step>("ask")
  const timer = React.useRef<number>(undefined)
  React.useEffect(() => () => window.clearTimeout(timer.current), [])
  const total = totalOf(going)
  const safe = going.filter((p) => p.group.safe)
  const lost = going.filter((p) => !p.group.safe)
  const n = going.reduce((m, p) => m + p.items.length, 0)

  const run = () => {
    setStep("busy")
    timer.current = window.setTimeout(() => {
      free(going)
      setStep("done")
      toast.success(`Freed ${amount(total)}`)
    }, 1_200)
  }
  const close = () => {
    if (step === "busy") return
    onClose()
    // After it has faded out.
    timer.current = window.setTimeout(() => setStep("ask"), 200)
  }

  return (
    <Dialog open={open} onOpenChange={(o) => !o && close()}>
      <DialogContent className="sm:max-w-lg" showCloseButton={step !== "busy"}>
        <DialogHeader>
          <DialogTitle className="pr-8 leading-snug">{step === "done" ? `Freed ${amount(total)}` : `Free ${amount(total)}?`}</DialogTitle>
          <DialogDescription>
            {step === "done" ? `${plural(n, "item")} removed. Docker now uses ${amount(vm.diskUsed)} of its ${amount(vm.disk)} disk.` : "Exactly this goes. Running containers keep running."}
          </DialogDescription>
        </DialogHeader>
        {step !== "done" && (
          <div tabIndex={0} role="group" aria-label="What goes" className="-mx-1 flex max-h-[50vh] flex-col gap-5 overflow-y-auto rounded px-1 outline-none focus-visible:ring-2 focus-visible:ring-ring">
            {lost.length > 0 && <Going title="Cannot be undone" bad picked={lost} />}
            {safe.length > 0 && <Going title="Docker can make or download it again" picked={safe} />}
          </div>
        )}
        <DialogFooter>
          {step === "done" ? (
            <Button onClick={close}>Done</Button>
          ) : (
            <>
              <Button variant="outline" disabled={step === "busy"} onClick={close}>
                Cancel
              </Button>
              <Button variant={lost.length ? "destructive" : "default"} disabled={step === "busy"} onClick={run}>
                {step === "busy" && <Spinner data-icon="inline-start" />}
                {step === "busy" ? "Freeing" : `Free ${amount(total)}`}
              </Button>
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

const what: Record<Group["id"], string> = { cache: "Build cache", images: "Image", containers: "Container", logs: "Older log lines", volumes: "Volume" }

function Going({ title, bad, picked }: { title: string; bad?: boolean; picked: Picked }) {
  return (
    <section aria-label={title}>
      <h3 className={cn("font-medium", bad && "text-bad-text")}>{title}</h3>
      <ul className="mt-1">
        {picked.flatMap((p) =>
          p.items.map((i) => (
            <li key={i.id} className="flex items-baseline gap-3 border-b py-1.5 last:border-b-0">
              <span className="min-w-0 flex-1 wrap-anywhere">
                {i.name} <span className="text-muted-foreground">{what[p.group.id]}</span>
              </span>
              <span className="shrink-0 tabular-nums">{amount(i.size)}</span>
            </li>
          ))
        )}
      </ul>
    </section>
  )
}
