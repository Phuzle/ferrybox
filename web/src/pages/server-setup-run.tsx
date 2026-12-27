// The setup's last step: the run, its steps, and each step's log as it is
// written.

import * as React from "react"
import {
  ArrowDownToLineIcon,
  ArrowRightIcon,
  CableIcon,
  CopyIcon,
  ExternalLinkIcon,
  PlayIcon,
  PlusIcon,
  SquareIcon,
} from "lucide-react"

import { Failed, PageHeader, Reading, Section } from "@/components/page"
import {
  HostKeyHelp,
  HostPrompts,
  LookButton,
  StepMark,
  stepLabel,
  type Looking,
} from "@/components/server-setup-bits"
import { State } from "@/components/state"
import { NotHere, useConfirm } from "@/components/sync-bits"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { UntrustedText } from "@/components/untrusted-text"
import { copyText, runAction } from "@/lib/actions"
import { activityPath, elapsed } from "@/lib/activity"
import { ApiError, type HostsResponse } from "@/lib/api"
import { awsDB, type Forward } from "@/lib/aws-databases"
import { plural, timeAgo } from "@/lib/format"
import { emptyDraft, forwardsApi, forwardsKeys } from "@/lib/forwards"
import { hostPath, hostsKeys } from "@/lib/hosts"
import { programLine, shellLine } from "@/lib/program"
import { queryCache } from "@/lib/query"
import { Link, navigate } from "@/lib/router"
import {
  adminPage,
  adminTunnels,
  canResume,
  focusStep,
  askedHostKey,
  guardLeft,
  logLines,
  loginURL,
  mergeLog,
  pollRun,
  runWords,
  said,
  setupApi,
  setupKeys,
  setupPath,
  setupTouches,
  tunnelTo,
  type AdminPage,
  type RunStep,
  type SetupRun,
  type StepLog,
} from "@/lib/server-setup"
import { visibleText } from "@/lib/untrusted"
import { useQuery } from "@/lib/use-query"
import { cn } from "@/lib/utils"
import { useNow } from "@/pages/keys"
import { AfterText, Code } from "@/pages/server-setup-review"

export function RunStage({
  id,
  name,
  looking,
  stages,
}: {
  id: string
  name: string
  looking: Looking
  stages: (r?: SetupRun) => React.ReactNode
}) {
  const key = setupKeys.run(id)
  const q = useQuery<SetupRun>(key, {
    pollMs: pollRun(queryCache.state<SetupRun>(key).data),
    staleMs: 500,
  })
  const r = q.data
  // The host's entry, its look and Activity follow the run's state.
  const state = r?.state
  const was = React.useRef(state)
  React.useEffect(() => {
    if (was.current && state && was.current !== state)
      queryCache.invalidate(setupTouches)
    was.current = state
  }, [state])

  if (!r) {
    if (q.error instanceof ApiError && q.error.status === 404)
      return (
        <NotHere
          title="This setup is gone"
          back={`Set up ${name}`}
          href={setupPath(name)}
        >
          ferrybox has no record of it any more.
        </NotHere>
      )
    return (
      <>
        <PageHeader title={`Set up ${name}`} />
        {stages()}
        {q.error ? (
          <Failed
            title="Could not read the setup"
            error={q.error}
            onRetry={() => void q.refresh()}
          />
        ) : (
          <Reading what="the setup" />
        )}
      </>
    )
  }
  return <RunView run={r} error={q.error} looking={looking} stages={stages} />
}

