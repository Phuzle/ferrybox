// What a project will be, before anything is made: what is in the way, what
// it still needs, and each service.

import * as React from "react"

import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import { Field, FieldDescription, FieldError, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { cores, nameList, size } from "@/lib/docker"
import { mainFile, planWords, portWords, textOf, toFill, withFile, withPort, type changesOf, type DiffLine, type Draft, type Plan, type PlanService, type Problem } from "@/lib/docker-compose"
import { onPlace, placeName } from "@/lib/docker-place"
import { cn } from "@/lib/utils"
import { ChooseFiles, type Place } from "@/pages/docker/compose-files"

const quiet = "rounded-xs font-medium text-foreground underline decoration-muted-foreground/40 underline-offset-4 outline-none hover:decoration-current focus-visible:ring-2 focus-visible:ring-ring"

// Problems are lines of the files, each with a way there.
export function Problems({ list, onGo, fix }: { list: Problem[]; onGo: (at: Place) => void; fix?: (p: Problem) => React.ReactNode }) {
  return (
    <ul className="flex flex-col gap-1.5 text-muted-foreground">
      {list.map((p, i) => {
        const file = p.file || mainFile
        return (
          <li key={i} className="wrap-anywhere">
            {(p.line || p.file) && (
              <>
                <button type="button" className={quiet} onClick={() => onGo({ file, line: p.line })}>
                  {[p.file && p.file !== mainFile && p.file, p.line && `Line ${p.line}`].filter(Boolean).join(", ") || mainFile}
                </button>
                {": "}
              </>
            )}
            {p.text} {fix?.(p)}
          </li>
        )
      })}
    </ul>
  )
}

function Part({ title, children }: { title: string; children: React.ReactNode }) {
  return (
    <section aria-label={title} className="flex min-w-0 flex-col gap-2.5">
      <h3 className="font-medium">{title}</h3>
      {children}
    </section>
  )
}

export function Refused({ title, ...rest }: { title: string } & React.ComponentProps<typeof Problems>) {
  return (
    <div role="alert" className="border-l-3 border-bad bg-bad-soft px-4 py-3">
      <p className="mb-1 font-medium">{title}</p>
      <Problems {...rest} />
    </div>
  )
}

type Changes = ReturnType<typeof changesOf>

type Props = {
  id: string
  // at is the place it is for.
  at: string
  plan: Plan
  draft: Draft
  edit: boolean
  changes?: Changes
  busy: boolean
  // onDraft: again is for what has to be looked at again at once.
  onDraft: (d: Draft, again?: boolean) => void
  onGo: (at: Place) => void
  onFile: (path: string, list: File[]) => void
}

export function PlanView({ id, at, plan, draft, edit, changes, busy, onDraft, onGo, onFile }: Props) {
  const fill = toFill(plan, draft.values)
  const taken = plan.refused.find((p) => p.code === "name_taken" && !p.line)
  const refused = plan.refused.filter((p) => p !== taken)
  // Ports and names that others have can be changed; the rest is a no.
  const busyOnes = refused.length > 0 && refused.every((p) => p.code)
  const otherPort = (p: Problem) => {
    const text = withPort(textOf(draft.files, mainFile), p)
    return (
      text !== undefined && (
        <button type="button" className={quiet} disabled={busy} onClick={() => onDraft({ ...draft, files: withFile(draft.files, { name: mainFile, text }) }, true)}>
          Use {p.free_port}
        </button>
      )
    )
  }
  return (
    <div className="flex flex-col gap-6">
      {refused.length > 0 && (
        <div className="flex flex-col gap-2">
          <Refused title={busyOnes ? "Something is taken already" : "ferrybox does not do this"} list={refused} onGo={onGo} fix={otherPort} />
          {!busyOnes && <p className="text-muted-foreground">If you need it, start this project with docker compose in a terminal{onPlace(at)}.</p>}
        </div>
      )}

      {plan.missing.length > 0 && (
        <Part title="Files it needs">
          <ul className="flex flex-col divide-y border-y">
            {plan.missing.map((m) => (
              <li key={`${m.for} ${m.path}`} className="flex flex-wrap items-center gap-x-4 gap-y-2 py-2.5">
                <div className="min-w-0 flex-1 basis-56">
                  <p className="font-mono text-xs leading-5 wrap-anywhere">{m.path}</p>
                  <p className="wrap-anywhere text-muted-foreground">{m.text}</p>
                </div>
                {m.can_add ? (
                  <div className="flex gap-1">
                    <Button type="button" variant="ghost" size="sm" disabled={busy} onClick={() => onGo({ file: m.path })}>
                      Paste it
                    </Button>
                    <ChooseFiles disabled={busy} onFiles={(l) => onFile(m.path, l)}>
                      Choose it
                    </ChooseFiles>
                  </div>
                ) : (
                  !!m.line && (
                    <Button type="button" variant="ghost" size="sm" onClick={() => onGo({ file: mainFile, line: m.line })}>
                      Go to line {m.line}
                    </Button>
                  )
                )}
              </li>
            ))}
          </ul>
        </Part>
      )}

      {fill.length > 0 && (
        <Part title="Values it asks for">
          <div className="grid gap-4 sm:grid-cols-2">
            {fill.map((v, i) => (
              <Field key={v.name}>
                <FieldLabel htmlFor={`${id}-value-${i}`} className="font-mono text-xs wrap-anywhere">
                  {v.name}
                </FieldLabel>
                <Input
                  id={`${id}-value-${i}`}
                  autoFocus={i === 0 && !plan.services.length}
                  type={v.secret ? "password" : "text"}
                  autoComplete={v.secret ? "new-password" : "off"}
                  autoCapitalize="none"
                  spellCheck={false}
                  required={v.required}
                  placeholder={v.required ? "" : v.default || "Empty"}
                  value={draft.values[v.name] ?? ""}
                  onChange={(e) => onDraft({ ...draft, values: { ...draft.values, [v.name]: e.target.value } })}
                />
              </Field>
            ))}
          </div>
          <p className="text-muted-foreground">They are written into the project's .env file.</p>
        </Part>
      )}

      {!edit && (
        <Field data-invalid={!!taken} className="sm:max-w-72">
          <FieldLabel htmlFor={`${id}-name`}>Project name</FieldLabel>
          <Input id={`${id}-name`} autoComplete="off" autoCapitalize="none" spellCheck={false} value={draft.name} placeholder={plan.name} onChange={(e) => onDraft({ ...draft, name: e.target.value })} aria-invalid={taken ? true : undefined} aria-describedby={`${id}-name-help`} />
          <div id={`${id}-name-help`}>{taken ? <FieldError>{taken.text}</FieldError> : plan.name_from === "suggested" && !draft.name && <FieldDescription>The file has no name, so this is one from its images.</FieldDescription>}</div>
        </Field>
      )}

      {changes && <Diff changes={changes} />}

      {plan.services.length > 0 && (
        <Part title={edit ? "What it is then" : "What will be made"}>
          <p className="-mt-1.5 text-muted-foreground">{planWords(plan)}</p>
          <ul className="flex flex-col divide-y border-y">
            {plan.services.map((s) => (
              <Service key={s.name} s={s} />
            ))}
          </ul>
          {plan.volumes.some((v) => v.exists) && !edit && <p className="wrap-anywhere">{nameList(plan.volumes.filter((v) => v.exists).map((v) => v.name))} {plan.volumes.filter((v) => v.exists).length === 1 ? "is" : "are"} there already: what is stored in there is used.</p>}
          {plan.warnings.length > 0 && <Problems list={plan.warnings} onGo={onGo} />}
        </Part>
      )}

      {(plan.profiles.length > 0 || plan.asks_open) && (
        <Part title="Choices">
          {plan.profiles.map((p) => (
            <Choice
              key={p.name}
              id={`${id}-profile-${p.name}`}
              on={p.on}
              busy={busy}
              label={`Profile ${p.name}`}
              text={`Also starts ${nameList(p.services)}`}
              onChange={(on) => onDraft({ ...draft, profiles: plan.profiles.filter((o) => (o.name === p.name ? on : o.on)).map((o) => o.name) }, true)}
            />
          ))}
          {plan.asks_open && <Choice id={`${id}-open`} on={draft.open} busy={busy} label="Other computers may reach its ports" text={`As the file says. Without this, only ${at ? `${at} itself` : placeName(at)} does.`} onChange={(open) => onDraft({ ...draft, open }, true)} />}
        </Part>
      )}
    </div>
  )
}

function Choice({ id, on, busy, label, text, onChange }: { id: string; on: boolean; busy: boolean; label: string; text: string; onChange: (on: boolean) => void }) {
  return (
    <div className="flex items-start gap-3">
      <Checkbox id={id} checked={on} disabled={busy} onCheckedChange={(x) => onChange(x === true)} aria-describedby={`${id}-text`} className="mt-0.5" />
      <div className="min-w-0">
        <label htmlFor={id} className="wrap-anywhere">
          {label}
        </label>
        <p id={`${id}-text`} className="wrap-anywhere text-muted-foreground">
          {text}
        </p>
      </div>
    </div>
  )
}

function Service({ s }: { s: PlanService }) {
  const facts = [
    s.containers.length > 1 && `${s.containers.length} containers`,
    ...s.mounts.filter((m) => m.source).map((m) => `${m.type} ${m.source} at ${m.target}${m.read_only ? ", read only" : ""}`),
    s.memory > 0 && `up to ${size(s.memory)}`,
    s.cpus > 0 && `up to ${cores(s.cpus)}`,
    s.once && "runs once and ends",
    s.needs.length > 0 && `after ${nameList(s.needs)}`,
  ].filter(Boolean)
  const open = s.ports.some((p) => p.open)
  return (
    <li className={cn("flex flex-col gap-0.5 py-2.5", !s.on && "text-muted-foreground")}>
      <div className="flex flex-wrap items-baseline justify-between gap-x-4">
        <span className="min-w-0 wrap-anywhere">
          <span className="font-medium">{s.name}</span>
          <span className="ml-2 font-mono text-xs text-muted-foreground">{s.image}</span>
        </span>
        {s.on ? s.ports.length > 0 && <span className="wrap-anywhere tabular-nums">{s.ports.map(portWords).join(", ")}</span> : <span>Off: profile {nameList(s.profiles)}</span>}
      </div>
      {s.on && facts.length > 0 && <p className="wrap-anywhere text-muted-foreground first-letter:uppercase">{facts.join("; ")}</p>}
      {s.on && open && <p className="text-warn-text">Other computers can reach {s.ports.length === 1 ? "this port" : "these ports"}</p>}
    </li>
  )
}

const signs: Record<DiffLine["kind"], string> = { same: " ", gone: "-", new: "+" }

function Diff({ changes }: { changes: Changes }) {
  if (!changes.length)
    return (
      <Part title="What changes">
        <p className="text-muted-foreground">Nothing in the files. What does not run is started again.</p>
      </Part>
    )
  return (
    <Part title="What changes">
      {changes.map((f) => (
        <figure key={f.name} className="min-w-0">
          <figcaption className="mb-1 font-mono text-xs text-muted-foreground">
            {f.name}
            {f.kind !== "changed" && `, ${f.kind}`}
          </figcaption>
          <div role="group" tabIndex={0} aria-label={`Changes in ${f.name}`} className="max-h-72 overflow-auto rounded-lg border font-mono text-xs leading-5 outline-none focus-visible:ring-2 focus-visible:ring-ring">
            <div className="w-max min-w-full py-1">
              {f.hunks.map((h, i) => (
                <div key={i} className={cn(i > 0 && "mt-1 border-t border-dashed pt-1")}>
                  {h.map((l, k) => (
                    <div key={k} className={cn("flex pr-3 whitespace-pre", l.kind === "gone" && "bg-bad-soft text-bad-text", l.kind === "new" && "bg-ok-soft text-ok-text")}>
                      <span aria-hidden className="w-10 shrink-0 pr-2 text-right opacity-60 select-none">
                        {l.now ?? l.was}
                      </span>
                      <span className="w-4 shrink-0">
                        <span aria-hidden>{signs[l.kind]}</span>
                        {l.kind !== "same" && <span className="sr-only">{l.kind === "gone" ? "Removed: " : "Added: "}</span>}
                      </span>
                      {l.text || " "}
                    </div>
                  ))}
                </div>
              ))}
            </div>
          </div>
        </figure>
      ))}
    </Part>
  )
}
