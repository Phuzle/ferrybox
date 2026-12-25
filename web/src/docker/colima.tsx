// Docker > Colima: the virtual machine Docker runs in (plan section 6).

import * as React from "react"
import { EllipsisIcon, PlayIcon, WrenchIcon } from "lucide-react"
import { toast } from "sonner"

import { Facts, PageHeader, Section } from "@/components/page"
import { State } from "@/components/state"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdown-menu"
import { Field, FieldDescription, FieldGroup, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { Spinner } from "@/components/ui/spinner"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { DockerPage, size } from "@/docker/bits"
import { GB, mac, now } from "@/docker/data"
import { live, setDocker, showDemo, useDocker } from "@/docker/store"
import { formatUptime } from "@/lib/format"

type Ask = "restart" | "stop" | "resize"

export function ColimaPage() {
  const s = useDocker()
  const [ask, setAsk] = React.useState<Ask>()
  const off = s.demo === "stopped"
  const state = off ? <State tone="idle">Off</State> : s.demo === "fault" ? <State tone="bad">Docker inside does not answer</State> : s.demo === "unreachable" ? <State tone="bad">Running, can't be reached</State> : <State tone="ok">Running</State>
  return (
    <DockerPage
      what="Colima"
      header={
        <PageHeader
          title="Colima"
          badges={s.demo !== "loading" && state}
          summary="The small virtual machine Docker runs in on this Mac"
          actions={
            s.demo === "loading" ? undefined : off ? (
              <Button onClick={() => showDemo("calm")}><PlayIcon data-icon="inline-start" />Turn on</Button>
            ) : (
              <>
                <Button variant="outline" onClick={() => setAsk("resize")}>Resize</Button>
                <DropdownMenu>
                  <DropdownMenuTrigger asChild><Button variant="outline" size="icon" aria-label="More"><EllipsisIcon /></Button></DropdownMenuTrigger>
                  <DropdownMenuContent align="end" className="w-auto">
                    <DropdownMenuItem onSelect={() => setAsk("restart")}>Restart</DropdownMenuItem>
                    <DropdownMenuItem onSelect={() => setDocker({ repairOpen: true })}><WrenchIcon />Repair the connection</DropdownMenuItem>
                    <DropdownMenuItem variant="destructive" onSelect={() => setAsk("stop")}>Turn off</DropdownMenuItem>
                  </DropdownMenuContent>
                </DropdownMenu>
              </>
            )
          }
        />
      }
    >
      <Facts
        items={[
          ["Processor", `${s.vm.cpus} of this Mac's ${mac.cpus} cores`],
          ["Memory", `${size(s.vm.memory)} of ${size(mac.memory)}`],
          ["Disk", `Up to ${size(s.vm.disk)}, ${size(s.vm.diskUsed)} used`],
          ...(off ? [] : ([["Running for", formatUptime(Math.max(0, now - s.vm.since) / 1000)]] as [string, string][])),
          ["Docker", s.vm.docker],
        ]}
      />
      <Projects />
      <Section title="When this Mac starts" plain>
        <p className="border-t pt-3">Colima starts by itself when you log in, through macOS. It keeps running when you quit ferrybox or any other app.</p>
      </Section>
      <AskDialog ask={ask} onClose={() => setAsk(undefined)} />
    </DockerPage>
  )
}

const after = { always: "Start it", last: "As it was before", off: "Leave it off" } as const
function Projects() {
  const s = useDocker()
  const names = [...new Set(s.containers.map((c) => c.project).filter((p) => p !== undefined))]
  const [picked, setPicked] = React.useState<Record<string, keyof typeof after>>({ shop: "always" })
  if (names.length === 0) return null
  return (
    <Section title="When Docker starts" plain>
      <Table aria-label="When Docker starts">
        <TableHeader>
          <TableRow><TableHead>Project</TableHead><TableHead className="hidden sm:table-cell">Containers</TableHead><TableHead className="w-48 pl-3">What to do</TableHead></TableRow>
        </TableHeader>
        <TableBody>
          {names.map((n) => (
            <TableRow key={n}>
              <TableCell className="font-medium">{n}</TableCell>
              <TableCell className="hidden text-muted-foreground sm:table-cell">{s.containers.filter((c) => c.project === n).length}</TableCell>
              <TableCell>
                <Select value={picked[n] ?? "last"} onValueChange={(v) => { setPicked({ ...picked, [n]: v as keyof typeof after }); toast.success(`${n}: ${after[v as keyof typeof after].toLowerCase()}`) }}>
                  <SelectTrigger size="sm" aria-label={`${n} when Docker starts`} className="w-44"><SelectValue /></SelectTrigger>
                  <SelectContent>{Object.entries(after).map(([id, name]) => <SelectItem key={id} value={id}>{name}</SelectItem>)}</SelectContent>
                </Select>
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
    </Section>
  )
}

function AskDialog({ ask, onClose }: { ask?: Ask; onClose: () => void }) {
  return (
    <Dialog open={!!ask} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-lg">{ask && <AskBody ask={ask} onClose={onClose} />}</DialogContent>
    </Dialog>
  )
}

function AskBody({ ask, onClose }: { ask: Ask; onClose: () => void }) {
  const s = useDocker()
  const [cpus, setCpus] = React.useState(String(s.vm.cpus))
  const [memory, setMemory] = React.useState(String(Math.round(s.vm.memory / GB)))
  const [disk, setDisk] = React.useState(String(Math.round(s.vm.disk / GB)))
  const [again, setAgain] = React.useState(true)
  const [busy, setBusy] = React.useState(false)
  const running = s.containers.filter((c) => c.state !== "stopped").length
  const resize = ask === "resize"
  const smaller = Number(disk) < s.vm.disk / GB
  const tooMuch = Number(memory) > (mac.memory / GB) * 0.75
  const same = resize && Number(cpus) === s.vm.cpus && Number(memory) === s.vm.memory / GB && Number(disk) === s.vm.disk / GB
  const fits = (v: string, least: number, most: number) => /^\d+$/.test(v) && Number(v) >= least && Number(v) <= most
  const wrong = resize && (!fits(cpus, 1, mac.cpus) || !fits(memory, 2, mac.memory / GB) || !fits(disk, 1, (s.vm.disk + mac.diskFree) / GB) || smaller)
  const go = () => {
    setBusy(true)
    window.setTimeout(() => {
      onClose()
      if (ask === "stop") return showDemo("stopped")
      if (resize) setDocker({ vm: { ...s.vm, cpus: Number(cpus), memory: Number(memory) * GB, disk: Number(disk) * GB, since: Date.now() } })
      else setDocker({ vm: { ...s.vm, since: Date.now() } })
      toast.success(resize ? "Colima has its new size" : "Colima restarted", { description: again && running > 0 ? `All ${running} containers are back.` : undefined })
    }, 1800)
  }
  return (
    <>
      <DialogHeader>
        <DialogTitle>{resize ? "Resize Colima" : ask === "stop" ? "Turn Docker off?" : "Restart Colima?"}</DialogTitle>
        <DialogDescription>
          {ask === "stop" ? `${running} running containers stop, and stay off until you turn Docker on.` : `This restarts Docker: ${running} running containers stop for about 40 seconds.`}
        </DialogDescription>
      </DialogHeader>
      {resize && (
        <FieldGroup>
          <div className="grid grid-cols-2 gap-4">
            <Field>
              <FieldLabel htmlFor="cpus">Processor cores</FieldLabel>
              <Input id="cpus" inputMode="numeric" value={cpus} onChange={(e) => setCpus(e.target.value)} />
              <FieldDescription>This Mac has {mac.cpus}</FieldDescription>
            </Field>
            <Field>
              <FieldLabel htmlFor="memory">Memory, GB</FieldLabel>
              <Input id="memory" inputMode="numeric" value={memory} onChange={(e) => setMemory(e.target.value)} aria-describedby="memory-note" />
              <FieldDescription id="memory-note" className={tooMuch ? "text-warn-text" : undefined}>{tooMuch ? "That leaves little for macOS and your apps" : `This Mac has ${mac.memory / GB}`}</FieldDescription>
            </Field>
          </div>
          <Field>
            <FieldLabel htmlFor="disk">Disk, GB</FieldLabel>
            <Input id="disk" inputMode="numeric" value={disk} onChange={(e) => setDisk(e.target.value)} aria-invalid={smaller} aria-describedby="disk-note" />
            <FieldDescription id="disk-note" className={smaller ? "text-bad-text" : undefined}>{smaller ? "The disk can only grow. Making it smaller would lose what is on it." : "It can grow, never shrink. It takes space on this Mac only as it fills."}</FieldDescription>
          </Field>
          {live(s) && s.demo === "normal" && <p className="text-muted-foreground">Short of memory? One container without a limit uses 5.6 GB. A limit for it helps more than a bigger machine.</p>}
        </FieldGroup>
      )}
      {ask !== "stop" && (
        <Label className="flex items-center gap-2.5 font-normal"><Checkbox checked={again} onCheckedChange={(v) => setAgain(v === true)} />Start the running containers again</Label>
      )}
      <DialogFooter>
        <Button variant="outline" onClick={onClose} disabled={busy}>Cancel</Button>
        <Button variant={ask === "stop" ? "destructive" : "default"} onClick={go} disabled={busy || wrong || same}>
          {busy && <Spinner data-icon="inline-start" />}
          {resize ? "Resize and restart" : ask === "stop" ? "Turn off" : "Restart"}
        </Button>
      </DialogFooter>
    </>
  )
}