function RunView({
  run: r,
  error,
  looking,
  stages,
}: {
  run: SetupRun
  error?: Error
  looking: Looking
  stages: (r?: SetupRun) => React.ReactNode
}) {
  const [picked, setPicked] = React.useState<string>()
  const [busy, setBusy] = React.useState(false)
  const running = r.state === "running"
  const now = useNow(running || r.state === "unknown")
  const focus = focusStep(r)
  const step = r.steps.find((s) => s.id === picked) ?? focus
  const words = runWords(r)
  const hostKey = canResume(r) && askedHostKey(r.error)
  const left =
    r.state === "unknown" && focus?.guarded
      ? guardLeft(focus, r.guard_seconds, now)
      : 0

  // What a look says shows on the setup's first page.
  const lookAgain: Looking = {
    ...looking,
    look: () => {
      looking.look()
      navigate(setupPath(r.host))
    },
  }
  const resume = async () => {
    setBusy(true)
    const done = await runAction(() => setupApi.resume(r.id), {
      success: `Resumed the setup of ${r.host}`,
      error: "The setup did not resume",
      invalidate: setupTouches,
    })
    setBusy(false)
    if (!done.ok) return
    // A step that runs again writes on in its log, so no log is at its end.
    for (const s of done.value.steps) {
      const key = setupKeys.log(r.id, s.id)
      const log = queryCache.state<StepLog>(key).data
      if (log && s.state !== "done" && s.state !== "skipped")
        queryCache.set<StepLog>(key, { ...log, done: false })
    }
    queryCache.set(setupKeys.run(r.id), done.value)
    setPicked(undefined)
  }
  const cancel = useConfirm({
    ask: async () => ({ confirm: "" }),
    run: () => setupApi.cancel(r.id),
    title: "Stop this setup?",
    body: () => (
      <p>
        The step that runs now is finished first. What is done stays, and you
        can resume later.
      </p>
    ),
    action: "Stop after this step",
    success: "The setup stops after this step",
    error: "The setup was not stopped",
    invalidate: setupTouches,
  })

  const entry = r.after?.host_entry && (
    <Section title={`Your entry for ${r.host}`} plain>
      <div className="max-w-2xl border-t pt-3">
        <AfterText
          name={r.host}
          after={r.after}
          done
          off={r.steps.some((s) => s.id === "sshd")}
        />
      </div>
    </Section>
  )

  return (
    <>
      <PageHeader
        title={words.title}
        summary={
          <div aria-live="polite">
            <State
              tone={words.tone}
              spin={running}
              className="items-baseline whitespace-normal"
            >
              {words.what}
            </State>
          </div>
        }
        actions={
          running ? (
            <Button
              variant="outline"
              disabled={cancel.busy || r.stopping}
              onClick={cancel.open}
            >
              {r.stopping ? (
                <Spinner data-icon="inline-start" />
              ) : (
                <SquareIcon data-icon="inline-start" />
              )}
              {r.stopping ? "Stopping" : "Stop"}
            </Button>
          ) : r.state === "done" ? (
            <>
              <Button asChild variant="outline">
                <Link href={setupPath(r.host)}>
                  <PlusIcon data-icon="inline-start" />
                  Add addons
                </Link>
              </Button>
              <Button asChild>
                <Link href={hostPath(r.host)}>
                  Open {r.host.length > 20 ? "the host" : r.host}
                  <ArrowRightIcon data-icon="inline-end" />
                </Link>
              </Button>
            </>
          ) : (
            <>
              {r.state === "failed" || r.state === "cancelled" ? (
                <Button asChild variant="outline">
                  <Link href={setupPath(r.host)}>Start a new one</Link>
                </Button>
              ) : (
                <LookButton
                  looking={lookAgain}
                  again
                  variant="outline"
                  disabled={looking.busy || left > 0}
                />
              )}
              {canResume(r) && (
                <Button
                  disabled={busy || left > 0}
                  onClick={() => void resume()}
                >
                  {busy ? (
                    <Spinner data-icon="inline-start" />
                  ) : (
                    <PlayIcon data-icon="inline-start" />
                  )}
                  Resume
                </Button>
              )}
            </>
          )
        }
      />
      {stages(r)}
      {error && (
        <Failed
          title="ferrybox is not answering, so this may be out of date"
          error={error}
        />
      )}
      {words.next && !hostKey && (
        <p className="-mt-2 max-w-3xl text-muted-foreground">
          {words.next}{" "}
          {left > 0 && (
            <span className="font-medium text-foreground tabular-nums">
              Wait {left} s.
            </span>
          )}
          {running && (
            <Link
              href={activityPath}
              className="text-foreground underline underline-offset-4"
            >
              Show it in Activity
            </Link>
          )}
        </p>
      )}
      {running && <HostPrompts name={r.host} />}
      {hostKey && <HostKeyHelp again="Resume" />}
      {r.steps.map(
        (s) => loginURL(s) && <SignIn key={s.id} step={s} url={loginURL(s)!} />
      )}

      {r.steps.map((s) => {
        const page = adminPage(s)
        return (
          page && <FirstAccount key={s.id} step={s} host={r.host} page={page} />
        )
      })}

      {/* A thing left to do comes before what is done. */}
      {r.state === "done" && r.after?.host_entry === "shown" && entry}

      <div className="grid min-w-0 items-start gap-x-10 gap-y-6 lg:grid-cols-[17rem_minmax(0,1fr)]">
        <ol aria-label="Steps" className="flex flex-col">
          {r.steps.map((s, i) => (
            <StepRow
              key={s.id}
              step={s}
              guard={r.guard_seconds}
              lost={!running && s.state === "running"}
              now={now}
              last={i === r.steps.length - 1}
              selected={s.id === step?.id}
              onPick={() => setPicked(s.id === focus?.id ? undefined : s.id)}
            />
          ))}
        </ol>
        {step && (
          <LogPane
            key={step.id}
            run={r}
            step={step}
            told={step.id === focus?.id && r.state !== "done"}
            onFollow={
              picked && running && focus && focus.id !== step.id
                ? () => setPicked(undefined)
                : undefined
            }
          />
        )}
      </div>

      {r.state === "done" && (
        <>
          {r.after?.host_entry === "changed" && entry}
          <p className="flex flex-wrap items-center gap-x-3 gap-y-2 text-muted-foreground">
            Updates may need a restart. Look at the server again to see if it
            does.
            <LookButton looking={lookAgain} again size="sm" variant="outline" />
          </p>
        </>
      )}
      {cancel.dialog}
    </>
  )
}

