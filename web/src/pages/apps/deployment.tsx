// One deployment (/apps/deployments/:id), live while it runs: its steps and
// the helper's log. When ferrybox loses the host the state is "Not known":
// the host goes on alone, and ferrybox reads how it ended when it answers.

import * as React from "react"
import { CheckIcon, CircleIcon, HandIcon, OctagonXIcon, SquareIcon, Undo2Icon, UnplugIcon, XIcon } from "lucide-react"

import { Facts, Failed, PageHeader, Reading, Section } from "@/components/page"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { runAction } from "@/lib/actions"
import { clockText, timeAgo } from "@/lib/format"
import { Link } from "@/lib/router"
import { useQuery } from "@/lib/use-query"
import { cn } from "@/lib/utils"
import { appPath, appsApi, appsKeys, type Deployment, type FirstAnswer, type State } from "@/pages/apps/api"
import { Ask, Beta, CodeBox, DeployState, link } from "@/pages/apps/bits"
import { deploymentWhy, isRunning, roundSteps, stateWord, stepDoing } from "@/pages/apps/words"

type Mark = "done" | "now" | "bad" | "lost" | "todo"

// stepMarks is how far each step of the round got.
export function stepMarks(d: Deployment): Mark[] {
  const reached = new Set(d.steps.map((s) => s.state))
  const at = d.state === "unknown" ? (d.known ?? d.steps[d.steps.length - 1]?.state) : d.state
  const failed = d.state === "went_back" || d.state === "stopped" || d.state === "broken"
  const last = d.steps[d.steps.length - 1]?.state
  return roundSteps.map((s) => {
    if (d.state === "live") return "done"
    if (d.state === "unknown" && s === at) return "lost"
    if (failed && s === last) return "bad"
    if (!failed && d.state !== "unknown" && s === at) return "now"
    return reached.has(s) && s !== at ? "done" : "todo"
  })
}

// useLog reads the helper's log a part at a time (the offset goes on).
function useLog(id: string, running: boolean) {
  const got = React.useRef({ text: "", offset: 0 })
  return useQuery<string>(appsKeys.log(id), {
    pollMs: running ? 3_000 : undefined,
    fetcher: async () => {
      for (let i = 0; i < 8; i++) {
        const from = got.current.offset
        const part = await appsApi.log(Number(id), from)
        // Two reads at once (a poll and a change event) start at the same
        // offset: only the first one adds its part.
        if (got.current.offset !== from) break
        got.current = { text: got.current.text + part.text, offset: part.offset }
        if (!part.text || part.done) break
      }
      return got.current.text
    },
  })
}

