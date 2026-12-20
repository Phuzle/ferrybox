import * as React from "react"
import { ArrowLeftIcon, CheckIcon, CopyIcon, PencilIcon, PlugZapIcon, TerminalIcon, Trash2Icon, TriangleAlertIcon } from "lucide-react"
import { toast } from "sonner"

import { HealthDot, healthLabel } from "@/components/health-dot"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty"
import { Separator } from "@/components/ui/separator"
import { Skeleton } from "@/components/ui/skeleton"
import { Spinner } from "@/components/ui/spinner"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip"
import { copyText, errorMessage, runAction } from "@/lib/actions"
import type { HostStatus, HostsResponse } from "@/lib/api"
import { awsDBKeys, type Forward } from "@/lib/aws-databases"
import { sentence, timeAgo } from "@/lib/format"
import { address, findHost, forwardsOf, hostPath, hostsApi, hostsKeys, loginLabel, sshCommand, type HostKnownHosts, type LoginCheck } from "@/lib/hosts"
import { keyOf, keyPath, keysKeys, typeText } from "@/lib/keys"
import type { KeyList } from "@/lib/keys-api"
import { Link, navigate } from "@/lib/router"
import { useQuery } from "@/lib/use-query"
import { HostDialog, healthText, useHostConfirms } from "@/pages/hosts"

