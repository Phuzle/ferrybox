// ferrybox's own GitHub App on Code and images. The page asks ferrybox for a
// manifest and posts it to GitHub in this tab; GitHub sends the tab back
// here with a code. What proves that it is the same tab is a word that only
// it keeps (sessionStorage).

import * as React from "react"
import { ArrowUpRightIcon, CircleAlertIcon, PlusIcon } from "lucide-react"

import { Failed, Field, Reading, Section } from "@/components/page"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Field as FormField, FieldDescription, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Spinner } from "@/components/ui/spinner"
import { errorMessage, runAction } from "@/lib/actions"
import { useQuery } from "@/lib/use-query"
import { isLocked, type FirstAnswer } from "@/pages/apps/api"
import { Ask } from "@/pages/apps/bits"
import { codeApi, codeKeys, keepBegun, takeReturn, type GitHubApp as Status, type Return } from "@/pages/apps/code-api"
import { UnlockRun } from "@/pages/docker/run-progress"

export function GitHubApp() {
  const q = useQuery<Status>(codeKeys.github)
  const [making, setMaking] = React.useState(false)
  const [back, setBack] = React.useState<Return>()
  const [problem, setProblem] = React.useState<string>()
  const [removing, setRemoving] = React.useState<FirstAnswer>()
  const [busy, setBusy] = React.useState(false)

  const finish = async (r: Return) => {
    setBusy(true)
    const done = await runAction(() => codeApi.githubBack(r), { success: (s) => `Made the GitHub App ${s.name ?? ""}`, error: "Could not finish the GitHub App", invalidate: [codeKeys.github], quiet: true })
    setBusy(false)
    if (!done.ok && isLocked(done.error)) return setBack(r)
    setBack(undefined)
    if (!done.ok) setProblem(errorMessage(done.error))
  }
  // The way back from GitHub: read once, and out of the address at once.
  React.useEffect(() => {
    const r = takeReturn()
    if (r) queueMicrotask(() => void finish(r))
  }, [])

  const askRemove = async () => {
    const r = await runAction(codeApi.githubForget, { error: "Could not remove the GitHub App" })
    if (r.ok) setRemoving(r.value)
  }
  const remove = async () => {
    if (!removing) return
    setBusy(true)
    await runAction(() => codeApi.githubForgetYes(removing.confirm), { success: "Removed the GitHub App here. Delete it on GitHub too.", error: "Could not remove the GitHub App", invalidate: [codeKeys.github] })
    setBusy(false)
    setRemoving(undefined)
  }

  const s = q.data
  return (
    <Section
      title="GitHub App"
      plain={!s?.made}
      actions={
        s?.made ? (
          <>
            <Button variant="outline" asChild>
              <a href={s.install_url} target="_blank" rel="noreferrer">
                Pick repos
                <ArrowUpRightIcon data-icon="inline-end" />
              </a>
            </Button>
            <Button variant="ghost" onClick={() => void askRemove()}>
              Remove
            </Button>
          </>
        ) : (
          s && (
            <Button variant="outline" disabled={busy} onClick={() => setMaking(true)}>
              {busy ? <Spinner data-icon="inline-start" /> : <PlusIcon data-icon="inline-start" />}
              Make the app
            </Button>
          )
        )
      }
    >
      {problem && (
        <Alert variant="destructive">
          <CircleAlertIcon />
          <AlertTitle>The GitHub App was not made</AlertTitle>
          <AlertDescription>{problem}</AlertDescription>
        </Alert>
      )}
      {q.error && !s ? (
        <Failed title="Could not read the GitHub App" error={q.error} onRetry={() => void q.refresh()} />
      ) : !s ? (
        <Reading what="the GitHub App" rows={2} />
      ) : !s.made ? (
        <p className="max-w-2xl text-muted-foreground">
          An app of your own on GitHub, for repos you pick. It may read their code and set commit statuses, and nothing else. It works without gh, and GitHub never calls this Mac.
        </p>
      ) : (
        <>
          <Field label="Name">
            <a href={s.url} target="_blank" rel="noreferrer" className="inline-flex items-center gap-1 underline-offset-4 hover:underline">
              {s.name}
              <ArrowUpRightIcon className="size-3.5" aria-hidden />
            </a>
          </Field>
          <Field label="Owner">{s.owner}</Field>
          <Field label="Repos">
            {s.problem ? (
              <span className="text-bad-text">{s.problem}</span>
            ) : s.installations.length === 0 ? (
              "None yet. Pick the repos it may read on GitHub."
            ) : (
              s.installations.map((x) => `${x.all ? "Every repo" : "Picked repos"} of ${x.account}`).join(", ")
            )}
          </Field>
        </>
      )}
      <Dialog open={making} onOpenChange={setMaking}>
        <DialogContent className="sm:max-w-lg">{making && <Make onClose={() => setMaking(false)} />}</DialogContent>
      </Dialog>
      <Dialog open={!!back} onOpenChange={(o) => !o && setBack(undefined)}>
        <DialogContent className="sm:max-w-lg">
          {back && (
            <UnlockRun
              why={{ title: "Unlock to finish the GitHub App", body: "GitHub made the app. ferrybox now fetches its key and keeps it in this Mac's secret store. Type the dashboard password." }}
              action="Unlock"
              onBack={() => setBack(undefined)}
              onUnlocked={() => void finish(back)}
            />
          )}
        </DialogContent>
      </Dialog>
      <Ask open={!!removing} title="Remove the GitHub App?" body={removing?.error ?? ""} action="Remove" destructive busy={busy} onYes={() => void remove()} onClose={() => setRemoving(undefined)} />
    </Section>
  )
}

