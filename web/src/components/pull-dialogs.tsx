// The forms for backups that ferrybox pulls. A schedule is saved here; a
// connection, an app and a job end in a command to run in a terminal, since
// the daemon takes those on its socket only. Each such form then watches for
// what the command makes, and says when it is there.

import * as React from "react"
import { CircleCheckIcon, PlusIcon, Trash2Icon, TriangleAlertIcon } from "lucide-react"

import { Command } from "@/components/pull-bits"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Field, FieldDescription, FieldError, FieldGroup, FieldLabel, FieldLegend, FieldSet } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { Spinner } from "@/components/ui/spinner"
import { runAction } from "@/lib/actions"
import type { HostsResponse } from "@/lib/api"
import {
  connectionNameFor,
  connectionNameProblem,
  connectionPath,
  defaultLate,
  formOf,
  hostName,
  isDatabase,
  lateProblem,
  loginProblem,
  noLogin,
  pathProblem,
  pullApi,
  pullCommands,
  pullJobPath,
  pullKeys,
  runtimes,
  scheduleData,
  sizeProblem,
  sourceKinds,
  sourceProblem,
  spanText,
  targetProblem,
  timingProblem,
  timingText,
  weekdays,
  type Connection,
  type DatabaseLogin,
  type PullApp,
  type PullAppForm,
  type PullJob,
  type PullJobForm,
  type Runtime,
  type Schedule,
  type SourceKind,
  type Timing,
  type TimingKind,
} from "@/lib/pulls"
import { navigate } from "@/lib/router"
import { appNameProblem, appPath, wholeNumber } from "@/lib/sync"
import { useQuery } from "@/lib/use-query"

// While a command waits to be run, the lists are asked for this often: the
// command line's changes send no event.
export const watchMs = 3_000

const why = "ferrybox changes what it reads from a server only from a terminal on this Mac, so no web page can."

function Shell({ title, description, children, onClose }: { title: string; description: React.ReactNode; children: React.ReactNode; onClose: () => void }) {
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="max-h-[calc(100svh-2rem)] overflow-y-auto sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{title}</DialogTitle>
          <DialogDescription>{description}</DialogDescription>
        </DialogHeader>
        {children}
      </DialogContent>
    </Dialog>
  )
}

type Step = { label: string; command: string }

// CommandStep is a form's end: the commands, then what they made.
function CommandStep({ steps, done, found, next, onBack }: { steps: Step[]; done: boolean; found: string; next: { label: string; go: () => void }; onBack: () => void }) {
  return (
    <>
      <p className="text-sm text-muted-foreground">{why}</p>
      {/* A grid item is at least as wide as its content, unless told. */}
      <ol className="flex min-w-0 flex-col gap-4">
        {steps.map((s, i) => (
          <li key={i} className="flex min-w-0 flex-col gap-1.5">
            <span className="text-sm font-medium">{steps.length > 1 ? `${i + 1}. ${s.label}` : s.label}</span>
            <Command text={s.command} />
          </li>
        ))}
      </ol>
      <div role="status" className={`flex items-center gap-2 text-sm ${done ? "text-status-up" : "text-muted-foreground"}`}>
        {done ? <CircleCheckIcon className="size-4 shrink-0" /> : <Spinner className="size-4 shrink-0" />}
        {done ? found : steps.length > 1 ? "Waiting for the first command to be run." : "Waiting for the command to be run."}
      </div>
      <DialogFooter>
        <Button variant="outline" onClick={onBack}>
          Back
        </Button>
        <Button onClick={next.go} disabled={!done}>
          {next.label}
        </Button>
      </DialogFooter>
    </>
  )
}

// CommandDialog shows one command for something this page cannot do.
export function CommandDialog({ title, description, command, onClose }: { title: string; description: string; command: string; onClose: () => void }) {
  return (
    <Shell title={title} description={description} onClose={onClose}>
      <p className="text-sm text-muted-foreground">Run this in a terminal on this Mac:</p>
      <Command text={command} />
      <DialogFooter>
        <Button variant="outline" onClick={onClose}>
          Close
        </Button>
      </DialogFooter>
    </Shell>
  )
}

function FormFooter({ onClose, busy, submit }: { onClose: () => void; busy?: boolean; submit: string }) {
  return (
    <DialogFooter>
      <Button type="button" variant="outline" onClick={onClose} disabled={busy}>
        Cancel
      </Button>
      <Button type="submit" disabled={busy}>
        {busy && <Spinner data-icon="inline-start" />}
        {submit}
      </Button>
    </DialogFooter>
  )
}

