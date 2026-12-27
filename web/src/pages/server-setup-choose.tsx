// The setup's second step: the base steps, what is optional, and the addons.

import * as React from "react"
import {
  ArrowRightIcon,
  BanIcon,
  BoxIcon,
  CloudIcon,
  ContainerIcon,
  GlobeIcon,
  HexagonIcon,
  KeyRoundIcon,
  RocketIcon,
  WaypointsIcon,
  type LucideIcon,
} from "lucide-react"

import { Failed, Section } from "@/components/page"
import { PickOne, TextField } from "@/components/pull-fields"
import { State } from "@/components/state"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import {
  Field,
  FieldDescription,
  FieldError,
  FieldLabel,
} from "@/components/ui/field"
import { Spinner } from "@/components/ui/spinner"
import { useSSHFolder } from "@/hooks/use-ssh-folder"
import { errorMessage, runAction } from "@/lib/actions"
import { plural, sentence } from "@/lib/format"
import { suggestKeyName } from "@/lib/hosts"
import { keysKeys, typeText } from "@/lib/keys"
import type { KeyDetail, KeyList } from "@/lib/keys-api"
import { queryCache } from "@/lib/query"
import {
  blockedBy,
  choiceProblems,
  hasChoiceProblems,
  inputKey,
  isLocked,
  needNames,
  openedPorts,
  pick,
  pickedPlugins,
  planRequest,
  portText,
  questions,
  setupApi,
  type Choice,
  type ChoiceProblems,
  type Look,
  type Plan,
  type PlanRequest,
  type Plugin,
  type PluginInput,
} from "@/lib/server-setup"
import { cn } from "@/lib/utils"
import { NewKeySection } from "@/pages/hosts"
import { storeWords } from "@/pages/keys"

type Props = {
  name: string
  look: Look
  plugins: Plugin[]
  keys: KeyDetail[]
  keysError?: Error
  choice: Choice
  onChange: (c: Choice) => void
  // baseDone: the server has every base step, so the addons come first.
  baseDone: boolean
  onPlan: (p: Plan, r: PlanRequest) => void
}

// What every step's row needs of the page.
type Form = Pick<Props, "look" | "plugins" | "choice" | "onChange" | "keys"> & {
  name: string
  problems: ChoiceProblems
}

export function ChooseStage({
  name,
  look,
  plugins,
  keys,
  keysError,
  choice,
  onChange,
  baseDone,
  onPlan,
}: Props) {
  const form = React.useRef<HTMLFormElement>(null)
  const [tried, setTried] = React.useState(false)
  const [busy, setBusy] = React.useState(false)
  const [refused, setRefused] = React.useState<unknown>()
  const found = choiceProblems(plugins, choice, keys)
  const mine = pickedPlugins(plugins, choice)
  const ports = openedPorts(mine)
  const f: Form = {
    name,
    look,
    plugins,
    choice,
    keys,
    onChange,
    problems: tried ? found : { inputs: {} },
  }

  const review = async () => {
    if (hasChoiceProblems(found)) {
      setTried(true)
      window.setTimeout(() =>
        form.current?.querySelector<HTMLElement>("[aria-invalid=true]")?.focus()
      )
      return
    }
    setBusy(true)
    setRefused(undefined)
    const r = planRequest(plugins, choice)
    const got = await runAction(() => setupApi.plan(name, r), {
      error: "Could not make the plan",
      quiet: true,
    })
    setBusy(false)
    if (got.ok) onPlan(got.value, r)
    else setRefused(got.error)
  }

  const base = (
    <Section title="Base setup" note={baseDone ? "all done" : undefined} plain>
      <ul className="border-t">
        {plugins
          .filter((p) => p.base && !p.optional)
          .map((p) => (
            <BaseStep key={p.id} f={f} p={p} />
          ))}
      </ul>
    </Section>
  )
  const extra = plugins.filter((p) => p.base && p.optional)
  const addons = plugins.filter((p) => !p.base)
  const more = (
    <>
      {extra.length > 0 && (
        <Section title="Optional" plain>
          <ul className="border-t">
            {extra.map((p) => (
              <BaseStep key={p.id} f={f} p={p} />
            ))}
          </ul>
        </Section>
      )}
    </>
  )
  return (
    <form
      ref={form}
      noValidate
      className="flex flex-col gap-9"
      onSubmit={(e) => {
        e.preventDefault()
        if (!busy) void review()
      }}
    >
      {keysError && (
        <Failed
          title="Could not read your keys"
          error={keysError}
          onRetry={() => queryCache.invalidate(keysKeys.list)}
        />
      )}
      {!baseDone && base}
      {!baseDone && more}
      {addons.length > 0 && (
        <Section title="Addons" plain>
          <ul className="grid gap-3 md:grid-cols-2">
            {addons.map((p) => (
              <Addon key={p.id} f={f} p={p} />
            ))}
          </ul>
        </Section>
      )}
      {baseDone && more}
      {baseDone && base}
      {!!refused && (
        <Failed
          title="ferrybox could not make a plan of this"
          error={new Error(errorMessage(refused))}
        />
      )}
      <Bar
        words={
          tried && hasChoiceProblems(found) ? (
            <span role="alert" className="text-bad-text">
              {found.none ?? "Something is missing above."}
            </span>
          ) : (
            <>
              <span className="text-foreground">
                {mine.length ? plural(mine.length, "step") : "Nothing picked"}
              </span>
              {ports.length > 0 &&
                `, opens ${plural(ports.length, "port")}: ${ports.join(", ")}`}
              <span className="block">
                Nothing runs yet. You read the plan first.
              </span>
            </>
          )
        }
      >
        <Button type="submit" aria-disabled={busy}>
          Review the plan
          {busy ? (
            <Spinner data-icon="inline-end" />
          ) : (
            <ArrowRightIcon data-icon="inline-end" />
          )}
        </Button>
      </Bar>
    </form>
  )
}

