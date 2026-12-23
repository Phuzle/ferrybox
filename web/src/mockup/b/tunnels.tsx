import { CopyIcon, PlusIcon } from "lucide-react"

import { Button } from "@/components/ui/button"
import { Switch } from "@/components/ui/switch"
import { copyText } from "@/lib/actions"
import type { Forward } from "@/lib/aws-databases"
import { switchOnRefusal } from "@/lib/forwards"

import { SignInButton, useFlip } from "../actions"
import { Failed, Nothing, State, Waiting } from "../bits"
import { useOpen } from "../dialogs"
import { ProposedLinks } from "../proposed/links"
import { reason, signInOf, tunnelList, tunnelTarget, tunnelTone, tunnelWords, useWorld, type World } from "../world"
import { bParts } from "./parts"
import { RouteLine } from "./route-line"
import { wayOfTunnel } from "./ways"

const { Page, Section } = bParts

/** TunnelWay is one open port drawn as the way it goes. */
export function TunnelWay({ f, w }: { f: Forward; w: World }) {
  const { busy, flip, name } = useFlip(f)
  const signIn = f.state === "needs-aws-sign-in" ? signInOf(w, tunnelTarget(f).profile) : undefined
  return (
    <div className="flex flex-col gap-3 border-b border-border px-4 py-4 last:border-b-0">
      <RouteLine small label={`Port ${name}`} stops={wayOfTunnel(f, w)} />
      <div className="flex min-h-9 flex-wrap items-center gap-x-3 gap-y-2">
        <Switch checked={f.enabled} disabled={busy || (!f.enabled && !!switchOnRefusal(f))} onCheckedChange={(on) => void flip(on)} aria-label={`Tunnel ${name}`} />
        <State tone={tunnelTone(f)}>{tunnelWords(f, w.now)}</State>
        {f.enabled && f.state === "retrying" && <span className="text-sm text-muted-foreground">{reason(f.lastError)} Tried {f.retries} times.</span>}
        <span className="flex-1" />
        {signIn && <SignInButton session={signIn.session.name} variant="outline" />}
        {f.enabled && !signIn && (
          <Button variant="outline" onClick={() => void copyText(`localhost:${f.bindPort}`, "the address")} aria-label={`Copy localhost:${f.bindPort}`}>
            <CopyIcon data-icon="inline-start" />
            Copy address
          </Button>
        )}
      </div>
    </div>
  )
}

export function Tunnels() {
  const w = useWorld()
  const open = useOpen()
  const all = [...tunnelList(w)].sort((a, b) => (a.bindPort ?? 0) - (b.bindPort ?? 0))
  const on = all.filter((f) => f.enabled)
  const off = all.filter((f) => !f.enabled)
  const add = (
    <Button onClick={() => open({ kind: "tunnel" })}>
      <PlusIcon data-icon="inline-start" />
      New tunnel
    </Button>
  )
  return (
    <Page title="Open ports" lead="Tunnels: ports on this Mac that lead somewhere else. In order of their number." actions={all.length > 0 && add}>
      {w.tunnels.error && !w.tunnels.data ? (
        <Failed what="the tunnels" error={w.tunnels.error} />
      ) : w.tunnels.loading ? (
        <Waiting rows={6} what="tunnels" />
      ) : all.length === 0 ? (
        <Nothing title="No port leads anywhere yet" action={add}>With a tunnel, localhost:5432 on this Mac can be the database on your server.</Nothing>
      ) : (
        <>
          <Section title="On" note={`${on.filter((f) => tunnelTone(f) === "ok").length} of ${on.length} open`}>
            {on.map((f) => (
              <TunnelWay key={f.id} f={f} w={w} />
            ))}
          </Section>
          {off.length > 0 && (
            <Section title="Off">
              {off.map((f) => (
                <TunnelWay key={f.id} f={f} w={w} />
              ))}
            </Section>
          )}
        </>
      )}
      <ProposedLinks area="tunnels" />
    </Page>
  )
}
