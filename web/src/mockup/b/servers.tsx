import { CopyIcon, PencilIcon, PlusIcon } from "lucide-react"

import { Button } from "@/components/ui/button"
import { copySSH, loginLabel } from "@/lib/hosts"
import { keyOf } from "@/lib/keys"
import { timingText } from "@/lib/pulls"

import { CheckButton, RunButton } from "../actions"
import { Ago, clock, dayName, Failed, Lane, laneSpans, Nothing, Spark, State, ticks, Waiting } from "../bits"
import { useOpen } from "../dialogs"
import { ProposedLinks } from "../proposed/links"
import { Go, to } from "../route"
import { backupJobs, hostTone, hostWords, percent, reason, recent, servers, tunnelList, uptime, useWorld, type World } from "../world"
import { DayRow, PlaceMap } from "./home"
import { bParts } from "./parts"
import { RouteLine } from "./route-line"
import { TunnelWay } from "./tunnels"
import { wayToServer } from "./ways"

const { Page, Section, Row, Facts } = bParts

export function Servers() {
  const w = useWorld()
  const open = useOpen()
  const add = (
    <Button onClick={() => open({ kind: "server" })}>
      <PlusIcon data-icon="inline-start" />
      Add a server
    </Button>
  )
  const none = servers(w).length === 0
  return (
    <Page title="Servers" lead="The machines this Mac logs in to, and the way to each." actions={!none && add}>
      {w.hosts.error && !w.hosts.data ? (
        <Failed what="your SSH config" error={w.hosts.error} />
      ) : w.hosts.loading ? (
        <Waiting rows={6} what="servers" />
      ) : none ? (
        <Nothing title="No servers yet" action={add}>ferrybox reads the ones in ~/.ssh/config, and keeps the ones you add in a file of its own.</Nothing>
      ) : (
        <PlaceMap w={w} only="servers" />
      )}
      <ProposedLinks area="servers" />
    </Page>
  )
}

