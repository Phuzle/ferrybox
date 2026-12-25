// The setup's third step: the exact plan from the server, every script to
// read, and the yes that starts it.

import * as React from "react"
import {
  ChevronDownIcon,
  CopyIcon,
  PlayIcon,
  ShieldCheckIcon,
  TriangleAlertIcon,
} from "lucide-react"

import { Failed, Section } from "@/components/page"
import { Segments } from "@/components/segments"
import { State } from "@/components/state"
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
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { copyText, errorMessage, runAction } from "@/lib/actions"
import { plural, sentence } from "@/lib/format"
import { queryCache } from "@/lib/query"
import { Link, navigate } from "@/lib/router"
import {
  askStart,
  confirmStart,
  keepGuard,
  portText,
  said,
  setupApi,
  setupKeys,
  setupPath,
  setupTouches,
  type After,
  type Plan,
  type PlanRequest,
  type PlanStep,
  type Plugin,
  type StartAsk,
  type StartResult,
} from "@/lib/server-setup"
import { useQuery } from "@/lib/use-query"
import { cn } from "@/lib/utils"
import { Bar } from "@/pages/server-setup-choose"

export function ReviewStage({
  name,
  plan,
  request,
  onPlan,
}: {
  name: string
  plan: Plan
  request: PlanRequest
  onPlan: (p: Plan) => void
}) {
  // The scripts are read again with the plan: an upgraded ferrybox has others.
  const plugins = useQuery<{ plugins: Plugin[] }>(setupKeys.plugins, {
    staleMs: 0,
  })
  const [ask, setAsk] = React.useState<StartAsk>()
  const [again, setAgain] = React.useState(false)
  const [shown, setShown] = React.useState(false)
  const [busy, setBusy] = React.useState(false)
  const [changed, setChanged] = React.useState(false)
  const [error, setError] = React.useState<unknown>()
  const todo = plan.steps.filter((s) => s.state !== "done")
  const problems = plan.problems ?? []
  const warnings = plan.warnings ?? []
  const guarded = todo.filter((s) => s.guarded)

  // go sends the request, with or without the token, and shows what came back.
  const go = async (send: () => Promise<StartResult>, second: boolean) => {
    setBusy(true)
    setError(undefined)
    const r = await runAction(send, {
      error: "The setup did not start",
      quiet: true,
      invalidate: second ? setupTouches : undefined,
    })
    setBusy(false)
    if (!r.ok) {
      setShown(false)
      setError(r.error)
    } else if (r.value.is === "started") {
      queryCache.set(setupKeys.run(r.value.run.id), r.value.run)
      keepGuard(r.value.run.id, plan.guard_seconds)
      navigate(setupPath(name, { run: r.value.run.id }))
    } else if (r.value.changed) {
      // The yes was for another plan: this one is read first.
      setShown(false)
      setChanged(true)
      onPlan(r.value.ask.plan)
      window.scrollTo(0, 0)
    } else {
      setChanged(false)
      setAsk(r.value.ask)
      setAgain(second)
      setShown(true)
    }
  }
  const post = (confirm?: string) => setupApi.start(name, request, confirm)

  return (
    <div className="flex flex-col gap-8">
      {problems.length > 0 && (
        <Alert variant="destructive">
          <TriangleAlertIcon />
          <AlertTitle>This cannot start yet</AlertTitle>
          <AlertDescription className="flex flex-col items-start gap-2">
            <Lines items={problems} />
            <Button
              asChild
              size="sm"
              variant="outline"
              className="border-foreground/25 text-foreground no-underline!"
            >
              <Link href={setupPath(name, { stage: "choose" })}>
                Change what you picked
              </Link>
            </Button>
          </AlertDescription>
        </Alert>
      )}
      {changed && (
        <Alert>
          <TriangleAlertIcon className="text-warn-text!" />
          <AlertTitle>The plan changed since you read it</AlertTitle>
          <AlertDescription>
            Nothing has started. This is the new plan: read it, then start it.
          </AlertDescription>
        </Alert>
      )}
      {warnings.length > 0 && (
        <Alert>
          <TriangleAlertIcon className="text-warn-text!" />
          <AlertTitle>Before you start</AlertTitle>
          <AlertDescription>
            <Lines items={warnings} />
          </AlertDescription>
        </Alert>
      )}

      <Section
        title={`What runs on ${name}`}
        note="in this order, as root"
        plain
      >
        <ol className="border-t">
          {plan.steps.map((s, i) => (
            <Step
              key={s.id}
              n={i + 1}
              step={s}
              plugin={plugins.data?.plugins.find((p) => p.id === s.id)}
              plugins={plugins}
              request={request}
            />
          ))}
        </ol>
      </Section>

      <div className="grid gap-8 lg:grid-cols-2 lg:gap-10">
        {guarded.length > 0 && (
          <Section title="If the new login does not work" plain>
            <div className="flex gap-3 border-t pt-3 text-muted-foreground">
              <ShieldCheckIcon
                className="mt-0.5 size-4 shrink-0 text-ok-text"
                aria-hidden
              />
              <p>
                {guarded.map((s) => s.name).join(" and ")}{" "}
                {guarded.length === 1 ? "stays" : "stay"} only if ferrybox gets
                in again with a second, new login. If it does not within{" "}
                {plan.guard_seconds} seconds, the server puts its old settings
                back by itself.
              </p>
            </div>
          </Section>
        )}
        {plan.after?.host_entry && (
          <Section title={`Your entry for ${name}`} plain>
            <div className="border-t pt-3">
              <AfterText name={name} after={plan.after} />
            </div>
          </Section>
        )}
      </div>

      {!!error && (
        <Failed
          title="The setup did not start"
          error={new Error(errorMessage(error))}
        />
      )}
      <Bar
        words={
          <>
            <span className="text-foreground">
              {todo.length
                ? `${plural(todo.length, "step")} to run`
                : "Everything here is done already"}
            </span>
            {plan.steps.length > todo.length &&
              todo.length > 0 &&
              `, ${plan.steps.length - todo.length} done already`}
            <span className="block">Nothing has run yet.</span>
          </>
        }
      >
        <Button asChild variant="outline">
          <Link href={setupPath(name, { stage: "choose" })}>Back</Link>
        </Button>
        <Button
          disabled={busy || problems.length > 0 || !todo.length}
          onClick={() => void go(() => askStart(post, plan.hash), false)}
        >
          {busy && !shown ? (
            <Spinner data-icon="inline-start" />
          ) : (
            <PlayIcon data-icon="inline-start" />
          )}
          Set up {name.length > 24 ? "this server" : name}
        </Button>
      </Bar>

      <AlertDialog
        open={shown}
        onOpenChange={(o) => !o && !busy && setShown(false)}
      >
        <AlertDialogContent className="data-[size=default]:sm:max-w-md">
          <AlertDialogHeader>
            <AlertDialogTitle>Set up {name}?</AlertDialogTitle>
            <AlertDialogDescription asChild>
              <div className="flex flex-col gap-2">
                {again && (
                  <p className="text-foreground">
                    You took a while, so ferrybox asks once more. The plan is
                    the same.
                  </p>
                )}
                <p>
                  {plural(todo.length, "step")}{" "}
                  {todo.length === 1 ? "runs" : "run"} as root on {name}:{" "}
                  {todo.map((s) => s.name).join(", ")}.
                </p>
                <p>You can stop between two steps.</p>
              </div>
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={busy}>Not now</AlertDialogCancel>
            <AlertDialogAction
              disabled={busy}
              onClick={(e) => {
                e.preventDefault()
                if (ask) void go(() => confirmStart(post, ask), true)
              }}
            >
              {busy && <Spinner data-icon="inline-start" />}
              Set it up
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  )
}

