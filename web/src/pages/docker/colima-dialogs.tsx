// What is asked before Colima's virtual machine stops, and its settings.

import * as React from "react"

import { Failed } from "@/components/page"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Field, FieldDescription, FieldError, FieldGroup, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Spinner } from "@/components/ui/spinner"
import { runAction } from "@/lib/actions"
import { colimaApi, colimaChanged, formOf, groupsOf, nameOf, rangeOf, readForm, runColima, sizes, stopsText, verbOf, type ColimaProfile, type ColimaQuestion, type ColimaSettings } from "@/lib/docker-colima"
import { refusal } from "@/lib/docker-run"
import { sentence } from "@/lib/format"
import { errorCode } from "@/lib/sync"

type Settings = Partial<ColimaSettings>

// StopDialog asks the daemon what exactly stops, shows that, and has it done.
// Closing it afterwards stops nothing.
export function StopDialog({ profile, action, settings, open, onClose }: { profile: string; action: "stop" | "restart"; settings?: Settings; open: boolean; onClose: () => void }) {
  const [question, setQuestion] = React.useState<ColimaQuestion>()
  const [failed, setFailed] = React.useState<unknown>()
  const [round, setRound] = React.useState(0)
  const [starting, setStarting] = React.useState(false)
  // Why it is asked once more.
  const [again, setAgain] = React.useState("")

  React.useEffect(() => {
    let on = true
    colimaApi.ask(profile, action, settings).then(
      (q) => on && setQuestion(q),
      (e: unknown) => on && setFailed(e)
    )
    return () => {
      on = false
    }
    // They are those it was opened with.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [round])

  const askAgain = (why = "") => {
    setAgain(why)
    setQuestion(undefined)
    setFailed(undefined)
    setRound((n) => n + 1)
  }
  const run = async () => {
    setStarting(true)
    const no = await runColima(profile, action, { settings, token: question!.confirm, started: onClose })
    if (!no) return
    setStarting(false)
    const code = errorCode(no)
    if (code === "confirm_stale") askAgain("The question was too old, so here it is again.")
    else if (code === "changed") askAgain("Something changed meanwhile, so here is the new list.")
    else setFailed(no)
  }

  const verb = verbOf(action).label
  const groups = question ? groupsOf(question) : []
  return (
    <Dialog open={open} onOpenChange={(o) => !o && !starting && onClose()}>
      <DialogContent className="sm:max-w-lg" showCloseButton={!starting}>
        <DialogHeader>
          <DialogTitle className="pr-8 leading-snug wrap-anywhere">
            {verb} {nameOf(profile)}?
          </DialogTitle>
          <DialogDescription>
            {again && `${again} `}
            {failed !== undefined ? "It goes on as before." : question ? stopsText(question.containers.length) : "Volumes and images stay."}
            {failed === undefined && question && action === "restart" && question.containers.length > 0 && " This takes a minute or two."}
          </DialogDescription>
        </DialogHeader>
        {failed !== undefined ? (
          <Failed title="Nothing was stopped" error={failed} onRetry={errorCode(failed) === "kept_by_job" ? undefined : () => askAgain()} />
        ) : !question ? (
          <p role="status" className="flex items-center gap-2 text-muted-foreground">
            <Spinner />
            Looking at what runs
          </p>
        ) : (
          <>
            {question.to && question.from && (
              <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-6 gap-y-1.5">
                <dt className="text-muted-foreground">New settings</dt>
                <dd>{sizes(question.to)}</dd>
                <dt className="text-muted-foreground">Now</dt>
                <dd>{sizes(question.from)}</dd>
              </dl>
            )}
            {groups.length > 0 && (
              <div tabIndex={0} role="group" aria-label="What stops" className="-mx-1 flex max-h-[45vh] flex-col gap-5 overflow-y-auto rounded px-1 outline-none focus-visible:ring-2 focus-visible:ring-ring">
                {groups.map((g) => (
                  <section key={g.back} aria-label={g.title}>
                    <h3 className={g.back === "gone" ? "font-medium text-bad-text" : "font-medium"}>{g.title}</h3>
                    <ul className="mt-1">
                      {g.list.map((c) => (
                        <li key={c.id} className="flex items-baseline gap-3 border-b py-1.5 last:border-b-0">
                          <span className="min-w-0 flex-1 wrap-anywhere">{c.name}</span>
                          <span className="min-w-0 wrap-anywhere text-muted-foreground">{[c.paused && "Paused", c.project].filter(Boolean).join(", ")}</span>
                        </li>
                      ))}
                    </ul>
                  </section>
                ))}
              </div>
            )}
          </>
        )}
        <DialogFooter>
          <Button variant="outline" disabled={starting} onClick={onClose}>
            {failed !== undefined ? "Close" : "Cancel"}
          </Button>
          {failed === undefined && (
            <Button variant={question?.containers.length ? "destructive" : "default"} disabled={starting || !question} onClick={() => void run()}>
              {starting && <Spinner data-icon="inline-start" />}
              {verb}
            </Button>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

const fields: { key: keyof ColimaSettings; label: string }[] = [
  { key: "cpus", label: "Processors" },
  { key: "memory", label: "Memory, in GB" },
  { key: "disk", label: "Disk, in GB" },
]

// SettingsDialog changes Colima's own settings file. While the machine runs
// they wait for a restart, which it offers.
export function SettingsDialog({ p, limits, open, onRestart, onClose }: { p: ColimaProfile; limits: ColimaSettings; open: boolean; onRestart: (s: Settings) => void; onClose: () => void }) {
  const id = React.useId()
  const [form, setForm] = React.useState(() => p.settings && formOf(p.settings))
  const [busy, setBusy] = React.useState(false)
  const [failed, setFailed] = React.useState("")
  const read = form && readForm(form, p, limits)
  const same = !read || (read.bad.length === 0 && Object.keys(read.change).length === 0)
  const range = rangeOf(p, limits)

  const save = async (e: React.FormEvent) => {
    e.preventDefault()
    if (busy || !read || read.bad.length) return
    if (same) return onClose()
    setBusy(true)
    const r = await runAction(() => colimaApi.save(p.name, read.change), {
      success: (s) => ({ title: `Saved the settings of ${nameOf(p.name)}`, description: `${sizes(s.to)}.${s.restart ? " In use after a restart." : ""}` }),
      error: `Could not save the settings of ${nameOf(p.name)}`,
      invalidate: colimaChanged,
      quiet: true,
    })
    setBusy(false)
    if (r.ok) onClose()
    else setFailed(sentence(refusal(r.error).error))
  }

  return (
    <Dialog open={open} onOpenChange={(o) => !o && !busy && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <form onSubmit={(e) => void save(e)} className="contents" noValidate>
          <DialogHeader>
            <DialogTitle className="pr-8 leading-snug wrap-anywhere">Settings of {nameOf(p.name)}</DialogTitle>
            <DialogDescription>{p.settings_why ? "They can't be changed here." : p.running ? "They are in use after a restart, which stops its containers for a moment." : "They are in use from the next start."}</DialogDescription>
          </DialogHeader>
          {p.settings_why && <p className="wrap-anywhere">{sentence(p.settings_why)}</p>}
          {form && (
            <FieldGroup>
              {fields.map(({ key, label }) => {
                const bad = !!read?.bad.includes(key)
                return (
                  <Field key={key} data-invalid={bad}>
                    <FieldLabel htmlFor={`${id}-${key}`}>{label}</FieldLabel>
                    <Input
                      id={`${id}-${key}`}
                      type="number"
                      inputMode="numeric"
                      step="1"
                      min="1"
                      value={form[key]}
                      onChange={(e) => {
                        setForm({ ...form, [key]: e.target.value })
                        setFailed("")
                      }}
                      disabled={busy}
                      aria-invalid={bad}
                      aria-describedby={`${id}-${key}-help`}
                    />
                    {bad ? <FieldError id={`${id}-${key}-help`}>{range[key]}.</FieldError> : <FieldDescription id={`${id}-${key}-help`}>{range[key]}.</FieldDescription>}
                  </Field>
                )
              })}
              {failed && <p role="alert" className="wrap-anywhere text-bad-text">{failed}</p>}
            </FieldGroup>
          )}
          <DialogFooter>
            <Button type="button" variant="outline" disabled={busy} onClick={onClose}>
              {form ? "Cancel" : "Close"}
            </Button>
            {form && (
              <Button type="submit" variant={p.running ? "outline" : "default"} disabled={busy || same || read!.bad.length > 0}>
                {busy && <Spinner data-icon="inline-start" />}
                Save
              </Button>
            )}
            {form && p.running && (
              <Button type="button" disabled={busy || same || read!.bad.length > 0} onClick={() => onRestart(read!.change)}>
                Save and restart
              </Button>
            )}
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
