// What ferrybox does on a server to switch monitoring on or off, as it goes:
// the steps, the sudo password if it needs one, and how it ended.

import * as React from "react"
import { toast } from "sonner"

import { useNow } from "@/components/aws-bits"
import { Steps } from "@/components/steps"
import { Button } from "@/components/ui/button"
import { DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { fullStop, sentence } from "@/lib/format"
import type { Prompt } from "@/lib/keys-api"
import { monitorChanged, monitorKeys, type MonitorJob } from "@/lib/monitor"
import { queryCache } from "@/lib/query"
import { visibleText } from "@/lib/untrusted"
import { useQuery } from "@/lib/use-query"
import { PromptBox } from "@/pages/keys"

const titles: Record<MonitorJob["kind"], [during: string, failed: string]> = {
  on: ["Switching on for", "Monitoring was not switched on for"],
  off: ["Switching off for", "Monitoring was not switched off for"],
  update: ["Working on", "This did not work on"],
}
export const jobTitle = (j: MonitorJob, host: string) => `${titles[j.kind]?.[j.state === "failed" ? 1 : 0] ?? "Working on"} ${host}`

// useJob is the last job on a host, asked every second while it runs. done is
// called when one ends well while the page looks on.
export function useJob(host: string, done: (j: MonitorJob) => void): MonitorJob | undefined {
  const key = monitorKeys.job(host)
  const [fast, setFast] = React.useState(false)
  const q = useQuery<MonitorJob>(key, { pollMs: fast ? 1_000 : undefined })
  const job = q.data?.id ? q.data : undefined
  const running = job?.state === "running"
  if (running !== fast) setFast(running)
  const seen = React.useRef<string>(undefined)
  const tell = React.useRef(done)
  React.useEffect(() => {
    tell.current = done
  })
  React.useEffect(() => {
    if (!job) return
    if (job.state === "running") seen.current = job.id
    else if (seen.current === job.id) {
      seen.current = undefined
      queryCache.invalidate([...monitorChanged, "/v1/alerts"])
      if (job.state === "done") tell.current(job)
    }
  }, [job])
  return job
}

export const startJob = (host: string, j: MonitorJob) => queryCache.set<MonitorJob>(monitorKeys.job(host), j)

export function JobView({ job, host, onClose, onRetry, more }: { job: MonitorJob; host: string; onClose: () => void; onRetry?: () => void; more?: React.ReactNode }) {
  const failed = job.state === "failed"
  return (
    <>
      <DialogHeader>
        <DialogTitle className="pr-8 leading-snug wrap-anywhere">{jobTitle(job, host)}</DialogTitle>
        <DialogDescription>{failed ? "What was begun is taken back where that was possible." : "Nothing else on the server is touched or restarted."}</DialogDescription>
      </DialogHeader>
      <Steps list={job.steps ?? []} />
      {job.state === "running" && job.prompt && <SudoPrompt host={host} id={job.prompt.id} />}
      {failed && (
        <p role="alert" className="border-l-3 border-bad bg-bad-soft px-3 py-2 wrap-anywhere">
          {fullStop(sentence(visibleText(job.error || "It ended without a reason.")))}
        </p>
      )}
      {failed ? (
        <DialogFooter>
          {more}
          <Button variant="outline" onClick={onClose}>
            Close
          </Button>
          {onRetry && <Button onClick={onRetry}>Try again</Button>}
        </DialogFooter>
      ) : (
        <p className="text-xs text-muted-foreground">You can close this. It goes on, and this page says how it ended.</p>
      )}
    </>
  )
}

// SudoPrompt is the server's own question for a password, answered here as
// every question of ssh is.
function SudoPrompt({ host, id }: { host: string; id: string }) {
  const prompts = useQuery<{ prompts: Prompt[] }>("/v1/prompts", { pollMs: 1_500 })
  const now = useNow()
  const p = prompts.data?.prompts.find((x) => x.id === id) ?? prompts.data?.prompts.find((x) => x.host === host)
  if (!p) return null
  return <PromptBox key={p.id} prompt={p} now={now} onAnswered={() => void prompts.refresh()} autoFocus />
}

export function tellJob(j: MonitorJob, host: string) {
  if (j.kind === "on") toast.success(`${host} is monitored`, { description: "Good alert rules are on already." })
  else if (j.kind === "off") toast.success(`${host} is not monitored any more`)
  else toast.success(`The probe on ${host} is up to date and runs`)
}