const Lines = ({ items }: { items: string[] }) => (
  <ul className="flex flex-col gap-1">
    {items.map((x) => (
      <li key={x} className="wrap-anywhere">
        {said(x)}
      </li>
    ))}
  </ul>
)

// AfterText is what becomes of the host's entry in the SSH config.
// off: the setup turned the old login off.
export function AfterText({
  name,
  after,
  done,
  off,
}: {
  name: string
  after: After
  done?: boolean
  off?: boolean
}) {
  const ours = after.host_entry === "changed"
  return (
    <div className="flex flex-col gap-2.5">
      <p className="text-muted-foreground">
        {ours
          ? done
            ? `ferrybox changed it to this, after a backup of the old one. ssh ${name} logs in as the new user.`
            : `ferrybox changes it to this at the end, after a backup, so that ssh ${name} logs in as the new user.`
          : `It is in your own SSH config, which ferrybox never edits. ${done ? "Change it there to this:" : "At the end, change it there to this:"}`}
      </p>
      {done && off && !ours && (
        <p>
          Until you do, ssh {name} may not get in: root and passwords can no
          longer log in.
        </p>
      )}
      {after.lines && <Code text={after.lines} what="the lines" />}
    </div>
  )
}

export function Code({ text, what }: { text: string; what: string }) {
  return (
    <div className="group/code relative min-w-0 rounded-lg bg-muted">
      <pre
        tabIndex={0}
        aria-label={what}
        className="overflow-x-auto rounded-lg p-3 pr-11 font-mono text-xs leading-relaxed outline-none focus-visible:ring-2 focus-visible:ring-ring"
      >
        {text}
      </pre>
      <Button
        type="button"
        variant="ghost"
        size="icon-sm"
        className="absolute top-1.5 right-1.5 bg-muted"
        aria-label={`Copy ${what}`}
        onClick={() => void copyText(text, what)}
      >
        <CopyIcon />
      </Button>
    </div>
  )
}

