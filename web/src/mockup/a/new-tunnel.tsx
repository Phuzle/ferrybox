import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Spinner } from "@/components/ui/spinner"

import type { NewTunnelProps } from "../dialogs"
import { useTunnelDraft } from "../tunnel-draft"
import { Machine, PortHere, PortThere, ServerField, ServicePicks } from "../tunnel-fields"

export function NewTunnel({ server, onClose }: NewTunnelProps) {
  const t = useTunnelDraft(server, onClose)
  const { d } = t
  return (
    <Dialog open onOpenChange={(o) => !o && !t.busy && onClose()}>
      <DialogContent className="max-h-[calc(100svh-2rem)] overflow-y-auto sm:max-w-lg">
        <form onSubmit={(e) => void t.submit(e)} className="flex flex-col gap-5">
          <DialogHeader>
            <DialogTitle>New tunnel</DialogTitle>
            <DialogDescription>ferrybox opens it now and again whenever it drops.</DialogDescription>
          </DialogHeader>
          <ServerField t={t} label="Through" />
          <ServicePicks t={t} />
          <div className="grid items-start gap-4 sm:grid-cols-[minmax(0,1fr)_8rem]">
            <Machine t={t} />
            <PortThere t={t} />
          </div>
          <PortHere t={t} />
          {t.error && <p role="alert" className="border-l-4 border-bad pl-3 text-sm">{t.error}</p>}
          <DialogFooter className="items-center">
            {t.ready && <p className="mr-auto min-w-0 text-sm text-muted-foreground" aria-live="polite">localhost:{d.bindPort} will be {d.targetHost === "localhost" ? d.host : d.targetHost}:{d.targetPort}</p>}
            <Button type="button" variant="outline" disabled={t.busy} onClick={onClose}>
              Cancel
            </Button>
            <Button type="submit" disabled={!t.ready || t.busy}>
              {t.busy && <Spinner data-icon="inline-start" />}
              Open tunnel
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
