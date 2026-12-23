import { ActivityIcon, CableIcon, PlusIcon, TimerIcon, ZapIcon } from "lucide-react"
import { cn } from "cn"

import { Button } from "@/components/ui/button"

import { CopyButton, SignInButton, TunnelSwitch } from "../actions"
import { Failed } from "../bits"
import { LineChart, Strip, Ticks } from "../charts"
import { useOpen } from "../dialogs"
import { cells, DAY, openTunnels, pct, tunnelStats } from "../metrics"
import { anyLoading, byTone, firstError, servers, signInOf, span, tunnelList, tunnelTarget, tunnelTone, tunnelWords, uptime, useWorld } from "../world"
import { Activity } from "./home"
import { btn, Chip, Figure, Grid, Loading, mono, Panel, Status, Table, Td, Tr } from "./parts"
import { Blank } from "./servers"
import { Frame } from "./shell"

export function TunnelsScreen() {
  const w = useWorld()
  const open = useOpen()
  const error = firstError(w.tunnels)
  const list = tunnelList(w).map((f) => ({ f, tone: tunnelTone(f), target: tunnelTarget(f) })).sort(byTone)
  const t = tunnelStats(w)
  const spansOf = (id: number) => w.history.data?.tunnels[id]
  const ups = list.filter((x) => x.f.enabled).map((x) => uptime(spansOf(x.f.id), w.now - DAY, w.now)).filter((x): x is number => x !== undefined)
  const longest = list.filter((x) => x.tone === "ok" && x.f.since).sort((a, b) => Date.parse(a.f.since!) - Date.parse(b.f.since!))[0]
  const since = longest ? span(w.now - Date.parse(longest.f.since!)).split(" ") : undefined
  const add = <Button className="h-8 rounded-[6px] px-3 text-[12.5px]" onClick={() => open({ kind: "tunnel" })}><PlusIcon data-icon="inline-start" />New tunnel</Button>
  return (
    <Frame title="Tunnels" icon={CableIcon} actions={add}>
      {error ? (
        <div className="p-5"><Failed what="tunnels" error={error} /></div>
      ) : anyLoading(w.tunnels, w.history) ? (
        <Loading what="tunnels" />
      ) : list.length === 0 ? (
        <Blank text="No tunnels yet" label="New tunnel" run={() => open({ kind: "tunnel" })} />
      ) : (
        <Grid rows={3}>
          <Panel className="lg:col-span-12">
            <div className="grid grid-cols-2 gap-x-4 gap-y-5 md:grid-cols-4">
              <Figure label="Open" value={`${t.open}/${t.on}`} sub={t.stuck ? `${t.stuck} stuck, ${t.off} off` : `${t.off} off`} subTone={t.stuck ? "warn" : undefined} />
              <Figure label="Uptime" value={pct(ups.length ? ups.reduce((a, b) => a + b, 0) / ups.length : undefined)} sub="24 hours" />
              <Figure label="Drops" value={t.drops} sub="24 hours" />
              <Figure label="Longest open" value={since?.[0] ?? "-"} unit={since?.slice(1).join(" ")} sub={longest?.target.name ?? "None open"} />
            </div>
          </Panel>
          <Panel title="All tunnels" icon={CableIcon} className="pb-0 lg:col-span-12 xl:col-span-9">
            <Table head={[{ name: "This Mac" }, { name: "Reaches" }, { name: "Through", className: "hidden md:table-cell" }, { name: "24 hours", className: "hidden lg:table-cell" }, { name: "State" }, { name: "", className: "hidden sm:table-cell" }]}>
              {list.map(({ f, tone, target }) => {
                const signIn = f.state === "needs-aws-sign-in" ? signInOf(w, f.awsProfile ?? f.host) : undefined
                return (
                  <Tr key={f.id}>
                    <Td><span className="flex items-center gap-3"><TunnelSwitch f={f} /><span className={cn(mono, "font-medium")}>:{f.bindPort}</span></span></Td>
                    <Td className={mono}>{target.name}<span className="text-muted-foreground">:{target.port}</span></Td>
                    <Td className="hidden md:table-cell"><Chip>{target.via}</Chip></Td>
                    <Td className="hidden lg:table-cell"><Strip className="h-4 w-44" gap={1.5} radius={1} now={w.now} ok="bg-[var(--chart-line)]" words={{ ok: "open", warn: "slow", bad: "dropped", idle: "off" }} label={`${target.name}, 24 hours`} cells={cells(spansOf(f.id), w.now - DAY, w.now, 48)} /></Td>
                    <Td><Status tone={tone}>{tunnelWords(f, w.now)}</Status></Td>
                    <Td className="hidden text-right sm:table-cell">
                      {signIn ? <SignInButton session={signIn.session.name} variant="outline" size="xs" className={btn} /> : f.enabled && <CopyButton variant="outline" size="xs" className={btn} text={`localhost:${f.bindPort}`} label={`localhost:${f.bindPort}`}>Copy</CopyButton>}
                    </Td>
                  </Tr>
                )
              })}
            </Table>
          </Panel>
          <Activity w={w} hours={24} only={(m) => m.kind === "tunnel"} className="lg:col-span-12 xl:col-span-3" />
          <Panel title="Open at once" icon={ActivityIcon} className="lg:col-span-12 xl:col-span-6" tools={<span className={cn(mono, "text-muted-foreground")}>24h</span>}>
            <LineChart stepped bottom={0} height={180} points={97} values={openTunnels(w)} from={w.now - DAY} to={w.now} format={(v) => String(Math.round(v))} label="Tunnels open at once, 24 hours" className="mt-auto -ml-2 w-[calc(100%+0.5rem)]" />
          </Panel>
          <Panel title="Time open" icon={TimerIcon} className="lg:col-span-6 xl:col-span-3">
            <ul className="flex flex-col gap-3">
              {list.filter((x) => x.f.enabled).slice(0, 5).map(({ f, target }) => {
                const up = uptime(spansOf(f.id), w.now - DAY, w.now)
                return (
                  <li key={f.id}>
                    <div className="mb-1.5 flex justify-between text-[12.5px]"><span className="font-medium">{target.name}</span><span className={mono}>{pct(up)}</span></div>
                    <Ticks part={(up ?? 0) / 100} />
                  </li>
                )
              })}
            </ul>
          </Panel>
          <Panel title="Open one" icon={ZapIcon} className="lg:col-span-6 xl:col-span-3">
            <div className="flex flex-wrap gap-2">
              {servers(w).filter((h) => h.health.state !== "down").slice(0, 6).map((h) => (
                <Button key={h.name} variant="outline" size="xs" className={btn} onClick={() => open({ kind: "tunnel", server: h.name })}><PlusIcon data-icon="inline-start" />{h.name}</Button>
              ))}
            </div>
            <p className="mt-3 text-[12px] text-muted-foreground">Pick what to go through.</p>
          </Panel>
        </Grid>
      )}
    </Frame>
  )
}
