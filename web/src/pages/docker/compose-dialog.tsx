// A project from a compose file, new or changed: the files, then what would
// be made of them, then a yes. Compose-job.tsx follows it from there.

import * as React from "react"

import { Command } from "@/components/pull-bits"
import { Failed, Nothing, Reading } from "@/components/page"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Spinner } from "@/components/ui/spinner"
import { errorMessage } from "@/lib/actions"
import { blocked, type DockerView } from "@/lib/docker"
import { changesOf, draftOf, emptyDraft, isEmptyDraft, mainFile, requestOf, sameThings, takeFiles, textOf, withFile, withShown, type ComposeJob, type ComposeList, type Draft, type Plan, type Problem, type ProjectFiles, type TextFile } from "@/lib/docker-compose"
import { onPlace, placeName } from "@/lib/docker-place"
import { refusal } from "@/lib/docker-run"
import { sentence } from "@/lib/format"
import { queryCache } from "@/lib/query"
import { setSearchParams, useSearchParam } from "@/lib/router"
import { useComposePlace } from "@/lib/use-place"
import { useQuery } from "@/lib/use-query"
import { ComposeFiles, type Place } from "@/pages/docker/compose-files"
import { PlanView, Refused } from "@/pages/docker/compose-plan"
import { UnlockRun } from "@/pages/docker/run-progress"

export type Hold = "typed" | "busy" | undefined
// bigDialog is the whole screen on a phone, with its buttons at the end of it.
export const bigDialog = "flex max-h-[calc(100svh-2rem)] flex-col max-sm:h-svh max-sm:max-h-none max-sm:max-w-none max-sm:rounded-none"

// useLast is a value of the address, and after it is gone still the last one:
// a dialog that closes keeps what it shows.
export function useLast(value: string | undefined): string | undefined {
  const [last, setLast] = React.useState(value)
  if (value && value !== last) setLast(value)
  return value ?? last
}

const passwordFor = {
  plan: (at: string) => ({ title: "Your password first", body: `This project uses a folder of ${placeName(at)}, or opens a port to other computers. Type your dashboard password to go on.` }),
  show: { title: "Your password first", body: "To see the passwords and keys in these files, type your dashboard password." },
}

type Look = { at: "files" } | { at: "plan"; plan: Plan; note?: string } | { at: "unlock"; plan: Plan }

type Props = {
  v: DockerView
  // Not shown: it only keeps what it has.
  shown?: boolean
  draft: Draft
  onDraft: (d: Draft) => void
  // edit is the project that is changed, and was its files before.
  edit?: string
  was?: TextFile[]
  // hidden is how many values are left out of the files; onShow asks for them.
  hidden?: number
  onShow?: () => void
  // choice is between this and one container.
  choice?: React.ReactNode
  onHold: (h: Hold) => void
  onClose: () => void
  onStarted: (j: ComposeJob) => void
}

