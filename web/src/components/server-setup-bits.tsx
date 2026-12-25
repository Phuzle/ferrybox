// The parts the host's page and the setup page share: the look at a server,
// what it says, and a step's state.

import * as React from "react"
import {
  CheckIcon,
  CircleHelpIcon,
  MinusIcon,
  SearchIcon,
  Undo2Icon,
  XIcon,
} from "lucide-react"

import { Cli, Failed } from "@/components/page"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { errorMessage, runAction } from "@/lib/actions"
import type { Prompt } from "@/lib/keys-api"
import { queryCache } from "@/lib/query"
import {
  activeRun,
  askedHostKey,
  setupApi,
  setupKeys,
  stepStates,
  type HostSetup,
  type StepState,
} from "@/lib/server-setup"
import { useQuery } from "@/lib/use-query"
import { cn } from "@/lib/utils"
import { PromptBox, useNow } from "@/pages/keys"

// useHostSetup is a host's last look and its runs.
export function useHostSetup(name: string | null) {
  const key = name === null ? null : setupKeys.host(name)
  const busy = !!key && !!activeRun(queryCache.state<HostSetup>(key).data)
  return useQuery<HostSetup>(key, { pollMs: busy ? 3_000 : 60_000 })
}

// useLook logs in to a server and reads what is there. Only a button calls
// it: ferrybox never looks by itself.
export function useLook(name: string) {
  const [busy, setBusy] = React.useState(false)
  const [error, setError] = React.useState<unknown>()
  const look = async () => {
    setBusy(true)
    setError(undefined)
    const r = await runAction(() => setupApi.look(name), {
      success: `Looked at ${name}`,
      error: `Could not look at ${name}`,
      quiet: true,
      invalidate: "/v1/prompts",
    })
    setBusy(false)
    if (r.ok)
      queryCache.set<HostSetup>(setupKeys.host(name), (old) => ({
        runs: old?.runs ?? [],
        look: r.value,
      }))
    else setError(r.error)
  }
  return { busy, error, look: () => void look() }
}
export type Looking = ReturnType<typeof useLook>

export function LookButton({
  looking,
  again,
  ...props
}: { looking: Looking; again?: boolean } & React.ComponentProps<
  typeof Button
>) {
  return (
    <Button disabled={looking.busy} onClick={looking.look} {...props}>
      {looking.busy ? (
        <Spinner data-icon="inline-start" />
      ) : (
        <SearchIcon data-icon="inline-start" />
      )}
      {looking.busy ? "Looking" : again ? "Look again" : "Look at this server"}
    </Button>
  )
}

// LookProgress is what shows while a look runs, or after it failed.
export function LookProgress({
  name,
  looking,
}: {
  name: string
  looking: Looking
}) {
  if (looking.busy)
    return (
      <div className="flex flex-col gap-3">
        <p
          role="status"
          className="flex items-center gap-2 text-muted-foreground"
        >
          <Spinner />
          Logging in to {name} and reading. This takes a few seconds.
        </p>
        <HostPrompts name={name} autoFocus />
      </div>
    )
  if (looking.error)
    return (
      <div className="flex flex-col gap-3">
        <Failed
          title={`Could not look at ${name}`}
          error={looking.error}
          onRetry={looking.look}
        />
        {askedHostKey(errorMessage(looking.error)) && (
          <HostKeyHelp again="Try again" />
        )}
      </div>
    )
  return null
}

// HostKeyHelp is for a login that ended at ssh's question about a new
// server's key. again is the button that makes ssh ask once more.
export function HostKeyHelp({ again }: { again: string }) {
  return (
    <p className="max-w-3xl text-muted-foreground">
      ssh asked if it may trust this server's key, and nobody answered. Only a
      terminal can answer that. Press {again}, then run <Cli args="prompts" />{" "}
      there while ssh waits, and check the fingerprint before you say yes.
    </p>
  )
}

// HostPrompts are the questions ssh asks while ferrybox logs in to a host.
export function HostPrompts({
  name,
  autoFocus = false,
}: {
  name: string
  autoFocus?: boolean
}) {
  const prompts = useQuery<{ prompts: Prompt[] }>("/v1/prompts", {
    pollMs: 1_500,
  })
  const mine = (prompts.data?.prompts ?? []).filter(
    (p) => p.host === name || (p.job.includes("setup") && p.job.includes(name))
  )
  const now = useNow(mine.length > 0)
  return mine.map((p) => (
    <PromptBox
      key={p.id}
      prompt={p}
      now={now}
      onAnswered={() => void prompts.refresh()}
      autoFocus={autoFocus}
    />
  ))
}

const marks: Record<StepState, { icon?: typeof CheckIcon; className: string }> =
  {
    waiting: { className: "border bg-background" },
    running: { className: "border border-primary/40 text-primary" },
    done: { icon: CheckIcon, className: "bg-ok-soft text-ok-text" },
    skipped: {
      icon: MinusIcon,
      className: "bg-secondary text-muted-foreground",
    },
    failed: { icon: XIcon, className: "bg-bad-soft text-bad-text" },
    put_back: { icon: Undo2Icon, className: "bg-warn-soft text-warn-text" },
    unknown: { icon: CircleHelpIcon, className: "bg-warn-soft text-warn-text" },
  }

// StepMark is a step's state as a round mark; the word stands beside it.
export function StepMark({
  state,
  className,
}: {
  state: StepState
  className?: string
}) {
  const m = marks[state] ?? marks.waiting
  const Icon = m.icon
  return (
    <span
      aria-hidden
      className={cn(
        "grid size-5.5 shrink-0 place-items-center rounded-full",
        m.className,
        className
      )}
    >
      {state === "running" ? (
        <Spinner className="size-3" />
      ) : (
        Icon && <Icon className="size-3.5" />
      )}
    </span>
  )
}

export const stepLabel = (s: StepState) => stepStates[s]?.label ?? s
