// What a new commit at an app's code does, for each environment: ferrybox
// tells you (the default), or deploys it when it only brings newer images.

import * as React from "react"
import { GitCommitHorizontalIcon } from "lucide-react"

import { Section } from "@/components/page"
import { Alert, AlertAction, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent } from "@/components/ui/dialog"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { errorMessage, runAction } from "@/lib/actions"
import { timeAgo } from "@/lib/format"
import { Link } from "@/lib/router"
import { useQuery } from "@/lib/use-query"
import { appPath, isLocked, type App, type Environment, type FirstAnswer } from "@/pages/apps/api"
import { Ask } from "@/pages/apps/bits"
import { codeApi, codeKeys, shortCommit, type Seen } from "@/pages/apps/code-api"
import { isRunning } from "@/pages/apps/words"
import { UnlockRun } from "@/pages/docker/run-progress"

const useSeen = (a: App, e: Environment) => useQuery<Seen>(a.source.kind === "code" ? codeKeys.seen(a.name, e.name) : null, { pollMs: 60_000 })

export function NewCommits({ a }: { a: App }) {
  if (a.source.kind !== "code") return null
  return (
    <Section title="New commits" note="ferrybox looks each minute.">
      {a.environments.map((e) => (
        <Row key={e.name} a={a} e={e} />
      ))}
    </Section>
  )
}

function Row({ a, e }: { a: App; e: Environment }) {
  const seen = useSeen(a, e)
  const [asked, setAsked] = React.useState<FirstAnswer>()
  const [locked, setLocked] = React.useState(false)
  const [busy, setBusy] = React.useState(false)
  const [problem, setProblem] = React.useState<string>()
  const done = { error: `Could not change ${e.name}`, invalidate: ["/v1/apps"] }
  const askDeploy = async () => {
    setProblem(undefined)
    const r = await runAction(() => codeApi.updates(a.name, e.name), { error: done.error, quiet: true })
    if (r.ok) setAsked(r.value)
    else if (isLocked(r.error)) setLocked(true)
    else setProblem(errorMessage(r.error))
  }
  const pick = (v: string) => {
    if (v === e.updates) return
    if (v === "deploy") return void askDeploy()
    void runAction(() => codeApi.updatesTell(a.name, e.name), { success: `${e.name}: ferrybox tells you of new commits`, ...done })
  }
  const yes = async () => {
    if (!asked) return
    setBusy(true)
    await runAction(() => codeApi.updatesDeploy(a.name, e.name, asked.confirm), { success: `${e.name}: new images are deployed by themselves`, ...done })
    setBusy(false)
    setAsked(undefined)
  }
  const s = seen.data
  return (
    <>
      <dt className="text-muted-foreground">{e.name}</dt>
      <dd className="flex min-w-0 flex-col gap-1.5 max-sm:mb-2">
        <Select value={e.updates} onValueChange={pick}>
          <SelectTrigger aria-label={`New commits for ${e.name}`} className="w-52">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="tell">Tell me</SelectItem>
            <SelectItem value="deploy">Deploy newer images</SelectItem>
          </SelectContent>
        </Select>
        {s && (
          <span className="text-sm text-muted-foreground">
            {s.new ? `Commit ${shortCommit(s.new)} is not deployed.` : s.live ? `Commit ${shortCommit(s.live)} runs, the newest.` : "Not deployed yet."}
            {s.at && ` Looked ${timeAgo(s.at)}.`}
          </span>
        )}
        {(problem ?? s?.problem) && <span className="text-sm text-bad-text">{problem ?? s?.problem}</span>}
        <Ask open={!!asked} title={`Deploy new images to ${e.name} without asking?`} body={asked?.error ?? ""} action="Turn on" busy={busy} onYes={() => void yes()} onClose={() => setAsked(undefined)} />
        <Dialog open={locked} onOpenChange={setLocked}>
          <DialogContent className="sm:max-w-lg">
            {locked && (
              <UnlockRun
                why={{ title: "Unlock to change this", body: "ferrybox deploys without asking only when you said so on an unlocked page. Type the dashboard password." }}
                action="Unlock"
                onBack={() => setLocked(false)}
                onUnlocked={() => {
                  setLocked(false)
                  void askDeploy()
                }}
              />
            )}
          </DialogContent>
        </Dialog>
      </dd>
    </>
  )
}

// NewCommit says on an app's Overview that its code has a commit that is not
// deployed, and why it was not when ferrybox may do it by itself.
export function NewCommit({ a, e }: { a: App; e: Environment }) {
  const s = useSeen(a, e).data
  if (!s?.new || !e.current || (e.deployment && isRunning(e.deployment.state))) return null
  return (
    <Alert>
      <GitCommitHorizontalIcon />
      <AlertTitle>New commit{a.source.branch ? ` on ${a.source.branch}` : ""}</AlertTitle>
      <AlertDescription>
        Commit {shortCommit(s.new)} is not deployed. {s.problem}
      </AlertDescription>
      <AlertAction>
        <Button size="sm" asChild>
          <Link href={appPath(a.name, "plan", e.name)}>See the plan</Link>
        </Button>
      </AlertAction>
    </Alert>
  )
}