export function ComposeSteps({ v, shown = true, draft, onDraft, edit, was, hidden, onShow, choice, onHold, onClose, onStarted }: Props) {
  const id = React.useId()
  // The place it is for: its calls stay there.
  const on = useComposePlace()
  const [look, setLook] = React.useState<Look>({ at: "files" })
  const [busy, setBusy] = React.useState<"check" | "send">()
  const [errors, setErrors] = React.useState<Problem[]>([])
  const [failed, setFailed] = React.useState<string>()
  const [at, setAt] = React.useState<Place>({ file: mainFile })
  // stale: something was typed since the plan was made.
  const [stale, setStale] = React.useState(false)
  const list = useQuery<ComposeList>(on.keys.list)
  const program = list.data?.program
  const why = blocked(v)
  const plan = look.at === "files" ? undefined : look.plan

  const changed = !!was && JSON.stringify(was) !== JSON.stringify(draft.files)
  const hold: Hold = busy === "send" ? "busy" : (edit ? changed || look.at !== "files" : !isEmptyDraft(draft)) ? "typed" : undefined
  React.useEffect(() => onHold(hold), [hold, onHold])

  // check asks what it would be. The one that is asked last counts.
  const turn = React.useRef(0)
  const check = async (d: Draft, note?: string): Promise<Plan | undefined> => {
    const mine = ++turn.current
    setBusy("check")
    setFailed(undefined)
    try {
      const p = await on.api.check(requestOf(d, edit))
      if (mine !== turn.current) return undefined
      setErrors(p.errors)
      setStale(false)
      if (p.errors.length) {
        const first = p.errors.find((e) => e.line) ?? p.errors[0]
        setLook({ at: "files" })
        setAt({ file: first.file || mainFile, line: first.line })
      } else setLook({ at: "plan", plan: p, note })
      return p
    } catch (e) {
      if (mine === turn.current) {
        setFailed(sentence(refusal(e).error))
        if (refusal(e).code === "no_compose") queryCache.invalidate(on.keys.list)
      }
    } finally {
      if (mine === turn.current) setBusy(undefined)
    }
    return undefined
  }

  const start = async (p: Plan) => {
    const q = requestOf(draft, edit)
    setBusy("send")
    setFailed(undefined)
    try {
      onStarted(await on.api.up(q, p.confirm!))
      queryCache.invalidate(on.changed)
      return
    } catch (e) {
      const no = refusal(e)
      if (no.code === "confirm_stale" || no.code === "not_ok") {
        // It is another one by now, or only the question was too old.
        const now = await check(draft, "Something changed since you looked. This is how it is now.")
        if (now && sameThings(now, p))
          try {
            setBusy("send")
            onStarted(await on.api.up(q, now.confirm!))
            queryCache.invalidate(on.changed)
            return
          } catch (e) {
            setFailed(errorMessage(e))
          }
      } else if (no.code === "locked") setLook({ at: "unlock", plan: p })
      else setFailed(sentence(no.error))
    }
    setBusy(undefined)
  }

  const change = (d: Draft, again?: boolean) => {
    onDraft(d)
    if (again) void check(d)
    else setStale(true)
  }
  const goTo = (place: Place) => {
    if (place.file !== mainFile && !draft.files.some((f) => f.name === place.file)) onDraft({ ...draft, files: withFile(draft.files, { name: place.file, text: "" }) })
    setAt(place)
    setLook({ at: "files" })
  }
  const addFile = async (path: string, chosen: File[]) => {
    const got = await takeFiles(draft.files, chosen, path)
    if (got.problem) return setFailed(got.problem)
    change({ ...draft, files: got.files }, true)
  }
  const setFiles = (files: TextFile[]) => {
    onDraft({ ...draft, files })
    // A line that was wrong may be right now, or another one.
    setErrors([])
  }

  if (!shown) return null
  if (look.at === "unlock") return <UnlockRun why={passwordFor.plan(on.at)} action="Unlock" onBack={() => setLook({ at: "plan", plan: look.plan })} onUnlocked={() => void check(draft)} />

  const submit = (e: React.FormEvent) => {
    e.preventDefault()
    if (busy || why) return
    if (!plan || stale || (!plan.ok && !plan.locked)) return void check(draft)
    if (plan.locked) return setLook({ at: "unlock", plan })
    void start(plan)
  }
  const empty = !textOf(draft.files, mainFile).trim()
  const action = !plan ? (edit ? "See what changes" : "Check it") : stale || (!plan.ok && !plan.locked) ? (plan.services.length ? "Check again" : "Go on") : plan.locked ? "Go on with your password" : edit ? "Apply" : `Start ${plan.name}`
  // Something in the file has to change first: checking again would say the same.
  const stuck = !!plan && !stale && !plan.ok && !plan.locked && (plan.refused.length > 0 || plan.missing.length > 0)
  const missingValue = !!plan && plan.variables.some((x) => x.required && !x.set && !draft.values[x.name])
  return (
    <form onSubmit={submit} className="contents" noValidate>
      <DialogHeader>
        <DialogTitle className="pr-8 leading-snug wrap-anywhere">{edit ? `Edit ${edit}` : "Run a project"}{onPlace(on.at)}</DialogTitle>
        <DialogDescription>{plan && !plan.services.length ? "It needs something from you first. Nothing is made yet." : plan ? (edit ? "Look it over. Nothing changes before you apply it." : "Look it over. Nothing is made before you start it.") : edit ? "Only what changed is made anew. Volumes stay." : `Paste a compose file, drop it here, or choose it.${on.at ? ` A folder in it is one of ${on.at}, so it needs its whole path.` : ""}`}</DialogDescription>
      </DialogHeader>
      {!plan && choice}

      <div className="-mx-4 flex min-h-0 flex-auto flex-col gap-4 overflow-y-auto px-4 py-1">
        {program && !program.ok && (
          <div role="alert" className="flex flex-col gap-3 border-l-3 border-warn bg-warn-soft px-4 py-3">
            <p className="wrap-anywhere">{sentence(program.why ?? "docker compose is not here")}</p>
            {program.install && <Command text={program.install} what="the command that installs it" />}
            <Button type="button" variant="outline" size="sm" className="self-start" onClick={() => queryCache.invalidate(on.keys.list)}>
              Look again
            </Button>
          </div>
        )}
        {failed && (
          <p role="alert" className="border-l-3 border-bad bg-bad-soft px-4 py-3 wrap-anywhere">
            {failed}
          </p>
        )}
        {plan ? (
          <>
            {look.at === "plan" && look.note && (
              <p role="status" className="border-l-3 border-warn bg-warn-soft px-4 py-3">
                {look.note}
              </p>
            )}
            <PlanView id={id} at={on.at} plan={plan} draft={draft} edit={!!edit} changes={was && changesOf(was, draft.files)} busy={!!busy} onDraft={change} onGo={goTo} onFile={(path, l) => void addFile(path, l)} />
          </>
        ) : (
          <>
            {errors.length > 0 && <Refused title={errors.length === 1 ? "There is a mistake in it" : "There are mistakes in it"} list={errors} onGo={setAt} />}
            <ComposeFiles files={draft.files} at={at} problems={errors} onFiles={setFiles} onAt={setAt} />
            {!!hidden && (
              <p className="text-muted-foreground">
                {hidden === 1 ? "One password or key is" : `${hidden} passwords and keys are`} hidden. A line you do not touch keeps its own.{" "}
                <Button type="button" variant="link" className="h-auto p-0" onClick={onShow}>
                  Show them
                </Button>
              </p>
            )}
          </>
        )}
      </div>

      <DialogFooter className="flex-row flex-wrap justify-end max-sm:rounded-none">
        {why && (
          <p role="status" className="basis-full text-muted-foreground">
            {why}
          </p>
        )}
        <Button type="button" variant="outline" disabled={busy === "send"} onClick={() => (plan ? setLook({ at: "files" }) : onClose())}>
          {plan ? "Back to the file" : "Cancel"}
        </Button>
        {!stuck && (
          <Button type="submit" disabled={!!why || !!busy || empty || program?.ok === false || (stale && missingValue) || (!!plan && !stale && missingValue)} title={why}>
            {busy && <Spinner data-icon="inline-start" />}
            {action}
          </Button>
        )}
      </DialogFooter>
    </form>
  )
}

