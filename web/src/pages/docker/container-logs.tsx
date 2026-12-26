// A container's log: search, only errors, follow. Its text is data from a
// program, already without control characters: always shown as text.

import * as React from "react"
import { SearchIcon } from "lucide-react"

import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Switch } from "@/components/ui/switch"
import { blocked, isUp, size, type DockerView } from "@/lib/docker"
import type { Container } from "@/lib/docker-api"
import { firstRows, levelOf, LogStream, mostRows, newLog, type LogState } from "@/lib/docker-log"
import { clockText, dateTime, plural, sentence, timeAgo } from "@/lib/format"
import { usePlace } from "@/lib/use-place"
import { cn } from "@/lib/utils"

const inkOf = { info: "", warn: "text-warn-text", error: "text-bad-text" }

// useLog follows a container's log while on. since changes when it starts or
// stops: a log that had ended goes on then.
function useLog(name: string, since: string, on: boolean): LogState {
  const { api } = usePlace()
  const [log, setLog] = React.useState(newLog)
  const stream = React.useRef<LogStream>(null)
  React.useEffect(() => {
    if (!on) return
    stream.current ??= new LogStream({ connect: (after, signal) => api.logStream(name, firstRows, after, signal), onChange: setLog })
    const s = stream.current
    s.start()
    return () => s.stop()
  }, [name, on, api])
  React.useEffect(() => {
    if (on) stream.current?.wake()
  }, [since, on])
  return log
}

export function ContainerLogs({ v, c }: { v: DockerView; c: Container }) {
  const why = blocked(v)
  const id = React.useId()
  const log = useLog(c.name, c.since, !why)
  const [query, setQuery] = React.useState("")
  const [errors, setErrors] = React.useState(false)
  // held is the log as it was when following stopped, so that nothing moves
  // under the reader.
  const [held, setHeld] = React.useState<LogState>()
  const box = React.useRef<HTMLDivElement>(null)
  const flows = !why && isUp(c) && log.link !== "ended"
  const { rows, skippedAt } = held ?? log
  const follow = !held

  const q = query.trim().toLowerCase()
  const shown = React.useMemo(() => rows.filter((l) => (!errors || levelOf(l.text) === "error") && (!q || l.text.toLowerCase().includes(q))), [rows, errors, q])
  const last = shown[shown.length - 1]?.id
  React.useLayoutEffect(() => {
    const el = box.current
    if (follow && el) el.scrollTop = el.scrollHeight
  }, [last, follow, q, errors])

  const setFollow = (on: boolean) => setHeld(on ? undefined : log)
  const onScroll = () => {
    const el = box.current
    if (!el) return
    // Reading further up stops it, the end starts it again.
    const atEnd = el.scrollHeight - el.scrollTop - el.clientHeight < 24
    if (atEnd !== follow) setFollow(atEnd)
  }
  const waiting = held ? (log.rows[log.rows.length - 1]?.id ?? 0) - (rows[rows.length - 1]?.id ?? 0) : 0
  const today = new Date().toDateString()

  const end =
    why ? `${why}${rows.length ? " These are the last known lines." : ""}`
    : log.link === "away" ? "The connection to the log broke. Trying again."
    : log.link === "ended" && log.why ? sentence(log.why)
    : c.state === "restarting" ? "It keeps ending and starting again."
    : c.state === "stopped" ? `It stopped ${timeAgo(c.since)}, so there are no new lines.`
    : c.state === "paused" ? "It is paused, so there are no new lines."
    : undefined

  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center gap-x-5 gap-y-3">
        <div className="relative max-w-sm min-w-48 flex-1">
          <SearchIcon aria-hidden className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" />
          <Input value={query} onChange={(e) => setQuery(e.target.value)} placeholder="Search the log" className="pl-8" aria-label="Search the log" />
        </div>
        <div className="flex h-8 items-center gap-2">
          <Switch id={`${id}-errors`} checked={errors} onCheckedChange={setErrors} />
          <Label htmlFor={`${id}-errors`} className="font-normal">Only errors</Label>
        </div>
        <div className="flex h-8 items-center gap-2">
          <Switch id={`${id}-follow`} checked={flows && follow} disabled={!flows} onCheckedChange={setFollow} />
          <Label htmlFor={`${id}-follow`} className="font-normal">Follow new lines</Label>
        </div>
      </div>

      <div className="relative">
        <div
          ref={box}
          onScroll={onScroll}
          role="log"
          aria-live="off"
          aria-label={`Log of ${c.name}, newest at the bottom`}
          tabIndex={0}
          className="h-[min(32rem,60vh)] overflow-y-auto rounded-lg bg-muted/40 p-3 font-mono text-xs leading-relaxed outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          {shown.map((l) => {
            const level = levelOf(l.text)
            return (
              <React.Fragment key={l.id}>
                {l.id === skippedAt && <p className="my-1 font-sans text-muted-foreground">Some lines are left out here: it wrote faster than they can be shown.</p>}
                <div className="flex gap-3">
                  {l.at && (
                    <time dateTime={l.at} title={dateTime(l.at)} className="shrink-0 text-muted-foreground tabular-nums">
                      {new Date(l.at).toDateString() === today ? clockText(l.at, true) : new Date(l.at).toLocaleDateString("en-US", { month: "short", day: "numeric" })}
                    </time>
                  )}
                  {level !== "info" && <span className="sr-only">{level}</span>}
                  <span className={cn("min-w-0 wrap-anywhere whitespace-pre-wrap", inkOf[level])}>
                    {l.text}
                    {l.cut && <span className="text-muted-foreground"> (cut here: the line is longer)</span>}
                  </span>
                </div>
              </React.Fragment>
            )
          })}
          {shown.length === 0 && <p className="font-sans text-sm text-muted-foreground">{rows.length === 0 ? (why ? "The log can be read once Docker answers." : log.link === "connecting" ? "Reading the log" : "Nothing yet") : errors && !q ? "No errors in these lines" : "No line matches"}</p>}
          {end && <p role="status" className="mt-2 border-t pt-2 font-sans text-muted-foreground">{end}</p>}
        </div>
        {waiting > 0 && (
          <Button size="sm" className="absolute right-4 bottom-3" onClick={() => setFollow(true)}>
            {plural(waiting, "new line")}
          </Button>
        )}
      </div>

      <p className="text-muted-foreground">
        {c.log_size !== undefined && `${size(c.log_size)} on disk, ${c.log_cap ? `kept under ${size(c.log_cap)}` : "with no size limit"}. `}
        {rows.length >= mostRows ? `The last ${mostRows} lines are shown. ` : ""}Passwords and keys that are recognised are hidden.
      </p>
    </div>
  )
}
