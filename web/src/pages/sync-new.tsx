import * as React from "react"
import { PlusIcon } from "lucide-react"

import { LearnMore } from "@/components/learn"
import { useNow } from "@/components/aws-bits"
import { Facts, Failed, Nothing, PageHeader, Reading, Section } from "@/components/page"
import { Command } from "@/components/pull-bits"
import { LoginFields, PickOne, SourceFields, TextField } from "@/components/pull-fields"
import { Segments } from "@/components/segments"
import { State } from "@/components/state"
import { Button } from "@/components/ui/button"
import { Field, FieldError, FieldLabel } from "@/components/ui/field"
import { Spinner } from "@/components/ui/spinner"
import { UntrustedText } from "@/components/untrusted-text"
import { errorMessage, runAction } from "@/lib/actions"
import type { HostsResponse } from "@/lib/api"
import { routeMissing } from "@/lib/aws-databases"
import { type Draft, type DraftState, type Every, type SetupForm, type SetupProblems, draftIs, draftKeys, draftNow, draftOf, draftPath, draftsApi, emptySetup, formOfDraft, hasProblems, newBackupPath, setupProblems } from "@/lib/drafts"
import { plural } from "@/lib/format"
import { hostsKeys } from "@/lib/hosts"
import { visible } from "@/lib/overview"
import { hostName, isDatabase, newSource, pullJobPath, pullKeys, runsAs, runtimes, sourceKinds, sourceWhat, timingText, weekdays, withKind, type Connection, type PullApp, type Runtime } from "@/lib/pulls"
import { queryCache } from "@/lib/query"
import { Link, navigate, useSearchParam } from "@/lib/router"
import { appsPath, errorCode } from "@/lib/sync"
import { useQuery } from "@/lib/use-query"

const everies: { id: Every; name: string }[] = [
  { id: "hours", name: "Every 6 hours" },
  { id: "daily", name: "Every day" },
  { id: "weekly", name: "Every week" },
]
// A Select's value cannot be empty, and no host has a space in its name.
const thisMac = "this mac"

// SyncNewPage (/sync/new) sets a backup up. It leaves a draft with the
// daemon (?draft=), which is approved in a terminal; this page never makes
// anything itself.
export function SyncNewPage() {
  const id = useSearchParam("draft")
  // What was filled in, to change it and ask again.
  const [form, setForm] = React.useState(emptySetup)
  const [sent, setSent] = React.useState<DraftState>()
  const top = React.useRef<HTMLDivElement>(null)
  const was = React.useRef(id)
  React.useEffect(() => {
    if (was.current === id) return
    was.current = id
    top.current?.focus()
  }, [id])
  const drafts = useQuery<{ drafts: DraftState[] }>(draftKeys.list, { pollMs: 30_000 })
  if (routeMissing(drafts.error))
    return (
      <>
        <PageHeader title="New backup" />
        <Nothing>
          This ferrybox cannot take a backup from the dashboard yet: upgrade it first, or start from <Link href="/sync/connections" className="underline underline-offset-4">Connections</Link>.
        </Nothing>
      </>
    )
  return (
    <div ref={top} tabIndex={-1} className="flex flex-col gap-8 outline-none">
      {id ? (
        <Sent
          key={id}
          id={id}
          last={sent?.id === id ? sent : undefined}
          onEdit={(d) => {
            if (d) setForm(formOfDraft(d))
            navigate(newBackupPath)
          }}
          onNew={() => {
            setForm(emptySetup())
            navigate(newBackupPath)
          }}
        />
      ) : (
        <Setup
          form={form}
          setForm={setForm}
          waiting={drafts.data?.drafts ?? []}
          onSent={(d) => {
            setSent(d)
            queryCache.set(draftKeys.draft(d.id), d)
            navigate(draftPath(d.id))
          }}
        />
      )}
    </div>
  )
}

const quiet: SetupProblems = { sources: [] }

