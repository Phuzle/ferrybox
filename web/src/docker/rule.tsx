// A rule (/docker/rules/:id): its sentence to change, what it would have
// done, and what it did.

import * as React from "react"
import { Trash2Icon } from "lucide-react"
import { toast } from "sonner"

import { Field, Nothing, PageHeader, Section } from "@/components/page"
import { State } from "@/components/state"
import { AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent, AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle } from "@/components/ui/alert-dialog"
import { Button } from "@/components/ui/button"
import { Select, SelectContent, SelectGroup, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { DockerPage } from "@/docker/bits"
import { DryRun, RuleSentence, Spared, useSpared } from "@/docker/rule-fields"
import { DidLog, flipRule } from "@/docker/rule-log"
import { RepairRule } from "@/docker/rule-repair"
import { changeRule, rules, rulesFor, sentenceOf, waits, type Rule, type Settings } from "@/docker/rule-store"
import { useDocker } from "@/docker/store"
import { Link, navigate } from "@/lib/router"

export function RulePage({ id }: { id: string }) {
  const s = useDocker()
  const r = rulesFor(rules.use(), s).find((x) => x.id === id)
  if (s.demo === "loading") return <DockerPage what="the rule" header={<PageHeader title="Rule" />}>{null}</DockerPage>
  if (!r) {
    return (
      <DockerPage what="the rule" header={<PageHeader title="Rule" />}>
        <Nothing>
          This rule is not here any more.{" "}
          <Link href="/docker/rules" className="text-foreground underline underline-offset-4">
            See all rules
          </Link>
        </Nothing>
      </DockerPage>
    )
  }
  return r.kind === "repair" ? <RepairRule r={r} /> : <PlainRule r={r} />
}

const pauses = [
  [10, "10 min"],
  [30, "30 min"],
  [60, "1 h"],
  [1440, "1 day"],
] as const

function PlainRule({ r }: { r: Rule }) {
  const state = useDocker()
  const [d, setD] = React.useState<Settings>(r.settings)
  const [asking, setAsking] = React.useState(false)
  // Reset makes the number fields start over too.
  const [n, setN] = React.useState(0)
  const { all } = useSpared(r.kind, d)
  const changed = JSON.stringify(d) !== JSON.stringify(r.settings)
  const set = (c: Partial<Settings>) => setD({ ...d, ...c })
  const text = sentenceOf(r.kind, r.settings)
  const tests = state.containers.filter((c) => c.temporary)
  const save = (e: React.FormEvent) => {
    e.preventDefault()
    if (all || !changed) return
    changeRule(r.id, { settings: d })
    toast.success("Rule saved", { description: sentenceOf(r.kind, d) })
  }
  const remove = () => {
    const before = rules.get()
    rules.set(before.filter((x) => x.id !== r.id))
    navigate("/docker/rules")
    toast.success("Rule deleted", { description: text, action: { label: "Undo", onClick: () => rules.set(before) } })
  }
  return (
    <DockerPage
      what="the rule"
      header={
        <PageHeader
          title={text}
          badges={<State tone={r.on ? "ok" : "idle"}>{r.on ? "On" : "Off"}</State>}
          summary={waits(state)}
          actions={
            <>
              {!r.builtIn && (
                <Button variant="ghost" className="text-muted-foreground" onClick={() => setAsking(true)}>
                  <Trash2Icon data-icon="inline-start" />
                  Delete
                </Button>
              )}
              <Button variant={r.on ? "outline" : "default"} onClick={() => flipRule(r, !r.on)}>
                {r.on ? "Turn off" : "Turn on"}
              </Button>
            </>
          }
        />
      }
    >
      <form onSubmit={save}>
        <Section title="Settings">
          <Field label="Rule">
            <div className="flex flex-col gap-3">
              <RuleSentence key={n} kind={r.kind} s={d} set={set} />
              <Spared kind={r.kind} s={d} />
            </div>
          </Field>
          {r.kind === "tests" && (
            <Field label="Test containers">
              {tests.length
                ? tests.map((c, i) => (
                    <React.Fragment key={c.name}>
                      {i > 0 && ", "}
                      <Link href={`/docker/containers/${c.name}`} className="underline-offset-4 hover:underline">
                        {c.name}
                      </Link>
                    </React.Fragment>
                  ))
                : "None"}
              <span className="block text-muted-foreground">You mark a container as a test on its page. This rule touches no others.</span>
            </Field>
          )}
          <Field label={r.kind === "schedule" ? "If the Mac sleeps" : "Then waits"}>
            {r.kind === "schedule" ? (
              "ferrybox catches up when it wakes."
            ) : (
              <div className="flex flex-wrap items-center gap-2">
                <Select value={String(d.cooldown)} onValueChange={(v) => set({ cooldown: Number(v) })}>
                  <SelectTrigger aria-label="How long it waits before it does this again">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectGroup>
                      {pauses.map(([v, name]) => (
                        <SelectItem key={v} value={String(v)}>
                          {name}
                        </SelectItem>
                      ))}
                    </SelectGroup>
                  </SelectContent>
                </Select>
                before it does this again to the same container
              </div>
            )}
          </Field>
        </Section>
        {changed && (
          <div className="mt-5 flex gap-2">
            <Button type="submit" disabled={all}>
              Save
            </Button>
            <Button
              type="button"
              variant="outline"
              onClick={() => {
                setD(r.settings)
                setN(n + 1)
              }}
            >
              Cancel
            </Button>
          </div>
        )}
      </form>
      {!all && (
        <Section title="Dry run" note={changed ? "with your changes" : undefined} plain>
          <div className="border-t pt-3">
            <DryRun kind={r.kind} s={d} />
          </div>
        </Section>
      )}
      <DidLog r={r} />
      <AlertDialog open={asking} onOpenChange={setAsking}>
        <AlertDialogContent className="data-[size=default]:sm:max-w-lg">
          <AlertDialogHeader>
            <AlertDialogTitle>Delete this rule?</AlertDialogTitle>
            <AlertDialogDescription>{text}. Containers stay as they are now. What it did stays in the timeline.</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction variant="destructive" onClick={remove}>
              Delete
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </DockerPage>
  )
}
