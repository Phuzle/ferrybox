// The host page's "Monitoring": what the server uses now, or how to begin
// measuring it. All of it is on the tab Usage.

import { ArrowRightIcon } from "lucide-react"

import { Section } from "@/components/page"
import { State, toneInk } from "@/components/state"
import { Button } from "@/components/ui/button"
import { timeAgo } from "@/lib/format"
import { fresh, monitorKeys, monitorWords, monitored, timeOf, usagePath, usesOf, type MonitorHost, type MonitorList } from "@/lib/monitor"
import { Link } from "@/lib/router"
import { useQuery } from "@/lib/use-query"

export function HostMonitoring({ name }: { name: string }) {
  const { data } = useQuery<MonitorList>(monitorKeys.list, { pollMs: 30_000 })
  // An older ferrybox has no monitoring.
  if (!data) return null
  const m = data.hosts?.find((x) => x.host === name)
  return (
    <Section title="Monitoring" plain>
      <div className="flex flex-wrap items-center justify-between gap-x-6 gap-y-3 border-t pt-3">
        {monitored(m) ? (
          <On m={m} />
        ) : (
          <p className="min-w-0 flex-1 basis-64 text-muted-foreground">
            {m
              ? "It is off. What was measured before is still here."
              : "See its CPU, memory and disk over time, and get alerts also while this computer sleeps. This puts a small program on the server, and asks you first."}
          </p>
        )}
        <Button asChild variant="outline">
          <Link href={usagePath(name)}>
            {monitored(m) ? "See its usage" : "Set up monitoring"}
            <ArrowRightIcon data-icon="inline-end" />
          </Link>
        </Button>
      </div>
    </Section>
  )
}

function On({ m }: { m: MonitorHost }) {
  const { tone, word } = monitorWords(m)
  const uses = usesOf(m).filter((u) => u.value !== undefined)
  const old = !fresh(m) && m.state !== "starting"
  return (
    <div className="flex min-w-0 flex-wrap items-center gap-x-3">
      <State tone={tone}>{word}</State>
      {uses.length > 0 && (
        <span className="text-muted-foreground tabular-nums">
          {uses.map(({ name, value, tone }, i) => (
            <span key={name}>
              {i > 0 && ", "}
              <span className={old || tone === "ok" ? undefined : toneInk[tone]}>
                {i ? name.toLowerCase() : name} {value}%
              </span>
            </span>
          ))}
          {old && timeOf(m.heard) !== undefined && `, ${timeAgo(m.heard!)}`}
        </span>
      )}
    </div>
  )
}