function Setup({ form: f, setForm, waiting, onSent }: { form: SetupForm; setForm: (f: SetupForm) => void; waiting: DraftState[]; onSent: (d: DraftState) => void }) {
  const hosts = useQuery<HostsResponse>(hostsKeys.list)
  const connections = useQuery<{ connections: Connection[] }>(pullKeys.connections)
  const apps = useQuery<{ apps: PullApp[] }>(pullKeys.pulls).data?.apps
  const now = useNow()
  const ref = React.useRef<HTMLFormElement>(null)
  const [tried, setTried] = React.useState(false)
  const [busy, setBusy] = React.useState(false)
  const [refused, setRefused] = React.useState<unknown>()
  const all = setupProblems(f)
  // It says nothing about a field before someone tried to send it.
  const p = tried ? all : quiet
  const set = (x: Partial<SetupForm>) => setForm({ ...f, ...x })
  const names = f.sources.map((s) => s.name)
  const setSource = (i: number, x: Partial<SetupForm["sources"][number]>) => set({ sources: f.sources.map((s, k) => (k === i ? { ...s, ...x } : s)) })
  const databases = f.sources.some((s) => isDatabase(s.kind))
  const known = connections.data?.connections ?? []
  const options = [...new Set([...known.map((c) => c.host), ...(hosts.data ? visible(hosts.data).map((h) => h.name) : [])])].filter(Boolean).sort()
  const open = waiting.filter((d) => draftIs(d, now) === "waiting")
  const app = apps?.find((a) => a.tenant === f.app)

  const send = async () => {
    if (hasProblems(all)) {
      setTried(true)
      // After the messages are drawn.
      window.setTimeout(() => ref.current?.querySelector<HTMLElement>("[aria-invalid=true]")?.focus())
      return
    }
    setBusy(true)
    setRefused(undefined)
    const r = await runAction(() => draftsApi.create(draftOf(f, known)), { error: "The backup was not set up", quiet: true, invalidate: draftKeys.list })
    setBusy(false)
    if (r.ok) onSent(r.value)
    else setRefused(r.error)
  }

  return (
    <>
      <PageHeader
        title="New backup"
        summary={<>Say where the app runs and what to save. You approve it once in a terminal. <LearnMore slug="sync/overview" anchor="make-a-backup" what="backups" /></>}
      />
      {open.length > 0 && (
        <Section title="Waiting for your approval" plain>
          <ul className="border-t">
            {open.map((d) => (
              <li key={d.id} className="flex items-center gap-4 border-b py-2.5">
                <Link href={draftPath(d.id)} className="font-medium underline-offset-4 hover:underline">
                  {d.draft.app}/{d.draft.job}
                </Link>
                <span className="text-muted-foreground">{leftText(d, now)}</span>
              </li>
            ))}
          </ul>
        </Section>
      )}
      <form
        ref={ref}
        noValidate
        className="flex max-w-3xl flex-col gap-8"
        onSubmit={(e) => {
          e.preventDefault()
          if (!busy) void send()
        }}
      >
        <Section title="Where it runs" plain>
          <div className="grid items-start gap-5 sm:grid-cols-2">
            <Field data-invalid={!!p.host}>
              <FieldLabel htmlFor="new-host">Host</FieldLabel>
              <PickOne id="new-host" invalid={!!p.host} placeholder={hosts.loading ? "Reading the hosts" : "Pick a host"} value={f.host === "" ? thisMac : (f.host ?? "")} onChange={(v) => set({ host: v === thisMac ? "" : v })} options={[...options.map((h) => ({ value: h, label: h })), { value: thisMac, label: hostName("") }]} />
              {p.host && <FieldError>{p.host}</FieldError>}
            </Field>
            <Field>
              <FieldLabel htmlFor="new-runtime">What it is there</FieldLabel>
              <PickOne id="new-runtime" value={f.runtime} onChange={(runtime) => set({ runtime })} options={(Object.keys(runtimes) as Runtime[]).map((r) => ({ value: r, label: runtimes[r].label }))} />
            </Field>
            {f.runtime !== "host" && <TextField id="new-target" label={runtimes[f.runtime].target!} help={runtimes[f.runtime].hint} value={f.target} problem={p.target} onChange={(e) => set({ target: e.target.value })} />}
          </div>
          {hosts.error && <Failed title="Could not read the hosts" error={hosts.error} onRetry={() => void hosts.refresh()} />}
        </Section>

        <Section title="What to back up" plain>
          <div className="grid items-start gap-5 sm:grid-cols-2">
            <TextField id="new-app" label="App" placeholder="shop" help={app ? "You have this app already: this adds a job to it." : "A short name of your own."} value={f.app} problem={p.app} onChange={(e) => set({ app: e.target.value })} />
            <TextField id="new-job" label="Job" help="One job is one backup of all that is below." value={f.job} problem={p.job} onChange={(e) => set({ job: e.target.value })} />
          </div>
          <div className="mt-3 flex flex-col gap-3">
            {f.sources.map((s, i) => (
              <SourceFields
                key={i}
                n={i}
                inContainer={f.runtime === "docker"}
                source={s}
                problem={p.sources[i]}
                onChange={(x) => setSource(i, x)}
                onKind={(kind) => set({ sources: withKind(f.sources, i, kind) })}
                onRemove={f.sources.length > 1 ? () => set({ sources: f.sources.filter((_, k) => k !== i) }) : undefined}
              />
            ))}
            <Button type="button" variant="outline" size="sm" className="w-fit" disabled={f.sources.length >= 20} onClick={() => set({ sources: [...f.sources, newSource("folder", names)] })}>
              <PlusIcon data-icon="inline-start" />
              Add another
            </Button>
            {databases && <LoginFields login={f.login} problem={p.login} inContainer={f.runtime === "docker" ? f.target : undefined} onChange={(x) => set({ login: { ...f.login, ...x } })} />}
          </div>
        </Section>

        <Section title="When, and for how long" plain>
          <Segments label="How often" value={f.every} options={everies} onPick={(every) => set({ every })} />
          <div className="mt-2 grid items-start gap-5 sm:grid-cols-3">
            {f.every === "weekly" && (
              <Field>
                <FieldLabel htmlFor="new-day">On</FieldLabel>
                <PickOne id="new-day" value={f.weekday} onChange={(weekday) => set({ weekday })} options={Object.entries(weekdays).map(([value, label]) => ({ value, label }))} />
              </Field>
            )}
            {f.every !== "hours" && <TextField id="new-at" label="At" type="time" className="dark:scheme-dark" value={f.at} problem={p.at} onChange={(e) => set({ at: e.target.value })} />}
            <TextField id="new-keep" label="Keep for, in days" inputMode="numeric" value={f.keepDays} problem={p.keepDays} help="The newest 7 are always kept." onChange={(e) => set({ keepDays: e.target.value })} />
          </div>
        </Section>

        {!!refused && (
          <Failed title={errorCode(refused) === "too_many" ? "Three backups wait for your approval already. Answer one, or take one back." : "ferrybox did not take it"} error={new Error(errorMessage(refused))} />
        )}
        <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
          <Button type="submit" aria-disabled={busy}>
            {busy && <Spinner data-icon="inline-start" />}
            Ask for approval
          </Button>
          <p className="text-muted-foreground">Nothing runs yet. You approve it in a terminal on this Mac.</p>
        </div>
      </form>
    </>
  )
}

