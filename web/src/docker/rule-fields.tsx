// A rule as a sentence with fields in it, and what it would have done.

import * as React from "react"

import { Input } from "@/components/ui/input"
import { Select, SelectContent, SelectGroup, SelectItem, SelectLabel, SelectTrigger, SelectValue } from "@/components/ui/select"
import { Checkbox } from "@/components/ui/checkbox"
import { Label } from "@/components/ui/label"
import { now } from "@/docker/data"
import { acts, dryRun, every, inTarget, stops, targetsOf, type Act, type Days, type Kind, type Settings } from "@/docker/rule-store"
import { useDocker } from "@/docker/store"
import { clock } from "@/lib/chart"
import { plural, sentence } from "@/lib/format"
import { Link } from "@/lib/router"

type Change = (change: Partial<Settings>) => void

function Pick<T extends string>({ label, value, options, onPick }: { label: string; value: T; options: [T, string][]; onPick: (v: T) => void }) {
  return (
    <Select value={value} onValueChange={(v) => onPick(v as T)}>
      <SelectTrigger aria-label={label}>
        <SelectValue />
      </SelectTrigger>
      <SelectContent>
        <SelectGroup>
          {options.map(([v, name]) => (
            <SelectItem key={v} value={v}>
              {name}
            </SelectItem>
          ))}
        </SelectGroup>
      </SelectContent>
    </Select>
  )
}

function Target({ value, any, onPick }: { value: string; any: string; onPick: (v: string) => void }) {
  const t = targetsOf(useDocker().containers)
  // A rule can be about something that is gone.
  const gone = value !== every && !t.projects.includes(value) && !t.containers.includes(value)
  return (
    <Select value={value} onValueChange={onPick}>
      <SelectTrigger aria-label="Which containers" className="max-w-full">
        <SelectValue />
      </SelectTrigger>
      <SelectContent>
        <SelectGroup>
          <SelectItem value={every}>{any}</SelectItem>
          {gone && <SelectItem value={value}>{value}</SelectItem>}
        </SelectGroup>
        {t.projects.length > 0 && (
          <SelectGroup>
            <SelectLabel>Projects</SelectLabel>
            {t.projects.map((p) => (
              <SelectItem key={p} value={p}>
                {p}
              </SelectItem>
            ))}
          </SelectGroup>
        )}
        {t.containers.length > 0 && (
          <SelectGroup>
            <SelectLabel>Containers</SelectLabel>
            {t.containers.map((c) => (
              <SelectItem key={c} value={c}>
                {c}
              </SelectItem>
            ))}
          </SelectGroup>
        )}
      </SelectContent>
    </Select>
  )
}

// Num keeps what is typed until it is a number in range.
function Num({ label, value, min, max, unit, onChange }: { label: string; value: number; min: number; max: number; unit?: string; onChange: (n: number) => void }) {
  const [text, setText] = React.useState(String(value))
  const n = Number(text)
  const ok = text !== "" && Number.isInteger(n) && n >= min && n <= max
  return (
    <span className="inline-flex items-center gap-1.5">
      <Input
        type="number"
        inputMode="numeric"
        aria-label={label}
        aria-invalid={!ok || undefined}
        title={ok ? undefined : `From ${min} to ${max}`}
        className="w-18"
        required
        min={min}
        max={max}
        value={text}
        onChange={(e) => {
          setText(e.target.value)
          const v = Number(e.target.value)
          if (e.target.value !== "" && Number.isInteger(v) && v >= min && v <= max) onChange(v)
        }}
        onBlur={() => !ok && setText(String(value))}
      />
      {unit}
    </span>
  )
}

const Time = ({ label, value, onChange }: { label: string; value: string; onChange: (v: string) => void }) => <Input type="time" required aria-label={label} className="w-30" value={value} onChange={(e) => e.target.value && onChange(e.target.value)} />