export function Server({ name }: { name: string }) {
  const w = useWorld()
  const open = useOpen()
  const h = servers(w).find((x) => x.name === name)
  if (!h)
    return (
      <Page title={name}>
        {w.hosts.loading ? <Waiting what={name} /> : w.hosts.error ? <Failed what={name} error={w.hosts.error} /> : <Nothing title="ssh knows no such server">It may have been renamed or removed from ~/.ssh/config.</Nothing>}
      </Page>
    )
  const tunnels = tunnelList(w).filter((f) => !f.via && f.host === name)
  const jobs = backupJobs(w).filter((j) => j.host === name)
  const behind = servers(w).filter((x) => x.proxy_jump === name)
  const key = keyOf(h, w.keys.data?.keys ?? [])
  return (
    <Page
      title={name}
      lead={h.group && `In ${h.group}`}
      actions={
        <>
          <CheckButton host={name} variant="outline" />
          <Button onClick={() => void copySSH(name)}>
            <CopyIcon data-icon="inline-start" />
            Copy ssh {name}
          </Button>
        </>
      }
    >
      <section aria-label="The way there" className="flex flex-col gap-4 rounded-lg border border-border bg-card px-4 py-6 md:px-6">
        <RouteLine label={`From this Mac to ${name}`} stops={wayToServer(h, w)} />
        {h.health.state === "down" && <p className="border-l-4 border-bad pl-3 text-sm">{reason(h.health.error) ?? "It does not answer."} ferrybox keeps trying.</p>}
      </section>
      <Section
        title="Tunnels through it"
        action={
          <Button variant="outline" onClick={() => open({ kind: "tunnel", server: name })}>
            <PlusIcon data-icon="inline-start" />
            New tunnel
          </Button>
        }
      >
        {tunnels.length ? tunnels.map((f) => <TunnelWay key={f.id} f={f} w={w} />) : <Quiet>None. A tunnel makes a port on this Mac reach one on {name}.</Quiet>}
      </Section>
      <Section title="Backups from it">
        {jobs.length ? (
          jobs.map((j) => (
            <Row
              key={`${j.app}/${j.job}`}
              to={to.backup(j.app)}
              title={`${j.app}, ${j.job}`}
              detail={j.schedule ? timingText(j.schedule) : "No schedule"}
              state={
                <span className="flex flex-col sm:items-end">
                  <State tone={j.tone}>{j.words}</State>
                  {j.lastGood && <span className="text-sm text-muted-foreground"><Ago at={j.lastGood} now={w.now} /></span>}
                </span>
              }
              actions={j.schedule?.state !== "disabled" && !j.running && <RunButton app={j.app} job={j.job} variant="outline" />}
            />
          ))
        ) : (
          <Quiet>Nothing on {name} is backed up.</Quiet>
        )}
      </Section>
      {behind.length > 0 && (
        <Section title="Reached through it">
          {behind.map((x) => (
            <Row key={x.name} to={to.server(x.name)} title={x.name} detail={`${x.user}@${x.hostname}`} state={<State tone={hostTone(x)}>{hostWords(x, w)}</State>} />
          ))}
        </Section>
      )}
      <Week name={name} w={w} />
      <Section
        title="Logging in"
        action={
          h.source === "ferrybox" && (
            <Button variant="outline" onClick={() => open({ kind: "server", editing: h })}>
              <PencilIcon data-icon="inline-start" />
              Edit
            </Button>
          )
        }
      >
        <Facts
          items={[
            ["Address", <span key="a" className="font-mono text-[13px]">{h.user}@{h.hostname}{h.port !== 22 && `:${h.port}`}</span>],
            ["Key", key ? <Go key="k" to={to.keys} className="underline underline-offset-4">{key.name}</Go> : h.identity_files?.length ? "A file ferrybox does not manage" : "ssh's default keys"],
            ["Last login", h.login_check ? <span key="l">{loginLabel[h.login_check.result]}, <Ago at={Date.parse(h.login_check.checked_at)} now={w.now} /></span> : "Not tried yet"],
            ["Written in", <span key="f" className="font-mono text-[13px]">{h.file.replace("/Users/you", "~")}:{h.line}</span>],
          ]}
        />
      </Section>
      <ProposedLinks area="servers" />
    </Page>
  )
}

function Week({ name, w }: { name: string; w: World }) {
  const past = w.history.data?.hosts[name]
  const from = w.now - 7 * 86_400_000
  const up = uptime(past?.spans, from, w.now)
  const events = recent(w, 168).filter((m) => m.to === to.server(name)).slice(0, 6)
  const grid = ticks(from, w.now)
  return (
    <Section title="Last 7 days" note={up === undefined ? undefined : `Up ${percent(up)} of the time`}>
      <div className="grid gap-6 border-b border-border px-4 py-4 md:grid-cols-2">
        <div>
          <Lane from={from} to={w.now} now={w.now} spans={laneSpans(past?.spans)} grid={grid} label={up === undefined ? "Not measured" : `Up ${percent(up)} of the last 7 days`} className="h-20" />
          <div className="mt-1 flex justify-between text-xs text-muted-foreground tabular-nums">
            <span>{dayName(from)}</span>
            <span>Now</span>
          </div>
        </div>
        <Spark values={past?.latency ?? []} unit="ms" label="Time to answer" />
      </div>
      <ul>
        {events.map((m) => (
          <DayRow key={m.id} at={clock(m.at, w.now)} to={m.to} what={m.what} note={m.detail} />
        ))}
        {events.length === 0 && <li className="px-4 py-3 text-sm text-muted-foreground">No change in that time.</li>}
      </ul>
    </Section>
  )
}

export const Quiet = ({ children }: { children: React.ReactNode }) => <p className="px-4 py-3 text-sm text-muted-foreground">{children}</p>