// Bar holds a stage's way on, in reach however long the page is.
export function Bar({
  words,
  children,
}: {
  words: React.ReactNode
  children: React.ReactNode
}) {
  return (
    <div className="sticky bottom-(--dock-h,0px) z-10 -mx-4 -mb-6 flex flex-wrap items-center justify-between gap-x-6 gap-y-2 border-t bg-background/90 px-4 py-3 backdrop-blur-md lg:-mx-10 lg:-mb-9 lg:px-10">
      <p
        aria-live="polite"
        className="min-w-0 flex-1 basis-56 text-xs text-muted-foreground"
      >
        {words}
      </p>
      <div className="flex items-center gap-2 max-sm:w-full max-sm:[&>:last-child]:flex-1">
        {children}
      </div>
    </div>
  )
}

// useStep is what a row and a card both need to know about a step.
function useStep({ look, plugins, choice, onChange }: Form, p: Plugin) {
  const on = !!choice.picked[p.id]
  const blocked = on ? undefined : blockedBy(plugins, look, choice, p)
  const brings = on
    ? []
    : needNames(plugins, look, p).filter(
        (n) => !plugins.some((x) => x.name === n && choice.picked[x.id])
      )
  return {
    on,
    blocked,
    brings,
    locked: isLocked(look, p),
    toggle: (x: boolean) => onChange(pick(plugins, look, choice, p.id, x)),
  }
}

const list = (names: string[]) =>
  names.join(names.length === 2 ? " and " : ", ")

function BaseStep({ f, p }: { f: Form; p: Plugin }) {
  const s = useStep(f, p)
  const id = `step-${p.id}`
  return (
    <li className="flex items-start gap-3 border-b py-3.5">
      {s.locked ? (
        <Checkbox
          checked
          disabled
          aria-label={`${p.name}: done already`}
          className="mt-0.5"
        />
      ) : (
        <Checkbox
          id={id}
          className="mt-0.5"
          checked={s.on}
          disabled={!!s.blocked}
          onCheckedChange={(v) => s.toggle(v === true)}
          aria-describedby={`${id}-what`}
        />
      )}
      <div className="min-w-0 flex-1">
        <div className="flex flex-wrap items-baseline justify-between gap-x-4">
          {s.locked ? (
            <span className="font-medium">{p.name}</span>
          ) : (
            <label
              htmlFor={id}
              className={cn(
                "font-medium",
                s.blocked && "text-muted-foreground"
              )}
            >
              {p.name}
            </label>
          )}
          {s.locked && (
            <State tone="ok" className="text-xs text-muted-foreground">
              Done already
            </State>
          )}
        </div>
        <p id={`${id}-what`} className="mt-0.5 max-w-2xl text-muted-foreground">
          {sentence(p.summary)}
        </p>
        {s.on && !s.locked && !!p.notes?.length && <Notes notes={p.notes} />}
        {s.blocked && <Why>{s.blocked}</Why>}
        {!s.blocked && !s.locked && s.brings.length > 0 && (
          <Why plain>Needs {list(s.brings)}, which is picked with it.</Why>
        )}
        {s.on && !s.locked && (p.id === "user" || questions(p).length > 0) && (
          <div className="mt-3 grid max-w-2xl items-start gap-4 sm:grid-cols-2">
            <Questions f={f} p={p} />
            {p.id === "user" && <KeyPicker f={f} />}
          </div>
        )}
      </div>
    </li>
  )
}

