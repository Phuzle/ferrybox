// A host's server setup (/ssh/hosts/:name/setup): what was found, what to
// set up, the exact plan, and the run. The stage and the run are in the
// address, so Back, reload and the links from Activity work.

import * as React from "react"
import { ArrowRightIcon, PlusIcon } from "lucide-react"

import {
  Failed,
  Nothing,
  PageHeader,
  Reading,
  Section,
} from "@/components/page"
import { Command } from "@/components/pull-bits"
import {
  LookButton,
  LookProgress,
  useHostSetup,
  useLook,
  type Looking,
} from "@/components/server-setup-bits"
import { Reasons } from "@/components/server-setup-card"
import { Light, State } from "@/components/state"
import { Button } from "@/components/ui/button"
import { Table, TableBody, TableCell, TableRow } from "@/components/ui/table"
import type { HostStatus, HostsResponse } from "@/lib/api"
import { routeMissing } from "@/lib/aws-databases"
import { timeAgo } from "@/lib/format"
import { address, findHost, hostPath, hostsKeys } from "@/lib/hosts"
import { canRotateTo } from "@/lib/key-rotation"
import { keyOf, keysKeys } from "@/lib/keys"
import type { KeyList } from "@/lib/keys-api"
import { Link, navigate, rowLink, useSearchParam } from "@/lib/router"
import {
  activeRun,
  canResume,
  findings,
  isLocked,
  lastRun,
  runProgress,
  runWords,
  setupKeys,
  setupPath,
  staleLook,
  startChoice,
  sudoLine,
  verdict,
  type Choice,
  type HostSetup,
  type Look,
  type Plan,
  type PlanRequest,
  type Plugin,
  type SetupRun,
  type SetupStage,
  type Verdict,
} from "@/lib/server-setup"
import { useQuery } from "@/lib/use-query"
import { cn } from "@/lib/utils"
import { ChooseStage } from "@/pages/server-setup-choose"
import { ReviewStage } from "@/pages/server-setup-review"
import { RunStage } from "@/pages/server-setup-run"

// What was picked for a host, kept while the dashboard is open: going away to
// look at a key and back loses nothing.
const drafts = new Map<string, { at: string; choice: Choice }>()

