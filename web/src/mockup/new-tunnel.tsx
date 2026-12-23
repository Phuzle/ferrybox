import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Spinner } from "@/components/ui/spinner"

import { useTunnelDraft } from "./tunnel-draft"
import { Machine, PortHere, PortThere, ServerField, ServicePicks } from "./tunnel-fields"

export function NewTunnel({ server, onClose }: { server?: string; onClose: () => void }) {
  const t = useTunnelDraft(server, onClose)
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-md">
        <form onSubmit={(e) => void t.submit(e)} className="contents">
          <DialogHeader>
            <DialogTitle>New tunnel</DialogTitle>
            <DialogDescription>It opens again whenever it drops.</DialogDescription>
          </DialogHeader>
          <div className="flex flex-col gap-4">
            <ServerField t={t} label="Through" />
            <ServicePicks t={t} />
            <div className="grid grid-cols-[1fr_7rem] gap-3">
              <Machine t={t} />
              <PortThere t={t} />
            </div>
            <PortHere t={t} />
            {t.error && <p role="alert" className="text-sm text-bad-text">{t.error}.</p>}
          </div>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={onClose}>Cancel</Button>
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