// TextField is a labelled input with its problem, once there is one to
// show, or its help.
function TextField({ id, label, problem, help, mono, ...props }: { id: string; label: string; problem?: string; help?: React.ReactNode; mono?: boolean } & React.ComponentProps<typeof Input>) {
  return (
    <Field data-invalid={!!problem}>
      <FieldLabel htmlFor={id}>{label}</FieldLabel>
      <Input id={id} autoComplete="off" spellCheck={false} aria-invalid={!!problem} className={mono ? "font-mono text-xs" : undefined} {...props} />
      {problem ? <FieldError>{problem}</FieldError> : help && <FieldDescription>{help}</FieldDescription>}
    </Field>
  )
}

function Pick<T extends string>({ id, value, onChange, options, label, className = "w-full" }: { id?: string; value: T; onChange: (v: T) => void; options: { value: T; label: string }[]; label?: string; className?: string }) {
  return (
    <Select value={value} onValueChange={(v) => onChange(v as T)}>
      <SelectTrigger id={id} aria-label={label} className={className}>
        <SelectValue />
      </SelectTrigger>
      <SelectContent position="popper" className="max-h-72">
        {options.map((o) => (
          <SelectItem key={o.value} value={o.value}>
            {o.label}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  )
}

const submitTo = (f: () => void) => (e: React.FormEvent) => {
  e.preventDefault()
  f()
}

// ---- a connection

// A Select's value cannot be empty, and no host has a space in its name.
const thisMac = "this mac"

export function AddConnectionDialog({ onClose }: { onClose: () => void }) {
  const hosts = useQuery<HostsResponse>("/v1/hosts")
  const [host, setHost] = React.useState<string>()
  const [name, setName] = React.useState<string>()
  const [tried, setTried] = React.useState(false)
  const [asked, setAsked] = React.useState(false)
  const known = useQuery<{ connections: Connection[] }>(pullKeys.connections, { pollMs: asked ? watchMs : undefined })
  const list = known.data?.connections ?? []

  const all = (hosts.data?.hosts ?? []).filter((h) => !h.shadowed)
  const picked = host ?? all[0]?.name ?? thisMac
  const target = picked === thisMac ? "" : picked
  const theName = name ?? (target ? connectionNameFor(target) : "this-mac")
  const problem = connectionNameProblem(theName, list.map((c) => c.name))
  const down = all.find((h) => h.name === target)?.health.state === "down"
  const go = () => {
    if (problem) return setTried(true)
    // What was suggested is now chosen: the list of hosts may still change,
    // and the command on screen must not.
    setHost(picked)
    setName(theName)
    setAsked(true)
  }

  if (asked)
    return (
      <Shell title={`Add ${theName}`} description={`Backups from ${target || "this Mac"}.`} onClose={onClose}>
        <CommandStep
          steps={[{ label: "Run this in a terminal on this Mac", command: pullCommands.addConnection(theName, target) }]}
          done={list.some((c) => c.name === theName && c.host === target)}
          found={`${theName} is there. Next, say which app to back up.`}
          next={{
            label: `Open ${theName}`,
            go: () => {
              onClose()
              navigate(connectionPath(theName))
            },
          }}
          onBack={() => setAsked(false)}
        />
      </Shell>
    )
  return (
    <Shell title="Add a connection" description="A server that ferrybox logs in to and backs up from. Nothing is installed there." onClose={onClose}>
      <form className="contents" onSubmit={submitTo(go)}>
        <FieldGroup>
          <Field>
            <FieldLabel htmlFor="connection-host">Host</FieldLabel>
            <Pick id="connection-host" value={picked} onChange={setHost} options={[...all.map((h) => ({ value: h.name, label: h.name })), { value: thisMac, label: "This Mac, without ssh" }]} />
            <FieldDescription>{down ? "It does not answer right now." : "From your SSH hosts. Its key or password is the one ssh uses."}</FieldDescription>
          </Field>
          <TextField
            id="connection-name"
            label="Name"
            value={theName}
            problem={tried || name !== undefined ? problem : undefined}
            help="What ferrybox calls it. Lower case letters, digits and -."
            onChange={(e) => setName(e.target.value)}
          />
        </FieldGroup>
        <FormFooter onClose={onClose} submit="Continue" />
      </form>
    </Shell>
  )
}

// ---- an app

// PullAppDialog says where an app runs: a new one, or old's new place.
export function PullAppDialog({ connection, old, onClose }: { connection?: string; old?: PullApp; onClose: () => void }) {
  const [form, setForm] = React.useState<PullAppForm>({
    app: old?.tenant ?? "",
    connection: old?.connection ?? connection ?? "",
    runtime: old?.runtime ?? "docker",
    target: old?.target ?? "",
    node: old?.node ?? "",
  })
  const [tried, setTried] = React.useState(false)
  const [asked, setAsked] = React.useState(false)
  const connections = useQuery<{ connections: Connection[] }>(pullKeys.connections).data?.connections ?? []
  const pulls = useQuery<{ apps: PullApp[] }>(pullKeys.pulls, { pollMs: asked ? watchMs : undefined }).data?.apps ?? []
  const set = (x: Partial<PullAppForm>) => setForm({ ...form, ...x })
  const host = connections.find((c) => c.name === form.connection)?.host
  const rt = runtimes[form.runtime]
  const look = host === undefined ? undefined : pullCommands.look(host, form.runtime)
  const problems = {
    app: appNameProblem(form.app) ?? (!old && pulls.some((a) => a.tenant === form.app) ? "ferrybox pulls that app already: change it on its page." : undefined),
    target: targetProblem(form.runtime, form.target),
    node: !form.node ? undefined : form.node.startsWith("~") ? "A full path, starting with /." : pathProblem(form.node),
  }
  const command = pullCommands.setApp(form)
  const [same, setSame] = React.useState(false)
  const saved = pulls.some((a) => pullCommands.setApp({ ...form, app: a.tenant, connection: a.connection, runtime: a.runtime, target: a.target ?? "", node: a.node ?? "" }) === command)
  // same: nothing was changed, so there is nothing to wait for.
  const ask = () => {
    setSame(saved)
    setAsked(true)
  }

  if (asked)
    return (
      <Shell title={old ? `Change where ${form.app} runs` : `Back up ${form.app}`} description={`Over the connection ${form.connection}.`} onClose={onClose}>
        <CommandStep
          steps={[{ label: "Run this in a terminal on this Mac", command }]}
          done={saved}
          found={old ? (same ? `${form.app} has these settings already.` : "Saved.") : `${form.app} is there. Next, choose what to back up.`}
          next={{
            label: old ? "Done" : "Add a job",
            go: () => {
              onClose()
              if (!old) navigate(`${appPath(form.app)}?new=job`)
            },
          }}
          onBack={() => setAsked(false)}
        />
      </Shell>
    )
  return (
    <Shell
      title={old ? `Change where ${old.tenant} runs` : "Back up an app"}
      description="Where the app runs says how its files and databases are reached."
      onClose={onClose}
    >
      <form className="contents" onSubmit={submitTo(() => (problems.app || problems.target || problems.node ? setTried(true) : ask()))}>
        <FieldGroup>
          {!old && (
            <TextField
              id="pull-app"
              label="App"
              autoFocus
              placeholder="shop"
              value={form.app}
              problem={tried ? problems.app : undefined}
              help="A new name, or an app you have here already."
              onChange={(e) => set({ app: e.target.value })}
            />
          )}
          {(old || !connection) && (
            <Field>
              <FieldLabel htmlFor="pull-connection">Connection</FieldLabel>
              <Pick id="pull-connection" value={form.connection} onChange={(v) => set({ connection: v })} options={connections.map((c) => ({ value: c.name, label: `${c.name} (${hostName(c.host)})` }))} />
            </Field>
          )}
          <Field>
            <FieldLabel htmlFor="pull-runtime">Runs as</FieldLabel>
            <Pick id="pull-runtime" value={form.runtime} onChange={(v) => set({ runtime: v, target: "" })} options={(Object.keys(runtimes) as Runtime[]).map((k) => ({ value: k, label: runtimes[k].label }))} />
            {!rt.target && <FieldDescription>{rt.hint}</FieldDescription>}
          </Field>
          {rt.target && (
            <TextField id="pull-target" label={rt.target} mono value={form.target} problem={tried ? problems.target : undefined} help={rt.hint} onChange={(e) => set({ target: e.target.value })} />
          )}
          {look && (
            <Field>
              <FieldLabel>See what runs there</FieldLabel>
              <Command text={look} />
            </Field>
          )}
          <TextField
            id="pull-node"
            label="Node or bun there (optional)"
            mono
            value={form.node}
            problem={tried ? problems.node : undefined}
            help="Its full path, if ferrybox does not find it by itself. Without one, all data is sent in full on every run."
            onChange={(e) => set({ node: e.target.value })}
          />
        </FieldGroup>
        <FormFooter onClose={onClose} submit="Continue" />
      </form>
    </Shell>
  )
}

// ---- when it runs

type LateMode = "default" | "after" | "never"
type When = { kind: TimingKind; hours: string; at: string; weekday: string; late: LateMode; lateN: string; lateUnit: "days" | "hours" }

function whenOf(s: Schedule | undefined, kind: TimingKind): When {
  const h = Math.round((s?.alertAfter ?? 0) / 3600)
  const days = h > 0 && h % 24 === 0
  return {
    kind: s?.kind ?? kind,
    hours: String(s?.hours ?? 6),
    at: s?.at || "03:00",
    weekday: s?.weekday || "sun",
    late: !s || s.alertAfter === 0 ? (kind === "none" ? "after" : "default") : s.alertAfter < 0 ? "never" : "after",
    lateN: h > 0 ? String(days ? h / 24 : h) : "3",
    lateUnit: h > 0 && !days ? "hours" : "days",
  }
}

function timingOf(w: When): Timing {
  const n = wholeNumber(w.lateN, 1, 9_999)
  return {
    kind: w.kind,
    ...(w.kind === "hours" && { hours: wholeNumber(w.hours, 1, 168) ?? 0 }),
    ...((w.kind === "daily" || w.kind === "weekly") && { at: w.at }),
    ...(w.kind === "weekly" && { weekday: w.weekday }),
    alertAfter: w.late === "never" ? -1 : w.late === "default" ? 0 : (n ?? 0) * (w.lateUnit === "days" ? 86_400 : 3600),
  }
}

function whenProblems(w: When) {
  const t = timingOf(w)
  return {
    time: timingProblem(t),
    late: w.late === "after" ? (wholeNumber(w.lateN, 1, 9_999) === undefined ? "A whole number, at least 1." : lateProblem(t)) : undefined,
  }
}

// nothing: no times and no alert is no schedule at all.
const nothing = (w: When) => w.kind === "none" && w.late !== "after"

// WhenFields are a schedule's fields. pushed: the app sends its backups
// itself, so ferrybox can only watch for late ones.
function WhenFields({ when, onChange, pushed }: { when: When; onChange: (w: When) => void; pushed?: boolean }) {
  const set = (x: Partial<When>) => onChange({ ...when, ...x })
  const p = whenProblems(when)
  const late: { value: LateMode; label: string }[] = [
    ...(when.kind === "none" ? [] : [{ value: "default" as const, label: `After ${spanText(defaultLate(timingOf(when)))} (the default)` }]),
    { value: "after", label: "After a time you choose" },
    { value: "never", label: "Never" },
  ]
  return (
    <>
      {!pushed && (
        <Field data-invalid={!!p.time}>
          <FieldLabel htmlFor="when-kind">Runs</FieldLabel>
          <div className="flex flex-wrap items-center gap-2">
            <Pick
              id="when-kind"
              className="w-44"
              value={when.kind}
              onChange={(kind) => set({ kind, late: kind === "none" && when.late === "default" ? "never" : kind !== "none" && when.kind === "none" && when.late === "never" ? "default" : when.late })}
              options={[
                { value: "hours", label: "Every few hours" },
                { value: "daily", label: "Every day" },
                { value: "weekly", label: "Every week" },
                { value: "none", label: "Only when I start it" },
              ]}
            />
            {when.kind === "weekly" && <Pick label="Day" className="w-32" value={when.weekday} onChange={(weekday) => set({ weekday })} options={Object.entries(weekdays).map(([value, label]) => ({ value, label }))} />}
            {(when.kind === "daily" || when.kind === "weekly") && <Input type="time" aria-label="Time" className="w-36" value={when.at} onChange={(e) => set({ at: e.target.value })} />}
            {when.kind === "hours" && (
              <span className="flex items-center gap-2 text-sm">
                <Input inputMode="numeric" aria-label="Hours between runs" className="w-16" value={when.hours} aria-invalid={!!p.time} onChange={(e) => set({ hours: e.target.value })} />
                hours
              </span>
            )}
          </div>
          {p.time ? <FieldError>{p.time}</FieldError> : (when.kind === "daily" || when.kind === "weekly") && <FieldDescription>In this Mac's time zone. A run missed while it sleeps starts when it wakes.</FieldDescription>}
        </Field>
      )}
      <Field data-invalid={!!p.late}>
        <FieldLabel htmlFor="when-late">Alert me when there is no good backup</FieldLabel>
        <div className="flex flex-wrap items-center gap-2">
          <Pick id="when-late" className="w-56" value={when.late} onChange={(v) => set({ late: v })} options={late} />
          {when.late === "after" && (
            <span className="flex items-center gap-2">
              <Input inputMode="numeric" aria-label="How long" className="w-16" value={when.lateN} aria-invalid={!!p.late} onChange={(e) => set({ lateN: e.target.value })} />
              <Pick label="Unit" className="w-24" value={when.lateUnit} onChange={(lateUnit) => set({ lateUnit })} options={[{ value: "days", label: "days" }, { value: "hours", label: "hours" }]} />
            </span>
          )}
        </div>
        {p.late && <FieldError>{p.late}</FieldError>}
      </Field>
    </>
  )
}

// ScheduleDialog saves when a job runs. pushed: see WhenFields.
export function ScheduleDialog({ app, job, schedule, pushed, onClose }: { app: string; job: string; schedule?: Schedule; pushed?: boolean; onClose: () => void }) {
  const [w, setW] = React.useState(() => whenOf(schedule, pushed ? "none" : "daily"))
  const [busy, setBusy] = React.useState(false)
  const id = `${app}/${job}`
  const p = whenProblems(w)
  const save = async () => {
    if (p.time || p.late) return
    if (nothing(w) && !schedule) return onClose()
    setBusy(true)
    const t = timingOf(w)
    const r = await runAction<unknown>(() => (nothing(w) ? pullApi.removeSchedule(app, job) : pullApi.setSchedule(app, job, t)), {
      success: pushed ? `Saved the alert of ${id}` : nothing(w) ? `${id} runs only when you start it` : { title: `Saved the schedule of ${id}`, description: timingText(t) },
      error: "The schedule was not saved",
      invalidate: scheduleData,
    })
    setBusy(false)
    if (r.ok) onClose()
  }
  return (
    <Shell
      title={pushed ? `Late backups of ${id}` : `Schedule of ${id}`}
      description={pushed ? "Its app sends the backups, so ferrybox cannot start them. It can tell you when they stop coming." : "When ferrybox backs it up by itself. A run that cannot reach the server is tried again."}
      onClose={() => !busy && onClose()}
    >
      <form className="contents" onSubmit={submitTo(() => void save())}>
        <FieldGroup>
          <WhenFields when={w} onChange={setW} pushed={pushed} />
          {schedule?.paused && <p className="text-sm text-muted-foreground">It is paused, and stays so until you resume it.</p>}
        </FieldGroup>
        <FormFooter onClose={onClose} busy={busy} submit="Save" />
      </form>
    </Shell>
  )
}

// ---- a job

const newSource = (kind: SourceKind, taken: string[]): PullJobForm["sources"][number] => {
  const base = kind === "folder" ? "files" : kind === "file" ? "file" : isDatabase(kind) ? kind : "db"
  let name = base
  for (let i = 2; taken.includes(name); i++) name = `${base}-${i}`
  return { kind, name, what: "" }
}

// PullJobDialog says what a job backs up: a new one with its schedule, or
// old changed.
export function PullJobDialog({ app, old, onClose }: { app: PullApp; old?: PullJob; onClose: () => void }) {
  const [start] = React.useState(() => (old ? formOf(app.tenant, old) : undefined))
  const [form, setForm] = React.useState<PullJobForm>(
    () => start ?? { app: app.tenant, job: "", sources: [newSource("folder", [])], login: noLogin, maxSize: "" }
  )
  const [when, setWhen] = React.useState(() => whenOf(undefined, "daily"))
  const [tried, setTried] = React.useState(false)
  const [asked, setAsked] = React.useState(false)
  const pulls = useQuery<{ apps: PullApp[] }>(pullKeys.pulls, { pollMs: asked ? watchMs : undefined }).data?.apps
  const jobs = (pulls?.find((a) => a.tenant === app.tenant) ?? app).jobs
  const set = (x: Partial<PullJobForm>) => setForm({ ...form, ...x })
  const setSource = (i: number, x: Partial<PullJobForm["sources"][number]>) => set({ sources: form.sources.map((s, k) => (k === i ? { ...s, ...x } : s)) })
  const setLogin = (x: Partial<DatabaseLogin>) => set({ login: { ...form.login, ...x } })
  const names = form.sources.map((s) => s.name)
  const databases = form.sources.some((s) => isDatabase(s.kind))
  const job = !form.job
    ? "Give the job a name."
    : appNameProblem(form.job)
      ? "Only lower case letters, digits and -, starting with a letter or digit."
      : !old && jobs.some((j) => j.job === form.job)
        ? `There is already a job ${form.job}.`
        : undefined
  const login = databases ? loginProblem(form.login) : undefined
  const size = sizeProblem(form.maxSize)
  const w = whenProblems(when)
  const bad = !!job || !!login || !!size || form.sources.some((s) => sourceProblem(s, names)) || (!old && !!(w.time || w.late))
  const id = `${app.tenant}/${form.job}`
  const command = bad ? "" : pullCommands.setJob(form)
  const saved = jobs.some((j) => j.job === form.job && pullCommands.setJob(formOf(app.tenant, j)) === command && !formOf(app.tenant, j).lost)
  // same: nothing was changed, so there is nothing to wait for.
  const [same, setSame] = React.useState(false)
  const ask = () => {
    setSame(saved)
    setAsked(true)
  }

  if (asked)
    return (
      <Shell title={old ? `Change ${id}` : `Add ${id}`} description={old ? "The job is saved as a whole: this replaces what it backs up." : "Then it can be run and scheduled here."} onClose={onClose}>
        <CommandStep
          steps={[
            { label: old ? "Save it" : "Add the job", command },
            ...(old || nothing(when) ? [] : [{ label: `Schedule it: ${timingText(timingOf(when)).toLowerCase()}`, command: pullCommands.setSchedule(app.tenant, form.job, timingOf(when)) }]),
            { label: "Check that ferrybox can read it all", command: pullCommands.check(app.tenant) },
          ]}
          done={saved}
          found={same ? `${id} has these settings already.` : `${id} is saved.`}
          next={{
            label: `Open ${form.job}`,
            go: () => {
              onClose()
              navigate(pullJobPath(app.tenant, form.job))
            },
          }}
          onBack={() => setAsked(false)}
        />
      </Shell>
    )
  return (
    <Shell title={old ? `Change ${id}` : `Add a job to ${app.tenant}`} description="A job is one backup: its folders and databases are saved together, as one snapshot." onClose={onClose}>
      <form className="contents" onSubmit={submitTo(() => (bad ? setTried(true) : ask()))}>
        {start?.lost && (
          <Alert>
            <TriangleAlertIcon className="text-status-slow" />
            <AlertTitle>Saving this drops some settings</AlertTitle>
            <AlertDescription>This job has database settings that the command line cannot give, such as a login for each database. The new command replaces them.</AlertDescription>
          </Alert>
        )}
        <FieldGroup>
          {!old && <TextField id="job-name" label="Job" autoFocus placeholder="data" value={form.job} problem={tried ? job : undefined} onChange={(e) => set({ job: e.target.value })} />}
          <FieldSet>
            <FieldLegend variant="label">What to back up</FieldLegend>
            {form.sources.map((s, i) => (
              <SourceFields
                key={i}
                n={i}
                source={s}
                problem={tried ? sourceProblem(s, names) : undefined}
                onChange={(x) => setSource(i, x)}
                onKind={(kind) => setSource(i, newSource(kind, names.filter((_, k) => k !== i)))}
                onRemove={form.sources.length > 1 ? () => set({ sources: form.sources.filter((_, k) => k !== i) }) : undefined}
              />
            ))}
            <Button type="button" variant="outline" size="sm" className="w-fit" onClick={() => set({ sources: [...form.sources, newSource("folder", names)] })}>
              <PlusIcon data-icon="inline-start" />
              Add another
            </Button>
          </FieldSet>
          {databases && <LoginFields login={form.login} problem={tried ? login : undefined} inContainer={app.runtime === "docker" ? app.target : undefined} onChange={setLogin} />}
          <TextField
            id="job-size"
            label="Stop a run after this much new data"
            className="w-32"
            placeholder="50G"
            value={form.maxSize}
            problem={tried ? size : undefined}
            help="Such as 200G. It is 50G unless you say so."
            onChange={(e) => set({ maxSize: e.target.value })}
          />
          {!old && <WhenFields when={when} onChange={setWhen} />}
          {!old && <p className="text-sm text-muted-foreground">Backups are kept for 30 days unless you change it. You can, on the app's page, after the first backup.</p>}
        </FieldGroup>
        <FormFooter onClose={onClose} submit="Continue" />
      </form>
    </Shell>
  )
}

function SourceFields({
  n,
  source: s,
  problem,
  onChange,
  onKind,
  onRemove,
}: {
  n: number
  source: PullJobForm["sources"][number]
  problem?: string
  onChange: (x: Partial<PullJobForm["sources"][number]>) => void
  onKind: (k: SourceKind) => void
  onRemove?: () => void
}) {
  const db = isDatabase(s.kind)
  return (
    <div className="flex flex-col gap-2 rounded-lg border p-3" role="group" aria-label={`Source ${n + 1}`}>
      <div className="flex items-center gap-2">
        <Pick label="Kind" className="min-w-0 flex-1" value={s.kind} onChange={onKind} options={(Object.keys(sourceKinds) as SourceKind[]).map((k) => ({ value: k, label: sourceKinds[k] }))} />
        <Input aria-label="Name in the backup" title="Its name in the backup" className="w-28 sm:w-36" spellCheck={false} autoComplete="off" value={s.name} onChange={(e) => onChange({ name: e.target.value })} />
        <Button type="button" variant="ghost" size="icon-sm" aria-label={`Remove source ${n + 1}`} disabled={!onRemove} onClick={onRemove}>
          <Trash2Icon />
        </Button>
      </div>
      {s.kind !== "redis" && (
        <Input
          aria-label={db ? "Database" : "Path on the server"}
          className="font-mono text-xs"
          spellCheck={false}
          autoComplete="off"
          placeholder={s.kind === "mongodb" ? "every database" : db ? "database name" : s.kind === "folder" ? "/srv/shop/uploads" : s.kind === "sqlite" ? "/srv/shop/data.db" : "/srv/shop/config.json"}
          value={s.what}
          aria-invalid={!!problem}
          onChange={(e) => onChange({ what: e.target.value })}
        />
      )}
      {problem ? (
        <FieldError>{problem}</FieldError>
      ) : (
        <FieldDescription className="text-xs">
          {s.kind === "redis" ? "The whole server, with redis-cli." : db ? "Dumped with the database's own tool, which must be there." : s.kind === "sqlite" ? "Copied safely while the app uses it." : "As the app sees it, inside its container if it has one."}
        </FieldDescription>
      )}
    </div>
  )
}

function LoginFields({ login: l, problem, inContainer, onChange }: { login: DatabaseLogin; problem?: string; inContainer?: string; onChange: (x: Partial<DatabaseLogin>) => void }) {
  const field = (id: keyof DatabaseLogin, label: string, placeholder: string) => (
    <Field>
      <FieldLabel htmlFor={`db-${id}`}>{label}</FieldLabel>
      <Input id={`db-${id}`} className="font-mono text-xs" autoComplete="off" spellCheck={false} placeholder={placeholder} value={l[id]} onChange={(e) => onChange({ [id]: e.target.value })} />
    </Field>
  )
  return (
    <FieldSet>
      <FieldLegend variant="label">Database login (optional)</FieldLegend>
      <FieldDescription>
        {inContainer ? `The tools run in the container ${inContainer}. ` : ""}For all databases of this job. Leave it empty to use what the container's variables say.
      </FieldDescription>
      <div className="grid gap-4 sm:grid-cols-2">
        {inContainer === undefined && field("container", "Container", "the server itself")}
        {field("host", "Host", "localhost")}
        {field("port", "Port", "the usual one")}
        {field("user", "User", "backup")}
        {field("passwordEnv", "Password variable", "PGPASSWORD")}
      </div>
      {problem ? <FieldError>{problem}</FieldError> : <FieldDescription>The variable's name, where the tool runs. ferrybox never takes the password.</FieldDescription>}
    </FieldSet>
  )
}
