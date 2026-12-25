// "Run a container": an image with its name and ports, the rest behind one
// fold, or all of it from a pasted docker run command. The address opens it
// (/docker/containers?new=run, with &like= for another like one).

import * as React from "react"
import { ChevronRightIcon, CopyIcon } from "lucide-react"
import { toast } from "sonner"

import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Field, FieldContent, FieldDescription, FieldError, FieldGroup, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Select, SelectContent, SelectGroup, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { size } from "@/docker/bits"
import { blocked, containerPath, nameList } from "@/docker/container-actions"
import { cores } from "@/docker/container-limits"
import { GB, type Restart } from "@/docker/data"
import { readRunCommand, writeRunCommand, type RunCommand } from "@/docker/run-command"
import { containerOf, emptyDraft, fill, freePort, fromCommand, fromContainer, insideOf, nameFor, networksOf, notesOf, onNetwork, problemsOf, rowId, specOf, takenBy, withoutSecrets, type Draft, type Filled } from "@/docker/run-draft"
import { Ports, Storage, Values, type RunForm } from "@/docker/run-fields"
import { endLog, factsOf, imagesHere, isCrash, isHere, isMissing, keepImage, limitsFor, needsMet, sizeOf } from "@/docker/run-images"
import { FailedRun, Running, type Step } from "@/docker/run-progress"
import { inTerminal } from "@/docker/run-safety"
import { rules } from "@/docker/rule-store"
import { addContainer, dockerState, setDocker, useDocker } from "@/docker/store"
import { copyText } from "@/lib/actions"
import { plural } from "@/lib/format"
import { navigate, setSearchParams, useSearchParam } from "@/lib/router"

// What a click beside the dialog would lose.
type Hold = "typed" | "busy" | undefined

export function RunDialog() {
  const open = useSearchParam("new") === "run"
  const like = useSearchParam("like")
  const [hold, setHold] = React.useState<Hold>()
  const close = () => {
    setHold(undefined)
    setSearchParams({ new: undefined, like: undefined })
  }
  const keep = (e: Event) => {
    if (hold) e.preventDefault()
  }
  return (
    <Dialog open={open} onOpenChange={(o) => !o && hold !== "busy" && close()}>
      {/* On a phone it is the whole screen, with its buttons at the end of it. */}
      <DialogContent showCloseButton={hold !== "busy"} onInteractOutside={keep} onEscapeKeyDown={keep} className="flex max-h-[calc(100svh-2rem)] flex-col max-sm:h-svh max-sm:max-h-none max-sm:max-w-none max-sm:rounded-none sm:max-w-xl">
        <RunSteps like={like} onHold={setHold} onClose={close} />
      </DialogContent>
    </Dialog>
  )
}

const focusOn = (id: string) => window.requestAnimationFrame(() => document.getElementById(id)?.focus())

