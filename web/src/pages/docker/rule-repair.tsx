// Automatic repair (/docker/rules/repair): a rule about the connection to
// Docker, not about containers, so it has a page of its own.

import * as React from "react"

import { Field, PageHeader, Section } from "@/components/page"
import { Segments } from "@/components/segments"
import { State } from "@/components/state"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { draftOf, settingsOf, wrong, type Draft, type Rule, type RuleDetail } from "@/lib/docker-rules"
import { thisComputer } from "@/lib/platform"
import type { Docker } from "@/lib/use-docker"
import { DockerPage } from "@/pages/docker/bits"
import { flipRule, saveRule } from "@/pages/docker/rule-actions"
import { DryRun, Time } from "@/pages/docker/rule-fields"
import { DidLog } from "@/pages/docker/rule-log"

export function RepairRule({ v, r }: { v: Docker; r: RuleDetail }) {
  const [asking, setAsking] = React.useState(false)
  const saved = draftOf(r.settings)
  // What is picked and not saved yet.
  const [d, setD] = React.useState<Draft>()
  const [busy, setBusy] = React.useState(false)
  const now = d ?? saved
  const why = wrong("repair", now)
  const put = (from: string, to: string) => setD(from === saved.from && to === saved.to ? undefined : { ...now, from, to })
  const save = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!d || why || busy) return
    setBusy(true)
    if (await saveRule("", r, settingsOf("repair", d))) setD(undefined)
    setBusy(false)
  }
  return (
    <DockerPage
      v={v}
      what="the rule"
      header={
        <PageHeader
          title="Automatic repair"
          badges={<State tone={r.on ? "ok" : "idle"}>{r.on ? "On" : "Off"}</State>}
          summary={`When ${thisComputer} loses its connection to Docker, ferrybox makes a new one. It never restarts a container.`}
          actions={
            <Button variant={r.on ? "outline" : "default"} onClick={() => (r.on ? void flipRule("", r, false) : setAsking(true))}>
              {r.on ? "Turn off" : "Turn on"}
            </Button>
          }
        />
      }
    >
      <Section title="How it goes" plain>
        <ol className="flex flex-col border-t">
          <Step n={1} title="Docker can't be reached for 30 seconds, but it still runs">
            This is about Colima. Any other trouble is left to you.
          </Step>
          <Step n={2} title="ferrybox makes the connection again">
            Your containers go on running. It tries 3 times at most, with longer pauses between.
          </Step>
          <Step n={3} title="If that does not help, it tells you and stops">
            What to do then is up to you.
          </Step>
        </ol>
      </Section>

      <form onSubmit={(e) => void save(e)}>
        <Section title="Settings">
          <Field label="When">
            <div className="flex flex-wrap items-center gap-2">
              <Segments
                label="At which hours"
                value={now.from ? "hours" : "any"}
                options={[
                  { id: "any", name: "At any time" },
                  { id: "hours", name: "Only between" },
                ]}
                onPick={(h) => (h === "any" ? put("", "") : put(saved.from || "09:00", saved.to || "18:00"))}
              />
              {now.from && (
                <>
                  <Time label="From" value={now.from} onChange={(from) => put(from, now.to)} />
                  and
                  <Time label="Until" value={now.to} onChange={(to) => put(now.from, to)} />
                </>
              )}
            </div>
            {why && (
              <p role="alert" className="mt-2">
                {why}
              </p>
            )}
          </Field>
        </Section>
        {d && (
          <div className="mt-5 flex gap-2">
            <Button type="submit" disabled={!!why || busy}>
              Save
            </Button>
            <Button type="button" variant="outline" onClick={() => setD(undefined)}>
              Cancel
            </Button>
          </div>
        )}
      </form>

      {!why && (
        <Section title="Dry run" note={d ? "with your changes" : undefined} plain>
          <div className="border-t pt-3">
            <DryRun kind="repair" settings={settingsOf("repair", now)} />
          </div>
        </Section>
      )}
      <DidLog r={r} />
      <TurnOnRepair r={r} open={asking} onOpenChange={setAsking} />
    </DockerPage>
  )
}

function Step({ n, title, children }: { n: number; title: string; children: React.ReactNode }) {
  return (
    <li className="flex gap-4 border-b py-3">
      <span className="w-4 shrink-0 text-muted-foreground tabular-nums" aria-hidden>
        {n}
      </span>
      <div className="min-w-0 flex-1">
        <div className="font-medium">{title}</div>
        <div className="text-muted-foreground">{children}</div>
      </div>
    </li>
  )
}

// TurnOnRepair says what it does and what it does not, before it is on.
export function TurnOnRepair({ r, open, onOpenChange }: { r: Rule; open: boolean; onOpenChange: (open: boolean) => void }) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>Turn on automatic repair?</DialogTitle>
          <DialogDescription>When the connection to Docker breaks, ferrybox makes a new one, even when you are away.</DialogDescription>
        </DialogHeader>
        <p>It never stops or restarts a container, or Colima. If a new connection does not help after 3 tries, Docker stays out of reach until you do something, and ferrybox tells you.</p>
        <DialogFooter>
          <Button variant="outline" onClick={() => onOpenChange(false)}>
            Cancel
          </Button>
          <Button
            onClick={() => {
              onOpenChange(false)
              void flipRule("", r, true)
            }}
          >
            Turn on
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