function SignIn({ step, url }: { step: RunStep; url: string }) {
  return (
    <div className="flex flex-wrap items-center justify-between gap-x-6 gap-y-3 rounded-xl border border-warn/40 bg-warn-soft px-4 py-3">
      <div className="min-w-0 flex-1 basis-64">
        <div className="font-medium">{step.name} waits for you to sign in</div>
        <div className="text-xs wrap-anywhere text-muted-foreground">
          {visibleText(url)}
        </div>
      </div>
      <Button asChild variant="outline">
        <a href={url} target="_blank" rel="noopener noreferrer">
          Open the sign-in page
          <ExternalLinkIcon data-icon="inline-end" />
        </a>
      </Button>
    </div>
  )
}

// FirstAccount is the way to an addon's admin page. Its first visitor becomes
// the admin, so this waits for the user on the run's page.
function FirstAccount({
  step,
  host,
  page,
}: {
  step: RunStep
  host: string
  page: AdminPage
}) {
  const [busy, setBusy] = React.useState(false)
  const list = useQuery<{ forwards: Forward[] }>(
    page.open ? null : forwardsKeys.list
  )
  const hosts = useQuery<HostsResponse>(page.open ? hostsKeys.list : null)
  const at = page.open
    ? hosts.data?.hosts.find((h) => h.name === host && !h.shadowed)?.hostname
    : "localhost"
  const url =
    at && `http://${at.includes(":") ? `[${at}]` : at}:${page.ports[0]}`
  const missing = page.ports.filter(
    (p) => !tunnelTo(list.data?.forwards, host, p)?.enabled
  )
  const ready = page.open || missing.length === 0
  const open = async () => {
    setBusy(true)
    await runAction(
      async () => {
        for (const port of missing) {
          const off = tunnelTo(list.data?.forwards, host, port)
          if (off) await awsDB.switchForward(off.id, true)
          else
            await forwardsApi.add({
              ...emptyDraft(host),
              bindPort: String(port),
              targetPort: String(port),
            })
        }
      },
      {
        success: `The tunnel to ${step.name} is open`,
        error: "The tunnel did not open",
        invalidate: [forwardsKeys.list],
      }
    )
    setBusy(false)
  }
  return (
    <div className="flex flex-col gap-3 rounded-xl border border-warn/40 bg-warn-soft px-4 py-3">
      <div className="flex flex-wrap items-center justify-between gap-x-6 gap-y-3">
        <div className="min-w-0 flex-1 basis-64">
          <div className="font-medium">
            Make {step.name}'s first account now
          </div>
          <p>
            Whoever opens its admin page first becomes the admin.{" "}
            {page.open
              ? "The page is open to the whole internet."
              : "Only a tunnel reaches the page."}
          </p>
        </div>
        {!ready ? (
          <Button
            variant="outline"
            disabled={busy || !list.data}
            onClick={() => void open()}
          >
            {busy ? (
              <Spinner data-icon="inline-start" />
            ) : (
              <CableIcon data-icon="inline-start" />
            )}
            Open the tunnel
          </Button>
        ) : (
          url && (
            <Button asChild variant="outline">
              <a href={url} target="_blank" rel="noopener noreferrer">
                Open the admin page
                <ExternalLinkIcon data-icon="inline-end" />
              </a>
            </Button>
          )
        )}
      </div>
      {!page.open && (
        <details className="text-xs">
          <summary className="w-fit cursor-pointer rounded-sm text-muted-foreground outline-none focus-visible:ring-2 focus-visible:ring-ring">
            Or in a terminal
          </summary>
          <div className="mt-2 flex flex-col gap-2">
            <Code text={adminTunnels(host, page)} what="the commands" />
            <p>Then open http://localhost:{page.ports[0]}.</p>
          </div>
        </details>
      )}
      {step.id === "coolify" && (
        <div className="flex flex-col gap-2 text-xs">
          <p>
            Coolify takes the first account only in the 10 minutes after it
            starts. Later, restart it first:
          </p>
          <Code
            text={programLine(
              shellLine(["ssh", host, "sudo", "docker", "restart", "coolify"])
            )}
            what="the restart command"
          />
        </div>
      )}
    </div>
  )
}

