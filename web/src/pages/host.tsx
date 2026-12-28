import * as React from "react"
import { CheckIcon, CopyIcon, EllipsisIcon, PanelBottomIcon, PencilIcon, PlugZapIcon, ScrollTextIcon, ServerCogIcon, ServerOffIcon, TerminalIcon, Trash2Icon, TriangleAlertIcon } from "lucide-react"
import { toast } from "sonner"

import { AnswerChart } from "@/components/answer-chart"
import { Changes } from "@/components/changes"
import { HostDocker } from "@/components/host-docker"
import { HostMonitoring } from "@/components/host-monitoring"
import { HostDrop } from "@/components/host-drop"
import { healthLabel } from "@/components/health-dot"
import { Command } from "@/components/pull-bits"
import { Learn } from "@/components/learn"
import { Details, Facts, Failed, Field, Nothing, PageHeader, Reading, Section } from "@/components/page"
import { useRemoveFromHost } from "@/components/remove-from-host"
import { Segments } from "@/components/segments"
import { ServerSetupCard } from "@/components/server-setup-card"
import { State, healthTone } from "@/components/state"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu"
import { Skeleton } from "@/components/ui/skeleton"
import { Spinner } from "@/components/ui/spinner"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip"
import { useAsked } from "@/hooks/use-asked"
import { copyText, errorMessage, runAction } from "@/lib/actions"
import type { HostStatus, HostsResponse } from "@/lib/api"
import { sentence, timeAgo } from "@/lib/format"
import { answerText } from "@/lib/history"
import { address, copySSH, findHost, hostPath, hostsApi, hostsKeys, loginLabel, openTerminal, sshCommand, type HostKnownHosts, type LoginCheck } from "@/lib/hosts"
import { hostKeys, onHostText, type HostKey } from "@/lib/key-hosts"
import { keyOf, keyPath, keysKeys, typeText } from "@/lib/keys"
import type { KeyList } from "@/lib/keys-api"
import { answerMs, backupJobs, shownHealth } from "@/lib/overview"
import { withSearch } from "@/lib/paths"
import { programLine, shellWord } from "@/lib/program"
import { pullJobPath, pullKeys, type PullApp, type Schedule, until } from "@/lib/pulls"
import { Link, navigate, rowLink, setSearchParams, useSearchParam } from "@/lib/router"
import { canSetUp, setupPath } from "@/lib/server-setup"
import { terminals } from "@/lib/terminals"
import { useQuery } from "@/lib/use-query"
import { HostDialog, useHostConfirms } from "@/pages/hosts"
import { UsageTab } from "@/pages/monitor/usage"
import { HostForwards } from "@/pages/ssh-forwards"
import { HostApps } from "@/components/host-apps"

