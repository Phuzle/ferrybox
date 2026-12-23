import { cn } from "cn"
import { CopyIcon, PencilIcon, PlusIcon } from "lucide-react"

import { Button } from "@/components/ui/button"
import { copySSH, loginLabel } from "@/lib/hosts"
import { keyOf } from "@/lib/keys"

import { CheckButton } from "../actions"
import { Ago, Failed, Nothing, Spark, State, Waiting } from "../bits"
import { useOpen } from "../dialogs"
import { ProposedLinks } from "../proposed/links"
import { Go, to } from "../route"
import { backupJobs, hostTone, hostWords, jobID, percent, reason, recent, servers, tunnelList, uptime, useWorld } from "../world"
import { Happened } from "./now"
import { aParts } from "./parts"
import { Axis, BackupLane, RangePicker, ServerLane, useRange } from "./timeline"
import { TunnelRow } from "./tunnels"

const { Page, Section, Row, Facts } = aParts

export function Servers() {
  const w = useWorld()
  const open = useOpen()
  const range = useRange(w.now)
  const all = servers(w)
  const groups = [...new Set(all.map((h) => h.group ?? "Other"))]
  const add = (
    <Button onClick={() => open({ kind: "server" })}>
      <PlusIcon data-icon="inline-start" />
      Add a server
    </Button>
  )
  return (
    <Page title="Servers" lead="Every machine ssh knows, and how it has been." actions={<><RangePicker range={range} />{all.length > 0 && add}</>}>
      {w.hosts.error && !w.hosts.data ? (
        <Failed what="your SSH config" error={w.hosts.error} />
      ) : w.hosts.loading ? (
        <Waiting rows={6} what="servers" />
      ) : all.length === 0 ? (
        <Nothing title="No servers yet" action={add}>ferrybox reads the ones in ~/.ssh/config, and keeps the ones you add in a file of its own.</Nothing>
      ) : (
        <div className="flex flex-col gap-7">
          <div className="-mb-7">
            <Axis range={range} />
          </div>
          {groups.map((g) => (
            <Section key={g} title={groups.length === 1 && g === "Other" ? "All" : g[0].toUpperCase() + g.slice(1)}>
              {all
                .filter((h) => (h.group ?? "Other") === g)
                .map((h) => (
                  <Row
                    key={h.name}
                    to={to.server(h.name)}
                    title={h.name}
                    detail={`${h.user}@${h.hostname}`}
                    middle={<ServerLane host={h} w={w} range={range} />}
                    state={<State tone={hostTone(h)}>{hostWords(h, w)}</State>}
                    actions={
                      <Button variant="outline" onClick={() => void copySSH(h.name)} aria-label={`Copy ssh ${h.name}`}>
                        <CopyIcon data-icon="inline-start" />
                        Copy ssh
                      </Button>
                    }
                  />
                ))}
            </Section>
          ))}
        </div>
      )}
      <ProposedLinks area="servers" />
    </Page>
  )
}

