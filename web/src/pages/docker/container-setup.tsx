// What a container was made with: its command, environment and storage.

import { Failed, Field, Nothing, Reading, Section } from "@/components/page"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import type { Container, ContainerSetup } from "@/lib/docker-api"
import { joinWords } from "@/lib/docker-run-command"
import { placeName } from "@/lib/docker-place"
import { dateTime } from "@/lib/format"
import { usePlace } from "@/lib/use-place"

const kindOf = (type: string, where: string) => ({ volume: "Volume", bind: `On ${where}`, tmpfs: "In memory only" })[type] ?? type

export function ContainerSetupView({ c, setup, error, onRetry }: { c: Container; setup?: ContainerSetup | null; error?: Error; onRetry: () => void }) {
  const where = placeName(usePlace().at)
  if (error) return <Failed title="Could not read its details" error={error} onRetry={onRetry} />
  if (setup === undefined) return <Reading what="its details" />
  if (setup === null) return <Nothing>Its details are read once Docker answers</Nothing>
  const ports = c.ports.filter((p) => p.host)
  return (
    <>
      <Section title="Made from">
        <Field label="Image"><span className="wrap-anywhere">{c.image}</span></Field>
        {setup.command.length > 0 && <Field label="Command"><code className="font-mono text-xs wrap-anywhere">{joinWords(setup.command)}</code></Field>}
        {setup.folder && <Field label="Works in"><code className="font-mono text-xs wrap-anywhere">{setup.folder}</code></Field>}
        {setup.user && <Field label="Runs as">{setup.user}</Field>}
        {ports.length > 0 && <Field label="Ports">{[...new Set(ports.map((p) => `${p.host} on ${where} to ${p.container}${p.protocol === "udp" ? "/udp" : ""} in it`))].join(", ")}</Field>}
        <Field label="Network">{setup.networks.length ? setup.networks.map((n) => (n.address ? `${n.name} (${n.address})` : n.name)).join(", ") : "None"}</Field>
        <Field label="Made">{dateTime(setup.created)}</Field>
        {c.state === "stopped" && c.exit !== undefined && <Field label="Exit code">{c.exit}{c.exit === 0 && ", it ended normally"}</Field>}
      </Section>
      <Section plain title="Environment" note="Secret values are never shown">
        {setup.env.length === 0 ? (
          <Nothing>No values are set</Nothing>
        ) : (
          <Table aria-label="Environment">
            <TableHeader>
              <TableRow>
                <TableHead>Name</TableHead>
                <TableHead>Value</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {setup.env.map((e) => (
                <TableRow key={e.name}>
                  <TableCell className="font-mono text-xs whitespace-normal wrap-anywhere sm:w-1/3">{e.name}</TableCell>
                  <TableCell className="whitespace-normal">{e.hidden ? <span className="text-muted-foreground">Hidden</span> : <span className="font-mono text-xs wrap-anywhere">{e.value}</span>}</TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </Section>
      <Section plain title="Storage" note="What stays when the container is removed">
        {setup.mounts.length === 0 ? (
          <Nothing>Nothing: all it writes goes with it</Nothing>
        ) : (
          <Table aria-label="Storage">
            <TableHeader>
              <TableRow>
                <TableHead>From</TableHead>
                <TableHead>In the container</TableHead>
                <TableHead className="hidden sm:table-cell">Access</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {setup.mounts.map((m) => (
                <TableRow key={m.target}>
                  <TableCell className="align-top whitespace-normal">
                    <span className="wrap-anywhere">{m.source || "None"}</span>
                    <span className="block text-xs text-muted-foreground">
                      {kindOf(m.type, where)}
                      {m.read_only && <span className="sm:hidden">, read only</span>}
                    </span>
                  </TableCell>
                  <TableCell className="align-top font-mono text-xs whitespace-normal wrap-anywhere">{m.target}</TableCell>
                  <TableCell className="hidden align-top text-muted-foreground sm:table-cell">{m.read_only ? "Read only" : "Can write"}</TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </Section>
    </>
  )
}
