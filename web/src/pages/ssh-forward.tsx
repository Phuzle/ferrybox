import * as React from "react"
import {
  AlertTriangleIcon,
  ArrowLeftIcon,
  CableIcon,
  DatabaseIcon,
  MessageCircleQuestionIcon,
  PowerIcon,
  PowerOffIcon,
  RefreshCwIcon,
  Trash2Icon,
} from "lucide-react"

import { HistorySection, LogSection, nextTry } from "@/components/forward-sections"
import { Field, Section } from "@/components/page"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import {
  Empty,
  EmptyContent,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "@/components/ui/empty"
import { Skeleton } from "@/components/ui/skeleton"
import { Spinner } from "@/components/ui/spinner"
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip"
import { errorMessage } from "@/lib/actions"
import { toolInstall, type Forward } from "@/lib/aws-databases"
import { sentence, timeAgo } from "@/lib/format"
import {
  findForward,
  forwardInWords,
  forwardLocal,
  forwardsPath,
  forwardSpec,
  forwardTitle,
  isKubectl,
  isLoopback,
  isSSHForward,
  kindFlag,
  kindLabel,
  kubectlTarget,
  switchOnRefusal,
} from "@/lib/forwards"
import { tunnelHref } from "@/lib/links"
import { Link, navigate } from "@/lib/router"
import { CopyButton } from "@/pages/aws-databases"
import { ForwardStateBadge, HostCell, useForwardControls, useForwards } from "@/pages/ssh-forwards"

// SSHForwardPage is one forward's own page (/tunnels/:id, T-80): what
// it does, its state with the reason in plain sight, its controls, and its
// connection history and live log (the parts a database's tunnel page
// shows, components/forward-sections).
export function SSHForwardPage({ id }: { id: string }) {
  const forwards = useForwards()
  const f = findForward(forwards.data?.forwards, id)
  useScrollToHash(!!f)

  if (!forwards.data) {
    return forwards.error ? (
      <Alert variant="destructive">
        <AlertTriangleIcon />
        <AlertTitle>Could not read the forwards</AlertTitle>
        <AlertDescription>{sentence(errorMessage(forwards.error))}</AlertDescription>
      </Alert>
    ) : (
      <div className="flex flex-col gap-4">
        <Skeleton className="h-10 w-64" />
        <Skeleton className="h-48 w-full" />
      </div>
    )
  }
  if (!f) {
    return (
      <Empty className="flex-1">
        <EmptyHeader>
          <EmptyMedia variant="icon">
            <CableIcon />
          </EmptyMedia>
          <EmptyTitle>No forward {id}</EmptyTitle>
          <EmptyDescription>ferrybox has no saved forward with that number. It may have been removed.</EmptyDescription>
        </EmptyHeader>
        <EmptyContent>
          <Button variant="outline" asChild>
            <Link href={forwardsPath}>
              <ArrowLeftIcon data-icon="inline-start" />
              All forwards
            </Link>
          </Button>
        </EmptyContent>
      </Empty>
    )
  }
  if (f.via === "ssm") {
    // An SSM tunnel's page is its database's.
    return (
      <Empty className="flex-1">
        <EmptyHeader>
          <EmptyMedia variant="icon">
            <DatabaseIcon />
          </EmptyMedia>
          <EmptyTitle>Forward {id} is a tunnel to an AWS database</EmptyTitle>
          <EmptyDescription>Its state, history and log are on the database's page.</EmptyDescription>
        </EmptyHeader>
        <EmptyContent>
          <Button asChild>
            <Link href={tunnelHref(f)}>Open the database</Link>
          </Button>
        </EmptyContent>
      </Empty>
    )
  }
  return <ForwardDetail key={f.id} f={f} />
}

// useScrollToHash scrolls to #log or #history (the list's row menu) once
// the page has them.
function useScrollToHash(ready: boolean) {
  React.useEffect(() => {
    if (!ready) return
    const hash = window.location.hash.slice(1)
    if (hash) document.getElementById(hash)?.scrollIntoView({ block: "start" })
  }, [ready])
}

function ForwardDetail({ f }: { f: Forward }) {
  const { busy, flip, askRemove, dialog } = useForwardControls(f, () => navigate(forwardsPath))
  const local = forwardLocal(f)
  const refusal = !f.enabled ? switchOnRefusal(f) : undefined
  const halted = f.state === "not-allowed" || f.state === "needs-tool"
  const ssh = isSSHForward(f)
  const kubectl = isKubectl(f)
  // A kubectl port-forward says so (T-54): "port-forward", kubectl's
  // syntax, its context and namespace, and its cluster's page.
  const noun = kubectl ? "port-forward" : "forward"
  const flag = kubectl ? "" : kindFlag(f.kind)
  const command = ssh && flag ? `fbx forwards add ${f.host} ${forwardSpec(f)}${f.public ? " -public" : ""}` : undefined
  const listensOn = f.kind === "R" ? `${f.host} (the server)` : "this Mac"

  return (
    <div className="flex max-w-4xl flex-col gap-8">
      <header className="flex flex-wrap items-start justify-between gap-4">
        <div className="flex min-w-0 flex-col gap-1">
          <div className="flex flex-wrap items-center gap-2">
            <h1 className="truncate page-title">{forwardTitle(f)}</h1>
            <Badge variant={ssh ? "outline" : "secondary"}>{kindLabel(f)}</Badge>
            {f.public && <Badge variant="destructive">public</Badge>}
          </div>
          <p className="text-muted-foreground">{forwardInWords(f)}</p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Tooltip>
            <TooltipTrigger asChild>
              <span className="inline-flex">
                <Button variant={f.enabled ? "outline" : "default"} disabled={busy || !!refusal} onClick={() => void flip(!f.enabled)}>
                  {busy ? (
                    <Spinner data-icon="inline-start" />
                  ) : f.enabled ? (
                    <PowerOffIcon data-icon="inline-start" />
                  ) : (
                    <PowerIcon data-icon="inline-start" />
                  )}
                  {f.enabled ? "Switch off" : "Switch on"}
                </Button>
              </span>
            </TooltipTrigger>
            <TooltipContent className="max-w-72">
              {refusal ?? (f.enabled ? "ferrybox stops it and does not start it again" : "ferrybox starts it and keeps it up")}
            </TooltipContent>
          </Tooltip>
          {(halted || f.state === "retrying" || f.state === "port-in-use") && f.enabled && (
            <Button variant="outline" disabled={busy} onClick={() => void flip(true)}>
              <RefreshCwIcon data-icon="inline-start" />
              Try again
            </Button>
          )}
          <Button variant="outline" className="text-destructive" disabled={busy} onClick={() => void askRemove()}>
            <Trash2Icon data-icon="inline-start" />
            Remove
          </Button>
        </div>
      </header>

      {f.state === "waiting-for-you" && (
        <Alert>
          <MessageCircleQuestionIcon />
          <AlertTitle>ssh is waiting for an answer</AlertTitle>
          <AlertDescription>
            <p>
              It asked a question (a password, a passphrase or a new host key) and waits. Answer it on{" "}
              <Link href="/" className="underline underline-offset-4">
                Home
              </Link>
              , or with fbx prompts in a terminal.
            </p>
          </AlertDescription>
        </Alert>
      )}
      <ToolAlert f={f} busy={busy} onRetry={() => void flip(true)} />

      <Section title="Forward">
        {kubectl ? (
          <>
            <Field label="Cluster">
              <HostCell f={f} />
              {f.awsProfile && <span className="text-muted-foreground"> · AWS profile {f.awsProfile}</span>}
            </Field>
            <Field label="Context">
              <span className="font-mono text-xs break-all">{f.host}</span>
            </Field>
          </>
        ) : (
          <Field label="Host">
            <HostCell f={f} />
            {!ssh && <span className="text-muted-foreground"> · through {f.via}</span>}
          </Field>
        )}
        <Field label="Kind">
          {kindLabel(f)}
          {flag && <span className="font-mono text-xs text-muted-foreground"> ({flag})</span>}
        </Field>
        <Field label="Listens on">
          <span className="font-mono text-xs">
            {f.bindAddr || (f.kind === "R" ? "the server's loopback" : "localhost")}:
            {f.kind === "R" && f.bindPort === 0 ? "a port the server picks" : f.bindPort}
          </span>
          <span className="text-muted-foreground"> on {listensOn}</span>
          {!isLoopback(f.bindAddr) && (
            <span className="block text-xs text-destructive">Other machines that reach {listensOn} can connect.</span>
          )}
        </Field>
        {kubectl && (
          <Field label="Connects to">
            <span className="font-mono text-xs">{kubectlTarget(f)}</span>
            {!f.namespace && <span className="text-muted-foreground"> (the context&apos;s namespace)</span>}
          </Field>
        )}
        {!kubectl && f.kind !== "D" && f.targetHost && (
          <Field label="Connects to">
            <span className="font-mono text-xs">
              {f.targetHost}:{f.targetPort}
            </span>
            <span className="text-muted-foreground"> as {f.kind === "R" ? "this Mac" : f.host} sees it</span>
          </Field>
        )}
        {local && (
          <Field label={f.kind === "D" ? "SOCKS proxy" : "Local address"}>
            <span className="flex items-center gap-1">
              <span className="font-mono text-xs">{local}</span>
              <CopyButton text={local} label="Copy the local address" what="the local address" />
            </span>
          </Field>
        )}
        <Field label={kubectl ? "kubectl" : "ssh"}>
          <span className="font-mono text-xs">
            {kubectl ? `kubectl port-forward ${forwardSpec(f)}` : forwardSpec(f)}
          </span>
        </Field>
        {command && (
          <Field label="From a terminal">
            <span className="flex min-w-0 items-center gap-1">
              <code className="truncate rounded-md bg-muted px-2 py-1 font-mono text-xs">{command}</code>
              <CopyButton text={command} label="Copy the command" what="the command" />
            </span>
            <span className="block text-xs text-muted-foreground">
              Saves the same forward; fbx forwards log {f.id} -f follows its log.
            </span>
          </Field>
        )}
        <Field label="Saved">{f.created ? timeAgo(f.created) : <span className="text-muted-foreground">unknown</span>}</Field>
      </Section>

      <Section title="State">
        <Field label="State">
          <span className="flex flex-wrap items-center gap-2">
            <ForwardStateBadge f={f} />
            {!f.enabled && f.state !== "off" ? "(switched off)" : ""}
            {f.since && <span className="text-muted-foreground">since {timeAgo(f.since)}</span>}
            {f.state === "retrying" && f.nextTry && <span className="text-muted-foreground">{nextTry(f.nextTry)}</span>}
          </span>
        </Field>
        <Field label="Retries">
          {f.retries > 0 ? (
            `${f.retries} since it last stayed up`
          ) : (
            <span className="text-muted-foreground">None</span>
          )}
        </Field>
        {f.lastError && f.state !== "needs-tool" && (
          <Field label={f.state === "connected" || !f.enabled ? "Last error" : "Why"}>
            <span className={f.state === "connected" || !f.enabled ? "text-muted-foreground" : "text-destructive"}>
              {sentence(f.lastError)}
            </span>
            {f.lastErrorAt && <span className="text-muted-foreground"> · {timeAgo(f.lastErrorAt)}</span>}
          </Field>
        )}
        {f.warning && <Field label="Warning">{sentence(f.warning)}</Field>}
      </Section>

      <div id="history" className="scroll-mt-20">
        <HistorySection f={f} empty={`Nothing yet: entries come as the ${noun} starts, connects or drops.`} />
      </div>
      <div id="log" className="scroll-mt-20">
        <LogSection
          f={f}
          noun={noun}
          title={kubectl ? "Port-forward log" : "Forward log"}
          label={`Log of ${noun} ${forwardTitle(f)}`}
          empty={`Nothing in the log yet: ferrybox writes here when the ${noun} starts, with what ${ssh ? "ssh" : f.via} says.`}
        />
      </div>
      {dialog}
    </div>
  )
}

// ToolAlert says a forward cannot start because a program it needs is
// not installed, with the command that installs it and Try again.
function ToolAlert({ f, busy, onRetry }: { f: Forward; busy: boolean; onRetry: () => void }) {
  const t = toolInstall(f)
  if (!t || !f.needsTool) return null
  return (
    <Alert variant="destructive">
      <AlertTriangleIcon />
      <AlertTitle>{t.tool} is not installed</AlertTitle>
      <AlertDescription>
        <p>ferrybox does not start this forward or retry until it is there. Install it, then press Try again:</p>
        <div className="mt-1 flex items-center gap-1">
          <code className="rounded bg-muted px-1.5 py-0.5 font-mono text-xs text-foreground">{t.command}</code>
          <CopyButton text={t.command} label="Copy the install command" what="the install command" />
        </div>
        <Button size="sm" variant="outline" className="mt-2" disabled={busy} onClick={onRetry}>
          {busy ? <Spinner data-icon="inline-start" /> : <RefreshCwIcon data-icon="inline-start" />}
          Try again
        </Button>
      </AlertDescription>
    </Alert>
  )
}