// StepRow is one step. lost: it went on when ferrybox lost touch, so how it is
// now is not known.
function StepRow({
  step: s,
  guard,
  lost,
  now,
  last,
  selected,
  onPick,
}: {
  step: RunStep
  guard: number
  lost: boolean
  now: number
  last: boolean
  selected: boolean
  onPick: () => void
}) {
  const took = s.started
    ? elapsed((s.ended ? Date.parse(s.ended) : now) - Date.parse(s.started))
    : undefined
  const trouble =
    lost ||
    s.state === "failed" ||
    s.state === "put_back" ||
    s.state === "unknown"
  return (
    <li className="relative">
      {!last && (
        <span
          aria-hidden
          className={cn(
            "absolute top-8 bottom-[-0.375rem] left-[1.4375rem] w-px",
            s.state === "done" || s.state === "skipped"
              ? "bg-ok/50"
              : "bg-border"
          )}
        />
      )}
      <button
        type="button"
        aria-pressed={selected}
        disabled={s.state === "waiting"}
        onClick={onPick}
        className={cn(
          "flex w-full items-start gap-3 rounded-lg px-3 py-2 text-left transition-colors outline-none focus-visible:ring-2 focus-visible:ring-ring",
          selected ? "bg-secondary" : s.state !== "waiting" && "hover:bg-muted"
        )}
      >
        <StepMark state={lost ? "unknown" : s.state} className="relative" />
        <span className="min-w-0 flex-1">
          <span
            className={cn(
              "block leading-5.5",
              s.state === "waiting" ? "text-muted-foreground" : "font-medium"
            )}
          >
            {s.name}
          </span>
          {s.state === "running" && !lost && s.guarded && (
            <span className="block text-xs text-muted-foreground">
              Proving a second login. If it fails, the server undoes this within{" "}
              {guard} seconds.
            </span>
          )}
        </span>
        <span
          className={cn(
            "shrink-0 text-xs leading-5.5 tabular-nums",
            trouble
              ? s.state === "failed"
                ? "text-bad-text"
                : "text-warn-text"
              : "text-muted-foreground"
          )}
        >
          {lost ? (
            "Lost touch"
          ) : trouble || s.state === "skipped" || s.state === "waiting" ? (
            stepLabel(s.state)
          ) : (
            <span aria-label={`${stepLabel(s.state)}, ${took ?? ""}`}>
              {took}
            </span>
          )}
        </span>
      </button>
    </li>
  )
}

// useStepLog reads a step's log from the start, then only what was added.
function useStepLog(run: SetupRun, step: RunStep) {
  const key = setupKeys.log(run.id, step.id)
  const done = queryCache.state<StepLog>(key).data?.done
  return useQuery<StepLog>(step.state === "waiting" ? null : key, {
    fetcher: async () => {
      const old = queryCache.state<StepLog>(key).data
      return mergeLog(old, await setupApi.log(run.id, step.id, old?.next ?? 0))
    },
    // A resumed step writes on in a log that was done.
    pollMs: step.state === "running" ? 1_000 : done ? undefined : 5_000,
    staleMs: 500,
  })
}