const icons: Record<string, LucideIcon> = {
  docker: ContainerIcon,
  caddy: GlobeIcon,
  tailscale: WaypointsIcon,
  "node-pm2": HexagonIcon,
  dokploy: RocketIcon,
  coolify: CloudIcon,
}

function Addon({ f, p }: { f: Form; p: Plugin }) {
  const s = useStep(f, p)
  const id = `step-${p.id}`
  const Icon = icons[p.id] ?? BoxIcon
  const off = !!s.blocked
  return (
    <li
      className={cn(
        "relative flex min-w-0 flex-col gap-3 rounded-xl border p-4 transition-colors",
        !off && !s.locked && "hover:border-input has-focus-visible:border-ring",
        s.on && "border-primary/45 bg-primary/5 hover:border-primary/60",
        (off || s.locked) && "bg-muted/40"
      )}
    >
      <div className="flex items-start gap-3">
        <span
          className={cn(
            "grid size-9 shrink-0 place-items-center rounded-lg bg-secondary text-muted-foreground",
            s.on && "bg-primary/12 text-primary"
          )}
        >
          <Icon className="size-4.5" aria-hidden />
        </span>
        <div className="min-w-0 flex-1">
          {s.locked ? (
            <span className="font-medium">{p.name}</span>
          ) : (
            // All of the card picks it.
            <label
              htmlFor={id}
              className={cn(
                "font-medium after:absolute after:inset-0 after:rounded-xl",
                off && "cursor-not-allowed text-muted-foreground"
              )}
            >
              {p.name}
            </label>
          )}
          <p id={`${id}-what`} className="mt-0.5 text-muted-foreground">
            {sentence(p.summary)}
          </p>
        </div>
        {s.locked ? (
          <State tone="ok" className="text-xs text-muted-foreground">
            On this server
          </State>
        ) : (
          <Checkbox
            id={id}
            className="mt-0.5"
            checked={s.on}
            disabled={off}
            onCheckedChange={(v) => s.toggle(v === true)}
            aria-describedby={`${id}-what${off ? ` ${id}-why` : ""}`}
          />
        )}
      </div>
      {off ? (
        <p id={`${id}-why`} className="flex gap-2 text-xs">
          <BanIcon
            className="mt-0.5 size-3.5 shrink-0 text-muted-foreground"
            aria-hidden
          />
          {s.blocked}
        </p>
      ) : (
        !s.locked && (
          <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1 text-xs">
            {needNames(f.plugins, f.look, p).length > 0 && (
              <Meta label="Needs">
                {list(needNames(f.plugins, f.look, p))}, picked with it
              </Meta>
            )}
            <Meta label="Opens">
              {p.ports?.length ? p.ports.map(portText).join(", ") : "No ports"}
            </Meta>
            {p.trusts && <Meta label="Trusts">{p.trusts}</Meta>}
          </dl>
        )
      )}
      {s.on && (
        <div className="relative flex flex-col gap-3 empty:hidden">
          {!!p.notes?.length && <Notes notes={p.notes} />}
          <Questions f={f} p={p} />
        </div>
      )}
    </li>
  )
}

const Meta = ({
  label,
  children,
}: {
  label: string
  children: React.ReactNode
}) => (
  <>
    <dt className="text-muted-foreground">{label}</dt>
    <dd className="wrap-anywhere">{children}</dd>
  </>
)

const Why = ({
  plain,
  children,
}: {
  plain?: boolean
  children: React.ReactNode
}) => (
  <p
    className={cn(
      "mt-1 flex items-start gap-1.5 text-xs",
      plain && "text-muted-foreground"
    )}
  >
    {!plain && (
      <BanIcon
        className="mt-0.5 size-3.5 shrink-0 text-muted-foreground"
        aria-hidden
      />
    )}
    {children}
  </p>
)

function Notes({ notes }: { notes: string[] }) {
  return (
    <ul className="mt-1 flex max-w-2xl flex-col gap-0.5 text-xs text-muted-foreground">
      {notes.map((n) => (
        <li key={n}>{sentence(n)}</li>
      ))}
    </ul>
  )
}

// ---- what a step asks

function Questions({ f, p }: { f: Form; p: Plugin }) {
  const values = f.choice.inputs[p.id] ?? {}
  const set = (id: string, v: string) =>
    f.onChange({
      ...f.choice,
      inputs: { ...f.choice.inputs, [p.id]: { ...values, [id]: v } },
    })
  return questions(p).map((i) => (
    <Question
      key={i.id}
      f={f}
      p={p}
      i={i}
      value={values[i.id] ?? ""}
      onChange={(v) => set(i.id, v)}
    />
  ))
}

