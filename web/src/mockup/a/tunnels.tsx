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
import { byTone, reason, signInOf, tunnelList, tunnelTarget, tunnelTone, tunnelWords, useWorld, type World } from "../world"
import { aParts } from "./parts"
import { Axis, RangePicker, TunnelLane, useRange, type Range } from "./timeline"

const { Page, Section, Row } = aParts

export function TunnelRow({ f, w, range }: { f: Forward; w: World; range: Range }) {
  const { busy, flip, name } = useFlip(f)
  const t = tunnelTarget(f)
  const signIn = f.state === "needs-aws-sign-in" ? signInOf(w, t.profile) : undefined
  return (
    <Row
      title={
        <span className="flex items-center gap-2.5">
          <Switch checked={f.enabled} disabled={busy || (!f.enabled && !!switchOnRefusal(f))} onCheckedChange={(on) => void flip(on)} aria-label={`Tunnel ${name}`} />
          <span className="tabular-nums">{f.bindPort}</span>
          <span className="truncate">{t.name}</span>
        </span>
      }
      detail={f.enabled && f.state === "retrying" ? `${reason(f.lastError)} Tried ${f.retries} times.` : `Port ${t.port}${t.via === t.name ? " there" : ` through ${t.via}`}`}
      middle={<TunnelLane f={f} w={w} range={range} />}
      state={<State tone={tunnelTone(f)}>{tunnelWords(f, w.now)}</State>}
      actions={
        signIn ? (
          <SignInButton session={signIn.session.name} variant="outline" />
        ) : !f.enabled ? undefined : (
          <Button variant="outline" onClick={() => void copyText(`localhost:${f.bindPort}`, "the address")} aria-label={`Copy localhost:${f.bindPort}`}>
            <CopyIcon data-icon="inline-start" />
            Copy
          </Button>
        )
      }
    />
  )
}

export function Tunnels() {
  const w = useWorld()
  const open = useOpen()
  const range = useRange(w.now)
  const all = tunnelList(w)
  const on = all.filter((f) => f.enabled).map((f) => ({ f, tone: tunnelTone(f) })).sort(byTone)
  const off = all.filter((f) => !f.enabled)
  const add = (
    <Button onClick={() => open({ kind: "tunnel" })}>
      <PlusIcon data-icon="inline-start" />
      New tunnel
    </Button>
  )
  return (
    <Page title="Tunnels" lead="Ports on this Mac that reach something far away. ferrybox opens them again when they drop." actions={<><RangePicker range={range} />{all.length > 0 && add}</>}>
      {w.tunnels.error && !w.tunnels.data ? (
        <Failed what="the tunnels" error={w.tunnels.error} />
      ) : w.tunnels.loading ? (
        <Waiting rows={6} what="tunnels" />
      ) : all.length === 0 ? (
        <Nothing title="No tunnels yet" action={add}>With one, localhost:5432 on this Mac can be the database on your server.</Nothing>
      ) : (
        <div className="flex flex-col gap-7">
          <div className="-mb-7">
            <Axis range={range} />
          </div>
          <Section title="On" note={`${on.filter((x) => x.tone === "ok").length} of ${on.length} open`}>
            {on.map(({ f }) => (
              <TunnelRow key={f.id} f={f} w={w} range={range} />
            ))}
          </Section>
          {off.length > 0 && (
            <Section title="Off">
              {off.map((f) => (
                <TunnelRow key={f.id} f={f} w={w} range={range} />
              ))}
            </Section>
          )}
        </div>
      )}
      <ProposedLinks area="tunnels" />
    </Page>
  )
}

