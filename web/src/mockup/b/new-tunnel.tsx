import { cn } from "cn"
import { DatabaseIcon, LaptopIcon, ServerIcon, type LucideIcon } from "lucide-react"

import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Spinner } from "@/components/ui/spinner"

import type { NewTunnelProps } from "../dialogs"
import { useTunnelDraft } from "../tunnel-draft"
import { Machine, PortHere, PortThere, ServerField, ServicePicks } from "../tunnel-fields"
import { Line } from "./route-line"

/** The form is the way itself: fill in its three stops. */
export function NewTunnel({ server, onClose }: NewTunnelProps) {
  const t = useTunnelDraft(server, onClose)
  const there = !!t.d.targetPort && !t.problems.targetPort && !t.problems.targetHost
  return (
    <Dialog open onOpenChange={(o) => !o && !t.busy && onClose()}>
      <DialogContent className="max-h-[calc(100svh-2rem)] overflow-y-auto sm:max-w-lg">
        <form onSubmit={(e) => void t.submit(e)} className="flex flex-col gap-5">
          <DialogHeader>
            <DialogTitle>New tunnel</DialogTitle>
            <DialogDescription>Say where it should lead. ferrybox keeps it open.</DialogDescription>
          </DialogHeader>
          <ol>
            <Stop icon={ServerIcon} title="Go through" done={!!t.d.host}>
              <ServerField t={t} label="Server" />
            </Stop>
            <Stop icon={DatabaseIcon} title="To reach" done={there && !!t.d.host}>
              <ServicePicks t={t} />
              <div className="grid items-start gap-3 sm:grid-cols-[minmax(0,1fr)_7rem]">
                <Machine t={t} />
                <PortThere t={t} />
              </div>
            </Stop>
            <Stop icon={LaptopIcon} title="And have it here" done={t.ready} last>
              <PortHere t={t} />
            </Stop>
          </ol>
          {t.error && <p role="alert" className="border-l-4 border-bad pl-3 text-sm">{t.error}</p>}
          <DialogFooter>
            <Button type="button" variant="outline" disabled={t.busy} onClick={onClose}>
              Cancel
            </Button>
            <Button type="submit" disabled={!t.ready || t.busy}>
              {t.busy && <Spinner data-icon="inline-start" />}
              {t.ready ? `Open localhost:${t.d.bindPort}` : "Open tunnel"}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

function Stop({ icon: Icon, title, done, last, children }: { icon: LucideIcon; title: string; done: boolean; last?: boolean; children: React.ReactNode }) {
  return (
    <li className="grid grid-cols-[2.25rem_minmax(0,1fr)] gap-x-4">
      <span className="flex flex-col items-center">
        <span className={cn("grid size-9 shrink-0 place-items-center rounded-full border-2 bg-popover", done ? "border-ok text-ok-text" : "border-input text-muted-foreground")}>
          <Icon className="size-4.5" aria-hidden />
        </span>
        {!last && <Line tone={done ? "ok" : "idle"} upright className="flex-1" />}
      </span>
      <fieldset className={cn("flex min-w-0 flex-col gap-3 pt-1", !last && "pb-6")}>
        <legend className="float-left w-full pt-1 font-semibold">{title}</legend>
        {children}
      </fieldset>
    </li>
  )
}
