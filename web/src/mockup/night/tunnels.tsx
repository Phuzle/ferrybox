import { cn } from "cn"
import { ArrowRightIcon, PlusIcon } from "lucide-react"

import { Button } from "@/components/ui/button"

import { CopyButton, SignInButton, TunnelSwitch } from "../actions"
import { Failed } from "../bits"
import { LineChart, Spark, Strip } from "../charts"
import { useOpen } from "../dialogs"
import { cells, DAY, openTunnels, pct, tunnelStats } from "../metrics"
import { anyLoading, byTone, firstError, signInOf, span, tunnelList, tunnelTarget, tunnelTone, tunnelWords, uptime, useWorld } from "../world"
import { Feed, Start } from "./home"
import { btn, Loading, Panel, Pill, Stat } from "./parts"
import { Frame } from "./shell"

export function TunnelsScreen() {
  const w = useWorld()
  const open = useOpen()
  const error = firstError(w.tunnels)
  const waiting = anyLoading(w.tunnels, w.history)
  const list = tunnelList(w).map((f) => ({ f, tone: tunnelTone(f), target: tunnelTarget(f) })).sort(byTone)
  const t = tunnelStats(w)
  const spansOf = (id: number) => w.history.data?.tunnels[id]
  const ups = list.filter((x) => x.f.enabled).map((x) => uptime(spansOf(x.f.id), w.now - DAY, w.now)).filter((x): x is number => x !== undefined)
  const perTunnel = list.filter((x) => x.f.enabled).map((x) => cells(spansOf(x.f.id), w.now - DAY, w.now, 24))
  const dropCells = (perTunnel[0] ?? []).map((c, i) => ({ ...c, tone: perTunnel.some((p) => p[i].tone === "bad") ? ("bad" as const) : ("ok" as const) }))
  const longest = list.filter((x) => x.tone === "ok" && x.f.since).sort((a, b) => Date.parse(a.f.since!) - Date.parse(b.f.since!))[0]
  const since = longest ? span(w.now - Date.parse(longest.f.since!)).split(" ") : undefined
  return (
    <Frame title="Tunnels" line={!error && !waiting && list.length > 0 && <><span className="text-ok-text">{t.open} open</span>{t.stuck > 0 && <> · <span className="text-warn-text">{t.stuck} stuck</span></>}{t.off > 0 && <> · {t.off} off</>}</>} actions={<Button className="h-9 rounded-[10px] px-3 text-[13px]" onClick={() => open({ kind: "tunnel" })}><PlusIcon data-icon="inline-start" /><span>New<span className="max-sm:hidden"> tunnel</span></span></Button>}>
      {error ? <Failed what="tunnels" error={error} /> : waiting ? <Loading what="tunnels" /> : list.length === 0 ? <Start /> : (
        <>
          <div className="grid grid-cols-2 gap-4 xl:grid-cols-4">
            <Stat label="Open" value={<>{t.open}<span className="text-muted-foreground">/{t.on}</span></>} foot={t.stuck ? <span className="text-warn-text">{t.stuck} stuck</span> : "All open"} chart={<Spark values={openTunnels(w)} width={104} height={40} points={97} label="Tunnels open, 24 hours" />} />
            <Stat label="Uptime" value={pct(ups.length ? ups.reduce((a, b) => a + b, 0) / ups.length : undefined)} foot="24 hours" />
            <Stat label="Drops" value={t.drops} foot="24 hours" chart={<Strip className="h-9 w-24" gap={2} radius={9} now={w.now} words={{ ok: "all open", warn: "slow", bad: "one dropped", idle: "off" }} label="Drops, 24 hours" cells={dropCells} />} />
            <Stat label="Longest open" value={since?.[0] ?? "-"} unit={since?.slice(1).join(" ")} foot={longest?.target.name ?? "None open"} />
          </div>
          <Panel title="All tunnels" className="pb-2">
            <ul className="flex flex-col">
              {list.map(({ f, tone, target }) => {
                const signIn = f.state === "needs-aws-sign-in" ? signInOf(w, f.awsProfile ?? f.host) : undefined
                return (
                  <li key={f.id} className={cn("grid grid-cols-[auto_minmax(0,1fr)_auto] items-center gap-x-4 gap-y-1 border-b border-dashed border-border py-2.5 text-[13px] last:border-0 lg:grid-cols-[auto_minmax(0,1.3fr)_minmax(0,1.5fr)_8.5rem_6rem]")}>
                    <TunnelSwitch f={f} />
                    <div className="min-w-0">
                      <div className="flex items-center gap-2 font-medium"><span className="tabular-nums">:{f.bindPort}</span><ArrowRightIcon className="size-3.5 shrink-0 text-muted-foreground" aria-label="to" /><span className="truncate">{target.name}<span className="text-muted-foreground tabular-nums">:{target.port}</span></span></div>
                      <div className="truncate text-[12px] text-muted-foreground">through {target.via}</div>
                    </div>
                    <Strip className="h-6 max-lg:hidden" gap={3} radius={9} now={w.now} words={{ ok: "open", warn: "slow", bad: "dropped", idle: "off" }} label={`${target.name}, 24 hours`} cells={cells(spansOf(f.id), w.now - DAY, w.now, 40)} />
                    <div className="lg:text-right"><Pill tone={tone}><span className="sm:hidden">{tunnelWords(f, w.now).replace(/ for .*/, "")}</span><span className="max-sm:hidden">{tunnelWords(f, w.now)}</span></Pill></div>
                    <div className="text-right max-lg:hidden">{signIn ? <SignInButton session={signIn.session.name} variant="outline" size="sm" className={btn} /> : f.enabled && <CopyButton variant="outline" size="sm" className={btn} text={`localhost:${f.bindPort}`} label={`localhost:${f.bindPort}`}>Copy</CopyButton>}</div>
                  </li>
                )
              })}
            </ul>
          </Panel>
          <div className="grid gap-4 xl:grid-cols-[minmax(0,1.9fr)_minmax(0,1fr)]">
            <Panel title="Open at once" note={<span className="text-[12px] text-muted-foreground">24 hours</span>}><LineChart stepped grid="rows" bottom={0} height={200} points={97} values={openTunnels(w)} from={w.now - DAY} to={w.now} format={(v) => String(Math.round(v))} label="Tunnels open at once, 24 hours" className="-ml-2 w-[calc(100%+0.5rem)]" /></Panel>
            <Feed w={w} most={4} only={(m) => m.kind === "tunnel"} />
          </div>
        </>
      )}
    </Frame>
  )
}
