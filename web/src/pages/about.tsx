// About (/about): which daemon this is and where it keeps things (from
// /v1/status), the CLI's common commands, the keyboard shortcuts, and
// where to read more or report a problem.

import * as React from "react"
import { BookOpenIcon, BugIcon, ExternalLinkIcon, FileTextIcon, ShieldAlertIcon, TagIcon } from "lucide-react"

import { Field } from "@/components/aws-bits"
import { isMac } from "@/components/header-actions"
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card"
import { Kbd, KbdGroup } from "@/components/ui/kbd"
import { Skeleton } from "@/components/ui/skeleton"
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
  { command: "ferrybox keys install <key> <host>", does: "Add a key to a server's authorized_keys" },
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
  { keys: [mod, "B"], does: "Show or hide the sidebar" },
  { keys: ["D"], does: "Switch between light and dark (outside text fields)" },
  { keys: ["↑", "↓"], does: "In the command box: move; Enter opens, Esc closes" },
  { keys: ["←", "→"], does: "In a tab group (Settings): move between tabs" },
]

const links: { label: string; href: string; icon: React.ComponentType<{ className?: string }>; note: string }[] = [
  { label: "README", href: `${repoURL}#readme`, icon: BookOpenIcon, note: "Install, quick start and what works today" },
  { label: "Documentation", href: `${repoURL}/tree/main/docs`, icon: FileTextIcon, note: "The Sync protocol, releases and more" },
  { label: "Releases", href: `${repoURL}/releases`, icon: TagIcon, note: "What changed in each version" },
  { label: "Report a problem", href: `${repoURL}/issues/new`, icon: BugIcon, note: "Open an issue on GitHub" },
  {
    label: "Security",
    href: `${repoURL}/blob/main/SECURITY.md`,
    icon: ShieldAlertIcon,
    note: "Found a security problem? Report it privately, not in an issue",
  },
]

function Mono({ children }: { children: React.ReactNode }) {
  return <span className="font-mono text-xs break-all">{children}</span>
}

export function AboutPage({ status }: { status: Query<Status> }) {
  const st = status.data
  const loading = <Skeleton className="h-4 w-40" />
  return (
    <div className="flex max-w-4xl min-w-0 flex-col gap-6">
      <header className="flex flex-col gap-1">
        <h1 className="text-3xl font-semibold tracking-tight">About</h1>
        <p className="text-muted-foreground">Which ferrybox this is, the commands and shortcuts, and where to get help.</p>
      </header>
      <Card>
        <CardHeader>
          <CardTitle>This ferrybox</CardTitle>
          <CardDescription>Worth adding to a problem report.</CardDescription>
        </CardHeader>
        <CardContent>
          <dl className="grid grid-cols-1 gap-x-8 gap-y-3 text-sm sm:grid-cols-[10rem_minmax(0,1fr)]">
            <Field label="Version">
              {st ? (
                <>
                  {versionLabel(st.version)}
                  {st.commit && <span className="text-muted-foreground"> ({st.commit})</span>}
                </>
              ) : (
                loading
              )}
            </Field>
            <Field label="Namespace">
              {st ? `${st.namespace}${st.namespace !== releaseNamespace ? " (a development build)" : ""}` : loading}
            </Field>
            <Field label="Running for">{st ? `${formatUptime(st.uptime_seconds)}, process ${st.pid}` : loading}</Field>
            <Field label="Workspace">{st ? <Mono>{st.workspace}</Mono> : loading}</Field>
            <Field label="Logs">{st ? <Mono>{`${st.workspace.replace(/\/+$/, "")}/logs`}</Mono> : loading}</Field>
            <Field label="CLI socket">{st ? <Mono>{st.socket}</Mono> : loading}</Field>
            <Field label="Dashboard">{st ? <Mono>{st.http_addr}</Mono> : loading}</Field>
          </dl>
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle>Command line</CardTitle>
          <CardDescription>
            The commands you use most. <code className="font-mono">fbx</code> is the short name for{" "}
            <code className="font-mono">ferrybox</code>, and every command explains itself with{" "}
            <code className="font-mono">-h</code>.
          </CardDescription>
        </CardHeader>
        <CardContent>
          <div className="rounded-lg border">
            <Table>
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
          </div>
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle>Keyboard shortcuts</CardTitle>
        </CardHeader>
        <CardContent>
          <div className="rounded-lg border">
            <Table>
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
          </div>
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle>Read more, or get help</CardTitle>
        </CardHeader>
        <CardContent>
          <ul className="flex flex-col gap-3 text-sm">
            {links.map((l) => {
              const Icon = l.icon
              return (
                <li key={l.href} className="flex items-start gap-3">
                  <Icon className="mt-0.5 size-4 shrink-0 text-muted-foreground" />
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
        </CardContent>
      </Card>
    </div>
  )
}