// LogText is one line. Its indent is kept; what hides or reorders text shows.
function LogText({ text }: { text: string }) {
  const line = text.replaceAll("\t", "    ").trimEnd()
  const core = line.trimStart()
  return (
    <>
      {line.slice(0, line.length - core.length)}
      {core && <UntrustedText text={core} />}
    </>
  )
}

// LogPane follows a step's log until the reader scrolls up, and again once
// they are back at the bottom. told: the page's head tells the step's detail.
function LogPane({
  run,
  step,
  told,
  onFollow,
}: {
  run: SetupRun
  step: RunStep
  told: boolean
  onFollow?: () => void
}) {
  const q = useStepLog(run, step)
  const text = q.data?.text ?? ""
  const { lines, cut } = React.useMemo(() => logLines(text), [text])
  const live = step.state === "running" && run.state === "running"
  const [follow, setFollow] = React.useState(true)
  const box = React.useRef<HTMLDivElement>(null)
  React.useLayoutEffect(() => {
    const el = box.current
    if (follow && el) el.scrollTop = el.scrollHeight
  }, [lines, follow])
  const onScroll = () => {
    const el = box.current
    if (!el) return
    const end = el.scrollHeight - el.scrollTop - el.clientHeight < 24
    if (end !== follow) setFollow(end)
  }
  return (
    <section
      aria-label={`Log of ${step.name}`}
      className="flex min-w-0 flex-col gap-2"
    >
      <div className="flex min-h-8 flex-wrap items-center justify-between gap-2">
        <h2 className="section-title">
          {step.name}
          {step.ended && (
            <span className="ml-2 font-normal text-muted-foreground">
              {timeAgo(step.ended)}
            </span>
          )}
        </h2>
        <div className="flex items-center gap-1">
          {live && (
            <State tone={follow ? "ok" : "idle"} className="mr-1 text-xs">
              {follow ? "Live" : "Paused"}
            </State>
          )}
          {(onFollow || (live && !follow)) && (
            <Button
              size="sm"
              variant="ghost"
              onClick={onFollow ?? (() => setFollow(true))}
            >
              <ArrowDownToLineIcon data-icon="inline-start" />
              {onFollow ? "Go to the running step" : "Follow"}
            </Button>
          )}
          {lines.length > 0 && (
            <Button
              size="sm"
              variant="ghost"
              onClick={() => void copyText(text, "the log")}
            >
              <CopyIcon data-icon="inline-start" />
              Copy
            </Button>
          )}
        </div>
      </div>
      {!told && step.detail && step.state !== "running" && (
        <p className="wrap-anywhere text-muted-foreground">
          {said(visibleText(step.detail))}
        </p>
      )}
      {q.error && (
        <Failed
          title="Could not read the log"
          error={q.error}
          onRetry={() => void q.refresh()}
        />
      )}
      <div
        ref={box}
        onScroll={onScroll}
        role="log"
        aria-live="off"
        aria-label={`Output of ${step.name}`}
        tabIndex={0}
        className={cn(
          "overflow-y-auto rounded-lg bg-muted/60 p-3.5 font-mono text-xs leading-relaxed outline-none focus-visible:ring-2 focus-visible:ring-ring",
          live ? "h-[min(26rem,55svh)]" : "max-h-[min(26rem,55svh)] min-h-28"
        )}
      >
        {cut > 0 && (
          <p className="mb-2 font-sans text-muted-foreground">
            {plural(cut, "older line")} not shown. Copy has all of it.
          </p>
        )}
        {lines.length === 0 ? (
          <p className="font-sans text-muted-foreground">
            {step.state === "waiting"
              ? "It has not started."
              : live || q.loading
                ? "Nothing yet."
                : step.state === "skipped"
                  ? "Nothing ran here."
                  : "It wrote nothing."}
          </p>
        ) : (
          lines.map((l, i) => (
            <div
              key={cut + i}
              className="min-h-[1lh] wrap-anywhere whitespace-pre-wrap"
            >
              <LogText text={l} />
            </div>
          ))
        )}
        {live && follow && lines.length > 0 && (
          <span
            aria-hidden
            className="inline-block h-3.5 w-1.5 translate-y-0.5 animate-pulse bg-primary/70"
          />
        )}
      </div>
    </section>
  )
}
