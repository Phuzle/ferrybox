import * as React from "react"
import { PlusIcon } from "lucide-react"

import { Button } from "@/components/ui/button"
import { plural, timeAgo } from "@/lib/format"
import { keyOf } from "@/lib/keys"
import { forwardHref } from "@/lib/links"

import { CheckButton, CopyButton, TunnelSwitch } from "../actions"
import { Failed } from "../bits"
import { LineChart, toneLine } from "../charts"
import { useOpen } from "../dialogs"
import { answerText, DAY, hostFigures, pct, timesOf } from "../metrics"
import { Go, to } from "../route"
import { activity, inTime, serverView, stateWord } from "../views"
import { anyLoading, byTone, firstError, hostTone, jobID, lastSpan, ms, reason, servers, span, tunnelTarget, tunnelTone, tunnelWords, useWorld, type World } from "../world"
import { longs, type Long } from "./home"
import { act, Cell, Facts, Line, List, more, Nothing, Quiet, Reading, RowLink, Section, Segments, toneInk, wide, Word } from "./parts"
import { Page } from "./shell"

export function ServersScreen() {
  const w = useWorld()
  const open = useOpen()
  const list = servers(w).map((h) => ({ h, tone: hostTone(h) })).sort(byTone)
  const error = firstError(w.hosts)
  return (
    <Page title="Hosts" actions={<Button className={act} onClick={() => open({ kind: "server" })}><PlusIcon data-icon="inline-start" />Add host</Button>}>
      {error ? <Failed what="hosts" error={error} /> : anyLoading(w.hosts) ? <Reading what="hosts" /> : list.length === 0 ? <Nothing>No hosts yet</Nothing> : (
        <List label="Hosts" head={[{ name: "State" }, { name: "Name" }, { name: "Address", className: "max-md:hidden" }, { name: "Answer", className: "text-right" }, { name: "Carries", className: "max-lg:hidden" }, { name: "Checked", className: "text-right max-sm:hidden" }]}>
          {list.map(({ h, tone }) => {
            const { tunnels, backups } = serverView(w, h.name)
            const checked = ms(h.health.checked_at)
            return (
              <Line key={h.name}>
                <Cell><Word tone={tone}>{stateWord[h.health.state]}</Word></Cell>
                <Cell><RowLink to={to.server(h.name)}>{h.name}</RowLink></Cell>
                <Cell className={wide.md}>{h.hostname}</Cell>
                <Cell className="text-right">{tone !== "bad" && h.health.latency_ms !== undefined && answerText(h.health.latency_ms)}</Cell>
                <Cell className={wide.lg}>{[tunnels.length && plural(tunnels.length, "tunnel"), backups.length && plural(backups.length, "backup")].filter(Boolean).join(", ")}</Cell>
                <Cell className={`text-right ${wide.sm}`}>{checked && timeAgo(new Date(checked).toISOString(), w.now)}</Cell>
              </Line>
            )
          })}
        </List>
      )}
    </Page>
  )
}

