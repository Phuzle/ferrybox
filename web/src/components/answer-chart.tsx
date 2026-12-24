import * as React from "react"

import { LineChart } from "@/components/line-chart"
import { Failed, Section } from "@/components/page"
import { Segments } from "@/components/segments"
import { Skeleton } from "@/components/ui/skeleton"
import { type HostsHistory, type Range, answerText, answerTick, answerTimes, gapWords, historyFailed, historyKeys, median, percent, ranges, uptime } from "@/lib/history"
import { useQuery } from "@/lib/use-query"

// AnswerChart is one host's answer time: when it got slow, or stopped.
export function AnswerChart({ host, slow }: { host: string; slow?: boolean }) {
  const [range, setRange] = React.useState<Range>("24h")
  const past = useQuery<HostsHistory>(historyKeys.host(host, range), { pollMs: 5 * 60_000 })
  const values = answerTimes(past.data?.hosts[0])
  const usual = median(values)
  const up = uptime(past.data)
  const tint = slow ? ({ "--chart-line": "var(--warn)", "--chart-fill": "var(--warn)" } as React.CSSProperties) : undefined
  const note = [usual !== undefined && `usually ${answerText(usual)}`, up !== undefined && `up ${percent(up)}`].filter(Boolean).join(", ")
  return (
    <Section plain title="Answer time" note={note} actions={<Segments label="Time" value={range} options={ranges} onPick={setRange} />}>
      {past.loading ? (
        <Skeleton className="h-45 w-full" />
      ) : historyFailed(past.error) ? (
        <Failed title="Could not read the history" error={past.error} onRetry={() => void past.refresh()} />
      ) : (
        <div style={tint}>
          <LineChart
            grid="rows"
            // An empty chart needs no more room than its one line.
            height={values.some((v) => v !== null) ? 180 : 64}
            values={values}
            from={past.data ? Date.parse(past.data.from) : 0}
            to={past.data ? Date.parse(past.data.to) : 1}
            format={answerText}
            tick={answerTick}
            gap={(at) => gapWords(past.data?.hosts ?? [], at)}
            label={`Answer time of ${host}`}
          />
        </div>
      )}
    </Section>
  )
}