export function ServerSetupPage({ name }: { name: string }) {
  const hosts = useQuery<HostsResponse>(hostsKeys.list, { pollMs: 15_000 })
  const setup = useHostSetup(name)
  const looking = useLook(name)
  const stage = useSearchParam("stage")
  const run = useSearchParam("run")
  const [draft, setDraft] = React.useState(() => drafts.get(name))
  const [plan, setPlan] = React.useState<{ plan: Plan; request: PlanRequest }>()
  const h = findHost(hosts.data, name)
  const active = activeRun(setup.data)?.id

  // A setup that runs is what this page is about.
  React.useEffect(() => {
    if (active && !run)
      navigate(setupPath(name, { run: active }), { replace: true })
  }, [active, run, name])

  // Each stage starts at its top, for the keyboard too.
  const top = React.useRef<HTMLDivElement>(null)
  const at = run ?? stage
  const was = React.useRef(at)
  React.useEffect(() => {
    if (was.current === at) return
    was.current = at
    window.scrollTo(0, 0)
    top.current?.focus({ preventScroll: true })
  }, [at])

  if (routeMissing(setup.error))
    return (
      <>
        <PageHeader title={`Set up ${name}`} />
        <Nothing>
          This ferrybox cannot set servers up yet. Upgrade it first.
        </Nothing>
      </>
    )
  if (!h && !run)
    return (
      <>
        <PageHeader title={`Set up ${name}`} />
        {hosts.data ? (
          <Nothing>
            No host has this name.{" "}
            <Link
              href="/ssh/hosts"
              className="text-foreground underline underline-offset-4"
            >
              All hosts
            </Link>
          </Nothing>
        ) : hosts.error ? (
          <Failed
            title="Could not read your hosts"
            error={hosts.error}
            onRetry={() => void hosts.refresh()}
          />
        ) : (
          <Reading what={name} />
        )}
      </>
    )

  const look = setup.data?.look ?? undefined
  // A setup changed the server since the look: it is looked at again first.
  const can = !!look && !verdict(look).stop && !staleLook(setup.data!)
  const now: SetupStage = run
    ? "run"
    : stage === "review" && plan && can
      ? "review"
      : (stage === "choose" || stage === "review") && can
        ? "choose"
        : "found"
  return (
    <div
      ref={top}
      tabIndex={-1} // What gets the focus is not left under the bar at the bottom.
      className="flex min-w-0 flex-col gap-7 outline-none [&_:is(a,button,input)]:scroll-mt-20 [&_:is(a,button,input)]:scroll-mb-28"
    >
      {now !== "run" && (
        <PageHeader
          title={`Set up ${name}`}
          summary={
            h && (
              <Link
                href={hostPath(name)}
                className="underline-offset-4 hover:text-foreground hover:underline"
              >
                {h.user && `${h.user}@`}
                {address(h)}
              </Link>
            )
          }
        />
      )}
      {now !== "run" && <Stages name={name} now={now} />}
      {run ? (
        <RunStage
          key={run}
          id={run}
          name={name}
          looking={looking}
          stages={(r) => <Stages name={name} now="run" run={r} />}
        />
      ) : !setup.data ? (
        setup.error ? (
          <Failed
            title="Could not read the last look"
            error={setup.error}
            onRetry={() => void setup.refresh()}
          />
        ) : (
          <Reading what="the last look" />
        )
      ) : now === "found" || !look ? (
        <FoundStage name={name} setup={setup.data} looking={looking} />
      ) : now === "review" && plan ? (
        <ReviewStage
          name={name}
          plan={plan.plan}
          request={plan.request}
          onPlan={(p) => setPlan({ ...plan, plan: p })}
        />
      ) : (
        <Choose
          name={name}
          host={h}
          look={look}
          draft={draft?.at === look.at ? draft.choice : undefined}
          setDraft={(choice) => {
            const d = { at: look.at, choice }
            drafts.set(name, d)
            setDraft(d)
          }}
          onPlan={(p, request) => {
            setPlan({ plan: p, request })
            navigate(setupPath(name, { stage: "review" }))
          }}
        />
      )}
    </div>
  )
}

// ---- where in the setup this is

const stages: { id: SetupStage; label: string }[] = [
  { id: "found", label: "Found" },
  { id: "choose", label: "Choose" },
  { id: "review", label: "Review" },
  { id: "run", label: "Run" },
]

// Stages shows them all; the run's own bar fills as its steps end.
function Stages({
  name,
  now,
  run,
}: {
  name: string
  now: SetupStage
  run?: SetupRun
}) {
  const at = stages.findIndex((s) => s.id === now)
  const { done, total } = run ? runProgress(run) : { done: 0, total: 0 }
  return (
    <ol
      className="grid grid-cols-4 gap-1.5 sm:gap-2"
      aria-label="Steps of the setup"
    >
      {stages.map((s, i) => {
        // Back to a stage that is behind; a run is not taken back.
        const back = i < at && now !== "run"
        const words = (
          <>
            <span className="text-muted-foreground tabular-nums">{i + 1}</span>{" "}
            {s.label}
          </>
        )
        return (
          <li
            key={s.id}
            aria-current={i === at ? "step" : undefined}
            className="min-w-0"
          >
            <span
              aria-hidden
              className={cn(
                "block h-0.75 overflow-hidden rounded-full transition-colors",
                i <= at && s.id !== "run" ? "bg-primary" : "bg-secondary"
              )}
            >
              {s.id === "run" && total > 0 && (
                <span
                  className="block h-full rounded-full bg-primary transition-[width] duration-500"
                  style={{ width: `${(done / total) * 100}%` }}
                />
              )}
            </span>
            {back ? (
              <Link
                href={setupPath(name, {
                  stage: s.id === "choose" ? "choose" : undefined,
                })}
                className="mt-1.5 block w-fit rounded text-xs underline-offset-4 outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring"
              >
                {words}
              </Link>
            ) : (
              <span
                className={cn(
                  "mt-1.5 block text-xs",
                  i === at ? "font-medium" : "text-muted-foreground"
                )}
              >
                {words}
              </span>
            )}
          </li>
        )
      })}
    </ol>
  )
}

// ---- 1: what was found

