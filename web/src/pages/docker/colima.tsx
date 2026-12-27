// Docker > Colima: the virtual machine Docker runs in, and how ferrybox
// knows how it is.

import * as React from "react"
import { CheckIcon, SlidersHorizontalIcon, XIcon } from "lucide-react"

import { Band } from "@/components/band"
import { Facts, Nothing, PageHeader, Section } from "@/components/page"
import { Segments } from "@/components/segments"
import { State } from "@/components/state"
import { Button } from "@/components/ui/button"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { asOf, cpuText, live, percent, size, starting, type DockerView } from "@/lib/docker"
import { gb, going, nameOf, sizes, someNames, troubleAfter, type ColimaProfile, type ColimaSettings } from "@/lib/docker-colima"
import { sentence } from "@/lib/format"
import { thisComputer } from "@/lib/platform"
import { setSearchParams, useSearchParam } from "@/lib/router"
import { useColima } from "@/lib/use-colima"
import { useDocker } from "@/lib/use-docker"
import { DockerPage } from "@/pages/docker/bits"
import { SettingsDialog, StopDialog } from "@/pages/docker/colima-dialogs"
import { AfterBand, GoingSteps, StartButton, StopButton } from "@/pages/docker/colima-machine"

function MachineState({ v }: { v: DockerView }) {
  switch (v.health) {
    case "healthy":
      return <State tone="ok">Running</State>
    case "unreachable":
      return <State tone="bad">Running, can&apos;t be reached</State>
    case "fault":
      return <State tone="bad">Docker inside does not answer</State>
    case "stopped":
      return starting(v) ? <State tone="idle" spin>Starting</State> : <State tone="idle">Off</State>
    default:
      return null
  }
}

// Actions are what one can do with the machine.
function Actions({ p, limits, start }: { p: ColimaProfile; limits: ColimaSettings; start: boolean }) {
  const [settings, setSettings] = React.useState({ n: 0, open: false })
  // The restart that puts new settings to use.
  const [change, setChange] = React.useState<{ n: number; open: boolean; to?: Partial<ColimaSettings> }>({ n: 0, open: false })
  return (
    <>
      <Button variant="outline" onClick={() => setSettings({ n: settings.n + 1, open: true })}>
        <SlidersHorizontalIcon data-icon="inline-start" />
        Settings
      </Button>
      {p.running ? (
        <>
          <StopButton short profile={p.name} action="stop" />
          {/* New settings that wait bring their own. */}
          {(!p.pending || p.kept) && <StopButton short profile={p.name} action="restart" />}
        </>
      ) : (
        // The line above the page has it for the one that Docker runs in.
        start && <StartButton profile={p.name}>Start {nameOf(p.name)}</StartButton>
      )}
      {settings.n > 0 && (
        <SettingsDialog
          key={`settings-${settings.n}`}
          p={p}
          limits={limits}
          open={settings.open}
          onClose={() => setSettings({ ...settings, open: false })}
          onRestart={(to) => {
            setSettings({ ...settings, open: false })
            setChange({ n: change.n + 1, open: true, to })
          }}
        />
      )}
      {change.n > 0 && <StopDialog key={`restart-${change.n}`} profile={p.name} action="restart" settings={change.to} open={change.open} onClose={() => setChange({ ...change, open: false })} />}
    </>
  )
}

export function ColimaPage() {
  const v = useDocker()
  const s = v.status
  const asked = useSearchParam("profile")
  const { list, profile: p } = useColima(v, { always: true, name: asked ?? undefined })
  // Docker's own status is about the one it runs in.
  const here = s?.provider === "colima" && (!asked || asked === (s.profile ?? "default"))
  const colima = here || !!p
  const m = here ? v.machine : null
  const job = going(p)
  const after = p && troubleAfter(p)
  const facts: [string, React.ReactNode][] = []
  if (m && v.health !== "stopped") {
    facts.push(["Processor", `${m.cpus} cores, ${cpuText(m.cpu)} in use`], ["Memory", `${size(m.memory)}, ${percent(m.memory_used, m.memory)}% in use`])
    if (m.disk) facts.push(["Disk", `Up to ${size(m.disk)}${m.disk_used !== undefined ? `, ${size(m.disk_used)} used` : ""}`])
    facts.push(["Kind", m.arch])
  }
  else if (p?.settings) facts.push(["Processors", p.settings.cpus], ["Memory", gb(p.settings.memory)], ["Disk", `Up to ${gb(p.settings.disk)}`])
  if (here && s?.version) facts.push(["Docker", s.version])
  if (p && !p.starter.own) facts.push(["Started by", `Your own job ${p.starter.label}`])
  if (here && s?.profile && s.profile !== "default") facts.push(["Profile", s.profile])
  if (here && s?.socket) facts.push(["Socket", <code key="socket" className="font-mono text-xs wrap-anywhere">{s.socket}</code>])
  return (
    <DockerPage
      v={v}
      what="Colima"
      steps
      header={
        <PageHeader
          title="Colima"
          badges={!v.loading && colima && !job && (here ? <MachineState v={v} /> : p && <State tone={p.running ? "ok" : "idle"}>{p.running ? "Running" : "Off"}</State>)}
          summary={v.loading || colima ? `The small virtual machine Docker runs in on ${thisComputer}` : undefined}
          actions={p && !job && <Actions key={p.name} p={p} limits={list!.limits} start={!here} />}
        />
      }
    >
      {list && list.profiles.length > 1 && p && (
        <Segments label="Profile" value={p.name} options={list.profiles.map((x) => ({ id: x.name, name: x.name }))} onPick={(name) => setSearchParams({ profile: name })} />
      )}
      {!here && after && <AfterBand p={p!} after={after} />}
      {job && <GoingSteps job={job} />}
      {p?.pending && !job && p.settings && (
        <Band role="status" tone="warn" title="New settings wait for a restart" action={!p.kept && <StopButton profile={p.name} action="restart" />}>
          It will have {sizes(p.settings)}.
        </Band>
      )}
      {p && !p.running && !job && !p.open && p.missing.length > 0 && <p className="max-w-3xl wrap-anywhere">When you start it here, ferrybox also starts {someNames(p.missing)}.</p>}
      {!colima && <Nothing>Docker does not run in Colima on {thisComputer}. This is what ferrybox knows about it.</Nothing>}
      {facts.length > 0 && !job && <Facts items={facts} />}
      {here && !job && m && !live(v) && v.health !== "stopped" && s && <p className="text-muted-foreground">These figures are from {asOf(s.at)}.</p>}
      {here && !job && s.evidence.length > 0 && (
        <Section title="How ferrybox knows" note={`Looked at ${asOf(s.at)}`} plain>
          <Table aria-label="What ferrybox looked at">
            <TableHeader>
              <TableRow>
                <TableHead>What</TableHead>
                <TableHead>What it saw</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {s.evidence.map((e) => (
                <TableRow key={e.name}>
                  <TableCell className="align-top whitespace-normal">
                    <span className="flex items-start gap-2">
                      {e.ok ? <CheckIcon className="mt-0.5 size-4 shrink-0 text-ok-text" aria-label="Yes" /> : <XIcon className="mt-0.5 size-4 shrink-0 text-bad-text" aria-label="No" />}
                      {e.name}
                    </span>
                  </TableCell>
                  <TableCell className="align-top wrap-anywhere whitespace-normal text-muted-foreground">{sentence(e.detail)}</TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </Section>
      )}
    </DockerPage>
  )
}