// HostPage is one host's own page (/ssh/hosts/:name, convention 2): how
// ssh reaches it, the key it logs in with, its last checks, its
// known_hosts entries and forwards, and its actions.
export function HostPage({ name }: { name: string }) {
  const hosts = useQuery<HostsResponse>(hostsKeys.list, { pollMs: 15_000 })
  const keys = useQuery<KeyList>(keysKeys.list, { pollMs: 60_000 })
  const h = findHost(hosts.data, name)
  const known = useQuery<HostKnownHosts>(h ? hostsKeys.knownHosts(name) : null, { pollMs: 60_000 })
  const [editing, setEditing] = React.useState({ open: false, n: 0 })
  // A host with nothing to log in to (github.com) has no such tab.
  const usage = useSearchParam("tab") === "usage" && !!h && canSetUp(h)
  const [checking, setChecking] = React.useState(false)
  // The check just run: shown until the list has it.
  const [check, setCheck] = React.useState<LoginCheck>()
  const { askRemove, dialog: confirmDialog } = useHostConfirms({
    onRemoved: () => navigate("/ssh/hosts"),
  })

  const fromHost = useRemoveFromHost({ keys: keys.data?.keys, hosts: hosts.data?.hosts })
  // An added host's Undo and the timeline come with ?remove=1.
  useAsked("remove", !!h, () => h?.source === "ferrybox" && askRemove(h))

  if (!h)
    return (
      <>
        <PageHeader title={name} />
        {hosts.data ? (
          <Nothing>No host has this name. It may have been removed.</Nothing>
        ) : hosts.error ? (
          <Failed title="Could not read your hosts" error={hosts.error} onRetry={() => void hosts.refresh()} />
        ) : (
          <Reading what={name} />
        )}
      </>
    )

  const ours = h.source === "ferrybox"
  const k = keyOf(h, keys.data?.keys ?? [])
  const login = newer(check, h.login_check)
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

  const health = shownHealth(h)
  const tone = healthTone[health.state]
  const facts: [string, React.ReactNode][] = [["Address", `${h.user ? `${h.user}@` : ""}${address(h)}`]]
  if (h.proxy_jump)
    facts.push([
      "Through",
      jump ? (
        <Link key="jump" href={hostPath(jump.name)} className={factLink}>
          {jump.name}
        </Link>
      ) : (
        h.proxy_jump
      ),
    ])
  facts.push([
    "Key",
    k ? (
      <Link key="key" href={keyPath(k.id)} className={factLink}>
        {k.name}
      </Link>
    ) : h.identity_files?.length ? (
      h.identity_files.map((f) => f.split("/").pop()).join(", ")
    ) : (
      "ssh's default"
    ),
  ])
  if (h.group)
    facts.push([
      "Group",
      <Link key="group" href={`/ssh/hosts?group=${encodeURIComponent(h.group)}`} className={factLink}>
        {h.group}
      </Link>,
    ])
  if (health.checked_at) facts.push(["Checked", timeAgo(health.checked_at)])

  return (
    <>
      <PageHeader
        title={h.name}
        summary={
          <State tone={tone}>
            <span>
              {healthLabel[health.state]}
              {answerMs(health) !== undefined && `, ${answerText(answerMs(health))}`}
              {health.error && <span className="whitespace-normal text-muted-foreground"> {sentence(health.error)}</span>}
              {h.health.via && <span className="whitespace-normal text-muted-foreground">{health === h.health ? `: ferrybox checks only ${h.health.via}, which it is reached through.` : ` This is ${h.health.via}, which it is reached through.`}</span>}
            </span>
          </State>
        }
        actions={
          <>
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button variant="ghost" size="icon" aria-label={`More for ${h.name}`}>
                  <EllipsisIcon />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end" className="w-auto max-w-[min(24rem,calc(100vw-2rem))] min-w-52">
                <DropdownMenuItem onSelect={() => void copySSH(h.name)}>
                  <CopyIcon />
                  <span className="wrap-anywhere">Copy {sshCommand(h.name)}</span>
                </DropdownMenuItem>
                {canSetUp(h) && (
                  <DropdownMenuItem asChild>
                    <Link href={setupPath(h.name)}>
                      <ServerCogIcon />
                      Server setup
                    </Link>
                  </DropdownMenuItem>
                )}
                <DropdownMenuItem asChild>
                  <Link href={withSearch("/timeline", { object: h.name })}>
                    <ScrollTextIcon />
                    What happened
                  </Link>
                </DropdownMenuItem>
                <DropdownMenuSeparator />
                <DropdownMenuItem disabled={!ours} onSelect={() => setEditing((e) => ({ open: true, n: e.n + 1 }))}>
                  <PencilIcon />
                  Edit
                </DropdownMenuItem>
                <DropdownMenuItem variant="destructive" disabled={!ours} onSelect={() => askRemove(h)}>
                  <Trash2Icon />
                  Remove
                </DropdownMenuItem>
                {!ours && <p className="px-2 py-1.5 text-xs text-muted-foreground">In your own config: edit it there.</p>}
              </DropdownMenuContent>
            </DropdownMenu>
            <Button variant="outline" onClick={() => void test()} disabled={checking}>
              {checking ? <Spinner data-icon="inline-start" /> : <PlugZapIcon data-icon="inline-start" />}
              Test login
            </Button>
            <Button variant="outline" onClick={() => void terminals.openHere(h.name)}>
              <PanelBottomIcon data-icon="inline-start" />
              Open here
            </Button>
            <Button onClick={() => void openTerminal(h.name)}>
              <TerminalIcon data-icon="inline-start" />
              Open in terminal
            </Button>
          </>
        }
      />

      {canSetUp(h) && (
        <div data-usage-top className="scroll-mt-20">
          <Segments
            label="What to show"
            value={usage ? "usage" : "overview"}
            options={[
              { id: "overview", name: "Overview" },
              { id: "usage", name: "Usage" },
            ]}
            onPick={(t) => setSearchParams({ tab: t === "usage" ? t : undefined, range: undefined, container: undefined })}
          />
        </div>
      )}
      {usage ? (
        <UsageTab h={h} />
      ) : (
        <>
      {h.uncertain && h.uncertain.length > 0 && (
        <Alert>
          <TriangleAlertIcon />
          <AlertTitle>ssh may read this host differently</AlertTitle>
          <AlertDescription>{h.uncertain.map(sentence).join(" ")}</AlertDescription>
        </Alert>
      )}

      <Facts items={facts} />
      {login && (
        <div className="-mt-2">
          <State tone={login.result === "ok" ? "ok" : "bad"}>
            {loginLabel[login.result]} {timeAgo(login.checked_at)}
          </State>
          {login.message && login.result !== "ok" && <p className="mt-0.5 text-muted-foreground">{sentence(login.message)}</p>}
        </div>
      )}

      {canSetUp(h) && <ServerSetupCard name={h.name} />}
      {canSetUp(h) && <HostMonitoring name={h.name} />}
      {canSetUp(h) && <HostDocker name={h.name} />}
      {/* MOCKUP (T-109) */}
      <HostApps host={h.name} />

      {/* A host behind another is not checked itself, so it has no times. */}
      {!h.proxy_jump && !h.proxy_command && <AnswerChart host={h.name} slow={health.state === "slow"} />}

      <KeysHere host={h.name} on={hostKeys(h, hosts.data?.hosts ?? [], keys.data?.keys ?? [])} onRemove={(x) => fromHost.open(x.key, x.dest)} />
      <HostForwards host={h.name} />
      <HostBackups host={h.name} />
      <HostDrop key={h.name} host={h.name} />
      <Changes kind="host" object={h.name} />

      <Details>
        <Section title="Connection">
          <Field label="Defined in">
            <span className="flex min-w-0 items-center gap-1">
              <span className="truncate font-mono text-xs">
                {h.file}:{h.line}
              </span>
              <CopyButton text={h.file} label="Copy the file's path" what="the path" />
            </span>
          </Field>
          <Field label="Port">{h.port || 22}</Field>
          {h.proxy_command && (
            <Field label="ProxyCommand">
              <code className="font-mono text-xs break-all">{h.proxy_command}</code>
            </Field>
          )}
          {h.container && <Field label="Container">{h.container}</Field>}
          {k && <Field label="Key">{(k.hosts ?? []).includes(h.name) ? "Installed by ferrybox" : "Not installed by ferrybox"}</Field>}
          {k && (
            <Field label="Fingerprint">
              <span className="font-mono text-xs break-all">{k.fingerprint}</span>
            </Field>
          )}
        </Section>
        <Section title="known_hosts" plain>
          <KnownHosts h={h} known={known.data} error={known.error} />
        </Section>
      </Details>

      <Learn page="host" count={1} />
        </>
      )}

      <HostDialog key={editing.n} open={editing.open} editing={h} onOpenChange={(open) => setEditing((e) => ({ ...e, open }))} />
      {confirmDialog}
      {fromHost.dialog}
    </>
  )
}