export function DeploymentPage({ id }: { id: string }) {
  const q = useQuery<Deployment>(appsKeys.deployment(id), { pollMs: 10_000 })
  const d = q.data
  const running = !!d && isRunning(d.state)
  const log = useLog(id, running || d?.state === "unknown")
  const box = React.useRef<HTMLPreElement>(null)
  const [taking, setTaking] = React.useState<FirstAnswer>()
  const [busy, setBusy] = React.useState(false)
  // A new line scrolls the log, not the page.
  React.useEffect(() => {
    if (box.current) box.current.scrollTop = box.current.scrollHeight
  }, [log.data])

  if (q.error && !d)
    return (
      <>
        <PageHeader title="Deployment" badges={<Beta />} />
        <Failed title="Could not read the deployment" error={q.error} onRetry={() => void q.refresh()} />
      </>
    )
  if (!d)
    return (
      <>
        <PageHeader title="Deployment" badges={<Beta />} />
        <Reading what="the deployment" rows={5} />
      </>
    )

  const why = deploymentWhy(d)
  const lost = d.state === "unknown"
  const bringBack = d.state === "broken" || (lost && d.code === "helper_gone")
  // A lost launch the user stopped: it may have run, so it stays unknown.
  const stoppedLost = lost && d.code === "no_answer" && d.known === "stopped"
  // What Go takes as it is: unknown after the helper ended, a stopped lost
  // launch, or stopped because another version serves (other_writer).
  const takeable = (lost && (d.code === "helper_gone" || d.code === "other_writer" || stoppedLost)) || (d.state === "stopped" && d.code === "other_writer")
  const beforeSwitch = running && !d.steps.some((s) => s.state === "switching")
  const stop = () =>
    runAction(() => appsApi.stopDeployment(d.id), {
      success: bringBack ? `Bringing version ${d.from} back` : "Stopped. The old version kept running.",
      error: bringBack ? `Could not bring version ${d.from} back` : "Could not stop the deployment",
      invalidate: ["/v1/apps"],
    })
  // Take it as it is (T-116 should 18): Go reads what runs and says it;
  // the dialog shows that before the yes.
  const askTake = async () => {
    setBusy(true)
    const r = await runAction(() => appsApi.askTake(d.id), { error: "Could not read what runs on the host" })
    setBusy(false)
    if (r.ok && r.value.confirm) setTaking(r.value)
  }
  const take = async () => {
    if (!taking) return
    setBusy(true)
    const r = await runAction(() => appsApi.take(d.id, taking.confirm), { success: "Taken as it is", error: "Could not take it", invalidate: ["/v1/apps"] })
    setBusy(false)
    if (r.ok) setTaking(undefined)
  }
  const marks = stepMarks(d)

  return (
    <>
      <PageHeader
        title={d.from ? `Version ${d.from} to ${d.to}` : `Version ${d.to}`}
        badges={
          <>
            <DeployState state={d.state} />
            <Beta />
          </>
        }
        summary={
          <>
            <Link href={appPath(d.app, undefined, d.environment)} className={link}>
              {d.app}
            </Link>
            {d.environment !== "production" && ` ${d.environment}`} on {d.host}, started {timeAgo(d.started)}
          </>
        }
        actions={
          <>
            {(beforeSwitch || bringBack) && (
              <Button variant="outline" onClick={() => void stop()}>
                {bringBack ? <Undo2Icon data-icon="inline-start" /> : <SquareIcon data-icon="inline-start" />}
                {bringBack ? `Bring version ${d.from} back` : "Stop"}
              </Button>
            )}
            {takeable && (
              <Button variant="outline" disabled={busy} onClick={() => void askTake()}>
                <HandIcon data-icon="inline-start" />
                Take it as it is
              </Button>
            )}
          </>
        }
      />
      {lost && (
        <Alert>
          <UnplugIcon />
          <AlertTitle>Connection to {d.host} lost</AlertTitle>
          <AlertDescription>
            {d.code === "helper_gone"
              ? `The helper on ${d.host} stopped before it ended. Bring version ${d.from} back, or look at the host.`
              : d.code === "other_writer" || stoppedLost
                ? (d.error ?? "")
                : `The host goes on alone and writes how it ended. ferrybox reads it when ${d.host} answers again. The lost connection broke nothing.`}
            {d.heard && ` Last heard ${timeAgo(d.heard)}.`}
          </AlertDescription>
        </Alert>
      )}
      <Ask open={!!taking} title="Take it as it is?" body={taking?.error ?? ""} action="Take it" busy={busy} onYes={() => void take()} onClose={() => setTaking(undefined)} />
      {(d.state === "went_back" || d.state === "stopped" || d.state === "broken") && (
        <Alert>
          {d.state === "broken" ? <OctagonXIcon /> : <Undo2Icon />}
          <AlertTitle>{d.state === "went_back" ? `Went back to version ${d.from}` : d.state === "broken" ? "Going back failed too" : d.from ? `Version ${d.from} kept running` : "Stopped"}</AlertTitle>
          {why && <AlertDescription>{why}</AlertDescription>}
        </Alert>
      )}
      <Facts
        items={[
          ["Started", clockText(d.started, true)],
          ["Took", d.ended ? `${Math.max(1, Math.round((Date.parse(d.ended) - Date.parse(d.started)) / 1000))} s` : running ? "Running" : "Not known yet"],
          ["Host", d.host],
        ]}
      />
      <Section title="Steps" plain>
        <ol className="flex flex-col border-t" aria-label="Steps">
          {roundSteps.map((s: State, i) => {
            const m = marks[i]
            return (
              <li key={s} className="flex h-11 items-center gap-3 border-b" aria-current={m === "now" ? "step" : undefined}>
                <span className="flex size-5 shrink-0 items-center justify-center">
                  {m === "done" ? (
                    <CheckIcon className="size-4 text-ok-text" aria-label="Done" />
                  ) : m === "now" ? (
                    <Spinner className="size-4" />
                  ) : m === "bad" ? (
                    <XIcon className="size-4 text-bad-text" aria-label="Failed" />
                  ) : m === "lost" ? (
                    <UnplugIcon className="size-4 text-warn-text" aria-label="Not known" />
                  ) : (
                    <CircleIcon className="size-3 text-muted-foreground/50" aria-hidden />
                  )}
                </span>
                <span className={cn(m === "todo" && "text-muted-foreground", m === "bad" && "text-bad-text", m === "lost" && "text-warn-text")}>{m === "now" ? `${stepDoing[s]}…` : stateWord[s]}</span>
              </li>
            )
          })}
        </ol>
      </Section>
      <Section title="Log" note={running ? "live" : undefined} plain>
        {log.error && !log.data ? (
          <Failed title="Could not read the log" error={log.error} onRetry={() => void log.refresh()} />
        ) : (
          <CodeBox ref={box} role="log" aria-live="polite" className="whitespace-pre-wrap wrap-anywhere">
            {log.data || (log.loading ? "Reading…" : "Nothing yet.")}
          </CodeBox>
        )}
      </Section>
    </>
  )
}