export function Server({ name }: { name: string }) {
  const w = useWorld()
  const open = useOpen()
  const range = useRange(w.now, 168)
  const h = servers(w).find((x) => x.name === name)
  const up = { to: to.servers, label: "Servers" }
  if (!h)
    return (
      <Page title={name} up={up}>
        {w.hosts.loading ? <Waiting what={name} /> : w.hosts.error ? <Failed what={name} error={w.hosts.error} /> : <Nothing title="ssh knows no such server">It may have been renamed or removed from ~/.ssh/config.</Nothing>}
      </Page>
    )
  const past = w.history.data?.hosts[name]
  const key = keyOf(h, w.keys.data?.keys ?? [])
  const jobs = backupJobs(w).filter((j) => j.host === name)
  const tunnels = tunnelList(w).filter((f) => !f.via && f.host === name)
  const behind = servers(w).filter((x) => x.proxy_jump === name)
  const events = recent(w, 168).filter((m) => m.to === to.server(name))
  const share = uptime(past?.spans, range.from, range.now)
  return (
    <Page
      title={name}
      up={up}
      lead={
        <span className="flex flex-wrap items-center gap-x-3">
          <State tone={hostTone(h)}>{hostWords(h, w)}</State>
          {h.health.state === "down" && reason(h.health.error)}
          {h.proxy_jump && (
            <span>
              Reached through <Go to={to.server(h.proxy_jump)} className="underline underline-offset-4">{h.proxy_jump}</Go>
            </span>
          )}
        </span>
      }
      actions={
        <>
          {h.source === "ferrybox" && (
            <Button variant="ghost" onClick={() => open({ kind: "server", editing: h })}>
              <PencilIcon data-icon="inline-start" />
              Edit
            </Button>
          )}
          <CheckButton host={name} variant="outline" />
          <Button onClick={() => void copySSH(name)}>
            <CopyIcon data-icon="inline-start" />
            Copy ssh {name}
          </Button>
        </>
      }
    >
      <section aria-labelledby="line">
        <div className="flex flex-wrap items-center justify-between gap-3 pb-1">
          <h2 id="line" className="text-base font-semibold">
            {share === undefined ? "Not measured yet" : `Up ${percent(share)} of the time`}
          </h2>
          <RangePicker range={range} />
        </div>
        <div className="border-y-2 border-foreground bg-card">
          <ServerLane host={h} w={w} range={range} className="h-16" />
        </div>
        <LaneAxis range={range} />
      </section>
      <div className="grid gap-x-10 gap-y-8 lg:grid-cols-[minmax(0,1fr)_22rem]">
        <div className="flex min-w-0 flex-col gap-8">
          <Section
            title="Tunnels through it"
            action={
              <Button variant="outline" onClick={() => open({ kind: "tunnel", server: name })}>
                <PlusIcon data-icon="inline-start" />
                New tunnel
              </Button>
            }
          >
            {tunnels.length ? tunnels.map((f) => <TunnelRow key={f.id} f={f} w={w} range={range} />) : <Quiet>None. A tunnel makes a port on this Mac reach one on {name}.</Quiet>}
          </Section>
          <Section title="Backups from it">
            {jobs.length ? jobs.map((j) => <Row key={jobID(j)} to={to.backup(j.app)} title={jobID(j)} middle={<BackupLane job={j} range={range} />} state={<State tone={j.tone}>{j.words}</State>} />) : <Quiet>Nothing on {name} is backed up.</Quiet>}
          </Section>
          <Section title="What happened here">
            {events.length ? <ol>{events.map((m) => <Happened key={m.id} m={m} now={w.now} />)}</ol> : <Quiet>No change in the last 7 days.</Quiet>}
          </Section>
        </div>
        <div className="flex min-w-0 flex-col gap-8">
          <Section title="Time to answer">
            <div className="pt-4">
              <Spark values={past?.latency ?? []} unit="ms" label="Last 7 days" />
            </div>
          </Section>
          <Section title="Logging in">
            <Facts
              items={[
                ["Address", <span key="a" className="font-mono text-[13px]">{h.hostname}</span>],
                ["User", h.user],
                ...(h.port !== 22 ? [["Port", h.port] as [string, React.ReactNode]] : []),
                ["Key", key ? <Go key="k" to={to.keys} className="underline underline-offset-4">{key.name}</Go> : h.identity_files?.length ? "A file ferrybox does not manage" : "ssh's default keys"],
                ["Last login", h.login_check ? <span key="l">{loginLabel[h.login_check.result]}, <Ago at={Date.parse(h.login_check.checked_at)} now={w.now} /></span> : "Not tried yet"],
                ...(behind.length ? [["Way to", behind.map((x) => x.name).join(", ")] as [string, React.ReactNode]] : []),
                ["Written in", <span key="f" className="font-mono text-[13px]">{h.file.replace("/Users/you", "~")}:{h.line}</span>],
              ]}
            />
          </Section>
        </div>
      </div>
      <ProposedLinks area="servers" />
    </Page>
  )
}

/** LaneAxis is the axis for a lane that has the page's whole width. */
function LaneAxis({ range }: { range: ReturnType<typeof useRange> }) {
  return (
    <div className="md:[&>div]:grid-cols-[minmax(0,1fr)] [&_span.hidden]:!hidden">
      <Axis range={range} sticky={false} />
    </div>
  )
}

export const Quiet = ({ children, className }: { children: React.ReactNode; className?: string }) => <p className={cn("py-3 text-sm text-muted-foreground", className)}>{children}</p>
