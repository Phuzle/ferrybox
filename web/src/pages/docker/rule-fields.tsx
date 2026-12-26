// A rule as a sentence with fields in it, whom it leaves alone, and what it
// would have done.

import * as React from "react"

import { useNow } from "@/components/aws-bits"
import { Checkbox } from "@/components/ui/checkbox"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Select, SelectContent, SelectGroup, SelectItem, SelectLabel, SelectTrigger, SelectValue } from "@/components/ui/select"
import { Skeleton } from "@/components/ui/skeleton"
import { errorMessage } from "@/lib/actions"
import { clock } from "@/lib/chart"
import { containerPath, type Container } from "@/lib/docker-api"
import { aboutContainer, aboutProject, everything, ranText, rulesApi, targetsOf, withOf, type Days, type Draft, type RuleDo, type RuleKind, type RulePreview, type RuleSettings, type Spared as SparedBy } from "@/lib/docker-rules"
import { sentence } from "@/lib/format"
import { Link } from "@/lib/router"
import { cn } from "@/lib/utils"
import { usePlace } from "@/lib/use-place"
import { quietLink } from "@/pages/docker/bits"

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

function About({ value, any, containers, onPick }: { value: string; any: string; containers: Container[]; onPick: (v: string) => void }) {
  const t = targetsOf(containers)
  const known = [everything, ...t.projects.map(aboutProject), ...t.containers.map(aboutContainer)]
  return (
    <Select value={value} onValueChange={onPick}>
      <SelectTrigger aria-label="Which containers" className="max-w-full">
        <SelectValue />
      </SelectTrigger>
      <SelectContent>
        <SelectGroup>
          <SelectItem value={everything}>{any}</SelectItem>
          {/* A rule can be about something that is gone. */}
          {!known.includes(value) && <SelectItem value={value}>{value.slice(value.indexOf(":") + 1)}</SelectItem>}
        </SelectGroup>
        {t.projects.length > 0 && (
          <SelectGroup>
            <SelectLabel>Projects</SelectLabel>
            {t.projects.map((p) => (
              <SelectItem key={p} value={aboutProject(p)}>
                {p}
              </SelectItem>
            ))}
          </SelectGroup>
        )}
        {t.containers.length > 0 && (
          <SelectGroup>
            <SelectLabel>Containers</SelectLabel>
            {t.containers.map((c) => (
              <SelectItem key={c} value={aboutContainer(c)}>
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
function Num({ label, value, min, max, step = 1, unit, onChange }: { label: string; value: number; min: number; max: number; step?: number; unit?: string; onChange: (n: number) => void }) {
  const [text, setText] = React.useState(String(value))
  const fits = (s: string) => s !== "" && Number(s) >= min && Number(s) <= max && (step < 1 || Number.isInteger(Number(s)))
  const ok = fits(text)
  return (
    <span className="inline-flex items-center gap-1.5">
      <Input
        type="number"
        inputMode={step < 1 ? "decimal" : "numeric"}
        aria-label={label}
        aria-invalid={!ok || undefined}
        title={ok ? undefined : `From ${min} to ${max}`}
        className="w-18"
        required
        min={min}
        max={max}
        step={step < 1 ? "any" : step}
        value={text}
        onChange={(e) => {
          setText(e.target.value)
          if (fits(e.target.value)) onChange(Number(e.target.value))
        }}
        onBlur={() => !ok && setText(String(value))}
      />
      {unit}
    </span>
  )
}

export const Time = ({ label, value, onChange }: { label: string; value: string; onChange: (v: string) => void }) => <Input type="time" required aria-label={label} className="w-36 sm:w-30 dark:scheme-dark" value={value} onChange={(e) => e.target.value && onChange(e.target.value)} />

const dos: [RuleDo, string][] = [
  ["tell", "tell me"],
  ["restart", "restart it"],
  ["stop", "stop it"],
  ["limit", "limit it to"],
]

export function RuleSentence({ kind, d, set, containers, cpus }: { kind: RuleKind; d: Draft; set: (change: Partial<Draft>) => void; containers: Container[]; cpus?: number }) {
  const id = React.useId()
  const about = (any: string) => <About value={d.about} any={any} containers={containers} onPick={(v) => set({ about: v })} />
  return (
    <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-2.5">
      {kind === "schedule" && (
        <>
          Stop
          {about("every container")}
          at
          <Time label="Stop at" value={d.stop_at} onChange={(stop_at) => set({ stop_at })} />
          <Pick<Days> label="On which days" value={d.days} options={[["daily", "every day"], ["weekdays", "on weekdays"], ["weekends", "at weekends"]]} onPick={(days) => set({ days })} />
          and
          <Pick label="Start it again" value={d.start_at ? "start" : "stay"} options={[["start", "start it at"], ["stay", "leave it off"]]} onPick={(v) => set({ start_at: v === "start" ? "06:00" : "" })} />
          {d.start_at && <Time label="Start at" value={d.start_at} onChange={(start_at) => set({ start_at })} />}
        </>
      )}
      {kind === "threshold" && (
        <>
          When
          {about("any container")}
          uses
          <Num label="Percent" value={d.percent} min={10} max={100} unit="%" onChange={(percent) => set({ percent })} />
          of its
          <Pick<Draft["of"]> label="Of what" value={d.of} options={[["memory", "memory"], ["cpu", "CPU"]]} onPick={(of) => set(withOf(d, of))} />
          for
          <Num label="Minutes" value={d.minutes} min={1} max={120} unit="min," onChange={(minutes) => set({ minutes })} />
          <Pick<RuleDo> label="Then do" value={d.do} options={dos.filter(([v]) => v !== "limit" || d.of === "cpu")} onPick={(v) => set({ do: v })} />
          {d.do === "limit" && <Num label="Cores" value={d.cores} min={0.1} max={cpus ?? 1024} step={0.1} unit={d.cores === 1 ? "core" : "cores"} onChange={(cores) => set({ cores })} />}
        </>
      )}
      {(kind === "idle" || kind === "tests") && (
        <>
          Stop
          {kind === "idle" ? about("every container") : <span>test containers</span>}
          after
          <Num label="Hours" value={d.hours} min={1} max={72} unit="h" onChange={(hours) => set({ hours })} />
          without activity
          {kind === "tests" && (
            <span className="inline-flex items-center gap-2 sm:ml-4">
              <Checkbox id={`${id}m`} checked={d.low_memory} onCheckedChange={(v) => set({ low_memory: v === true })} />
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

export function Names({ list }: { list: string[] }) {
  const { at } = usePlace()
  return list.map((n, i) => (
    <React.Fragment key={n}>
      {i > 0 && (i === list.length - 1 ? " and " : ", ")}
      <Link href={containerPath(n, at)} className={quietLink}>
        {n}
      </Link>
    </React.Fragment>
  ))
}

const few = 6

export function Spared({ about, by }: { about: string; by: SparedBy }) {
  const { names, all } = by
  if (!names.length) return null
  const one = names.length === 1
  if (all)
    return (
      <p role="alert">
        {one ? `${names[0]} is protected, so no rule touches it.` : `All containers of ${about} are protected, so no rule touches them.`} Pick something else, or turn that off on {one ? "its page" : "their pages"}.
      </p>
    )
  return (
    <p className="text-muted-foreground">
      Leaves <Names list={names.length > few ? names.slice(0, few - 1) : names} />
      {names.length > few && `, and ${names.length - few + 1} more`} alone: {one ? "it is" : "they are"} protected.
    </p>
  )
}

// DryRun: the same rule, held against the last 7 days. Nothing is done.
export function DryRun({ kind, settings }: { kind: RuleKind; settings: RuleSettings }) {
  const place = usePlace().at
  const key = JSON.stringify([kind, settings])
  const now = useNow()
  const [got, setGot] = React.useState<{ key: string; data?: RulePreview; error?: string }>()
  React.useEffect(() => {
    const stop = new AbortController()
    // Not for each digit that is typed.
    const timer = window.setTimeout(() => {
      const [k, s] = JSON.parse(key) as [RuleKind, RuleSettings]
      rulesApi(place).preview(k, s, stop.signal).then(
        (data) => !stop.signal.aborted && setGot({ key, data }),
        (e) => !stop.signal.aborted && setGot({ key, error: errorMessage(e) })
      )
    }, 300)
    return () => {
      window.clearTimeout(timer)
      stop.abort()
    }
  }, [key, place])
  if (!got)
    return (
      <div role="status" className="flex h-5 items-center">
        <span className="sr-only">Working out what this would have done</span>
        <Skeleton className="h-3 w-72 max-w-full" />
      </div>
    )
  const p = got.data
  const at = (iso: string) => clock(Date.parse(iso), now)
  const shown = p?.runs.slice(0, 5) ?? []
  return (
    <div className={cn("flex min-w-0 flex-col gap-2 transition-opacity", got.key !== key && "opacity-50")} aria-live="polite" aria-busy={got.key !== key}>
      {got.error ? (
        <p>Could not work out what this would have done. {got.error}</p>
      ) : (
        p && (
          <>
            <p>{ranText(p, at, now)}</p>
            {shown.length > 0 && (
              <ul className="flex flex-col">
                {shown.map((r) => (
                  <li key={`${r.at}${r.text}`} className="flex gap-4 py-1 text-muted-foreground">
                    <span className="w-28 shrink-0 tabular-nums">{sentence(at(r.at))}</span>
                    <span className="min-w-0 wrap-anywhere">{r.text}</span>
                  </li>
                ))}
                {p.total > shown.length && <li className="py-1 text-muted-foreground">and {p.total - shown.length} more</li>}
              </ul>
            )}
            {p.measured && <p className="text-xs text-muted-foreground">{p.note}</p>}
          </>
        )
      )}
    </div>
  )
}
