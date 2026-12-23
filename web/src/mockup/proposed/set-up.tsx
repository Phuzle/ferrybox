// Proposed: set a backup up in the browser, approve it on this Mac (T-94).
// The browser only saves a draft. What is pulled, and from where, is still
// decided on the daemon's socket: by the command in the terminal.

import * as React from "react"
import { PlusIcon, XIcon } from "lucide-react"

import { Button } from "@/components/ui/button"
import { Field, FieldDescription, FieldError, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { State } from "@/mockup/bits"
import { useParts } from "@/mockup/parts"
import { servers, useWorld } from "@/mockup/world"

import { draftProblems, draftSummary, hasProblems, minute, sourceLabels, type Draft, type SourceKind } from "./model"
import { Choice, Command, Pad, useArrive } from "./shared"

const code = "K7QF"
const lasts = 15 * minute
const often = [
  { id: "6h", name: "Every 6 hours" },
  { id: "day", name: "Every day" },
  { id: "week", name: "Every week" },
] as const

const start: Draft = { host: "", app: "", container: "", sources: [{ id: 1, kind: "folder", what: "" }], every: "day", at: "03:00", keepDays: "30" }

type Stage = { at: "form" } | { at: "waiting"; until: number } | { at: "approved" } | { at: "refused" } | { at: "ended" }

export function SetUp() {
  const [draft, setDraft] = React.useState(start)
  const [stage, setStage] = React.useState<Stage>({ at: "form" })
  const arrived = useArrive<HTMLDivElement>(stage.at)
  const hosts = servers(useWorld())
  const d = { ...draft, host: draft.host || hosts[0]?.name || "web-prod" }
  return (
    <div ref={arrived} tabIndex={-1} className="flex flex-col gap-8 outline-none">
      {stage.at === "form" ? (
        <Form draft={d} hosts={hosts.length ? hosts.map((h) => h.name) : [d.host]} onChange={setDraft} onSend={() => setStage({ at: "waiting", until: Date.now() + lasts })} />
      ) : (
        <Sent draft={d} stage={stage} setStage={setStage} onNew={() => { setDraft(start); setStage({ at: "form" }) }} />
      )}
    </div>
  )
}

function Form({ draft: d, hosts, onChange, onSend }: { draft: Draft; hosts: string[]; onChange: (d: Draft) => void; onSend: () => void }) {
  const { Section } = useParts()
  const id = React.useId()
  const form = React.useRef<HTMLFormElement>(null)
  const [tried, setTried] = React.useState(false)
  const all = draftProblems(d)
  // Say nothing about a field before someone tried to send it.
  const p = tried ? all : { sources: {} as Record<number, string>, app: undefined, container: undefined, at: undefined, keepDays: undefined }
  const set = (x: Partial<Draft>) => onChange({ ...d, ...x })
  const source = (sid: number, x: Partial<Draft["sources"][number]>) => set({ sources: d.sources.map((s) => (s.id === sid ? { ...s, ...x } : s)) })

  return (
    <form
      ref={form}
      noValidate
      className="flex flex-col gap-8"
      onSubmit={(e) => {
        e.preventDefault()
        if (!hasProblems(all)) return onSend()
        setTried(true)
        // After the messages are drawn.
        window.setTimeout(() => form.current?.querySelector<HTMLElement>("[aria-invalid=true]")?.focus())
      }}
    >
      <Section title="What to back up">
        <Pad className="gap-5">
          <div className="grid items-start gap-5 md:grid-cols-3">
            <Field>
              <FieldLabel htmlFor={`${id}host`}>Server</FieldLabel>
              <Select value={d.host} onValueChange={(host) => set({ host })}>
                <SelectTrigger id={`${id}host`} className="w-full">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {hosts.map((h) => (
                    <SelectItem key={h} value={h}>
                      {h}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </Field>
            <Text id={`${id}container`} label="Container" placeholder="shop-web" value={d.container} error={p.container} onChange={(container) => set({ container })} />
            <Text id={`${id}app`} label="Name of the app" placeholder="shop" value={d.app} error={p.app} onChange={(app) => set({ app })} />
          </div>
          <ul className="flex flex-col gap-4">
            {d.sources.map((s, i) => {
              const k = sourceLabels[s.kind]
              return (
                <li key={s.id} className="grid grid-cols-[minmax(0,1fr)_auto] items-start gap-3 md:grid-cols-[13rem_minmax(0,1fr)_auto]">
                  <Field className="col-span-2 md:col-span-1">
                    <FieldLabel htmlFor={`${id}kind${s.id}`}>Kind {i + 1}</FieldLabel>
                    <Select value={s.kind} onValueChange={(kind) => source(s.id, { kind: kind as SourceKind })}>
                      <SelectTrigger id={`${id}kind${s.id}`} className="w-full">
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        {Object.entries(sourceLabels).map(([kind, l]) => (
                          <SelectItem key={kind} value={kind}>
                            {l.label}
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                  </Field>
                  <Text id={`${id}what${s.id}`} label={k.what} placeholder={k.example} value={s.what} error={p.sources[s.id]} onChange={(what) => source(s.id, { what })} />
                  <Button type="button" variant="ghost" size="icon" className="mt-7" aria-label={`Remove ${k.label} ${i + 1}`} disabled={d.sources.length === 1} onClick={() => set({ sources: d.sources.filter((x) => x.id !== s.id) })}>
                    <XIcon />
                  </Button>
                </li>
              )
            })}
          </ul>
          <Button type="button" variant="outline" className="self-start" onClick={() => set({ sources: [...d.sources, { id: Math.max(...d.sources.map((s) => s.id)) + 1, kind: "postgres", what: "" }] })}>
            <PlusIcon data-icon="inline-start" />
            Add another
          </Button>
        </Pad>
      </Section>

      <Section title="When, and for how long">
        <Pad className="gap-5">
          <Choice label="How often" value={d.every} options={often} onPick={(every) => set({ every })} />
          <div className="grid items-start gap-5 sm:grid-cols-2 md:grid-cols-3">
            {d.every !== "6h" && <Text id={`${id}at`} label={d.every === "week" ? "On Sunday at" : "At"} type="time" value={d.at} error={p.at} onChange={(at) => set({ at })} />}
            <Text id={`${id}keep`} label="Keep for, in days" inputMode="numeric" value={d.keepDays} error={p.keepDays} onChange={(keepDays) => set({ keepDays })} />
          </div>
        </Pad>
      </Section>

      <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
        <Button type="submit">Ask for approval</Button>
        <p className="max-w-[60ch] text-sm text-muted-foreground">Nothing runs yet. You approve it in a terminal on this Mac.</p>
      </div>
    </form>
  )
}

function Text({ id, label, error, hint, value, onChange, ...input }: { id: string; label: string; error?: string; hint?: string; value: string; onChange: (v: string) => void } & Omit<React.ComponentProps<"input">, "onChange" | "value" | "id">) {
  return (
    <Field data-invalid={!!error || undefined}>
      <FieldLabel htmlFor={id}>{label}</FieldLabel>
      <Input id={id} className="dark:scheme-dark" value={value} onChange={(e) => onChange(e.target.value)} aria-invalid={!!error || undefined} aria-describedby={error ? `${id}error` : undefined} autoComplete="off" spellCheck={false} {...input} />
      {hint && <FieldDescription>{hint}</FieldDescription>}
      {error && <FieldError id={`${id}error`}>{error}</FieldError>}
    </Field>
  )
}

function Sent({ draft: d, stage, setStage, onNew }: { draft: Draft; stage: Exclude<Stage, { at: "form" }>; setStage: (s: Stage) => void; onNew: () => void }) {
  const { Section, Facts } = useParts()
  const lines = draftSummary(d)
  const facts = <Facts items={lines.map((l) => [l.label, <span key="v" className="break-words">{l.value}</span>])} />

  if (stage.at === "approved")
    return (
      <Section title={`${d.app} is set up`} action={<State tone="ok">Approved</State>}>
        {facts}
        <Pad>
          <p className="text-muted-foreground">The first backup is running now.</p>
          <Button variant="outline" className="self-start" onClick={onNew}>
            Set up another
          </Button>
        </Pad>
      </Section>
    )
  if (stage.at !== "waiting")
    return (
      <Section title={stage.at === "refused" ? "You said no in the terminal" : "The request has ended"} action={<State tone="idle">Nothing was set up</State>}>
        <Pad>
          <p className="max-w-[70ch] text-muted-foreground">{stage.at === "refused" ? "The draft is deleted. What you filled in is still here." : "A request ends after 15 minutes. What you filled in is still here."}</p>
          <Button className="self-start" onClick={() => setStage({ at: "form" })}>
            Change it and ask again
          </Button>
        </Pad>
      </Section>
    )
  return (
    <>
      <Section title="Waiting for your approval" note={<Left until={stage.until} onEnd={() => setStage({ at: "ended" })} />}>
        <Pad>
          <p>Run this in a terminal on this Mac. This page moves on by itself.</p>
          <Command label="the approval command">{`fbx approve ${code}`}</Command>
          <p className="max-w-[70ch] text-sm text-muted-foreground">
            Why not a button here? Whoever gets into this page, or a bad extension in your browser, could then tell ferrybox to copy any file from your servers. The terminal reads the request from ferrybox itself, not from this page. Compare the two before you say yes.
          </p>
          <Button variant="outline" className="self-start" onClick={() => setStage({ at: "form" })}>
            Take it back
          </Button>
        </Pad>
      </Section>
      <Section title={`What you asked for: ${d.app}`}>{facts}</Section>
      <Section title="What the terminal shows" note="Only in this mockup">
        <Pad>
          <pre className="overflow-x-auto rounded-md bg-hull p-4 font-mono text-sm leading-relaxed text-hull-foreground" tabIndex={0} role="region" aria-label="The terminal">
            {`$ fbx approve ${code}\n\nA browser asked to back up "${d.app}":\n\n${lines.map((l) => `  ${l.label.padEnd(8)}${l.value}`).join("\n")}\n\nApprove this? [y/N]`}
          </pre>
          <div className="flex flex-wrap gap-2">
            <Button variant="outline" onClick={() => setStage({ at: "approved" })}>
              Play “y”
            </Button>
            <Button variant="outline" onClick={() => setStage({ at: "refused" })}>
              Play “n”
            </Button>
            <Button variant="outline" onClick={() => setStage({ at: "ended" })}>
              Play 15 minutes passing
            </Button>
          </div>
        </Pad>
      </Section>
    </>
  )
}

function Left({ until, onEnd }: { until: number; onEnd: () => void }) {
  const { now } = useWorld()
  const ended = now >= until
  const end = React.useEffectEvent(onEnd)
  React.useEffect(() => {
    if (ended) end()
  }, [ended])
  const min = Math.min(lasts / minute, Math.max(1, Math.ceil((until - now) / minute)))
  return <>Ends in {min} min</>
}