function RunSteps({ like, onHold, onClose }: { like?: string; onHold: (h: Hold) => void; onClose: () => void }) {
  const s = useDocker()
  const id = React.useId()
  const why = blocked(s)
  const [model] = React.useState(() => s.containers.find((c) => c.name === like))
  const [draft, setDraft] = React.useState<Draft>(() => (model ? fromContainer(model, s) : emptyDraft))
  // The image the form goes by: not each letter while it is typed.
  const [look, setLook] = React.useState(draft.image)
  const [pasted, setPasted] = React.useState<RunCommand>()
  const [unread, setUnread] = React.useState<string>()
  const [more, setMore] = React.useState(() => draft.env.some((e) => e.missing))
  const [tried, setTried] = React.useState(false)
  const [left, setLeft] = React.useState<string[]>([])
  const [step, setStep] = React.useState<Step>({ at: "form" })
  const timer = React.useRef<number>(undefined)
  const form = React.useRef<HTMLFormElement>(null)
  React.useEffect(() => () => window.clearTimeout(timer.current), [])

  const d = fill(draft, look, s)
  const problems = problemsOf(d, s)
  const name = d.name.trim() || nameFor(d.image.trim(), s, d.base)
  const later = (ms: number, run: () => void) => {
    window.clearTimeout(timer.current)
    timer.current = window.setTimeout(run, ms)
  }
  const set = (change: Partial<Draft>) => {
    setDraft((o) => ({ ...o, ...change }))
    onHold("typed")
  }
  const focus = (key: string) => focusOn(`${id}-${key}`)
  const f: RunForm = {
    id,
    d,
    s,
    set,
    problem: (key) => {
      const p = problems[key]
      return p && (tried || (left.includes(key) && !p.empty)) ? p.text : undefined
    },
    leave: (key) => !left.includes(key) && setLeft([...left, key]),
    focus,
  }

  // readImage takes what is in the image field as a command, if it is one.
  const readImage = (text: string): boolean => {
    const c = readRunCommand(text)
    if (!c) return false
    window.clearTimeout(timer.current)
    onHold("typed")
    if ("error" in c) {
      setDraft({ ...draft, image: text.replace(/\s*\n\s*/g, " ") })
      setUnread(c.error)
      return true
    }
    const next = fromCommand(c, s)
    const wrong = Object.keys(problemsOf(fill(next, next.image, s), s))
    setDraft(next)
    setLook(next.image)
    setPasted(c)
    setUnread(undefined)
    setTried(false)
    setLeft(wrong)
    setMore(next.env.some((e) => e.missing) || c.envFiles.length > 0 || wrong.some(folded))
    return true
  }
  const typeImage = (image: string) => {
    set({ image })
    setUnread(undefined)
    later(400, () => setLook(image.trim()))
  }

  // checked is the form when nothing is wrong with it; else it shows what is.
  const checked = (): Filled | undefined => {
    if (readImage(draft.image)) return undefined
    const now = fill(draft, draft.image.trim(), s)
    const wrong = Object.keys(problemsOf(now, s))
    if (!wrong.length) return now
    setLook(draft.image.trim())
    setTried(true)
    if (wrong.some(folded)) setMore(true)
    window.requestAnimationFrame(() => form.current?.querySelector<HTMLElement>("[aria-invalid=true]")?.focus())
    return undefined
  }
  const submit = (e: React.FormEvent) => {
    e.preventDefault()
    const now = !why && !pasted?.unsafe.length && checked()
    if (now) run(now)
  }
  const copy = () => {
    const now = checked()
    if (!now) return
    const { spec, left } = withoutSecrets(specOf(now, s))
    void copyText(writeRunCommand(spec), left.length ? `the command, without the value of ${nameList(left)}` : "the command")
  }

  // ---- running it: made up, nothing reaches Docker

  const run = (now: Filled) => {
    const image = now.image.trim()
    window.clearTimeout(timer.current)
    onHold("busy")
    setLook(image)
    if (isMissing(image)) {
      setStep({ at: "download", done: 0 })
      return later(1_200, () => fail({ kind: "missing", image }))
    }
    if (isHere(image, s)) return start(now)
    const total = sizeOf(image)!
    const load = (part: number) => {
      if (part > 1) {
        keepImage(image)
        return start(now)
      }
      setStep({ at: "download", done: Math.round(total * part), total })
      later(120, () => load(part + 0.04))
    }
    load(0)
  }
  const fail = (failure: Extract<Step, { at: "failed" }>["why"]) => {
    onHold("typed")
    setStep({ at: "failed", why: failure })
  }
  const start = (now: Filled) => {
    setStep({ at: "start" })
    later(900, () => {
      const state = dockerState()
      const c = containerOf(now, state, Date.now())
      for (const p of now.ports) {
        const udp = !!insideOf(p.inside)?.udp
        const by = p.mac.trim() && takenBy(p.mac, udp, state)
        if (by) return fail({ kind: "port", port: p.mac.trim(), by, free: freePort(Number(p.mac), udp, state, now.ports.map((o) => o.mac.trim())) })
      }
      const facts = factsOf(c.image)
      const lacks = !needsMet(facts, now.env)
      if (isCrash(c.image) || lacks) {
        addContainer({ ...c, state: "stopped", mem: 0, cpu: 0, exit: 1, why: "Ended at once, exit code 1" })
        return fail({ kind: "ended", name: c.name, exit: 1, needs: lacks ? facts?.needs : undefined, log: endLog(c.image) })
      }
      addContainer(c)
      onHold(undefined)
      toast.success(`Started ${c.name}`, { description: c.ports.length ? `On port ${nameList(c.ports)} of this Mac` : undefined })
      navigate(containerPath(c.name), { replace: true })
    })
  }
  // backTo is the form again, where the trouble is.
  const back = () => {
    window.clearTimeout(timer.current)
    onHold("typed")
    const failed = step.at === "failed" ? step.why : undefined
    setStep({ at: "form" })
    if (failed?.kind === "ended") {
      // The one that ended makes room for the next try.
      setDocker({ containers: dockerState().containers.filter((c) => c.name !== failed.name) })
      setMore(true)
      if (failed.needs) return setNeeded(failed.needs)
    }
    if (failed?.kind === "port") focus(`${d.ports.find((p) => p.mac.trim() === failed.port)?.id}-mac`)
    else focus("image")
  }
  const onPort = () => {
    if (step.at !== "failed" || step.why.kind !== "port") return
    const { port, free } = step.why
    const ports = d.ports.map((p) => (p.mac.trim() === port ? { ...p, mac: free } : p))
    setDraft({ ...draft, ports })
    run({ ...d, ports })
  }
  // setNeeded opens the row for a value the image can't do without.
  const setNeeded = (key: string) => {
    const row = d.env.find((e) => e.name.trim() === key) ?? { id: rowId(), name: key, value: "" }
    if (!d.env.includes(row)) set({ env: [...d.env, row] })
    setMore(true)
    focus(`${row.id}-value`)
  }

  if (step.at === "download" || step.at === "start") return <Running name={name} image={d.image.trim()} step={step} onStop={back} />
  if (step.at === "failed") {
    const { why: failed } = step
    return <FailedRun why={failed} onBack={back} onPort={onPort} onOpen={() => failed.kind === "ended" && navigate(containerPath(failed.name), { replace: true })} />
  }

  const settled = !!look && draft.image.trim() === look && !problems.image
  const here = settled && isHere(look, s)
  const bytes = settled ? sizeOf(look) : undefined
  const facts = settled ? factsOf(look) : undefined
  const imageProblem = unread ?? f.problem("image")
  const notes = pasted ? notesOf(pasted) : []
  const unsafe = pasted?.unsafe ?? []

  return (
    <form ref={form} onSubmit={submit} className="contents" noValidate>
      <DialogHeader>
        <DialogTitle className="pr-8 leading-snug wrap-anywhere">{model ? `Run another like ${model.name}` : "Run a container"}</DialogTitle>
        <DialogDescription>{model ? "It gets a name, ports and volumes of its own." : "Name an image, or paste a docker run command."}</DialogDescription>
      </DialogHeader>

      <div className="-mx-4 min-h-0 flex-auto overflow-y-auto px-4 py-1">
        <FieldGroup>
          <Field data-invalid={!!imageProblem}>
            <FieldLabel htmlFor={`${id}-image`}>Image</FieldLabel>
            <Input
              id={`${id}-image`}
              list={`${id}-images`}
              placeholder="postgres:17"
              autoFocus={!model}
              autoComplete="off"
              autoCapitalize="none"
              spellCheck={false}
              value={draft.image}
              onChange={(e) => typeImage(e.target.value)}
              onPaste={(e) => readImage(e.clipboardData.getData("text")) && e.preventDefault()}
              onBlur={() => {
                if (readImage(draft.image)) return
                window.clearTimeout(timer.current)
                setLook(draft.image.trim())
                f.leave("image")
              }}
              aria-invalid={!!imageProblem || undefined}
              aria-describedby={`${id}-image-help`}
            />
            <datalist id={`${id}-images`}>
              {imagesHere(s).map((i) => (
                <option key={i} value={i} />
              ))}
            </datalist>
            <div id={`${id}-image-help`} className="min-h-5">
              {imageProblem ? <FieldError>{imageProblem}</FieldError> : settled && <FieldDescription role="status">{here ? "Already here" : `Will be downloaded${bytes ? `, about ${size(bytes)}` : ""}`}</FieldDescription>}
            </div>
            {facts?.needs && !needsMet(facts, d.env) && (
              <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5">
                <span className="text-warn-text wrap-anywhere">It ends at once without a value for {facts.needs}.</span>
                <Button type="button" variant="outline" size="sm" onClick={() => setNeeded(facts.needs!)}>
                  Set it
                </Button>
              </div>
            )}
          </Field>

          {unsafe.length > 0 && (
            <div role="alert" className="flex flex-col items-start gap-3 border-l-3 border-bad bg-bad-soft px-4 py-3">
              <div className="min-w-0">
                <p className="font-medium">This command asks for too much</p>
                <ul className="mt-1 flex flex-col gap-1 text-muted-foreground">
                  {unsafe.map((u) => (
                    <li key={u.option} className="wrap-anywhere">
                      <code className="font-mono text-xs text-foreground">{u.option}</code> {u.why}
                    </li>
                  ))}
                </ul>
                <p className="mt-1 text-muted-foreground">{inTerminal}</p>
              </div>
              <Button type="button" variant="outline" size="sm" onClick={() => { setPasted({ ...pasted!, unsafe: [], left: [...unsafe.map((u) => u.option), ...pasted!.left] }); focus("name") }}>
                Go on without {unsafe.length === 1 ? "it" : "them"}
              </Button>
            </div>
          )}
          {notes.length > 0 && (
            <div role="status">
              <p>Filled in from the command.</p>
              <ul className="mt-1 flex list-disc flex-col gap-1 pl-4 text-muted-foreground">
                {notes.map((n) => (
                  <li key={n} className="wrap-anywhere">{n}</li>
                ))}
              </ul>
            </div>
          )}

          <Field data-invalid={!!f.problem("name")}>
            <FieldLabel htmlFor={`${id}-name`}>Name</FieldLabel>
            <Input id={`${id}-name`} placeholder={look ? nameFor(look, s, d.base) : "Optional"} autoComplete="off" autoCapitalize="none" spellCheck={false} value={draft.name} onChange={(e) => set({ name: e.target.value })} onBlur={() => f.leave("name")} aria-invalid={!!f.problem("name") || undefined} aria-describedby={f.problem("name") && `${id}-name-error`} />
            {f.problem("name") && <FieldError id={`${id}-name-error`}>{f.problem("name")}</FieldError>}
          </Field>

          <Ports f={f} none={settled && !here && !facts ? "Which ones it uses is not known before the download." : "None: nothing on this Mac can connect to it."} />

          <Collapsible open={more} onOpenChange={setMore} className="border-t pt-2">
            <CollapsibleTrigger asChild>
              <button type="button" className="group flex min-h-9 w-full items-start gap-2 rounded py-2 text-left outline-none focus-visible:ring-2 focus-visible:ring-ring">
                <ChevronRightIcon aria-hidden className="mt-0.5 size-4 shrink-0 text-muted-foreground transition-transform group-data-[state=open]:rotate-90" />
                <span className="min-w-0">
                  <span className="font-medium">More options</span>
                  <span className="ml-2 text-muted-foreground">{inShort(d)}</span>
                </span>
              </button>
            </CollapsibleTrigger>
            <CollapsibleContent className="pt-3 pb-1">
              <More f={f} look={look} />
            </CollapsibleContent>
          </Collapsible>
        </FieldGroup>
      </div>

      <DialogFooter className="flex-row flex-wrap justify-end max-sm:rounded-none">
        {why && <p role="status" className="basis-full text-muted-foreground">{why}</p>}
        <Button type="button" variant="ghost" className="mr-auto -ml-2 text-muted-foreground" onClick={copy}>
          <CopyIcon data-icon="inline-start" />
          Copy as a command
        </Button>
        <Button type="button" variant="outline" onClick={onClose}>
          Cancel
        </Button>
        <Button type="submit" disabled={!!why || unsafe.length > 0} title={why}>
          Run
        </Button>
      </DialogFooter>
    </form>
  )
}