export function ServerScreen({ name }: { name: string }) {
  const w = useWorld()
  const open = useOpen()
  const { host: h, tunnels, backups } = serverView(w, name)
  const error = firstError(w.hosts)
  if (!h || w.history.loading)
    return <Page title={name}>{error ? <Failed what="this host" error={error} /> : h || w.hosts.loading ? <Reading what={name} /> : <Quiet>No host {name}</Quiet>}</Page>
  const tone = hostTone(h)
  const last = lastSpan(w.history.data?.hosts[name]?.spans)
  const why = tone === "bad" ? reason(h.health.error)?.replace(/\.$/, "") : undefined
  const key = keyOf(h, w.keys.data?.keys ?? [])
  const changes = activity(w, 7 * 24, 200).filter((m) => m.kind === "server" && m.to === to.server(name)).slice(0, 5)
  const facts: [string, React.ReactNode][] = [["Address", `${h.user}@${h.hostname}`]]
  if (h.proxy_jump) facts.push(["Through", <Go key="t" to={to.server(h.proxy_jump)} className="outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring">{h.proxy_jump}</Go>])
  if (key) facts.push(["Key", <Go key="k" to={to.key(key.id)} className="outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring">{key.name}</Go>])
  facts.push(["Up, 7 days", pct(hostFigures(w, name).uptime)])
  return (
    <Page
      title={name}
      lead={<Word tone={tone}><span className={toneInk[tone]}>{stateWord[h.health.state]}{last && (tone === "bad" || tone === "warn") && ` for ${span(w.now - Date.parse(last.from))}`}</span>{why && <span className="text-muted-foreground">{why}</span>}</Word>}
      actions={
        <>
          <CopyButton text={`ssh ${name}`} label="the command" size="default" variant="outline" className={more}>Copy ssh</CopyButton>
          <CheckButton host={name} className={act} />
        </>
      }
    >
      <Facts items={facts} />
      <Answers w={w} name={name} />
      <Section title="Tunnels" action={<Button variant="ghost" size="sm" className="-mr-2 text-[12.5px] text-muted-foreground" onClick={() => open({ kind: "tunnel", server: name })}><PlusIcon data-icon="inline-start" />New</Button>}>
        {tunnels.length === 0 ? <Nothing>None</Nothing> : (
          <List label="Tunnels">
            {tunnels.map((t) => (
              <Line key={t.id}>
                <Cell><RowLink to={forwardHref(t)}>localhost:{t.bindPort}</RowLink></Cell>
                <Cell className={wide.sm}>{tunnelTarget(t).name}:{t.targetPort}</Cell>
                <Cell><Word tone={tunnelTone(t)}>{tunnelWords(t, w.now)}</Word></Cell>
                <Cell className="w-12 text-right"><span className="relative z-[1] inline-flex align-middle"><TunnelSwitch f={t} /></span></Cell>
              </Line>
            ))}
          </List>
        )}
      </Section>
      {backups.length > 0 && (
        <Section title="Backups">
          <List label="Backups">
            {backups.map((j) => (
              <Line key={jobID(j)}>
                <Cell><RowLink to={to.backup(j.app)}>{jobID(j)}</RowLink></Cell>
                <Cell><Word tone={j.tone}>{j.words}</Word></Cell>
                <Cell className={`text-right ${wide.sm}`}>{j.next ? `Next ${inTime(j.next, w.now)}` : ""}</Cell>
              </Line>
            ))}
          </List>
        </Section>
      )}
      {changes.length > 0 && (
        <Section title="Changes">
          <List label="Changes">
            {changes.map((m) => (
              <Line key={m.id}>
                <Cell><Word tone={m.tone}>{m.what.replace(`${name} `, "").replace(/^./, (c) => c.toUpperCase())}{m.detail && ` ${m.detail}`}{m.times > 1 && `, ${m.times} times`}</Word></Cell>
                <Cell className="text-right text-muted-foreground">{timeAgo(new Date(m.at).toISOString(), w.now)}</Cell>
              </Line>
            ))}
          </List>
        </Section>
      )}
    </Page>
  )
}

/** Answers is the one graph outside the overview: when it got slow, or stopped. */
function Answers({ w, name }: { w: World; name: string }) {
  const [long, setLong] = React.useState<Long>("day")
  const values = timesOf(w, long, name)
  const tone = hostTone(servers(w).find((h) => h.name === name)!)
  const { usual } = hostFigures(w, name)
  if (usual === undefined) return null
  const tint = tone === "warn" ? ({ "--chart-line": toneLine.warn, "--chart-fill": toneLine.warn } as React.CSSProperties) : undefined
  return (
    <section>
      <div className="mb-3 flex items-center gap-2.5">
        <h2 className="text-[13.5px] font-medium">Answer time</h2>
        <span className="text-[13px] text-muted-foreground tabular-nums">usually {answerText(usual)}</span>
        <div className="ml-auto"><Segments label="Time" value={long} options={longs} onPick={setLong} /></div>
      </div>
      <div style={tint}>
        <LineChart grid="rows" height={200} points={long === "day" ? 144 : 168} values={values} from={w.now - (long === "day" ? 1 : 7) * DAY} to={w.now} format={answerText} label={`Answer time of ${name}`} />
      </div>
    </section>
  )
}
