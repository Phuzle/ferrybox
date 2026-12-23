// The dialogs any screen may open: one place, so that a screen says
// open.signIn("work") and does not carry the dialog around. The sign-in,
// restore, schedule and server dialogs are today's; the new tunnel's is the
// direction's own (the form each direction shows).

import * as React from "react"

import { AWSSignInDialog } from "@/components/aws-sign-in"
import { ScheduleDialog } from "@/components/pull-dialogs"
import { RestoreDialog } from "@/components/sync-dialogs"
import type { HostStatus } from "@/lib/api"
import type { Schedule } from "@/lib/pulls"
import { queryCache } from "@/lib/query"
import type { SnapshotRef } from "@/lib/sync"
import { HostDialog } from "@/pages/hosts"

type Open =
  | { kind: "sign-in"; session: string }
  | { kind: "tunnel"; server?: string }
  | { kind: "server"; editing?: HostStatus }
  | { kind: "schedule"; app: string; job: string; schedule?: Schedule; pushed?: boolean }
  | { kind: "restore"; snapshot: SnapshotRef; committed?: string; path?: string }
  | { kind: "find" }

const Ctx = React.createContext<(o: Open) => void>(() => {})
export const useOpen = () => React.useContext(Ctx)

export type NewTunnelProps = { server?: string; onClose: () => void }

export function Dialogs({ newTunnel: NewTunnel, find, children }: { newTunnel: React.ComponentType<NewTunnelProps>; find: (onClose: () => void, open: boolean) => React.ReactNode; children: React.ReactNode }) {
  const [open, setOpen] = React.useState<Open>()
  const close = React.useCallback(() => setOpen(undefined), [])
  return (
    <Ctx.Provider value={setOpen}>
      {children}
      {find(close, open?.kind === "find")}
      {open?.kind === "sign-in" && (
        <AWSSignInDialog
          session={open.session}
          onClose={close}
          onDone={() => {
            close()
            queryCache.invalidate(["/v1/aws", "/v1/forwards"])
          }}
        />
      )}
      {open?.kind === "tunnel" && <NewTunnel server={open.server} onClose={close} />}
      {open?.kind === "server" && <HostDialog open editing={open.editing} onOpenChange={(o) => !o && close()} />}
      {open?.kind === "schedule" && <ScheduleDialog app={open.app} job={open.job} schedule={open.schedule} pushed={open.pushed} onClose={close} />}
      {open?.kind === "restore" && <RestoreDialog snapshot={open.snapshot} committed={open.committed} path={open.path} onClose={close} />}
    </Ctx.Provider>
  )
}
