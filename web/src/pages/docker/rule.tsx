// A rule (/docker/rules/:id): its sentence to change, what it would have
// done, and what it did.

import * as React from "react"
import { Trash2Icon } from "lucide-react"

import { Failed, Field, Nothing, PageHeader, Reading, Section } from "@/components/page"
import { State } from "@/components/state"
import { AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent, AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle } from "@/components/ui/alert-dialog"
import { Button } from "@/components/ui/button"
import { Select, SelectContent, SelectGroup, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { ApiError } from "@/lib/api"
import { nameList } from "@/lib/docker"
import { dockerRuleTitle, draftOf, ruleKeys, rulesPath, sameSettings, settingsOf, sparedBy, waiting, wrong, type Draft, type RuleDetail } from "@/lib/docker-rules"
import { atPlace, onPlace, placeName } from "@/lib/docker-place"
import { Link, navigate } from "@/lib/router"
import { useDocker, type Docker } from "@/lib/use-docker"
import { useQuery } from "@/lib/use-query"
import { DockerPage, quietLink } from "@/pages/docker/bits"
import { flipRule, removeRule, saveRule } from "@/pages/docker/rule-actions"
import { DryRun, Names, RuleSentence, Spared } from "@/pages/docker/rule-fields"
import { DidLog } from "@/pages/docker/rule-log"
import { RepairRule } from "@/pages/docker/rule-repair"

export function DockerRulePage({ id }: { id: string }) {
  const v = useDocker()
  const rule = useQuery<RuleDetail>(ruleKeys(v.place).rule(id), { pollMs: 10_000 })
  // The automatic repair is this computer's own.
  const gone = (rule.error instanceof ApiError && rule.error.status === 404) || (!!v.place && rule.data?.kind === "repair")
  const r = gone ? undefined : rule.data
  if (!r)
    return (
      <DockerPage v={v} what="the rule" header={<PageHeader title={dockerRuleTitle(id)} />}>
        {gone ? (
          <Nothing>
            This rule is not here any more.{" "}
            <Link href={atPlace(v.place, rulesPath)} className={quietLink}>
              See all rules
            </Link>
          </Nothing>
        ) : rule.error ? (
          <Failed title="Could not read the rule" error={rule.error} onRetry={() => void rule.refresh()} />
        ) : (
          <Reading what="the rule" />
        )}
      </DockerPage>
    )
  return r.kind === "repair" ? <RepairRule v={v} r={r} /> : <PlainRule key={r.id} v={v} r={r} />
}

const pauses: [minutes: number, name: string][] = [
  [10, "10 min"],
  [30, "30 min"],
  [60, "1 h"],
  [1440, "1 day"],
]

function PlainRule({ v, r }: { v: Docker; r: RuleDetail }) {
  // What is changed and not saved yet. Without it the rule is shown as it is,
  // also when somebody changes it elsewhere.
  const [mine, setMine] = React.useState<Draft>()
  // The number fields start over with it.
  const [n, setN] = React.useState(0)
  const [asking, setAsking] = React.useState(false)
  const [busy, setBusy] = React.useState(false)
  const d = mine ?? draftOf(r.settings)
  const settings = settingsOf(r.kind, d)
  const changed = !sameSettings(settings, r.settings)
  const by = sparedBy(r.kind, settings, v.containers)
  const why = wrong(r.kind, d, v.machine)
  const set = (c: Partial<Draft>) => setMine({ ...d, ...c })
  const reset = () => {
    setMine(undefined)
    setN(n + 1)
  }
  const tests = v.containers.filter((c) => c.temporary).map((c) => c.name)
  const save = async (e: React.FormEvent) => {
    e.preventDefault()
    if (by.all || why || !changed || busy) return
    setBusy(true)
    if (await saveRule(v.place, r, settings)) reset()
    setBusy(false)
  }
  const cooldowns = pauses.some(([m]) => m === d.cooldown) ? pauses : [...pauses, [d.cooldown, `${d.cooldown} min`] as [number, string]].sort((a, b) => a[0] - b[0])
  return (
    <DockerPage
      v={v}
      what="the rule"
      header={
        <PageHeader
          title={r.text}
          badges={<State tone={r.on ? "ok" : "idle"}>{r.on ? "On" : "Off"}</State>}
          summary={waiting(v.health)}
          actions={
            <>
              {!r.built_in && (
                <Button variant="ghost" className="text-muted-foreground" onClick={() => setAsking(true)}>
                  <Trash2Icon data-icon="inline-start" />
                  Delete
                </Button>
              )}
              <Button variant={r.on ? "outline" : "default"} onClick={() => void flipRule(v.place, r, !r.on)}>
                {r.on ? "Turn off" : "Turn on"}
              </Button>
            </>
          }
        />
      }
    >
      <form onSubmit={(e) => void save(e)}>
        <Section title="Settings">
          <Field label="Rule">
            <div className="flex flex-col gap-3">
              <RuleSentence key={n} kind={r.kind} d={d} set={set} containers={v.containers} cpus={v.machine?.cpus} />
              {why ? <p role="alert">{why}</p> : <Spared about={settings.project ?? "it"} by={by} />}
            </div>
          </Field>
          {r.kind === "tests" && (
            <Field label="Test containers">
              {tests.length ? <Names list={tests} /> : "None now"}
              <span className="block text-muted-foreground">Those you ran as a test container, and those of Testcontainers. This rule touches no others.</span>
            </Field>
          )}
          {r.stopped.length > 0 && (
            <Field label="Off now">
              <Names list={r.stopped} />
              <span className="block text-muted-foreground">This rule starts {r.stopped.length === 1 ? "it" : "them"} again, unless you do it before.</span>
            </Field>
          )}
          {r.kind === "schedule" ? (
            <Field label="After sleep">If {placeName("")} slept through a time, ferrybox makes up for it when it wakes. A stop that would be over by then is left out.</Field>
          ) : (
            <Field label="Then waits">
              <div className="flex flex-wrap items-center gap-2">
                <Select value={String(d.cooldown)} onValueChange={(m) => set({ cooldown: Number(m) })}>
                  <SelectTrigger aria-label="How long it waits before it does this again">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectGroup>
                      {cooldowns.map(([m, name]) => (
                        <SelectItem key={m} value={String(m)}>
                          {name}
                        </SelectItem>
                      ))}
                    </SelectGroup>
                  </SelectContent>
                </Select>
                before it does this again to the same container
              </div>
            </Field>
          )}
        </Section>
        {changed && (
          <div className="mt-5 flex gap-2">
            <Button type="submit" disabled={by.all || !!why || busy}>
              Save
            </Button>
            <Button type="button" variant="outline" onClick={reset}>
              Cancel
            </Button>
          </div>
        )}
      </form>
      {!by.all && !why && (
        <Section title="Dry run" note={changed ? "with your changes" : undefined} plain>
          <div className="border-t pt-3">
            <DryRun kind={r.kind} settings={settings} />
          </div>
        </Section>
      )}
      <DidLog r={r} />
      <AlertDialog open={asking} onOpenChange={setAsking}>
        <AlertDialogContent className="data-[size=default]:sm:max-w-lg">
          <AlertDialogHeader>
            <AlertDialogTitle className="wrap-anywhere">Delete this rule{onPlace(v.place)}?</AlertDialogTitle>
            <AlertDialogDescription>
              {r.text}. {r.stopped.length > 0 ? `It will not start ${nameList(r.stopped)} again: ${r.stopped.length === 1 ? "it stays" : "they stay"} off.` : "Containers stay as they are now."} What it did stays in the timeline.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction variant="destructive" onClick={() => void removeRule(v.place, r).then((ok) => ok && navigate(atPlace(v.place, rulesPath)))}>
              Delete
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </DockerPage>
  )
}
