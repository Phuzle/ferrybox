// What the Docker pages say about Colima's virtual machine while ferrybox
// works on it, and after that did not go well.

import * as React from "react"
import { PlayIcon, RotateCcwIcon, XIcon } from "lucide-react"

import { Band } from "@/components/band"
import { Steps } from "@/components/steps"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { runAction } from "@/lib/actions"
import { colimaApi, colimaChanged, nameOf, runColima, stepsOf, verbOf, type After, type ColimaJob, type ColimaProfile, type ColimaSettings } from "@/lib/docker-colima"
import { colimaPath } from "@/lib/docker-api"
import { Link } from "@/lib/router"
import { StopDialog } from "@/pages/docker/colima-dialogs"

// StartButton starts it. Nothing is asked: a start stops nothing.
export function StartButton({ profile, settings, variant, children }: { profile: string; settings?: Partial<ColimaSettings>; variant?: "outline"; children: React.ReactNode }) {
  const [busy, setBusy] = React.useState(false)
  const start = async () => {
    setBusy(true)
    await runColima(profile, "start", { settings })
    setBusy(false)
  }
  return (
    <Button variant={variant} disabled={busy} onClick={() => void start()}>
      {busy ? <Spinner data-icon="inline-start" /> : !settings && <PlayIcon data-icon="inline-start" />}
      {children}
    </Button>
  )
}

// StopButton opens the question before a stop or a restart.
export function StopButton({ profile, action, variant = "outline", short }: { profile: string; action: "stop" | "restart"; variant?: "outline" | "default"; short?: boolean }) {
  const [asked, setAsked] = React.useState({ n: 0, open: false })
  return (
    <>
      <Button variant={variant} onClick={() => setAsked({ n: asked.n + 1, open: true })}>
        {action === "restart" && <RotateCcwIcon data-icon="inline-start" />}
        {verbOf(action).label}
        {!short && ` ${nameOf(profile)}`}
      </Button>
      {asked.n > 0 && <StopDialog key={asked.n} profile={profile} action={action} open={asked.open} onClose={() => setAsked({ ...asked, open: false })} />}
    </>
  )
}

const now = (j: ColimaJob) => `${verbOf(j.action).now} ${nameOf(j.profile)}`

// GoingBand is on the pages that do not show the steps.
export function GoingBand({ job }: { job: ColimaJob }) {
  const step = stepsOf(job).find((s) => s.state === "running")
  return (
    <Band
      role="status"
      tone="idle"
      title={now(job)}
      action={
        <Button asChild variant="outline">
          <Link href={colimaPath}>See the steps</Link>
        </Button>
      }
    >
      {step?.text ?? "One moment"}
    </Band>
  )
}

export function GoingSteps({ job }: { job: ColimaJob }) {
  return (
    <section aria-label={now(job)}>
      <h2 className="section-title">{now(job)}</h2>
      <Steps list={stepsOf(job)} />
      <p className="text-muted-foreground">It goes on when you leave this page.</p>
    </section>
  )
}

export function AfterBand({ p, after }: { p: ColimaProfile; after: After }) {
  const putAway = () => void runAction(() => colimaApi.forget(p.name), { error: "Could not put this away", invalidate: colimaChanged })
  return (
    <Band
      tone="bad"
      title={after.title}
      action={
        <>
          {after.old && (
            <StartButton profile={p.name} settings={after.old} variant="outline">
              Start with the old settings
            </StartButton>
          )}
          {after.start && <StartButton profile={p.name}>{after.start}</StartButton>}
          <Button variant="ghost" size="icon-sm" aria-label="Put this away" onClick={putAway}>
            <XIcon />
          </Button>
        </>
      }
    >
      {after.text && <p>{after.text}</p>}
      {after.whys.length > 0 && (
        <ul className="mt-1 flex flex-col gap-0.5">
          {after.whys.map((w) => (
            <li key={w.name}>
              <span className="text-foreground">{w.name}: </span>
              {w.why}
            </li>
          ))}
        </ul>
      )}
    </Band>
  )
}