const leftText = (d: DraftState, now: number) => `Ends in ${Math.max(1, Math.ceil((Date.parse(d.expires) - now) / 60_000))} min`

function Sent({ id, last, onEdit, onNew }: { id: string; last?: DraftState; onEdit: (d?: Draft) => void; onNew: () => void }) {
  const key = draftKeys.draft(id)
  const now = useNow()
  const q = useQuery<DraftState>(key, { pollMs: 5_000 })
  const [busy, setBusy] = React.useState(false)
  const gone = errorCode(q.error) === "not_found"
  const d = q.data ?? last
  if (!d && !gone) return q.error ? <Failed title="Could not read the request" error={q.error} onRetry={() => void q.refresh()} /> : <Reading what="the request" />
  const is = draftNow(d, gone, now)
  const name = d ? `${d.draft.app}/${d.draft.job}` : "New backup"
  const takeBack = async () => {
    setBusy(true)
    const r = await runAction(() => draftsApi.remove(id), { error: "Could not take it back", invalidate: draftKeys.list })
    setBusy(false)
    if (r.ok) onEdit(d?.draft)
  }
  const facts = d && <DraftFacts d={d.draft} />

  if (is === "waiting" && d)
    return (
      <>
        <PageHeader
          title={name}
          summary={
            <span className="flex flex-wrap gap-x-3">
              <State tone="warn">Waiting for your approval</State>
              <span className="text-muted-foreground">{leftText(d, now)}</span>
            </span>
          }
          actions={
            <Button variant="outline" disabled={busy} onClick={() => void takeBack()}>
              Take it back
            </Button>
          }
        />
        {q.error && <Failed title="This may be out of date" error={q.error} />}
        <Section title="Run this in a terminal on this Mac" plain>
          <div className="max-w-3xl">{d.command ? <Command text={d.command} what="the approval command" /> : <Reading what="the command" rows={1} />}</div>
          <p className="max-w-3xl text-muted-foreground">
            It shows the request again and asks for a yes. Compare it with this page: the terminal reads it from ferrybox itself, so a bad page or browser extension cannot decide what ferrybox copies.
          </p>
        </Section>
        <Section title="What you asked for" plain>
          {facts}
        </Section>
      </>
    )
  if (is === "approved" && d)
    return (
      <>
        <PageHeader
          title={name}
          summary={<State tone="ok">Set up</State>}
          actions={
            <>
              <Button variant="outline" onClick={onNew}>
                Set up another
              </Button>
              <Button asChild>
                <Link href={pullJobPath(d.draft.app, d.draft.job)}>Open the job</Link>
              </Button>
            </>
          }
        />
        <p className="text-muted-foreground">The first backup starts now.</p>
        {facts}
      </>
    )
  return (
    <>
      <PageHeader
        title={name}
        summary={<State tone={is === "failed" ? "bad" : "idle"}>{is === "refused" ? "You said no in the terminal" : is === "failed" ? "It could not be set up" : is === "ended" || is === "gone" ? "The request has ended" : "Not known"}</State>}
        actions={<Button onClick={() => onEdit(d?.draft)}>{d ? "Change it and ask again" : "Start again"}</Button>}
      />
      {is === "failed" && d?.error && <Failed title="ferrybox could not make it" error={new Error(d.error)} />}
      <p className="text-muted-foreground">
        {is === "gone" ? "If you approved it, the job is under Backups." : "Nothing was set up."}
        {(is === "ended" || is === "gone") && " A request ends after 15 minutes, or when ferrybox restarts."} <Link href={appsPath} className="underline underline-offset-4">All apps</Link>
      </p>
      {facts}
    </>
  )
}

function DraftFacts({ d }: { d: Draft }) {
  return (
    <>
      <Facts
        items={[
          ["Host", hostName(d.connection.host)],
          ["Runs as", runsAs(d)],
          ["When", timingText(d.schedule)],
          ["Kept for", `${plural(d.keepDays, "day")}, and always the newest ${d.keepLast}`],
        ]}
      />
      <ul className="mt-4 border-t">
        {d.sources.map((s) => (
          <li key={s.name} className="flex flex-wrap gap-x-4 gap-y-0.5 border-b py-2.5">
            <span className="w-44 text-muted-foreground">{sourceKinds[s.kind] ?? s.kind}</span>
            <UntrustedText text={sourceWhat(s)} className="min-w-0 wrap-anywhere" />
            {s.passwordEnv && <span className="text-muted-foreground">password in {s.passwordEnv}</span>}
          </li>
        ))}
      </ul>
    </>
  )
}
