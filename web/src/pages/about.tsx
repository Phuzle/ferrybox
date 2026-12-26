// Settings > About (/settings/about): which daemon this is and where it keeps things (from
// /v1/status), the CLI's common commands, and where
// to read more or report a problem.

import * as React from "react"
import { ExternalLinkIcon } from "lucide-react"

import { Details, Facts, Field, Reading, Section } from "@/components/page"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import type { Status } from "@/lib/api"
import { formatUptime, versionLabel } from "@/lib/format"
import { docsURL } from "@/lib/guides"
import { releaseNamespace } from "@/lib/namespace"
import { programLine } from "@/lib/program"
import { Link } from "@/lib/router"
import type { Query } from "@/lib/use-query"

const repoURL = "https://github.com/Phuzle/ferrybox"

// The common commands, as in the README's quick start, without the program.
const commands: { command: string; does: string }[] = [
  { command: "status", does: "What the daemon is doing" },
  { command: "doctor", does: "Check this machine and say what is wrong" },
  { command: "activity", does: "What runs in the background; stop or retry it" },
  { command: "keys ls", does: "Your keys" },
  { command: "keys new <name>", does: "A new Ed25519 key, kept in the Keychain" },
  { command: "keys install <key> <host>", does: "Add a key to a host's authorized_keys" },
  { command: "hosts ls", does: "Every host, with its health" },
  { command: "ssh <host>", does: "Connect to a host (-open: in your terminal app)" },
  { command: "forwards log <id> -f", does: "A forward's or tunnel's log, live" },
  { command: "aws login <session>", does: "Sign in to an SSO session in the browser" },
  { command: "aws status", does: "Who each AWS profile is, and when its sign-in ends" },
  { command: "password", does: "Change the dashboard password" },
]

const links: { label: string; href: string; note: string }[] = [
  { label: "README", href: `${repoURL}#readme`, note: "Install, quick start and what works today" },
  { label: "Guides", href: docsURL, note: "Every part explained. The same as the Guide panel, to read in the browser" },
  { label: "Releases", href: `${repoURL}/releases`, note: "What changed in each version" },
  { label: "Report a problem", href: `${repoURL}/issues/new`, note: "Open an issue on GitHub" },
  {
    label: "Security",
    href: `${repoURL}/blob/main/SECURITY.md`,
    note: "Found a security problem? Report it privately, not in an issue",
  },
]

function Mono({ children }: { children: React.ReactNode }) {
  return <span className="font-mono text-xs break-all">{children}</span>
}

export function AboutSettings({ status }: { status: Query<Status> }) {
  const st = status.data
  return (
    <>
      {!st ? (
        <Reading what="the version" />
      ) : (
        <>
          <Facts
            items={[
              ["Version", versionLabel(st.version)],
              ["Running for", formatUptime(st.uptime_seconds)],
              ["Dashboard", st.http_addr],
              ...(st.namespace !== releaseNamespace ? ([["Development build", st.namespace]] as [string, React.ReactNode][]) : []),
            ]}
          />
          <Section title="For a problem report">
            <Field label="Workspace">
              <Mono>{st.workspace}</Mono>
            </Field>
            <Field label="Logs">
              <Mono>{`${st.workspace.replace(/\/+$/, "")}/logs`}</Mono>
            </Field>
            <Field label="CLI socket">
              <Mono>{st.socket}</Mono>
            </Field>
            <Field label="Process">{st.pid}</Field>
            {st.commit && <Field label="Commit">{st.commit}</Field>}
          </Section>
        </>
      )}

      <Section title="Help" plain>
          <ul className="flex flex-col gap-3 text-sm">
            <li className="flex flex-col">
              <Link href="/settings/shortcuts" className="self-start font-medium underline-offset-4 hover:underline">
                Keyboard shortcuts
              </Link>
              <span className="text-muted-foreground">All of them, and a switch for the single keys</span>
            </li>
            {links.map((l) => {
              return (
                <li key={l.href} className="flex items-start gap-3">
                  <div className="flex flex-col">
                    <a href={l.href} target="_blank" rel="noreferrer" className="inline-flex items-center gap-1 font-medium underline-offset-4 hover:underline">
                      {l.label}
                      <ExternalLinkIcon className="size-3 text-muted-foreground" aria-hidden="true" />
                      <span className="sr-only"> (opens in a new tab)</span>
                    </a>
                    <span className="text-muted-foreground">{l.note}</span>
                  </div>
                </li>
              )
            })}
          </ul>
      </Section>

      <Details title="Command line">
        <Section title="Most used commands" plain note="-h explains any command.">
            <Table aria-label="Commands">
              <TableHeader>
                <TableRow>
                  <TableHead>Command</TableHead>
                  <TableHead>What it does</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {commands.map((c) => (
                  <TableRow key={c.command}>
                    <TableCell className="whitespace-normal">
                      <code className="font-mono text-xs wrap-anywhere">{programLine(c.command)}</code>
                    </TableCell>
                    <TableCell className="whitespace-normal text-muted-foreground">{c.does}</TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
        </Section>
      </Details>
    </>
  )
}