function FoundStage({
  name,
  setup,
  looking,
}: {
  name: string
  setup: HostSetup
  looking: Looking
}) {
  const { look } = setup
  if (!look)
    return (
      <>
        <section className="flex max-w-2xl flex-col gap-4">
          <h2 className="section-title text-base">
            First, a look at the server
          </h2>
          <p className="text-muted-foreground">
            ferrybox logs in to {name} and reads its system, who can log in, its
            firewall and what is installed. It changes nothing there. Then you
            choose what to set up, and read all of it before anything runs.
          </p>
          <LookButton looking={looking} className="w-fit" />
          <LookProgress name={name} looking={looking} />
        </section>
        <Runs runs={setup.runs ?? []} />
      </>
    )
  const stale = staleLook(setup)
  const v: Verdict = stale
    ? {
        id: "used",
        tone: "idle",
        title: "A setup changed this server since the last look",
        why: "Look again to see how it is now. Then you can set up more.",
        stop: true,
      }
    : verdict(look)
  const open = lastRun(setup)
  return (
    <>
      {open && canResume(open) && (
        <div className="flex flex-wrap items-center justify-between gap-x-6 gap-y-3 rounded-xl border px-4 py-3">
          <div className="min-w-0 flex-1 basis-72">
            <State
              tone={runTone[open.state] ?? "idle"}
              className="font-medium whitespace-normal"
            >
              The last setup did not finish
            </State>
            <p className="text-muted-foreground">{runWords(open).title}</p>
          </div>
          <Button asChild variant="outline">
            <Link href={setupPath(name, { run: open.id })}>
              Open it
              <ArrowRightIcon data-icon="inline-end" />
            </Link>
          </Button>
        </div>
      )}
      <section
        className="flex flex-wrap items-start justify-between gap-x-8 gap-y-4"
        aria-label="Result"
      >
        <div className="min-w-0 flex-1 basis-80">
          <h2 className="flex items-baseline gap-2.5 text-base font-medium">
            <Light tone={v.tone} className="size-2 -translate-y-px" />
            {v.title}
          </h2>
          <div className="mt-1 flex max-w-2xl flex-col gap-1 text-muted-foreground">
            {v.why && <p>{v.why}</p>}
            {v.next && <p>{v.next}</p>}
            {v.id === "new" && !!look.reasons?.length && (
              <Reasons items={look.reasons} />
            )}
          </div>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <LookButton
            looking={looking}
            again
            variant={stale || v.id === "sudo" ? "default" : "outline"}
          />
          {!v.stop && (
            <Button asChild>
              <Link href={setupPath(name, { stage: "choose" })}>
                {v.id === "ready" ? (
                  <>
                    <PlusIcon data-icon="inline-start" />
                    Add addons
                  </>
                ) : (
                  <>
                    Choose what to set up
                    <ArrowRightIcon data-icon="inline-end" />
                  </>
                )}
              </Link>
            </Button>
          )}
        </div>
      </section>
      <LookProgress name={name} looking={looking} />
      {v.id === "sudo" && <SudoHelp look={look} name={name} />}
      <Section
        title="What was found"
        note={
          stale
            ? `${timeAgo(look.at)}, before the last setup`
            : timeAgo(look.at)
        }
        plain
      >
        <dl className="grid border-t sm:grid-cols-2 sm:gap-x-10">
          {findings(look).map((f) => (
            <div
              key={f.label}
              className="flex min-h-11 items-baseline gap-4 border-b py-2.5"
            >
              <dt className="w-28 shrink-0 text-muted-foreground">{f.label}</dt>
              <dd className="min-w-0 flex-1">
                <span className="flex items-baseline gap-2 wrap-anywhere">
                  {f.tone !== "idle" && (
                    <Light tone={f.tone} className="-translate-y-px" />
                  )}
                  {f.value}
                </span>
                {f.note && (
                  <span className="mt-0.5 block text-xs text-muted-foreground">
                    {f.note}
                  </span>
                )}
              </dd>
            </div>
          ))}
        </dl>
      </Section>
      <Runs runs={setup.runs ?? []} />
    </>
  )
}