// folded: this problem is about something behind "More options".
const folded = (key: string) => !["image", "name"].includes(key) && !/-(mac|inside)$/.test(key)

// inShort is what "More options" holds, for as long as it is closed too.
function inShort(d: Filled): string {
  const values = d.env.filter((e) => e.name.trim()).length
  const stored = d.mounts.filter((m) => m.to.trim()).length
  const memory = Number(d.memory)
  return [
    d.memory.trim() && memory > 0 ? size(memory * GB) : "no memory limit",
    d.cpus.trim() && Number(d.cpus) > 0 ? cores(Number(d.cpus)) : "no CPU limit",
    values > 0 && plural(values, "value"),
    stored > 0 && `${stored} stored`,
    d.network && `in ${d.network}`,
    d.temporary && "test container",
  ].filter(Boolean).join(", ")
}

const endings: [Restart, string][] = [
  ["no", "It does not start again"],
  ["unless-stopped", "It starts again, unless you stopped it"],
  ["always", "It always starts again"],
]
const own = "own"

function More({ f, look }: { f: RunForm; look: string }) {
  const { d, s, set, id } = f
  const test = rules.use().find((r) => r.kind === "tests")
  const networks = networksOf(s)
  const others = d.network ? onNetwork(d.network, s) : []
  const limits = limitsFor(look, s)
  const bad = (key: string) => f.problem(key)
  // Only a pasted command or another container brings the fourth one.
  const ends: [Restart, string][] = d.restart === "on-failure" ? [...endings, ["on-failure", `It starts again after a failure${d.tries ? `, up to ${plural(d.tries, "time")}` : ""}`]] : endings
  return (
    <FieldGroup>
      <Values f={f} />
      <Storage f={f} />
      <div className="flex flex-col gap-2">
        <div className="grid grid-cols-2 gap-4">
          <Field data-invalid={!!bad("memory")}>
            <FieldLabel htmlFor={`${id}-memory`}>Memory, in GB</FieldLabel>
            <Input id={`${id}-memory`} type="number" inputMode="decimal" step="any" min="0" placeholder="No limit" value={d.memory} onChange={(e) => set({ memory: e.target.value })} onBlur={() => f.leave("memory")} aria-invalid={!!bad("memory") || undefined} aria-describedby={`${id}-limits`} />
            {bad("memory") && <FieldError>{bad("memory")}</FieldError>}
          </Field>
          <Field data-invalid={!!bad("cpus")}>
            <FieldLabel htmlFor={`${id}-cpus`}>CPU, in cores</FieldLabel>
            <Input id={`${id}-cpus`} type="number" inputMode="decimal" step="any" min="0" placeholder="No limit" value={d.cpus} onChange={(e) => set({ cpus: e.target.value })} onBlur={() => f.leave("cpus")} aria-invalid={!!bad("cpus") || undefined} aria-describedby={`${id}-limits`} />
            {bad("cpus") && <FieldError>{bad("cpus")}</FieldError>}
          </Field>
        </div>
        <div id={`${id}-limits`}>
          {d.memory.trim() ? <FieldDescription>The most it may use. {limits.why}</FieldDescription> : <p role="status" className="text-warn-text">Without a limit it can use up all {size(s.vm.memory)}, and every other container stops working.</p>}
        </div>
      </div>
      <Field>
        <FieldLabel htmlFor={`${id}-restart`}>If it ends</FieldLabel>
        <Select value={d.restart} onValueChange={(v) => set({ restart: v as Restart })}>
          <SelectTrigger id={`${id}-restart`} className="w-full">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectGroup>
              {ends.map(([v, text]) => (
                <SelectItem key={v} value={v}>
                  {text}
                </SelectItem>
              ))}
            </SelectGroup>
          </SelectContent>
        </Select>
      </Field>
      <Field orientation="horizontal">
        <Checkbox id={`${id}-test`} checked={d.temporary} onCheckedChange={(v) => set({ temporary: v === true })} aria-describedby={`${id}-test-help`} />
        <FieldContent>
          <FieldLabel htmlFor={`${id}-test`} className="font-normal">Test container</FieldLabel>
          <FieldDescription id={`${id}-test-help`}>{test?.on ? `It stops by itself after ${test.settings.hours} h without activity.` : "It stops by itself when idle, once the rule for test containers is on. It is off now."}</FieldDescription>
        </FieldContent>
      </Field>
      <Field data-invalid={!!bad("network")}>
        <FieldLabel htmlFor={`${id}-network`}>Network</FieldLabel>
        <Select value={d.network || own} onValueChange={(v) => set({ network: v === own ? "" : v })}>
          <SelectTrigger id={`${id}-network`} className="w-full" aria-invalid={!!bad("network") || undefined} aria-describedby={`${id}-network-help`}>
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectGroup>
              <SelectItem value={own}>None of a project</SelectItem>
              {[...new Set([...networks, ...(d.network ? [d.network] : [])])].map((n) => (
                <SelectItem key={n} value={n}>
                  {n}
                </SelectItem>
              ))}
            </SelectGroup>
          </SelectContent>
        </Select>
        <div id={`${id}-network-help`}>
          {bad("network") ? (
            <FieldError>{bad("network")}</FieldError>
          ) : others.length > 0 ? (
            <FieldDescription>It reaches {others.length > 3 ? `${others.slice(0, 2).join(", ")} and ${others.length - 2} more` : nameList(others)} by name.</FieldDescription>
          ) : (
            networks.length > 0 && <FieldDescription>Join a project to reach its containers by name, such as {onNetwork(networks[networks.length - 1], s)[0]}.</FieldDescription>
          )}
        </div>
      </Field>
      <Field data-invalid={!!bad("command")}>
        <FieldLabel htmlFor={`${id}-command`}>Command</FieldLabel>
        <Input id={`${id}-command`} className="font-mono" placeholder="The image's own" autoComplete="off" autoCapitalize="none" spellCheck={false} value={d.command} onChange={(e) => set({ command: e.target.value })} onBlur={() => f.leave("command")} aria-invalid={!!bad("command") || undefined} />
        {bad("command") && <FieldError>{bad("command")}</FieldError>}
      </Field>
    </FieldGroup>
  )
}