const factLink = "underline-offset-4 outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring"

// KeysHere lists the ferrybox keys on the host: each is one line in its
// authorized_keys that "Remove from host" takes out again.
function KeysHere({ host, on, onRemove }: { host: string; on: HostKey[]; onRemove: (k: HostKey) => void }) {
  if (on.length === 0) return null
  return (
    <Section plain title="Keys on this host">
      <Table aria-label="Keys on this host" className="border-t">
        <TableBody>
          {on.map((x) => (
            <TableRow key={x.key.id} {...rowLink(keyPath(x.key.id))}>
              <TableCell className="max-w-0 min-w-32 sm:w-1/4">
                <Link href={keyPath(x.key.id)} className="block truncate font-medium underline-offset-4 hover:underline">
                  {x.key.name}
                </Link>
              </TableCell>
              <TableCell className="hidden text-muted-foreground md:table-cell">{typeText(x.key.type, x.key.bits)}</TableCell>
              <TableCell className="hidden text-muted-foreground sm:table-cell" title={x.installed ? undefined : "ferrybox did not put it there: the host's entry names it"}>
                {onHostText(x)}
              </TableCell>
              <TableCell className="w-0 text-right">
                <Button variant="ghost" size="sm" className="text-muted-foreground" onClick={() => onRemove(x)} aria-label={`Remove ${x.key.name} from ${host}`}>
                  <ServerOffIcon data-icon="inline-start" />
                  Remove from host
                </Button>
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
    </Section>
  )
}

// HostBackups lists the backups that are pulled from this host.
function HostBackups({ host }: { host: string }) {
  const pulls = useQuery<{ apps: PullApp[] }>(pullKeys.pulls, { pollMs: 60_000 })
  const schedules = useQuery<{ schedules: Schedule[] }>(pullKeys.schedules, { pollMs: 60_000 })
  const mine = (pulls.data?.apps ?? []).filter((a) => a.host === host)
  if (!mine.length) return null
  const all = schedules.data?.schedules ?? []
  return (
    <Section plain title="Backups">
      <Table aria-label="Backups">
        <TableBody>
          {backupJobs(mine, all.filter((s) => mine.some((a) => a.tenant === s.tenant))).map((j) => {
            const next = all.find((s) => s.tenant === j.app && s.job === j.job)?.next
            const href = pullJobPath(j.app, j.job)
            return (
              <TableRow key={`${j.app}/${j.job}`} {...rowLink(href)}>
                <TableCell>
                  <Link href={href} className="font-medium underline-offset-4 hover:underline">
                    {j.app}/{j.job}
                  </Link>
                </TableCell>
                <TableCell>
                  <State tone={j.tone}>{j.words}</State>
                </TableCell>
                <TableCell className="hidden text-right text-muted-foreground sm:table-cell">{next && `Next ${until(next)}`}</TableCell>
              </TableRow>
            )
          })}
        </TableBody>
      </Table>
    </Section>
  )
}

// newer is the more recent of two login checks.
function newer(a?: LoginCheck, b?: LoginCheck): LoginCheck | undefined {
  if (!a || !b) return a ?? b
  return Date.parse(a.checked_at) >= Date.parse(b.checked_at) ? a : b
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
      {known.entries.length > 0 && (
        <div className="flex flex-col gap-2 text-muted-foreground">
          <p>To stop trusting this host key, run this in a terminal. It backs known_hosts up first, and ssh asks again at the next login.</p>
          <Command text={programLine(`knownhosts rm ${shellWord(h.name)}`)} />
        </div>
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