function Step({
  n,
  step: s,
  plugin,
  plugins,
  request,
}: {
  n: number
  step: PlanStep
  plugin?: Plugin
  plugins: { loading: boolean; error?: Error }
  request: PlanRequest
}) {
  const [open, setOpen] = React.useState(false)
  const id = `plan-${s.id}`
  const answers = Object.entries(
    request.steps.find((x) => x.id === s.id)?.inputs ?? {}
  ).map(([k, v]): [string, string] => [
    plugin?.inputs?.find((i) => i.id === k)?.label ?? k,
    v,
  ])
  if (s.id === "user" && request.key) answers.push(["Key", request.key])
  const done = s.state === "done"
  return (
    <li className="border-b py-3.5">
      <div className="flex items-start gap-3.5">
        <span
          className={cn(
            "mt-px grid size-5.5 shrink-0 place-items-center rounded-full bg-secondary text-xs font-medium tabular-nums",
            done && "text-muted-foreground"
          )}
        >
          {n}
        </span>
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-x-3 gap-y-0.5">
            <h3 className={cn("font-medium", done && "text-muted-foreground")}>
              {s.name}
            </h3>
            {done && (
              <State tone="ok" className="text-xs text-muted-foreground">
                Done already, left as it is
              </State>
            )}
            {!done && s.guarded && (
              <span className="inline-flex items-center gap-1 text-xs text-ok-text">
                <ShieldCheckIcon className="size-3.5" aria-hidden />
                Guarded
              </span>
            )}
          </div>
          <p className="mt-0.5 max-w-2xl text-muted-foreground">
            {sentence(s.summary)}
          </p>
          {!done && (
            <dl className="mt-1.5 flex flex-col gap-0.5 text-xs">
              {answers.map(([k, v]) => (
                <Fact key={k} label={k}>
                  {v}
                </Fact>
              ))}
              {!!s.ports?.length && (
                <Fact label="Opens">{s.ports.map(portText).join(", ")}</Fact>
              )}
              {s.trusts && <Fact label="Trusts">{s.trusts}</Fact>}
            </dl>
          )}
          {!done &&
            s.notes?.map((x) => (
              <p
                key={x}
                className="mt-1 max-w-2xl text-xs text-muted-foreground"
              >
                {sentence(x)}
              </p>
            ))}
        </div>
        <Button
          type="button"
          variant="ghost"
          size="sm"
          className="-mt-0.5 text-muted-foreground"
          aria-expanded={open}
          aria-controls={id}
          aria-label={`Script of ${s.name}`}
          onClick={() => setOpen(!open)}
        >
          Script
          <ChevronDownIcon
            data-icon="inline-end"
            className={cn("transition-transform", open && "rotate-180")}
          />
        </Button>
      </div>
      {open && (
        <div id={id} className="mt-3 sm:pl-9">
          {plugin ? (
            <Script plugin={plugin} version={s.version} />
          ) : plugins.loading ? (
            <Spinner />
          ) : (
            <p className="text-muted-foreground">
              The script could not be read
              {plugins.error
                ? `: ${errorMessage(plugins.error)}`
                : ". Load the page again."}
            </p>
          )}
        </div>
      )}
    </li>
  )
}

const Fact = ({
  label,
  children,
}: {
  label: string
  children: React.ReactNode
}) => (
  <div className="flex gap-2">
    <dt className="shrink-0 text-muted-foreground">{label}</dt>
    <dd className="min-w-0 wrap-anywhere">{children}</dd>
  </div>
)

const what: Record<string, string> = {
  "install.sh": "Does the work",
  "check.sh": "Looks if it is done already, and changes nothing",
}

// Script shows a step's files as they run.
function Script({ plugin, version }: { plugin: Plugin; version: string }) {
  const at = (n: string) => (n === "install.sh" ? 0 : n.endsWith(".sh") ? 1 : 2)
  const files = [...plugin.files].sort((a, b) => at(a.name) - at(b.name))
  const [name, setName] = React.useState(files[0]?.name ?? "")
  const file = files.find((f) => f.name === name) ?? files[0]
  if (!file)
    return <p className="text-muted-foreground">This step has no script.</p>
  const lines = file.text.replace(/\n$/, "").split("\n")
  return (
    <div className="flex min-w-0 flex-col gap-2">
      {plugin.version !== version && (
        <p className="text-xs text-warn-text">
          ferrybox has version {plugin.version} of this now, and the plan is for{" "}
          {version}. Go back and make the plan again.
        </p>
      )}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
          <Segments
            label="File"
            value={file.name}
            options={files.map((f) => ({ id: f.name, name: f.name }))}
            onPick={setName}
          />
          <span className="text-xs text-muted-foreground max-sm:hidden">
            {what[file.name]}
          </span>
        </div>
        <Button
          type="button"
          variant="ghost"
          size="sm"
          onClick={() => void copyText(file.text, file.name)}
        >
          <CopyIcon data-icon="inline-start" />
          Copy
        </Button>
      </div>
      <div
        tabIndex={0}
        role="region"
        aria-label={`${file.name} of ${plugin.name}`}
        className="max-h-96 overflow-auto rounded-lg bg-muted py-3 font-mono text-xs leading-relaxed outline-none focus-visible:ring-2 focus-visible:ring-ring"
      >
        <table className="border-collapse">
          <tbody>
            {lines.map((l, i) => (
              <tr key={i}>
                <td className="w-0 pr-4 pl-3 text-right align-top text-muted-foreground/70 tabular-nums select-none">
                  {i + 1}
                </td>
                <td className="pr-4 whitespace-pre">{l || " "}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  )
}