// EditDialog changes a project (/docker/containers?edit=shop).
export function EditDialog({ v, onStarted }: { v: DockerView; onStarted: (j: ComposeJob) => void }) {
  const name = useSearchParam("edit")
  const shown = useLast(name)
  // Each time it is a new one: the files may be others by now.
  const [turn, setTurn] = React.useState({ open: !!name, n: 0 })
  if (turn.open !== !!name) setTurn({ open: !!name, n: turn.n + (name ? 1 : 0) })
  const [hold, setHold] = React.useState<Hold>()
  const close = () => {
    setHold(undefined)
    setSearchParams({ edit: undefined })
  }
  const keep = (e: Event) => {
    if (hold) e.preventDefault()
  }
  return (
    <Dialog open={!!name} onOpenChange={(o) => !o && hold !== "busy" && close()}>
      <DialogContent showCloseButton={hold !== "busy"} onInteractOutside={keep} onEscapeKeyDown={keep} className={`${bigDialog} sm:max-w-2xl`}>
        {shown && <EditOne key={`${shown} ${turn.n}`} v={v} name={shown} onHold={setHold} onClose={close} onStarted={(j) => { setHold(undefined); onStarted(j) }} />}
      </DialogContent>
    </Dialog>
  )
}

function EditOne({ v, name, onHold, onClose, onStarted }: { v: DockerView; name: string } & Pick<Props, "onHold" | "onClose" | "onStarted">) {
  const { at, api } = useComposePlace()
  const [read, setRead] = React.useState<{ project?: ProjectFiles; error?: unknown }>({})
  const [draft, setDraft] = React.useState(emptyDraft)
  const [step, setStep] = React.useState<"edit" | "unlock">("edit")
  const [round, setRound] = React.useState(0)
  // The files are not kept in the cache: they can have passwords in them.
  React.useEffect(() => {
    let on = true
    api.project(name).then(
      (project) => {
        if (!on) return
        setRead({ project })
        setDraft(draftOf(project))
      },
      (error: unknown) => on && setRead({ error })
    )
    return () => {
      on = false
    }
  }, [api, name, round])

  // show reads them once more, with the values. A line that was changed
  // meanwhile stays as it was typed.
  const show = async () => {
    try {
      const now = await api.project(name, true)
      const before = draftOf(read.project!)
      const after = draftOf(now)
      setDraft((d) => ({ ...d, files: d.files.map((f) => ({ ...f, text: withShown(f.text, textOf(before.files, f.name), textOf(after.files, f.name)) })) }))
      setRead({ project: now })
      setStep("edit")
    } catch (e) {
      if (refusal(e).code === "locked") setStep("unlock")
      else setRead({ ...read, error: e })
    }
  }
  if (step === "unlock") return <UnlockRun why={passwordFor.show} action="Show them" onBack={() => setStep("edit")} onUnlocked={() => void show()} />
  if (read.project) return <ComposeSteps v={v} draft={draft} onDraft={setDraft} edit={name} was={draftOf(read.project).files} hidden={read.project.hidden} onShow={() => void show()} onHold={onHold} onClose={onClose} onStarted={onStarted} />
  const none = !!read.error && refusal(read.error).code === "not_found"
  return (
    <>
      <DialogHeader>
        <DialogTitle className="pr-8 leading-snug wrap-anywhere">Edit {name}{onPlace(at)}</DialogTitle>
        <DialogDescription>{none ? "ferrybox changes only what it started." : "Its files are kept by ferrybox."}</DialogDescription>
      </DialogHeader>
      {!read.error ? <Reading what="its files" /> : none ? <Nothing>{name} was not started from here, so ferrybox has no file of it to change.</Nothing> : <Failed title="Its files could not be read" error={read.error} onRetry={() => { setRead({}); setRound(round + 1) }} />}
    </>
  )
}