// HostPage is one host's own page (/ssh/hosts/:name, convention 2): how
// ssh reaches it, the key it logs in with, its last checks, its
// known_hosts entries and forwards, and its actions.
export function HostPage({ name }: { name: string }) {
  const hosts = useQuery<HostsResponse>(hostsKeys.list, { pollMs: 15_000 })
  const keys = useQuery<KeyList>(keysKeys.list, { pollMs: 60_000 })
  const h = findHost(hosts.data, name)
  const known = useQuery<HostKnownHosts>(h ? hostsKeys.knownHosts(name) : null)
  const forwards = useQuery<{ forwards: Forward[] }>(awsDBKeys.forwards, {
    pollMs: 30_000,
  })
  const [editing, setEditing] = React.useState({ open: false, n: 0 })
  const [checking, setChecking] = React.useState(false)
  // The check just run: shown until the list has it.
  const [check, setCheck] = React.useState<LoginCheck>()
  const { askRemove, dialog: confirmDialog } = useHostConfirms({
    onRemoved: () => navigate("/ssh/hosts"),
  })

  if (!hosts.data) {
    return hosts.error ? (
      <Alert variant="destructive">
        <TriangleAlertIcon />
        <AlertTitle>Could not read your hosts</AlertTitle>
        <AlertDescription>{sentence(hosts.error.message)}</AlertDescription>
      </Alert>
    ) : (
      <div className="flex flex-col gap-4">
        <Skeleton className="h-10 w-64" />
        <Skeleton className="h-48 w-full" />
      </div>
    )
  }
  if (!h) {
    return (
      <Empty className="flex-1">
        <EmptyHeader>
          <EmptyMedia variant="icon">
            <TerminalIcon />
          </EmptyMedia>
          <EmptyTitle>No host {name}</EmptyTitle>
          <EmptyDescription>Neither your SSH config nor ferrybox's has a host by that name. It may have been removed.</EmptyDescription>
        </EmptyHeader>
        <EmptyContent>
          <Button variant="outline" asChild>
            <Link href="/ssh/hosts">
              <ArrowLeftIcon data-icon="inline-start" />
              All hosts
            </Link>
          </Button>
        </EmptyContent>
      </Empty>
    )
  }

  const ours = h.source === "ferrybox"
  const k = keyOf(h, keys.data?.keys ?? [])
  const login = newer(check, h.login_check)
  const mine = forwardsOf(forwards.data?.forwards, h.name)
  const jump = h.proxy_jump
    ? findHost(
        hosts.data,
        h.proxy_jump
          .split(",")[0]
          .replace(/^ssh:\/\//, "")
          .replace(/^.*@/, "")
          .replace(/:\d+$/, "")
      )
    : undefined

  const test = async () => {
    setChecking(true)
    const r = await runAction(() => hostsApi.check(h.name), {
      loading: `Logging in to ${h.name}…`,
      success: (c) =>
        c.result === "ok"
          ? {
              title: `Logged in to ${h.name}`,
              description: `ssh took ${(c.duration_ms / 1000).toFixed(1)} s.`,
            }
          : undefined,
      error: `Could not test ${h.name}`,
      invalidate: hostsKeys.list,
    })
    setChecking(false)
    if (!r.ok) return
    setCheck(r.value)
    if (r.value.result !== "ok")
      toast.error(`${h.name}: ${loginLabel[r.value.result].toLowerCase()}`, {
        description: r.value.message ? sentence(r.value.message) : undefined,
      })
  }

  return (
    <div className="flex max-w-4xl flex-col gap-8">
      <header className="flex flex-wrap items-start justify-between gap-4">
        <div className="flex min-w-0 flex-col gap-1">
          <div className="flex flex-wrap items-center gap-2">
            <h1 className="truncate text-3xl font-semibold tracking-tight">{h.name}</h1>
            <Badge variant={ours ? "default" : "secondary"}>{ours ? "ferrybox" : "yours"}</Badge>
            {h.group && (
              <Badge variant="outline" asChild>
                <Link href={`/ssh/hosts?group=${encodeURIComponent(h.group)}`}>{h.group}</Link>
              </Badge>
            )}
          </div>
          <p className="flex items-center gap-2 text-muted-foreground">
            <HealthDot state={h.health.via && h.health.jump ? h.health.jump.state : h.health.state} />
            <span className="truncate">
              {healthText(h)} · {h.user ? `${h.user}@` : ""}
              {address(h)}
            </span>
          </p>
        </div>
        <div className="flex flex-wrap gap-2">
          <Button variant="outline" onClick={() => void copyText(sshCommand(h.name), sshCommand(h.name))}>
            <CopyIcon data-icon="inline-start" />
            Copy ssh {h.name}
          </Button>
          <Button variant="outline" onClick={() => void test()} disabled={checking}>
            {checking ? <Spinner data-icon="inline-start" /> : <PlugZapIcon data-icon="inline-start" />}
            Test connection
          </Button>
          {ours && (
            <>
              <Button variant="outline" onClick={() => setEditing((e) => ({ open: true, n: e.n + 1 }))}>
                <PencilIcon data-icon="inline-start" />
                Edit
              </Button>
              <Button variant="outline" className="text-destructive" onClick={() => askRemove(h)}>
                <Trash2Icon data-icon="inline-start" />
                Remove
              </Button>
            </>
          )}
        </div>
      </header>

      {h.uncertain && h.uncertain.length > 0 && (
        <Alert>
          <TriangleAlertIcon />
          <AlertTitle>ssh may read this host differently</AlertTitle>
          <AlertDescription>{h.uncertain.map(sentence).join(" ")}</AlertDescription>
        </Alert>
      )}

      <Section title="Connection">
        <Field label="Name">
          <span className="font-mono text-xs">{h.name}</span>
        </Field>
        <Field label="Address">
          <span className="font-mono text-xs">{h.hostname || h.name}</span>
        </Field>
        <Field label="User">{h.user || <span className="text-muted-foreground">your login name</span>}</Field>
        <Field label="Port">{h.port || 22}</Field>
        {h.proxy_jump && (
          <Field label="ProxyJump">
            {jump ? (
              <Link href={hostPath(jump.name)} className="font-mono text-xs underline-offset-4 hover:underline">
                {h.proxy_jump}
              </Link>
            ) : (
              <span className="font-mono text-xs">{h.proxy_jump}</span>
            )}
          </Field>
        )}
        {h.proxy_command && (
          <Field label="ProxyCommand">
            <code className="font-mono text-xs break-all">{h.proxy_command}</code>
          </Field>
        )}
        <Field label="Defined in">
          <span className="flex min-w-0 items-center gap-1">
            <span className="truncate font-mono text-xs">
              {h.file}:{h.line}
            </span>
            <CopyButton text={h.file} label="Copy the file's path" what="the path" />
          </span>
          <span className="block text-xs text-muted-foreground">
            {ours ? "ferrybox's file: edit it here." : "Your own config: ferrybox only reads it, so edit it there."}
          </span>
        </Field>
        <Field label="Group">
          {h.group ? (
            <Link href={`/ssh/hosts?group=${encodeURIComponent(h.group)}`} className="underline-offset-4 hover:underline">
              {h.group}
            </Link>
          ) : (
            <span className="text-muted-foreground">None</span>
          )}
        </Field>
        {h.container && <Field label="Container">{h.container}</Field>}
      </Section>

      <Section title="Connect">
        <Field label="Command">
          <span className="flex min-w-0 items-center gap-1">
            <code className="rounded-md bg-muted px-2 py-1 font-mono text-xs">{sshCommand(h.name)}</code>
            <CopyButton text={sshCommand(h.name)} label={`Copy ${sshCommand(h.name)}`} what={sshCommand(h.name)} />
          </span>
        </Field>
        <Field label="In a new window">
          <span className="flex min-w-0 items-center gap-1">
            <code className="rounded-md bg-muted px-2 py-1 font-mono text-xs">ferrybox ssh {h.name} -open</code>
            <CopyButton text={`ferrybox ssh ${h.name} -open`} label="Copy the command" what={`ferrybox ssh ${h.name} -open`} />
          </span>
          <span className="block text-xs text-muted-foreground">Opens your terminal app (Settings), with the host's container and login commands.</span>
        </Field>
      </Section>

      <Section title="Key">
        <Field label="Logs in with">
          {k ? (
            <span className="flex flex-wrap items-center gap-2">
              <Link href={keyPath(k.id)} className="font-medium underline-offset-4 hover:underline">
                {k.name}
              </Link>
              <span className="text-muted-foreground">{typeText(k.type, k.bits)}</span>
            </span>
          ) : h.identity_files?.length ? (
            <span className="flex flex-col gap-0.5">
              {h.identity_files.map((f) => (
                <span key={f} className="font-mono text-xs break-all">
                  {f}
                </span>
              ))}
            </span>
          ) : (
            <span className="text-muted-foreground">ssh's own choice: your agent's keys and ~/.ssh/id_*</span>
          )}
        </Field>
        {k && (
          <Field label="On the server">
            {(k.hosts ?? []).includes(h.name) ? (
              "Installed by ferrybox"
            ) : (
              <span className="text-muted-foreground">
                Not installed by ferrybox: it may have been added another way. Install it from{" "}
                <Link href={keyPath(k.id)} className="underline underline-offset-4">
                  the key's page
                </Link>
                .
              </span>
            )}
          </Field>
        )}
        {k && (
          <Field label="Fingerprint">
            <span className="truncate font-mono text-xs">{k.fingerprint}</span>
          </Field>
        )}
      </Section>

      <Section title="Status">
        <Field label="SSH port">
          <HealthLine h={h} />
        </Field>
        <Field label="Login">
          {login ? (
            <span className="flex flex-col gap-0.5">
              <span className="flex items-center gap-2">
                <HealthDot state={login.result === "ok" ? "up" : "down"} />
                {loginLabel[login.result]}
                <span className="text-muted-foreground">
                  · {timeAgo(login.checked_at)} · {(login.duration_ms / 1000).toFixed(1)} s
                </span>
              </span>
              {login.message && login.result !== "ok" && <span className="text-xs text-muted-foreground">{sentence(login.message)}</span>}
            </span>
          ) : (
            <span className="text-muted-foreground">Not tested since ferrybox started. Test connection logs in with ssh, never asking anything.</span>
          )}
        </Field>
      </Section>

      <Section title="known_hosts" plain>
        <KnownHosts h={h} known={known.data} error={known.error} />
      </Section>

      <Section title="Port forwards" plain>
        {forwards.error && !forwards.data ? (
          <p className="text-sm text-muted-foreground">Forwards could not be read: {errorMessage(forwards.error)}</p>
        ) : mine.length === 0 ? (
          <p className="text-sm text-muted-foreground">
            No forwards through {h.name}. Add one with <code className="font-mono text-xs">ferrybox forwards add {h.name} -L 8080:localhost:80</code>.
          </p>
        ) : (
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>Forward</TableHead>
                <TableHead>State</TableHead>
                <TableHead className="hidden sm:table-cell">Since</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {mine.map((f) => (
                <TableRow key={f.id}>
                  <TableCell className="font-mono text-xs">{forwardText(f)}</TableCell>
                  <TableCell>
                    <span className="flex items-center gap-2">
                      <HealthDot
                        state={
                          f.state === "connected" ? "up" : f.state === "off" ? "unknown" : f.state === "starting" || f.state === "retrying" ? "slow" : "down"
                        }
                      />
                      {f.state}
                    </span>
                    {f.lastError && <span className="block text-xs text-muted-foreground">{sentence(f.lastError)}</span>}
                  </TableCell>
                  <TableCell className="hidden text-muted-foreground sm:table-cell">{f.since ? timeAgo(f.since) : ""}</TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </Section>

      <HostDialog key={editing.n} open={editing.open} editing={h} onOpenChange={(open) => setEditing((e) => ({ ...e, open }))} />
      {confirmDialog}
    </div>
  )
}

// newer is the more recent of two login checks.
function newer(a?: LoginCheck, b?: LoginCheck): LoginCheck | undefined {
  if (!a || !b) return a ?? b
  return Date.parse(a.checked_at) >= Date.parse(b.checked_at) ? a : b
}

export function forwardText(f: Forward) {
  const bind = `${f.bindAddr ? `${f.bindAddr}:` : ""}${f.bindPort}`
  const target = f.targetHost ? `${f.targetHost}:${f.targetPort}` : ""
  return `-${f.kind} ${bind}${target ? ` → ${target}` : ""}`
}

function HealthLine({ h }: { h: HostStatus }) {
  const s = h.health
  const shown = s.via && s.jump ? s.jump : s
  return (
    <span className="flex flex-col gap-0.5">
      <span className="flex items-center gap-2">
        <HealthDot state={shown.state} />
        {healthLabel[shown.state]}
        {shown.latency_ms !== undefined && shown.state !== "down" && <span className="text-muted-foreground">· {shown.latency_ms} ms</span>}
        {shown.checked_at && <span className="text-muted-foreground">· {timeAgo(shown.checked_at)}</span>}
      </span>
      {s.via && (
        <span className="text-xs text-muted-foreground">
          Checked at{" "}
          <Link href={hostPath(s.via)} className="underline underline-offset-4">
            {s.via}
          </Link>
          , the host it is reached through.
        </span>
      )}
      {shown.error && <span className="text-xs text-muted-foreground">{sentence(shown.error)}</span>}
    </span>
  )
}

function KnownHosts({ h, known, error }: { h: HostStatus; known?: HostKnownHosts; error?: Error }) {
  if (!known) {
    return error ? <p className="text-sm text-muted-foreground">known_hosts could not be read: {errorMessage(error)}</p> : <Skeleton className="h-9 w-full" />
  }
  const as = known.port === 22 ? known.name : `[${known.name}]:${known.port}`
  return (
    <div className="flex flex-col gap-3">
      <p className="text-sm text-muted-foreground">
        ssh checks {h.name}'s host key under <span className="font-mono text-xs text-foreground">{as}</span> in{" "}
        {known.files.length
          ? known.files.map((f, i) => (
              <React.Fragment key={f}>
                {i > 0 && ", "}
                <span className="font-mono text-xs">{f}</span>
              </React.Fragment>
            ))
          : "no file (UserKnownHostsFile none)"}
        .
      </p>
      {known.entries.length === 0 ? (
        <p className="text-sm text-muted-foreground">
          No entry yet: ssh asks you to check and accept the host key the first time you connect. ferrybox never accepts one for you.
        </p>
      ) : (
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>Type</TableHead>
              <TableHead>Fingerprint</TableHead>
              <TableHead className="hidden md:table-cell">Where</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {known.entries.map((e) => (
              <TableRow key={`${e.file}:${e.line}`}>
                <TableCell>
                  <span className="flex flex-wrap items-center gap-1">
                    {e.type}
                    {e.marker && <Badge variant="destructive">{e.marker}</Badge>}
                    {e.hashed && <Badge variant="outline">hashed</Badge>}
                  </span>
                </TableCell>
                <TableCell>
                  <span className="flex min-w-0 items-center gap-1">
                    <span className="max-w-[40vw] truncate font-mono text-xs md:max-w-none">{e.fingerprint}</span>
                    <CopyButton text={e.fingerprint} label="Copy the fingerprint" what="the fingerprint" />
                  </span>
                </TableCell>
                <TableCell className="hidden font-mono text-xs text-muted-foreground md:table-cell">
                  {e.file.split("/").pop()}:{e.line}
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}
    </div>
  )
}

// CopyButton copies with a toast (convention 8) and a tick.
function CopyButton({ text, label, what }: { text: string; label: string; what: string }) {
  const [copied, setCopied] = React.useState(false)
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <Button
          variant="ghost"
          size="icon-xs"
          aria-label={label}
          onClick={async () => {
            const r = await copyText(text, what)
            if (!r.ok) return
            setCopied(true)
            window.setTimeout(() => setCopied(false), 1500)
          }}
        >
          {copied ? <CheckIcon /> : <CopyIcon />}
        </Button>
      </TooltipTrigger>
      <TooltipContent>{label}</TooltipContent>
    </Tooltip>
  )
}

function Section({ title, plain, children }: { title: string; plain?: boolean; children: React.ReactNode }) {
  return (
    <section className="flex flex-col gap-3" aria-label={title}>
      <h2 className="text-lg font-semibold tracking-tight">{title}</h2>
      <Separator />
      {plain ? children : <dl className="grid grid-cols-1 gap-x-8 gap-y-3 text-sm sm:grid-cols-[10rem_minmax(0,1fr)]">{children}</dl>}
    </section>
  )
}

function Field({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <>
      <dt className="text-muted-foreground">{label}</dt>
      <dd className="min-w-0">{children}</dd>
    </>
  )
}