// Make asks whose App it is, then leaves for GitHub.
function Make({ onClose }: { onClose: () => void }) {
  const [org, setOrg] = React.useState("")
  const [busy, setBusy] = React.useState(false)
  const [locked, setLocked] = React.useState(false)
  const [problem, setProblem] = React.useState<string>()
  const go = async () => {
    setBusy(true)
    setProblem(undefined)
    const r = await runAction(() => codeApi.githubBegin(org.trim() || undefined), { error: "Could not begin", quiet: true })
    if (!r.ok) {
      setBusy(false)
      if (isLocked(r.error)) return setLocked(true)
      return setProblem(errorMessage(r.error))
    }
    keepBegun(r.value.state, r.value.key)
    const form = document.createElement("form")
    form.method = "post"
    form.action = r.value.action
    const field = document.createElement("input")
    field.type = "hidden"
    field.name = "manifest"
    field.value = r.value.manifest
    form.append(field)
    document.body.append(form)
    form.submit() // this tab goes to GitHub, and comes back
  }
  if (locked)
    return (
      <UnlockRun
        why={{ title: "Unlock to make the GitHub App", body: "ferrybox keeps the app's key, so it is made only on an unlocked page. Type the dashboard password." }}
        action="Unlock"
        onBack={() => setLocked(false)}
        onUnlocked={() => {
          setLocked(false)
          void go()
        }}
      />
    )
  return (
    <form
      className="contents"
      onSubmit={(ev) => {
        ev.preventDefault()
        void go()
      }}
    >
      <DialogHeader>
        <DialogTitle>Make the GitHub App</DialogTitle>
        <DialogDescription>GitHub shows you what it may do and asks for your yes, then brings you back here. After that you pick the repos.</DialogDescription>
      </DialogHeader>
      <FormField>
        <FieldLabel htmlFor="gorg">Organization</FieldLabel>
        <Input id="gorg" value={org} onChange={(ev) => setOrg(ev.target.value)} placeholder="Your own account" autoComplete="off" spellCheck={false} />
        <FieldDescription>Leave it empty for repos of your own account. A private app reads only the repos of the account that owns it.</FieldDescription>
      </FormField>
      {problem && (
        <p role="alert" className="text-bad-text">
          {problem}
        </p>
      )}
      <DialogFooter>
        <Button type="button" variant="outline" onClick={onClose}>
          Cancel
        </Button>
        <Button type="submit" disabled={busy}>
          {busy && <Spinner data-icon="inline-start" />}
          Go to GitHub
        </Button>
      </DialogFooter>
    </form>
  )
}
