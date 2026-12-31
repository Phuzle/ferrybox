// An app's Logs tab: one service's log, live, as Docker's container page
// reads it (the same stream reader, lib/docker-log).

import * as React from "react"

import { Nothing } from "@/components/page"
import { Segments } from "@/components/segments"
import { Label } from "@/components/ui/label"
import { Switch } from "@/components/ui/switch"
import { clockText } from "@/lib/format"
import { LogStream, levelOf, newLog, type LogState } from "@/lib/docker-log"
import { cn } from "@/lib/utils"
import { appsApi, type App, type Environment } from "@/pages/apps/api"
import { CodeBox } from "@/pages/apps/bits"

const linkWord: Record<LogState["link"], string | undefined> = { connecting: "connecting", live: "live", away: "trying again", ended: undefined }

function useAppLog(app: string, env: string, service: string, on: boolean): LogState {
  const [log, setLog] = React.useState<LogState>(newLog)
  React.useEffect(() => {
    if (!on || !service) return
    const s = new LogStream({ connect: (after, signal) => appsApi.logStream(app, env, service, after, signal), onChange: setLog })
    s.start()
    return () => s.stop()
  }, [app, env, service, on])
  return log
}

export function AppLogs({ a, e }: { a: App; e: Environment }) {
  const services = a.services.filter((s) => s.containers?.some((c) => c.environment === e.name))
  const [picked, setPicked] = React.useState<string>()
  const service = (services.find((s) => s.name === picked) ?? services.find((s) => s.kind === "web") ?? services[0])?.name ?? ""
  const [follow, setFollow] = React.useState(true)
  if (!e.seen) return <Nothing>ferrybox does not know yet what runs here. It asks the host.</Nothing>
  if (services.length === 0) return <Nothing>Nothing runs yet, so there is no log.</Nothing>
  return (
    <>
      <div className="flex flex-wrap items-center gap-3">
        {services.length > 1 && <Segments label="Service" value={service} options={services.map((s) => ({ id: s.name, name: s.name }))} onPick={setPicked} />}
        <div className="flex items-center gap-2">
          <Switch id="follow" checked={follow} onCheckedChange={setFollow} />
          <Label htmlFor="follow">Follow</Label>
        </div>
      </div>
      {/* A new key per service starts its log from nothing. */}
      <ServiceLog key={service} app={a.name} env={e.name} service={service} follow={follow} />
    </>
  )
}

function ServiceLog({ app, env, service, follow }: { app: string; env: string; service: string; follow: boolean }) {
  const log = useAppLog(app, env, service, follow)
  const box = React.useRef<HTMLPreElement>(null)
  React.useEffect(() => {
    if (follow && box.current) box.current.scrollTop = box.current.scrollHeight
  }, [log.rows, follow])
  return (
    <>
      {follow && linkWord[log.link] && <span className="text-muted-foreground">{linkWord[log.link]}</span>}
      <CodeBox ref={box} role="log" aria-label={`Log of ${service}`} className="max-h-[28rem]">
        {log.rows.length === 0 && <span className="text-muted-foreground">{log.why ?? (log.link === "ended" ? "No lines." : "Reading…")}</span>}
        {log.rows.map((l) => {
          const level = levelOf(l.text)
          return (
            <div key={l.id} className={cn("flex gap-3", level === "error" && "text-bad-text", level === "warn" && "text-warn-text")}>
              {l.at && <span className="shrink-0 text-muted-foreground tabular-nums">{clockText(l.at, true)}</span>}
              <span className="whitespace-pre-wrap wrap-anywhere">{l.text}</span>
            </div>
          )
        })}
      </CodeBox>
    </>
  )
}
