// Proposed: what the backups use, how fast that grows, and when this Mac's
// disk is full (T-94).

import * as React from "react"
import { cn } from "cn"

import { plural } from "@/lib/format"
import { formatBytes } from "@/lib/sync"
import { Nothing, Spark, State } from "@/mockup/bits"
import { useParts } from "@/mockup/parts"
import { to } from "@/mockup/route"
import { useWorld, type Tone } from "@/mockup/world"

import { exampleStorage, forecast, spanWords } from "./model"
import { Choice, Pad, useNothing } from "./shared"

const gb = (n: number) => Math.round(n / 1e8) / 10
const signed = (n: number) => (n > 0 ? `+${formatBytes(n)}` : n < 0 ? `-${formatBytes(-n)}` : "No change")

function Meter({ part, className }: { part: number; className?: string }) {
  return (
    <span aria-hidden className={cn("block h-2 rounded-[2px] bg-secondary", className)}>
      <span className="block h-full rounded-[2px] bg-foreground/70" style={{ width: `${Math.min(100, Math.max(0.5, 100 * part))}%` }} />
    </span>
  )
}

export function Storage() {
  const { id, Section, Row, Facts } = useParts()
  const { now } = useWorld()
  const nothing = useNothing()
  const [picked, setPicked] = React.useState("shop")
  const s = React.useMemo(() => exampleStorage(now), [now])
  if (nothing)
    return <Nothing title="No backups yet">After the first backup, its size is written down once a day. The forecast needs a week of sizes.</Nothing>

  const used = s.total[s.total.length - 1].bytes
  const f = forecast(s.total, s.free - s.floor)
  const tone: Tone = f.state !== "full" ? "ok" : f.days < 14 ? "bad" : f.days < 60 ? "warn" : "ok"
  const other = s.disk - s.free - used
  const app = s.apps.find((a) => a.app === picked) ?? s.apps[0]
  const sorted = [...s.apps].sort((a, b) => b.month - a.month)

  return (
    <>
      <div className={cn("grid gap-8", id === "a" && "lg:grid-cols-2")}>
        <Section title="This Mac's disk" action={<State tone={tone}>{f.state === "full" ? `Full in ${spanWords(f.days)}` : f.state === "steady" ? "Not growing" : "Not enough data yet"}</State>}>
          <Pad>
            <div role="img" aria-label={`Backups ${formatBytes(used)}, everything else ${formatBytes(other)}, free ${formatBytes(s.free)}`} className="flex h-7 gap-0.5 overflow-hidden rounded-[3px]">
              <span className="bg-foreground/80" style={{ width: `${(100 * used) / s.disk}%` }} />
              <span className="bg-muted-foreground/40" style={{ width: `${(100 * other) / s.disk}%` }} />
              <span className="flex-1 border border-input" />
            </div>
            <ul className="flex flex-wrap gap-x-5 gap-y-1 text-sm tabular-nums">
              {(
                [
                  ["Backups", used, "bg-foreground/80"],
                  ["Everything else", other, "bg-muted-foreground/40"],
                  ["Free", s.free, "border border-input"],
                ] as const
              ).map(([name, bytes, look]) => (
                <li key={name} className="flex items-center gap-2">
                  <span aria-hidden className={cn("size-3 rounded-[2px]", look)} />
                  {name} <span className="text-muted-foreground">{formatBytes(bytes)}</span>
                </li>
              ))}
            </ul>
          </Pad>
          <Facts
            items={[
              ["Growing by", f.state === "full" ? `${formatBytes(f.perDay * 30)} a month, from the last 30 days` : "Nothing worth counting"],
              ["Backups stop at", `${formatBytes(s.floor)} free${f.state === "full" ? `, around ${new Date(now + f.days * 86_400_000).toLocaleDateString("en-GB", { day: "numeric", month: "long", year: "numeric" })}` : ""}`],
              ["You hear of it", "60 days before, and again 14 days before"],
            ]}
          />
        </Section>
        <Section title="Last 90 days" note="All backups together">
          <Pad>
            <Spark values={s.total.map((p) => gb(p.bytes))} unit="GB" label="Size on disk" />
          </Pad>
        </Section>
      </div>

      <Section title="Growing the fastest" note="Last 30 days">
        {sorted.map((a) => (
          <Row
            key={a.app}
            to={to.backup(a.app)}
            title={a.app}
            detail={`Kept for ${plural(a.keepDays, "day")}`}
            middle={
              <div className="flex items-center gap-3 text-sm tabular-nums">
                <Meter part={a.bytes / used} className="flex-1" />
                <span className="w-18 text-right">{formatBytes(a.bytes)}</span>
              </div>
            }
            state={<span className="block min-w-18 text-right text-sm tabular-nums">{signed(a.month)}</span>}
          />
        ))}
      </Section>

      <Section title="If you kept them longer" action={<Choice label="App" value={app.app} options={s.apps.map((a) => ({ id: a.app, name: a.app }))} onPick={setPicked} />}>
        {app.keepBytes.map((k) => {
          const now = k.days === app.keepDays
          const more = k.bytes - app.bytes
          const fits = more < s.free - s.floor
          return (
            <Row
              key={k.days}
              title={k.days === 365 ? "1 year" : `${k.days} days`}
              detail={now ? "What you have now" : `${signed(more)}`}
              middle={
                <div className="flex items-center gap-3 text-sm tabular-nums">
                  <Meter part={k.bytes / Math.max(...app.keepBytes.map((x) => x.bytes))} className="flex-1" />
                  <span className="w-18 text-right">{formatBytes(k.bytes)}</span>
                </div>
              }
              state={now ? <span className="block min-w-24 text-sm text-muted-foreground">Now</span> : <State tone={fits ? "ok" : "bad"} className="min-w-24">{fits ? "Fits" : "Does not fit"}</State>}
            />
          )
        })}
        <Pad className="text-sm text-muted-foreground">
          <p>An estimate, from how much {app.app} grew in 90 days. Choosing here changes nothing.</p>
        </Pad>
      </Section>
    </>
  )
}
