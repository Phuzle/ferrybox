// Docker > Colima: the virtual machine Docker runs in, and how ferrybox
// knows how it is.

import * as React from "react"
import { CheckIcon, XIcon } from "lucide-react"

import { Facts, Nothing, PageHeader, Section } from "@/components/page"
import { State } from "@/components/state"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { asOf, cpuText, live, percent, size, starting, type DockerView } from "@/lib/docker"
import { sentence } from "@/lib/format"
import { thisComputer } from "@/lib/platform"
import { useDocker } from "@/lib/use-docker"
import { DockerPage } from "@/pages/docker/bits"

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

export function ColimaPage() {
  const v = useDocker()
  const s = v.status
  const colima = s?.provider === "colima"
  const m = v.machine
  const facts: [string, React.ReactNode][] = []
  if (m && v.health !== "stopped") {
    facts.push(["Processor", `${m.cpus} cores, ${cpuText(m.cpu)} in use`], ["Memory", `${size(m.memory)}, ${percent(m.memory_used, m.memory)}% in use`])
    if (m.disk) facts.push(["Disk", `Up to ${size(m.disk)}${m.disk_used !== undefined ? `, ${size(m.disk_used)} used` : ""}`])
    facts.push(["Kind", m.arch])
  }
  if (s?.version) facts.push(["Docker", s.version])
  if (s?.profile && s.profile !== "default") facts.push(["Profile", s.profile])
  if (s?.socket) facts.push(["Socket", <code key="socket" className="font-mono text-xs wrap-anywhere">{s.socket}</code>])
  return (
    <DockerPage
      v={v}
      what="Colima"
      header={<PageHeader title="Colima" badges={!v.loading && colima && <MachineState v={v} />} summary={v.loading || colima ? `The small virtual machine Docker runs in on ${thisComputer}` : undefined} />}
    >
      {!colima && <Nothing>Docker does not run in Colima on {thisComputer}. This is what ferrybox knows about it.</Nothing>}
      {facts.length > 0 && <Facts items={facts} />}
      {m && !live(v) && v.health !== "stopped" && s && <p className="text-muted-foreground">These figures are from {asOf(s.at)}.</p>}
      {s && s.evidence.length > 0 && (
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
