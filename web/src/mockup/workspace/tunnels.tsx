import { cn } from "cn"
import { ArrowRightIcon, PlusIcon } from "lucide-react"

import { Button } from "@/components/ui/button"

import { timeAgo } from "@/lib/format"

import { CopyButton, SignInButton, TunnelSwitch } from "../actions"
import { Failed } from "../bits"
import { LineChart, Strip } from "../charts"
import { useOpen } from "../dialogs"
import { cells, DAY, openTunnels, pct, tunnelStats } from "../metrics"
import { to, useRoute } from "../route"
import { activity } from "../views"
import { anyLoading, byTone, firstError, signInOf, span, tunnelList, tunnelTarget, tunnelTone, tunnelWords, uptime, useWorld, type World } from "../world"
import { Events, Start } from "./home"
import { Cell, Cells, Facts, Figure, Figures, first, ListLoading, Loading, second, Tag } from "./parts"
import { Group, Item, List, Open } from "./shell"

export function TunnelsScreen() {
  const w = useWorld()
  const open = useOpen()
  const { params } = useRoute()
  const error = firstError(w.tunnels)
  const waiting = anyLoading(w.tunnels, w.history)
  const list = tunnelList(w).map((f) => ({ f, tone: tunnelTone(f), target: tunnelTarget(f) })).sort(byTone)
  const asked = list.find((x) => String(x.f.id) === params.get("id"))
  const shown = asked ?? list[0]
  if (error) return <Open title="Tunnels"><div className="p-5"><Failed what="tunnels" error={error} /></div></Open>
  if (!waiting && list.length === 0) return <Open title="Tunnels"><Start /></Open>
  const groups = [
    { title: "Stuck", items: list.filter((x) => x.tone === "bad" || x.tone === "warn") },
    { title: "Open", items: list.filter((x) => x.tone === "ok") },
    { title: "Off", items: list.filter((x) => x.tone === "idle") },
  ].filter((g) => g.items.length)
  return (
    <>
      <List title="Tunnels" count={waiting ? undefined : list.length} away={!!asked} foot={<Button className={first} onClick={() => open({ kind: "tunnel" })}><PlusIcon data-icon="inline-start" />New tunnel</Button>}>
        {waiting ? <ListLoading /> : groups.map((g) => (
          <Group key={g.title} title={g.title} count={g.items.length}>
            {g.items.map((x) => <Item key={x.f.id} to={`${to.tunnels}?id=${x.f.id}`} on={x === shown} tone={x.tone} name={x.target.name} line={`through ${x.target.via}`} side={`:${x.f.bindPort}`} />)}
          </Group>
        ))}
      </List>
      {waiting ? <Open title="Tunnels" away><Loading what="tunnels" /></Open> : <Tunnel key={shown.f.id} w={w} x={shown} away={!asked} />}
    </>
  )
}

function Tunnel({ w, x: { f, tone, target }, away }: { w: World; x: { f: ReturnType<typeof tunnelList>[number]; tone: ReturnType<typeof tunnelTone>; target: ReturnType<typeof tunnelTarget> }; away: boolean }) {
  const spans = w.history.data?.tunnels[f.id]
  const drops = (spans ?? []).filter((s) => s.state === "down" && Date.parse(s.from) > w.now - DAY)
  const signIn = f.state === "needs-aws-sign-in" ? signInOf(w, f.awsProfile ?? f.host) : undefined
  const address = `localhost:${f.bindPort}`
  const all = tunnelStats(w)
  const since = tone === "ok" && f.since ? span(w.now - Date.parse(f.since)).split(" ") : undefined
  const events = activity(w, 24, 60).filter((m) => m.kind === "tunnel" && m.what.includes(` ${target.name} `))
  return (
    <Open
      title={target.name}
      state={<Tag tone={tone}>{tunnelWords(f, w.now).replace(/ for .*/, "")}</Tag>}
      line={`Through ${target.via}`}
      back={{ to: to.tunnels, label: "tunnels" }}
      away={away}
      actions={
        <>
          <label className="mr-1 flex items-center gap-2 text-[13px] text-muted-foreground"><TunnelSwitch f={f} />{f.enabled ? "On" : "Off"}</label>
          {signIn ? <SignInButton session={signIn.session.name} className={first} /> : <CopyButton text={address} label={address} size="default" variant="outline" className={cn(second, "max-sm:hidden")}>Copy address</CopyButton>}
        </>
      }
    >
      <Cells rows={5} className="border-t">
        <div className="col-span-full flex flex-wrap items-center gap-x-5 gap-y-2 p-5">
          <div><div className="text-[12.5px] text-muted-foreground">This Mac</div><div className="text-[22px] leading-8 font-medium tracking-[-0.025em] tabular-nums">{address}</div></div>
          <ArrowRightIcon className={cn("size-5", tone === "ok" ? "text-primary" : "text-muted-foreground")} aria-label="to" />
          <div className="min-w-0"><div className="text-[12.5px] text-muted-foreground">{target.via}</div><div className="truncate text-[22px] leading-8 font-medium tracking-[-0.025em] tabular-nums">{target.name}:{target.port}</div></div>
        </div>
        <Figures>
          <Figure label="Open for" value={since?.[0] ?? "-"} unit={since?.slice(1).join(" ")} foot={since ? "Without a drop" : f.enabled ? tunnelWords(f, w.now) : "Off"} tone={f.enabled ? tone : undefined} />
          <Figure label="Uptime, 24 hours" value={f.enabled ? pct(uptime(spans, w.now - DAY, w.now)) : "-"} foot="While it was on" />
          <Figure label="Drops, 24 hours" value={drops.length} foot={drops.length ? `Last ${timeAgo(drops.at(-1)!.from, w.now)}` : "None"} />
          <Figure label="All tunnels" value={<>{all.open}<span className="text-muted-foreground">/{all.on}</span></>} foot={all.stuck ? <span className="text-warn-text">{all.stuck} stuck</span> : "Open"} />
        </Figures>
        <Cell title="Last 24 hours" className="md:col-span-12">
          <Strip className="h-10" gap={3} radius={1} now={w.now} ok="bg-[var(--chart-line)]" words={{ ok: "open", warn: "slow", bad: "dropped", idle: "off" }} label={`${target.name}, 24 hours`} cells={cells(spans, w.now - DAY, w.now, 72)} />
          <div className="mt-2 flex justify-between text-[12px] text-muted-foreground"><span>24 h ago</span><span>now</span></div>
        </Cell>
        <Cell title="Info" className="md:col-span-5"><Facts items={[["Kind", target.profile ? (f.kubeCluster ? "Kubernetes" : "AWS") : "SSH"], ["Through", target.via], ["AWS profile", target.profile ?? "None"], ["Port here", f.bindPort], ["Port there", target.port ?? "-"]]} /></Cell>
        <Cell title="Changes" note="24 hours" className="md:col-span-7"><Events bare list={events} now={w.now} /></Cell>
        <Cell title="Open at once" note="all tunnels, 24 hours" className="md:col-span-12"><LineChart stepped grid="rows" bottom={0} height={150} points={97} values={openTunnels(w)} from={w.now - DAY} to={w.now} format={(v) => String(Math.round(v))} label="Tunnels open at once, 24 hours" className="-ml-2 w-[calc(100%+0.5rem)]" /></Cell>
      </Cells>
    </Open>
  )
}