function Question({
  f,
  p,
  i,
  value,
  onChange,
}: {
  f: Form
  p: Plugin
  i: PluginInput
  value: string
  onChange: (v: string) => void
}) {
  const id = `in-${p.id}-${i.id}`
  const problem = f.problems.inputs[inputKey(p.id, i.id)]
  const label =
    i.required || i.kind === "bool" ? i.label : `${i.label} (optional)`
  const help = i.help ? sentence(i.help) : undefined
  if (i.kind === "bool")
    return (
      <Field orientation="horizontal" className="items-start sm:col-span-2">
        <Checkbox
          id={id}
          checked={value === "true"}
          onCheckedChange={(v) => onChange(v === true ? "true" : "false")}
        />
        <FieldLabel htmlFor={id} className="font-normal">
          <span className="flex flex-col gap-0.5">
            {i.label}
            {help && <span className="text-muted-foreground">{help}</span>}
          </span>
        </FieldLabel>
      </Field>
    )
  if (i.kind === "select" && i.options?.length)
    return (
      <Field data-invalid={!!problem}>
        <FieldLabel htmlFor={id}>{label}</FieldLabel>
        <PickOne
          id={id}
          value={value}
          invalid={!!problem}
          placeholder="Pick one"
          onChange={onChange}
          options={i.options.map((o) => ({ value: o, label: o }))}
        />
        {problem ? (
          <FieldError>{problem}</FieldError>
        ) : (
          help && <FieldDescription>{help}</FieldDescription>
        )}
      </Field>
    )
  // What the server has now, for the two that change something it has.
  const now =
    p.id === "hostname"
      ? f.look.hostname
      : p.id === "timezone"
        ? f.look.timezone
        : undefined
  const zones = p.id === "timezone"
  return (
    <>
      <TextField
        id={id}
        label={label}
        value={value}
        problem={problem}
        help={now ? `Now ${now}.${help ? ` ${help}` : ""}` : help}
        list={zones ? `${id}-list` : undefined}
        type={i.kind === "email" ? "email" : "text"}
        autoCapitalize="none"
        placeholder={
          i.kind === "host"
            ? "app.example.com"
            : i.kind === "email"
              ? "you@example.com"
              : zones
                ? Intl.DateTimeFormat().resolvedOptions().timeZone
                : undefined
        }
        onChange={(e) => onChange(e.target.value)}
      />
      {zones && (
        <datalist id={`${id}-list`}>
          {Intl.supportedValuesOf("timeZone").map((z) => (
            <option key={z} value={z} />
          ))}
        </datalist>
      )}
    </>
  )
}

// KeyPicker is the key the new user logs in with: one of ferrybox's, or one
// made right here.
function KeyPicker({ f }: { f: Form }) {
  const [making, setMaking] = React.useState(false)
  const folder = useSSHFolder()
  const { keys, choice, onChange, name } = f
  const all = queryCache.state<KeyList>(keysKeys.list).data
  if (making)
    return (
      <div className="sm:col-span-2">
        <NewKeySection
          what={`${name}'s new user`}
          defaultName={suggestKeyName(
            name,
            (all?.keys ?? []).map((k) => k.name)
          )}
          store={storeWords(all?.secret_store, folder)}
          onCreated={(k) => {
            setMaking(false)
            onChange({ ...choice, key: k.name })
          }}
          onCancel={() => setMaking(false)}
        />
      </div>
    )
  const known = keys.some((k) => k.name === choice.key)
  return (
    <Field data-invalid={!!f.problems.key}>
      <FieldLabel htmlFor="setup-key">Key</FieldLabel>
      <div className="flex gap-2">
        {keys.length > 0 && (
          <PickOne
            id="setup-key"
            className="min-w-0 flex-1"
            placeholder="Pick a key"
            invalid={!!f.problems.key}
            value={known ? choice.key! : ""}
            onChange={(key) => onChange({ ...choice, key })}
            options={keys.map((k) => ({
              value: k.name,
              label: `${k.name}, ${typeText(k.type, k.bits)}`,
            }))}
          />
        )}
        <Button
          type="button"
          variant="outline"
          id={keys.length ? undefined : "setup-key"}
          aria-invalid={(!keys.length && !!f.problems.key) || undefined}
          onClick={() => setMaking(true)}
        >
          <KeyRoundIcon data-icon="inline-start" />
          {keys.length ? "New" : "Make a key"}
        </Button>
      </div>
      {f.problems.key ? (
        <FieldError>{f.problems.key}</FieldError>
      ) : (
        <FieldDescription>
          Only its public half goes to the server.
        </FieldDescription>
      )}
    </Field>
  )
}
