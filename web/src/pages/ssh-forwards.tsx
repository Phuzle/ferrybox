import * as React from "react"
import {
  AlertTriangleIcon,
  CableIcon,
  CopyIcon,
  EllipsisIcon,
  ExternalLinkIcon,
  HistoryIcon,
  PlusIcon,
  ScrollTextIcon,
  SearchIcon,
  ShieldAlertIcon,
  Trash2Icon,
} from "lucide-react"
import { toast } from "sonner"

import { HealthDot } from "@/components/health-dot"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import {
  Empty,
  EmptyContent,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "@/components/ui/empty"
import {
  Field,
  FieldDescription,
  FieldError,
  FieldGroup,
  FieldLabel,
  FieldLegend,
  FieldSet,
} from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { Separator } from "@/components/ui/separator"
import { Skeleton } from "@/components/ui/skeleton"
import { Spinner } from "@/components/ui/spinner"
import { Switch } from "@/components/ui/switch"
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table"
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group"
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip"
import { copyText, errorMessage, runAction } from "@/lib/actions"
import type { HostsResponse } from "@/lib/api"
import {
  awsDB,
  awsDBKeys,
  toolInstall,
  type Forward,
  type RemoveForwardConfirm,
} from "@/lib/aws-databases"
import { sentence, timeAgo } from "@/lib/format"
import {
  dashboardRefusal,
  draftCommand,
  draftComplete,
  draftProblems,
  draftWarning,
  emptyDraft,
  forwardHost,
  forwardInWords,
  forwardLocal,
  forwardPath,
  allTunnels,
  forwardsApi,
  forwardsPath,
  forwardsKeys,
  forwardSpec,
  forwardTitle,
  isKubectl,
  isSSHForward,
  isSSM,
  kindLabel,
  sshForwards,
  switchOnRefusal,
  type ForwardDraft,
  type ForwardKind,
} from "@/lib/forwards"
import { hostPath, hostsKeys } from "@/lib/hosts"
import { forwardHref, tunnelHref } from "@/lib/links"
import { Link, navigate, rowLink, setSearchParams, useSearchParam } from "@/lib/router"
import { tunnelWatch } from "@/lib/tunnel-watch"
import { useQuery } from "@/lib/use-query"
import {
  CopyButton,
  forwardHealth,
  forwardLabel,
  shortReason,
} from "@/pages/aws-databases"

// ---- shared with a forward's page and the host page

// useForwards reads the saved forwards (the list the Databases screens
// read too), and toasts how a forward the user just added or switched on
// turned out.
export function useForwards(pollMs = 5_000) {
  const q = useQuery<{ forwards: Forward[] }>(forwardsKeys.list, { pollMs })
  React.useEffect(() => {
    if (!q.data) return
    for (const t of tunnelWatch.settle(q.data.forwards)) {
      toast[t.kind](t.title, { id: `tunnel-${t.id}`, description: t.description })
    }
  }, [q.data])
  return q
}

// stateLabel is a forward's state in words: the databases' labels, with a
// missing program named and a refusal not blamed on AWS for a forward
// that is not AWS's.
export function stateLabel(f: Forward): string {
  if (f.state === "needs-tool") return `${f.needsTool || "A program"} not installed`
  if (f.state === "not-allowed" && f.via !== "ssm") return "Not allowed"
  return forwardLabel[f.state] ?? f.state
}

// ForwardStateBadge is a forward's state in plain sight (as TunnelBadge).
export function ForwardStateBadge({ f }: { f: Forward }) {
  const health = forwardHealth[f.state] ?? "unknown"
  return (
    <Badge variant={health === "down" ? "destructive" : "outline"} className="gap-1.5">
      <HealthDot state={health} />
      {stateLabel(f)}
      {f.retries > 0 && (f.state === "retrying" || f.state === "port-in-use") ? ` (${f.retries})` : ""}
    </Badge>
  )
}

// forwardReason is why a forward is not up, for a short visible line (its
// page has all of it): nothing while it is connected or off.
export function forwardReason(f: Forward): string | undefined {
  if (f.state === "connected" || f.state === "off" || !f.enabled) return undefined
  const tool = toolInstall(f)
  if (tool && f.needsTool) return `${tool.tool} is not installed: ${tool.command}`
  if (f.state === "waiting-for-you") return "ssh asked a question: answer it on Home, or with fbx prompts"
  if (f.lastError) return sentence(shortReason(f.lastError))
  return f.warning ? sentence(f.warning) : undefined
}

// HostCell is a forward's host: a link to the host's page for an ssh
// forward, to its EKS cluster's page for a kubectl port-forward (named by
// the cluster, with the whole context as its title); a forward of another
// kind names its own host.
export function HostCell({ f }: { f: Forward }) {
  if (isKubectl(f)) {
    return (
      <Link href={tunnelHref(f)} className="underline-offset-4 hover:underline" title={`kubectl context ${f.host}`}>
        {forwardHost(f)}
      </Link>
    )
  }
  if (isSSM(f)) {
    return (
      <Link href={tunnelHref(f)} className="underline-offset-4 hover:underline" title={`AWS profile ${f.host}`}>
        {f.host}
      </Link>
    )
  }
  if (!isSSHForward(f)) return <span>{f.host}</span>
  return (
    <Link href={hostPath(f.host)} className="underline-offset-4 hover:underline">
      {f.host}
    </Link>
  )
}

// useForwardControls switches a forward on and off and removes it (with
// the daemon's confirm token), with toasts; dialog is the remove
// confirmation to render.
export function useForwardControls(f: Forward, onRemoved?: () => void) {
  const [busy, setBusy] = React.useState(false)
  const [confirm, setConfirm] = React.useState<RemoveForwardConfirm>()
  const title = forwardTitle(f)
  // A kubectl port-forward says so, and its toasts name its local port as
  // the cluster page's do.
  const noun = isKubectl(f) ? "port-forward" : isSSM(f) ? "tunnel" : "forward"
  const Noun = isKubectl(f) ? "Port-forward" : isSSM(f) ? "Tunnel" : "Forward"
  const askRemove = async () => {
    setBusy(true)
    const r = await runAction(() => awsDB.removeForward(f.id), {
      success: (r) => ("done" in r ? `Removed ${noun} ${title}` : undefined),
      error: `Could not remove ${noun} ${title}`,
      invalidate: awsDBKeys.forwards,
    })
    setBusy(false)
    if (r.ok && "confirm" in r.value) setConfirm(r.value.confirm)
    else if (r.ok) onRemoved?.()
  }
  const remove = async (token: string) => {
    const r = await runAction(() => awsDB.confirmRemoveForward(f.id, token), {
      success: `Removed ${noun} ${title}`,
      error: `Could not remove ${noun} ${title}`,
      invalidate: awsDBKeys.forwards,
    })
    tunnelWatch.forget(f.id)
    if (r.ok) onRemoved?.()
  }
  const flip = async (on: boolean) => {
    setBusy(true)
    const r = await runAction(() => awsDB.switchForward(f.id, on), {
      success: on
        ? { title: `Switching ${noun} ${title} on`, description: "It says here when it is connected." }
        : `${Noun} ${title} switched off`,
      error: `Could not switch ${noun} ${title} ${on ? "on" : "off"}`,
      invalidate: [awsDBKeys.forwards, awsDBKeys.history(f.id)],
    })
    if (r.ok && on) tunnelWatch.expect(f.id, isKubectl(f) ? `localhost:${f.bindPort}` : title)
    if (!on) tunnelWatch.forget(f.id)
    setBusy(false)
  }
  const dialog = (
    <RemoveForwardDialog confirm={confirm} f={f} onRemove={remove} onClose={() => setConfirm(undefined)} />
  )
  return { busy, flip, askRemove, dialog }
}

// RemoveForwardDialog asks before a forward goes; yes sends the daemon's
// one-use token back (good for 2 minutes and for this forward only).
function RemoveForwardDialog({
  confirm,
  f,
  onRemove,
  onClose,
}: {
  confirm?: RemoveForwardConfirm
  f: Forward
  onRemove: (token: string) => Promise<void>
  onClose: () => void
}) {
  const [busy, setBusy] = React.useState(false)
  return (
    <AlertDialog open={!!confirm} onOpenChange={(o) => !o && !busy && onClose()}>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>
            Remove {isKubectl(f) ? "port-forward" : "forward"} {forwardTitle(f)}?
          </AlertDialogTitle>
          <AlertDialogDescription>
            ferrybox stops it and forgets it: {forwardInWords(confirm?.forward ?? f)} ends, with its history and log.
            Connections through it drop.
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel disabled={busy}>Cancel</AlertDialogCancel>
          <AlertDialogAction
            variant="destructive"
            disabled={busy}
            onClick={(e) => {
              e.preventDefault()
              if (!confirm) return
              setBusy(true)
              onRemove(confirm.confirm).finally(() => {
                setBusy(false)
                onClose()
              })
            }}
          >
            {busy && <Spinner data-icon="inline-start" />}
            Remove
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}

// ForwardSwitch is a forward's on/off switch; switching on what the
// dashboard may not open (-R, public) is the CLI's, and says so.
export function ForwardSwitch({ f, busy, flip }: { f: Forward; busy: boolean; flip: (on: boolean) => void }) {
  const refusal = !f.enabled ? switchOnRefusal(f) : undefined
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <span className="inline-flex">
          <Switch
            checked={f.enabled}
            disabled={busy || !!refusal}
            onCheckedChange={flip}
            aria-label={`Forward ${forwardTitle(f)} ${f.enabled ? "on" : "off"}`}
          />
        </span>
      </TooltipTrigger>
      <TooltipContent className="max-w-72">
        {refusal ?? (f.enabled ? "Switch the forward off" : "Switch the forward on")}
      </TooltipContent>
    </Tooltip>
  )
}

// ---- the list (/tunnels)

type KindFilter = "all" | "L" | "R" | "D" | "ssm" | "kubectl" | "other"

const kindOf = (f: Forward): KindFilter =>
  isSSM(f)
    ? "ssm"
    : isKubectl(f)
      ? "kubectl"
      : isSSHForward(f) && (f.kind === "L" || f.kind === "R" || f.kind === "D")
        ? f.kind
        : "other"

// SSHForwardsPage is the Tunnels page (/tunnels): every saved forward in
// one list, ssh's -L, -R and -D (T-80), SSM tunnels to AWS databases
// (their rows open the database's page), kubectl port-forwards (T-54),
// and kinds this dashboard does not know yet, each with its state, switch
// and menu.
export function SSHForwardsPage() {
  const forwards = useForwards()
  const [query, setQuery] = React.useState("")
  const [kind, setKind] = React.useState<KindFilter>("all")
  const [dialog, setDialog] = React.useState<{ open: boolean; host?: string; n: number }>({ open: false, n: 0 })

  // ?new=1 opens the New forward dialog (the command box's action);
  // &host= picks the host.
  const asked = useSearchParam("new")
  const askedHost = useSearchParam("host")
  const [seen, setSeen] = React.useState<string>()
  if (asked !== seen) {
    setSeen(asked)
    if (asked) setDialog((d) => ({ open: true, host: askedHost, n: d.n + 1 }))
  }
  React.useEffect(() => {
    if (asked) setSearchParams({ new: undefined, host: undefined }, { replace: true })
  }, [asked])

  const all = React.useMemo(() => allTunnels(forwards.data?.forwards), [forwards.data])
  const rows = React.useMemo(() => {
    const q = query.trim().toLowerCase()
    return all
      .filter((f) => kind === "all" || kindOf(f) === kind)
      .filter(
        (f) =>
          !q ||
          [f.host, forwardInWords(f), forwardSpec(f), f.targetHost ?? "", stateLabel(f), f.via ?? "", f.resource ?? ""].some((v) =>
            v.toLowerCase().includes(q)
          )
      )
  }, [all, query, kind])
  const count = (k: KindFilter) => all.filter((f) => kindOf(f) === k).length
  const openNew = () => setDialog((d) => ({ open: true, host: undefined, n: d.n + 1 }))

  return (
    <div className="flex flex-col gap-6">
      <header className="flex flex-wrap items-end justify-between gap-4">
        <div className="flex flex-col gap-1">
          <h1 className="text-3xl font-semibold tracking-tight">Tunnels</h1>
          <p className="text-muted-foreground">
            Every tunnel ferrybox keeps up, reconnecting when it drops: ssh forwards, tunnels to AWS databases through SSM, and kubectl
            port-forwards. Open a database tunnel from its{" "}
            <Link href="/aws/databases" className="underline underline-offset-4">
              database
            </Link>
            , a port-forward from its{" "}
            <Link href="/aws/clusters" className="underline underline-offset-4">
              cluster
            </Link>
            .
          </p>
        </div>
        <Button onClick={openNew}>
          <PlusIcon data-icon="inline-start" />
          New forward
        </Button>
      </header>

      {forwards.data && forwards.error && (
        <Alert variant="destructive">
          <AlertTriangleIcon />
          <AlertTitle>The list may be out of date</AlertTitle>
          <AlertDescription>{sentence(errorMessage(forwards.error))}</AlertDescription>
        </Alert>
      )}

      {!forwards.data ? (
        forwards.error ? (
          <Alert variant="destructive">
            <AlertTriangleIcon />
            <AlertTitle>Could not read the tunnels</AlertTitle>
            <AlertDescription>
              {sentence(errorMessage(forwards.error))} fbx forwards ls lists them in a terminal.
            </AlertDescription>
          </Alert>
        ) : (
          <Skeleton className="h-48 w-full" />
        )
      ) : all.length === 0 ? (
        <Empty className="border border-dashed">
          <EmptyHeader>
            <EmptyMedia variant="icon">
              <CableIcon />
            </EmptyMedia>
            <EmptyTitle>No tunnels yet</EmptyTitle>
            <EmptyDescription>
              A tunnel makes a port on this Mac reach one on a server, an AWS database or a Kubernetes service, and ferrybox
              keeps it up. Add an ssh forward here (or fbx forwards add web -L 8080:localhost:80), a database tunnel from
              its database&apos;s page, a port-forward from its cluster&apos;s.
            </EmptyDescription>
          </EmptyHeader>
          <EmptyContent>
            <Button onClick={openNew}>
              <PlusIcon data-icon="inline-start" />
              New forward
            </Button>
          </EmptyContent>
        </Empty>
      ) : (
        <div className="flex flex-col gap-4">
          <div className="flex flex-wrap items-center gap-2">
            <div className="relative min-w-48 flex-1">
              <SearchIcon className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" />
              <Input
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                placeholder="Search host, port, address or state"
                className="pl-8"
                aria-label="Search tunnels"
              />
            </div>
            <ToggleGroup
              type="single"
              variant="outline"
              size="sm"
              value={kind}
              onValueChange={(v) => v && setKind(v as KindFilter)}
              aria-label="Which kind"
            >
              <ToggleGroupItem value="all">All {all.length}</ToggleGroupItem>
              <ToggleGroupItem value="L">Local {count("L")}</ToggleGroupItem>
              <ToggleGroupItem value="R">Remote {count("R")}</ToggleGroupItem>
              <ToggleGroupItem value="D">SOCKS {count("D")}</ToggleGroupItem>
              {count("ssm") > 0 && <ToggleGroupItem value="ssm">Database {count("ssm")}</ToggleGroupItem>}
              {count("kubectl") > 0 && <ToggleGroupItem value="kubectl">kubectl {count("kubectl")}</ToggleGroupItem>}
              {count("other") > 0 && <ToggleGroupItem value="other">Other {count("other")}</ToggleGroupItem>}
            </ToggleGroup>
          </div>
          {rows.length === 0 ? (
            <p className="text-sm text-muted-foreground">No tunnel matches.</p>
          ) : (
            <div className="rounded-lg border">
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>Tunnel</TableHead>
                    <TableHead className="hidden xl:table-cell">Host</TableHead>
                    <TableHead className="hidden sm:table-cell">Kind</TableHead>
                    <TableHead>State</TableHead>
                    <TableHead className="hidden xl:table-cell">Since</TableHead>
                    <TableHead className="hidden 2xl:table-cell">Retries</TableHead>
                    <TableHead className="hidden 2xl:table-cell">Last error</TableHead>
                    <TableHead className="text-right">
                      <span className="sr-only">On, and actions</span>
                    </TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {rows.map((f) => (
                    <ForwardRow key={f.id} f={f} />
                  ))}
                </TableBody>
              </Table>
            </div>
          )}
        </div>
      )}

      <NewForwardDialog
        key={dialog.n}
        open={dialog.open}
        host={dialog.host}
        onOpenChange={(open) => setDialog((d) => ({ ...d, open }))}
      />
    </div>
  )
}

function ForwardRow({ f }: { f: Forward }) {
  const { busy, flip, askRemove, dialog } = useForwardControls(f)
  // An SSM tunnel's page is its database's (with its log and history).
  const href = forwardHref(f)
  const reason = forwardReason(f)
  const local = forwardLocal(f)
  return (
    <TableRow {...rowLink(href)}>
      <TableCell className="max-w-[50vw] min-w-44 whitespace-normal lg:max-w-xs">
        <Link href={href} className="font-medium underline-offset-4 hover:underline">
          {forwardInWords(f)}
        </Link>
        <span className="block truncate font-mono text-xs text-muted-foreground" title={forwardSpec(f)}>
          {forwardSpec(f)}
          <span className="xl:hidden"> · {forwardHost(f)}</span>
        </span>
      </TableCell>
      <TableCell className="hidden xl:table-cell">
        <HostCell f={f} />
      </TableCell>
      <TableCell className="hidden sm:table-cell">
        <Badge variant={isSSHForward(f) ? "outline" : "secondary"}>{kindLabel(f)}</Badge>
      </TableCell>
      <TableCell className="whitespace-normal">
        <span className="flex flex-col items-start gap-1">
          <ForwardStateBadge f={f} />
          {reason && (
            <span className={`block max-w-56 truncate text-xs 2xl:hidden ${f.lastError ? "text-destructive" : "text-muted-foreground"}`} title={reason}>
              {reason}
            </span>
          )}
        </span>
      </TableCell>
      <TableCell className="hidden whitespace-nowrap text-muted-foreground xl:table-cell">
        {f.since ? timeAgo(f.since) : "-"}
      </TableCell>
      <TableCell className="hidden text-muted-foreground tabular-nums 2xl:table-cell">{f.retries || "-"}</TableCell>
      <TableCell className="hidden max-w-64 2xl:table-cell">
        {f.lastError ? (
          <span
            className={`block truncate text-xs ${f.state === "connected" || !f.enabled ? "text-muted-foreground" : "text-destructive"}`}
            title={f.lastError}
          >
            {sentence(shortReason(f.lastError))}
          </span>
        ) : (
          <span className="text-muted-foreground">-</span>
        )}
      </TableCell>
      <TableCell>
        <div className="flex items-center justify-end gap-1">
          <ForwardSwitch f={f} busy={busy} flip={flip} />
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button variant="ghost" size="icon-sm" aria-label={`More for forward ${forwardTitle(f)}`}>
                <EllipsisIcon />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end" className="w-auto max-w-64 min-w-48">
              <DropdownMenuGroup>
                <DropdownMenuItem onSelect={() => navigate(href)}>
                  <ExternalLinkIcon />
                  Open
                </DropdownMenuItem>
                <DropdownMenuItem onSelect={() => navigate(`${href}#log`)}>
                  <ScrollTextIcon />
                  Log
                </DropdownMenuItem>
                <DropdownMenuItem onSelect={() => navigate(`${href}#history`)}>
                  <HistoryIcon />
                  Connection history
                </DropdownMenuItem>
                {local && (
                  <DropdownMenuItem onSelect={() => void copyText(local, "the local address")}>
                    <CopyIcon />
                    Copy {local}
                  </DropdownMenuItem>
                )}
              </DropdownMenuGroup>
              <DropdownMenuSeparator />
              <DropdownMenuGroup>
                <DropdownMenuItem variant="destructive" disabled={busy} onSelect={() => void askRemove()}>
                  <Trash2Icon />
                  Remove
                </DropdownMenuItem>
              </DropdownMenuGroup>
            </DropdownMenuContent>
          </DropdownMenu>
        </div>
        {dialog}
      </TableCell>
    </TableRow>
  )
}

// ---- the New forward dialog

const kindHelp: Record<ForwardKind, string> = {
  L: "A port on this Mac that reaches an address as the server sees it (ssh -L).",
  R: "A port on the server that reaches an address as this Mac sees it (ssh -R).",
  D: "A SOCKS proxy on this Mac whose connections go out from the server (ssh -D).",
}

// NewForwardDialog writes a forward (host, kind, ports and addresses),
// checks it as the daemon will, shows it in words and as the `fbx
// forwards add` it equals, and saves it. What the dashboard may not add
// (-R, a public bind address) keeps the command to copy instead.
export function NewForwardDialog({
  open,
  onOpenChange,
  host,
  onCreated,
}: {
  open: boolean
  onOpenChange: (open: boolean) => void
  host?: string
  onCreated?: (f: Forward) => void
}) {
  const hosts = useQuery<HostsResponse>(hostsKeys.list)
  const forwards = useQuery<{ forwards: Forward[] }>(forwardsKeys.list)
  const names = React.useMemo(
    () => [...new Set((hosts.data?.hosts ?? []).filter((h) => !h.shadowed).map((h) => h.name))].sort(),
    [hosts.data]
  )
  const [d, setD] = React.useState<ForwardDraft>(() => emptyDraft(host ?? ""))
  const [busy, setBusy] = React.useState(false)
  const [error, setError] = React.useState<string>()
  const set = (p: Partial<ForwardDraft>) => {
    setError(undefined)
    setD((x) => ({ ...x, ...p }))
  }
  const problems = draftProblems(d)
  const refusal = dashboardRefusal(d)
  const warning = draftWarning(d)
  const complete = draftComplete(d)
  const port = Number(d.bindPort)
  const clash =
    d.kind !== "R" && port > 0
      ? (forwards.data?.forwards ?? []).find((f) => f.enabled && f.kind !== "R" && f.bindPort === port)
      : undefined
  const words = complete
    ? forwardInWords({
        host: d.host,
        kind: d.kind,
        bindAddr: d.bindAddr.trim(),
        bindPort: port,
        targetHost: d.targetHost.trim(),
        targetPort: Number(d.targetPort),
      })
    : undefined
  const command = draftCommand(d)
  const here = d.kind === "R" ? (d.host || "the server") : "this Mac"
  const there = d.kind === "R" ? "this Mac" : d.host || "the server"

  const submit = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!complete || refusal || busy) return
    setBusy(true)
    setError(undefined)
    const r = await runAction(() => forwardsApi.add(d), {
      success: (res) => ({
        title: `Saved forward ${forwardTitle(res.forward)}`,
        description: res.warning ? sentence(res.warning) : forwardInWords(res.forward),
      }),
      error: "The forward was not saved",
      invalidate: forwardsKeys.list,
      quiet: true,
    })
    setBusy(false)
    if (!r.ok) {
      setError(sentence(errorMessage(r.error)))
      return
    }
    tunnelWatch.expect(r.value.forward.id, forwardTitle(r.value.forward))
    onOpenChange(false)
    onCreated?.(r.value.forward)
  }

  return (
    <Dialog open={open} onOpenChange={(o) => !busy && onOpenChange(o)}>
      <DialogContent className="max-h-[calc(100svh-2rem)] overflow-y-auto sm:max-w-lg">
        <form onSubmit={submit} className="flex flex-col gap-6">
          <DialogHeader>
            <DialogTitle>New forward</DialogTitle>
            <DialogDescription>ferrybox runs it with ssh and keeps it up, reconnecting when it drops.</DialogDescription>
          </DialogHeader>
          <FieldGroup>
            <Field data-invalid={!!problems.host || undefined}>
              <FieldLabel htmlFor="fwd-host">Host</FieldLabel>
              {names.length === 0 && hosts.data ? (
                <FieldDescription>
                  No hosts yet:{" "}
                  <Link href="/ssh/hosts?new=1" className="underline underline-offset-4" onClick={() => onOpenChange(false)}>
                    add one
                  </Link>{" "}
                  first.
                </FieldDescription>
              ) : (
                <Select value={d.host || undefined} onValueChange={(v) => set({ host: v })}>
                  <SelectTrigger id="fwd-host" className="w-full">
                    <SelectValue placeholder={hosts.data ? "Pick a host" : "Loading hosts…"} />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectGroup>
                      {(d.host && !names.includes(d.host) ? [d.host, ...names] : names).map((n) => (
                        <SelectItem key={n} value={n}>
                          {n}
                        </SelectItem>
                      ))}
                    </SelectGroup>
                  </SelectContent>
                </Select>
              )}
              {problems.host ? <FieldError>{problems.host}</FieldError> : <FieldDescription>The ssh host it runs through.</FieldDescription>}
            </Field>

            <Field>
              <FieldLabel id="fwd-kind-label">Kind</FieldLabel>
              <ToggleGroup
                type="single"
                variant="outline"
                value={d.kind}
                onValueChange={(v) => v && set({ kind: v as ForwardKind })}
                aria-labelledby="fwd-kind-label"
                className="w-full"
              >
                <ToggleGroupItem value="L" className="flex-1">
                  Local <span className="font-mono text-xs text-muted-foreground">-L</span>
                </ToggleGroupItem>
                <ToggleGroupItem value="R" className="flex-1">
                  Remote <span className="font-mono text-xs text-muted-foreground">-R</span>
                </ToggleGroupItem>
                <ToggleGroupItem value="D" className="flex-1">
                  SOCKS <span className="font-mono text-xs text-muted-foreground">-D</span>
                </ToggleGroupItem>
              </ToggleGroup>
              <FieldDescription>{kindHelp[d.kind]}</FieldDescription>
            </Field>

            <FieldSet>
              <FieldLegend variant="label">Listen on {here}</FieldLegend>
              <div className="grid grid-cols-[minmax(0,1fr)_7rem] gap-3">
                <Field data-invalid={!!problems.bindAddr || undefined}>
                  <FieldLabel htmlFor="fwd-bind" className="text-xs text-muted-foreground">
                    Address
                  </FieldLabel>
                  <Input
                    id="fwd-bind"
                    value={d.bindAddr}
                    onChange={(e) => set({ bindAddr: e.target.value })}
                    placeholder="localhost"
                    autoComplete="off"
                    spellCheck={false}
                    aria-invalid={!!problems.bindAddr || undefined}
                  />
                </Field>
                <Field data-invalid={!!problems.bindPort || undefined}>
                  <FieldLabel htmlFor="fwd-port" className="text-xs text-muted-foreground">
                    Port
                  </FieldLabel>
                  <Input
                    id="fwd-port"
                    value={d.bindPort}
                    onChange={(e) => set({ bindPort: e.target.value })}
                    placeholder={d.kind === "D" ? "1080" : d.targetPort || "8080"}
                    inputMode="numeric"
                    autoComplete="off"
                    aria-invalid={!!problems.bindPort || undefined}
                  />
                </Field>
              </div>
              {problems.bindAddr && <FieldError>{problems.bindAddr}</FieldError>}
              {problems.bindPort && <FieldError>{problems.bindPort}</FieldError>}
              {!problems.bindAddr && !problems.bindPort && (
                <FieldDescription>
                  {d.kind === "R"
                    ? "Empty is the server's loopback; 0 lets the server pick the port."
                    : "Empty is localhost: only this Mac can connect."}
                  {clash && ` Forward ${forwardTitle(clash)} already uses ${port}.`}
                </FieldDescription>
              )}
            </FieldSet>

            {d.kind !== "D" && (
              <FieldSet>
                <FieldLegend variant="label">Connect to, as {there} sees it</FieldLegend>
                <div className="grid grid-cols-[minmax(0,1fr)_7rem] gap-3">
                  <Field data-invalid={!!problems.targetHost || undefined}>
                    <FieldLabel htmlFor="fwd-target" className="text-xs text-muted-foreground">
                      Address
                    </FieldLabel>
                    <Input
                      id="fwd-target"
                      value={d.targetHost}
                      onChange={(e) => set({ targetHost: e.target.value })}
                      placeholder="localhost"
                      autoComplete="off"
                      spellCheck={false}
                      aria-invalid={!!problems.targetHost || undefined}
                    />
                  </Field>
                  <Field data-invalid={!!problems.targetPort || undefined}>
                    <FieldLabel htmlFor="fwd-target-port" className="text-xs text-muted-foreground">
                      Port
                    </FieldLabel>
                    <Input
                      id="fwd-target-port"
                      value={d.targetPort}
                      onChange={(e) => set({ targetPort: e.target.value })}
                      placeholder="5432"
                      inputMode="numeric"
                      autoComplete="off"
                      aria-invalid={!!problems.targetPort || undefined}
                    />
                  </Field>
                </div>
                {problems.targetHost && <FieldError>{problems.targetHost}</FieldError>}
                {problems.targetPort && <FieldError>{problems.targetPort}</FieldError>}
                {!problems.targetHost && !problems.targetPort && (
                  <FieldDescription>
                    localhost is {there} itself; a name or address is looked up from {there}.
                  </FieldDescription>
                )}
              </FieldSet>
            )}
          </FieldGroup>

          {warning && (
            <Alert>
              <ShieldAlertIcon />
              <AlertTitle>Other machines can connect</AlertTitle>
              <AlertDescription>{warning}</AlertDescription>
            </Alert>
          )}
          {refusal && <p className="text-sm text-muted-foreground">{refusal}</p>}

          <div className="flex flex-col gap-2 rounded-lg border bg-muted/40 p-3">
            {words && <p className="text-sm">{words}</p>}
            <div className="flex items-center gap-1">
              <code className="min-w-0 flex-1 font-mono text-xs break-all">{command}</code>
              <CopyButton text={command} label="Copy the command" what="the command" />
            </div>
            <p className="text-xs text-muted-foreground">The same forward from a terminal.</p>
          </div>

          {error && (
            <Alert variant="destructive">
              <AlertTriangleIcon />
              <AlertTitle>The forward was not saved</AlertTitle>
              <AlertDescription>{error}</AlertDescription>
            </Alert>
          )}

          <DialogFooter>
            <Button type="button" variant="outline" disabled={busy} onClick={() => onOpenChange(false)}>
              Cancel
            </Button>
            {refusal ? (
              <Button type="button" onClick={() => void copyText(command, "the command")}>
                <CopyIcon data-icon="inline-start" />
                Copy the command
              </Button>
            ) : (
              <Button type="submit" disabled={!complete || busy}>
                {busy ? <Spinner data-icon="inline-start" /> : <PlusIcon data-icon="inline-start" />}
                Save forward
              </Button>
            )}
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

// ---- a host's forwards (on /ssh/hosts/:name)

// HostForwards lists the forwards through one host, each linking its page,
// with New forward for this host.
export function HostForwards({ host }: { host: string }) {
  const forwards = useForwards(15_000)
  const [dialog, setDialog] = React.useState({ open: false, n: 0 })
  const mine = sshForwards(forwards.data?.forwards).filter((f) => isSSHForward(f) && f.host === host)
  return (
    <section className="flex flex-col gap-3" aria-label="Forwards">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 className="text-lg font-semibold tracking-tight">Forwards</h2>
        <div className="flex items-center gap-2">
          {mine.length > 0 && (
            <Button size="sm" variant="ghost" asChild>
              <Link href={forwardsPath}>All forwards</Link>
            </Button>
          )}
          <Button size="sm" variant="outline" onClick={() => setDialog((d) => ({ open: true, n: d.n + 1 }))}>
            <PlusIcon data-icon="inline-start" />
            New forward
          </Button>
        </div>
      </div>
      <Separator />
      {forwards.error && !forwards.data ? (
        <p className="text-sm text-muted-foreground">Forwards could not be read: {errorMessage(forwards.error)}</p>
      ) : !forwards.data ? (
        <Skeleton className="h-16 w-full" />
      ) : mine.length === 0 ? (
        <p className="text-sm text-muted-foreground">
          No forwards through {host}. New forward adds one, or from a terminal:{" "}
          <code className="font-mono text-xs">fbx forwards add {host} -L 8080:localhost:80</code>.
        </p>
      ) : (
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>Forward</TableHead>
              <TableHead>State</TableHead>
              <TableHead className="hidden sm:table-cell">Since</TableHead>
              <TableHead className="text-right">
                <span className="sr-only">On</span>
              </TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {mine.map((f) => (
              <HostForwardRow key={f.id} f={f} />
            ))}
          </TableBody>
        </Table>
      )}
      <NewForwardDialog
        key={dialog.n}
        open={dialog.open}
        host={host}
        onOpenChange={(open) => setDialog((d) => ({ ...d, open }))}
      />
    </section>
  )
}

function HostForwardRow({ f }: { f: Forward }) {
  const { busy, flip } = useForwardControls(f)
  const href = forwardPath(f.id)
  const reason = forwardReason(f)
  return (
    <TableRow {...rowLink(href)}>
      <TableCell className="whitespace-normal">
        <Link href={href} className="underline-offset-4 hover:underline">
          {forwardInWords(f)}
        </Link>
        <span className="block font-mono text-xs text-muted-foreground">{forwardSpec(f)}</span>
      </TableCell>
      <TableCell className="whitespace-normal">
        <ForwardStateBadge f={f} />
        {reason && (
          <span className={`block max-w-64 truncate text-xs ${f.lastError ? "text-destructive" : "text-muted-foreground"}`} title={reason}>
            {reason}
          </span>
        )}
      </TableCell>
      <TableCell className="hidden text-muted-foreground sm:table-cell">{f.since ? timeAgo(f.since) : ""}</TableCell>
      <TableCell className="text-right">
        <ForwardSwitch f={f} busy={busy} flip={flip} />
      </TableCell>
    </TableRow>
  )
}
