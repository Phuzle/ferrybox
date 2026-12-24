// About (/about): which daemon this is and where it keeps things (from
// /v1/status), the CLI's common commands, the keyboard shortcuts, and
// where to read more or report a problem.

import * as React from "react"
import { ExternalLinkIcon } from "lucide-react"

import { isMac } from "@/components/header-actions"
import { Details, Facts, Field, PageHeader, Reading, Section } from "@/components/page"
import { Kbd, KbdGroup } from "@/components/ui/kbd"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import type { Status } from "@/lib/api"
import { formatUptime, versionLabel } from "@/lib/format"
import { releaseNamespace } from "@/lib/namespace"
import type { Query } from "@/lib/use-query"

const repoURL = "https://github.com/Phuzle/ferrybox"

// The common commands, as in the README's quick start. fbx is the short name.
const commands: { command: string; does: string }[] = [
  { command: "ferrybox status", does: "What the daemon is doing" },
  { command: "ferrybox doctor", does: "Check this machine and say what is wrong" },
  { command: "ferrybox activity", does: "What runs in the background; stop or retry it" },
  { command: "ferrybox keys ls", does: "Your keys" },
  { command: "ferrybox keys new <name>", does: "A new Ed25519 key, kept in the Keychain" },
  { command: "ferrybox keys install <key> <host>", does: "Add a key to a host's authorized_keys" },
  { command: "ferrybox hosts ls", does: "Every host, with its health" },
  { command: "ferrybox ssh <host>", does: "Connect to a host (-open: in your terminal app)" },
  { command: "ferrybox forwards log <id> -f", does: "A forward's or tunnel's log, live" },
  { command: "ferrybox aws login <session>", does: "Sign in to an SSO session in the browser" },
  { command: "ferrybox aws status", does: "Who each AWS profile is, and when its sign-in ends" },
  { command: "ferrybox password", does: "Change the dashboard password" },
]

function Keys({ keys }: { keys: string[] }) {
  return (
    <KbdGroup>
      {keys.map((k) => (
        <Kbd key={k}>{k}</Kbd>
      ))}
    </KbdGroup>
  )
}

const mod = isMac ? "⌘" : "Ctrl"

// The shortcuts the dashboard registers (command-box, the sidebar, the
// theme, the tab groups).
const shortcuts: { keys: string[]; does: string }[] = [
  { keys: [mod, "K"], does: "Search pages and objects, and run actions" },
  { keys: [mod, "B"], does: "Show or hide the side panel" },
  { keys: ["D"], does: "Switch between light and dark (outside text fields)" },
  { keys: ["↑", "↓"], does: "In the command box: move; Enter opens, Esc closes" },
  { keys: ["←", "→"], does: "In a tab group (Settings): move between tabs" },
]

const links: { label: string; href: string; note: string }[] = [
  { label: "README", href: `${repoURL}#readme`, note: "Install, quick start and what works today" },
  { label: "Documentation", href: `${repoURL}/tree/main/docs`, note: "The Sync protocol, releases and more" },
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

export function AboutPage({ status }: { status: Query<Status> }) {
  const st = status.data
  return (
    <>
      <PageHeader title="About" />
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

      <Section title="Keyboard" plain>
            <Table aria-label="Keyboard shortcuts">
              <TableHeader>
                <TableRow>
                  <TableHead className="w-32">Keys</TableHead>
                  <TableHead>What they do</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {shortcuts.map((s) => (
                  <TableRow key={s.does}>
                    <TableCell>
                      <Keys keys={s.keys} />
                    </TableCell>
                    <TableCell className="whitespace-normal text-muted-foreground">{s.does}</TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
      </Section>

      <Section title="Help" plain>
          <ul className="flex flex-col gap-3 text-sm">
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
        <Section title="Most used commands" plain note="fbx is the short name, and -h explains any command.">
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
                    <TableCell>
                      <code className="font-mono text-xs">{c.command}</code>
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