export function RuleSentence({ kind, s, set }: { kind: Kind; s: Settings; set: Change }) {
  const id = React.useId()
  return (
    <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-2.5">
      {kind === "schedule" && (
        <>
          Stop
          <Target value={s.target} any="every container" onPick={(target) => set({ target })} />
          at
          <Time label="Stop at" value={s.stopAt} onChange={(stopAt) => set({ stopAt })} />
          <Pick<Days> label="On which days" value={s.days} options={[["every day", "every day"], ["weekdays", "on weekdays"], ["weekends", "at weekends"]]} onPick={(days) => set({ days })} />
          and
          <Pick label="Start it again" value={s.startAt ? "start" : "stay"} options={[["start", "start it at"], ["stay", "leave it off"]]} onPick={(v) => set({ startAt: v === "start" ? "06:00" : "" })} />
          {s.startAt && <Time label="Start at" value={s.startAt} onChange={(startAt) => set({ startAt })} />}
        </>
      )}
      {kind === "threshold" && (
        <>
          When
          <Target value={s.target} any="any container" onPick={(target) => set({ target })} />
          uses
          <Num label="Percent" value={s.percent} min={10} max={100} unit="%" onChange={(percent) => set({ percent })} />
          of its
          <Pick<Settings["measure"]> label="Of what" value={s.measure} options={[["memory", "memory"], ["CPU", "CPU"]]} onPick={(measure) => set({ measure })} />
          for
          <Num label="Minutes" value={s.minutes} min={1} max={120} unit="min," onChange={(minutes) => set({ minutes })} />
          <Pick<Act> label="Then do" value={s.act} options={Object.entries(acts) as [Act, string][]} onPick={(act) => set({ act })} />
        </>
      )}
      {(kind === "idle" || kind === "tests") && (
        <>
          Stop
          {kind === "idle" ? <Target value={s.target} any="every container" onPick={(target) => set({ target })} /> : <span>test containers</span>}
          after
          <Num label="Hours" value={s.hours} min={1} max={72} unit="h" onChange={(hours) => set({ hours })} />
          without activity
          {kind === "tests" && (
            <span className="inline-flex items-center gap-2 sm:ml-4">
              <Checkbox id={`${id}m`} checked={s.lowMemory} onCheckedChange={(v) => set({ lowMemory: v === true })} />
              <Label htmlFor={`${id}m`} className="font-normal">
                and when memory is low
              </Label>
            </span>
          )}
        </>
      )}
    </div>
  )
}

// spared is what a rule leaves alone, as it is protected. all: nothing is left
// for the rule to do.
export function useSpared(kind: Kind, s: Settings): { names: string[]; all: boolean } {
  const { containers } = useDocker()
  if (!stops(kind, s) || kind === "tests") return { names: [], all: false }
  const list = inTarget(containers, s.target)
  const names = list.filter((c) => c.protected).map((c) => c.name)
  return { names, all: names.length > 0 && names.length === list.length }
}

export function Spared({ kind, s }: { kind: Kind; s: Settings }) {
  const { names, all } = useSpared(kind, s)
  if (!names.length) return null
  if (all) return <p role="alert">{names.length === 1 ? `${names[0]} is protected, so a rule can't stop it.` : `All containers of ${s.target} are protected, so a rule can't stop them.`} Pick another one.</p>
  return (
    <p className="text-muted-foreground">
      Leaves{" "}
      {names.map((n, i) => (
        <React.Fragment key={n}>
          {i > 0 && (i === names.length - 1 ? " and " : ", ")}
          <Link href={`/docker/containers/${n}`} className="text-foreground underline-offset-4 hover:underline">
            {n}
          </Link>
        </React.Fragment>
      ))}{" "}
      running: {names.length === 1 ? "it is" : "they are"} protected.
    </p>
  )
}

// DryRun: the same rule, held against the last 7 days. Nothing runs.
export function DryRun({ kind, s }: { kind: Kind; s: Settings }) {
  const { containers, demo } = useDocker()
  const runs = demo === "empty" ? [] : dryRun(kind, s, containers)
  const shown = runs.slice(0, 5)
  return (
    <div className="flex min-w-0 flex-col gap-2" aria-live="polite">
      <p>{demo === "empty" ? "There were no containers in the last 7 days, so it would have done nothing." : runs.length ? `In the last 7 days this would have run ${runs.length === 1 ? "once" : plural(runs.length, "time")}.` : "In the last 7 days this would not have run."}</p>
      {shown.length > 0 && (
        <ul className="flex flex-col">
          {shown.map((r) => (
            <li key={`${r.at}${r.text}`} className="flex gap-4 py-1 text-muted-foreground">
              <span className="w-28 shrink-0 tabular-nums">{sentence(clock(r.at, now))}</span>
              <span className="min-w-0 wrap-anywhere">{r.text}</span>
            </li>
          ))}
          {runs.length > shown.length && <li className="py-1 text-muted-foreground">and {runs.length - shown.length} more</li>}
        </ul>
      )}
    </div>
  )
}