function SudoHelp({ look, name }: { look: Look; name: string }) {
  return (
    <Section title="What to do" plain>
      <ol className="flex max-w-2xl list-decimal flex-col gap-4 border-t pt-3 pl-5 marker:text-muted-foreground">
        {look.sudo === "password" ? (
          <>
            <li>
              <p className="mb-2">
                On {name}, open a new sudo file. visudo checks it, so a typo
                cannot break sudo.
              </p>
              <Command text="sudo visudo -f /etc/sudoers.d/ferrybox" />
            </li>
            <li>
              <p className="mb-2">
                Put this line in it and save. After that, sudo no longer asks{" "}
                {look.user} for a password.
              </p>
              <Command text={sudoLine(look.user)} what="the line" />
            </li>
            <li>Come back and look again.</li>
          </>
        ) : (
          <>
            <li>
              Change the user of{" "}
              <Link
                href={hostPath(name)}
                className="underline underline-offset-4"
              >
                {name}
              </Link>{" "}
              to root, or to one who may use sudo without a password.
            </li>
            <li>Come back and look again.</li>
          </>
        )}
      </ol>
    </Section>
  )
}

// ---- 2: choosing, once all it needs is read

function Choose({
  name,
  host,
  look,
  draft,
  setDraft,
  onPlan,
}: {
  name: string
  host: HostStatus | undefined
  look: Look
  draft?: Choice
  setDraft: (c: Choice) => void
  onPlan: (p: Plan, r: PlanRequest) => void
}) {
  const plugins = useQuery<{ plugins: Plugin[] }>(setupKeys.plugins, {
    staleMs: 60_000,
  })
  const keys = useQuery<KeyList>(keysKeys.list)
  if (!plugins.data)
    return plugins.error ? (
      <Failed
        title="Could not read what ferrybox can set up"
        error={plugins.error}
        onRetry={() => void plugins.refresh()}
      />
    ) : (
      <Reading what="what ferrybox can set up" />
    )
  if (!keys.data && !keys.error) return <Reading what="your keys" />
  const all = plugins.data.plugins
  // ferrybox has to log in with it by itself, to prove that it works.
  const usable = (keys.data?.keys ?? []).filter((k) => canRotateTo(k, ""))
  const current = host && keyOf(host, usable)?.name
  const choice = draft ?? startChoice(all, look, usable, current)
  return (
    <ChooseStage
      name={name}
      look={look}
      plugins={all}
      keys={usable}
      keysError={keys.data ? undefined : keys.error}
      choice={choice}
      onChange={setDraft}
      baseDone={all
        .filter((p) => p.base)
        .every((p) => isLocked(look, p) || p.optional)}
      onPlan={onPlan}
    />
  )
}

// ---- earlier runs

const runTone = {
  running: "ok",
  done: "ok",
  failed: "bad",
  cancelled: "idle",
  unknown: "warn",
  interrupted: "warn",
} as const
const runLabel = {
  running: "Running",
  done: "Done",
  failed: "Failed",
  cancelled: "Stopped",
  unknown: "Not known",
  interrupted: "Interrupted",
} as const

function Runs({ runs }: { runs: SetupRun[] }) {
  if (!runs.length) return null
  const sorted = [...runs].sort(
    (a, b) => Date.parse(b.started) - Date.parse(a.started)
  )
  return (
    <Section title="Earlier setups" plain>
      <Table aria-label="Earlier setups">
        <TableBody>
          {sorted.map((r) => {
            const href = setupPath(r.host, { run: r.id })
            const { done, total } = runProgress(r)
            return (
              <TableRow key={r.id} {...rowLink(href)}>
                <TableCell>
                  <State
                    tone={runTone[r.state] ?? "idle"}
                    spin={r.state === "running"}
                  >
                    <Link
                      href={href}
                      className="underline-offset-4 hover:underline"
                    >
                      {runLabel[r.state] ?? r.state}
                    </Link>
                  </State>
                </TableCell>
                <TableCell className="w-full max-w-0 truncate text-muted-foreground max-sm:hidden">
                  {r.steps.map((s) => s.name).join(", ")}
                </TableCell>
                <TableCell className="text-right text-muted-foreground tabular-nums">
                  {done} of {total} steps
                </TableCell>
                <TableCell className="text-right whitespace-nowrap text-muted-foreground">
                  {timeAgo(r.started)}
                </TableCell>
              </TableRow>
            )
          })}
        </TableBody>
      </Table>
    </Section>
  )
}
