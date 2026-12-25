// Automatic repair (/docker/rules/repair, plan section 5): the one rule that
// can stop everything, so it has its own page.

import * as React from "react"
import { PlayIcon } from "lucide-react"
import { toast } from "sonner"

import { Field, Nothing, PageHeader, Section } from "@/components/page"
import { Segments } from "@/components/segments"
import { State } from "@/components/state"
import { AlertDialog, AlertDialogContent, AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle } from "@/components/ui/alert-dialog"
import { Button } from "@/components/ui/button"
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdown-menu"
import { Input } from "@/components/ui/input"
import { Table, TableBody, TableCell, TableRow } from "@/components/ui/table"
import { outage } from "@/docker/alert-stories"
import { DockerPage } from "@/docker/bits"
import { HOUR, MIN, now } from "@/docker/data"
import { changeRule, dryRun, holds, holdsFor, type Rule, type Settings } from "@/docker/rule-store"
import { howFar, TurnOnRepair, type HowFar } from "@/docker/rule-repair-on"
import { DidLog, flipRule } from "@/docker/rule-log"
import { useDocker } from "@/docker/store"
import { clock } from "@/lib/chart"
import { plural, sentence } from "@/lib/format"
import { Link } from "@/lib/router"

export function RepairRule({ r }: { r: Rule }) {
  const s = useDocker()
  const d = r.settings
  const [asking, setAsking] = React.useState(false)
  const [showing, setShowing] = React.useState(false)
  const set = (c: Partial<Settings>, said: string) => {
    changeRule(r.id, { settings: { ...d, ...c } })
    toast.success(said)
  }
  const runs = s.demo === "empty" ? [] : dryRun("repair", d, s.containers)
  // In trouble the last known list is what a restart would stop.
  const running = s.demo === "stopped" ? [] : s.containers.filter((c) => c.state !== "stopped")
  const kept = running.filter((c) => c.protected)
  const alone = running.filter((c) => c.restart === "no")
  return (
    <DockerPage
      what="the rule"
      header={
        <PageHeader
          title="Automatic repair"
          badges={<State tone={r.on ? "ok" : "idle"}>{r.on ? "On" : "Off"}</State>}
          summary="When this Mac loses its connection to Docker, ferrybox makes it work again."
          actions={
            <Button variant={r.on ? "outline" : "default"} onClick={() => (r.on ? flipRule(r, false) : setAsking(true))}>
              {r.on ? "Turn off" : "Turn on"}
            </Button>
          }
        />
      }
    >
      <Section title="How it goes" plain>
        <ol className="flex flex-col border-t">
          <Step n={1} title="Docker can't be reached for 30 seconds, but it still runs">
            Any other trouble only sends an alert.
          </Step>
          <Step n={2} title="The gentle fix">
            ferrybox makes the connection again. Nothing stops.
          </Step>
          {d.restart ? (
            <>
              <Step
                n={3}
                title="If that does not help: a restart, after a countdown"
                action={
                  <Button variant="outline" size="sm" onClick={() => setShowing(true)}>
                    <PlayIcon data-icon="inline-start" />
                    Show the countdown
                  </Button>
                }
              >
                You have 60 seconds to cancel. Then every container stops for about a minute. At most one restart an hour.
              </Step>
              <Step n={4} title="What was running starts again">
                Databases first, then what needs them. You hear how it went.
              </Step>
            </>
          ) : (
            <Step n={3} title="If that does not help: an alert">
              You decide what to do. Docker is never restarted by itself.
            </Step>
          )}
        </ol>
      </Section>

      <Section title="Settings">
        <Field label="How far it may go">
          <Segments<HowFar> label="How far it may go" value={d.restart ? "restart" : "gentle"} options={[...howFar]} onPick={(v) => set({ restart: v === "restart" }, v === "restart" ? "It may restart Docker if needed" : "It never restarts Docker")} />
        </Field>
        <Field label="When">
          <div className="flex flex-wrap items-center gap-2">
            <Segments label="At which hours" value={d.only ? "hours" : "any"} options={[{ id: "any", name: "At any time" }, { id: "hours", name: "Only between" }]} onPick={(v) => set({ only: v === "hours" }, v === "hours" ? `Only between ${d.from} and ${d.to}` : "At any time")} />
            {d.only && (
              <>
                <Input type="time" aria-label="From" className="w-30" value={d.from} onChange={(e) => e.target.value && changeRule(r.id, { settings: { ...d, from: e.target.value } })} />
                and
                <Input type="time" aria-label="Until" className="w-30" value={d.to} onChange={(e) => e.target.value && changeRule(r.id, { settings: { ...d, to: e.target.value } })} />
              </>
            )}
          </div>
        </Field>
        {d.restart && (
          <Field label="A restart stops">
            {running.length === 0 ? (
              "Nothing now: no container is running."
            ) : (
              <div className="flex max-w-2xl flex-col gap-1">
                <span>
                  {running.length === 1 ? "The one container" : `All ${running.length} containers`} that {running.length === 1 ? "runs" : "run"} now.
                </span>
                {kept.length > 0 && (
                  <span className="text-muted-foreground">
                    Also the protected ones: <Names list={kept.map((c) => c.name)} />. Other rules never stop those, but a restart does.
                  </span>
                )}
                {alone.length > 0 && (
                  <span className="text-muted-foreground">
                    Docker would leave <Names list={alone.map((c) => c.name)} /> off. ferrybox starts {alone.length === 1 ? "it" : "them"} again.
                  </span>
                )}
              </div>
            )}
          </Field>
        )}
      </Section>

      {d.restart && <Holds />}

      <Section title="Dry run" plain>
        <div className="border-t pt-3">
          <p>{runs.length ? "In the last 7 days this would have run once." : "In the last 7 days this would not have run."}</p>
          {runs.map((x) => (
            <p key={x.at} className="mt-2 flex gap-4 text-muted-foreground">
              <span className="w-28 shrink-0 tabular-nums">{sentence(clock(x.at, now))}</span>
              <span className="min-w-0">
                {x.text}. It took {outage.min} minutes by hand.{" "}
                <Link href="/docker/alerts/i2" className="text-foreground underline-offset-4 hover:underline">
                  What happened
                </Link>
              </span>
            </p>
          ))}
        </div>
      </Section>
      <DidLog r={r} />
      <TurnOnRepair open={asking} onOpenChange={setAsking} />
      <AlertDialog open={showing} onOpenChange={setShowing}>
        <AlertDialogContent className="data-[size=default]:sm:max-w-lg">{showing && <Countdown n={running.length} onDone={() => setShowing(false)} />}</AlertDialogContent>
      </AlertDialog>
    </DockerPage>
  )
}

function Step({ n, title, action, children }: { n: number; title: string; action?: React.ReactNode; children: React.ReactNode }) {
  return (
    <li className="flex gap-4 border-b py-3">
      <span className="w-4 shrink-0 text-muted-foreground tabular-nums" aria-hidden>
        {n}
      </span>
      <div className="flex min-w-0 flex-1 flex-wrap items-center justify-between gap-x-6 gap-y-2">
        <div className="min-w-0 flex-1 basis-56">
          <div className="font-medium">{title}</div>
          <div className="text-muted-foreground">{children}</div>
        </div>
        {action}
      </div>
    </li>
  )
}

const Names = ({ list }: { list: string[] }) =>
  list.map((n, i) => (
    <React.Fragment key={n}>
      {i > 0 && (i === list.length - 1 ? " and " : ", ")}
      <Link href={`/docker/containers/${n}`} className="text-foreground underline-offset-4 hover:underline">
        {n}
      </Link>
    </React.Fragment>
  ))

// "Don't restart": an agent or you, for a while. It ends by itself.
function Holds() {
  const list = holdsFor(holds.use(), useDocker())
  const add = (ms: number) => {
    const id = `h${Date.now()}`
    const until = Date.now() + ms
    holds.set((l) => [...l, { id, who: "You", why: "", until }])
    toast.success(`Docker won't be restarted before ${clock(until, Date.now())}`, { action: { label: "Undo", onClick: () => holds.set((l) => l.filter((h) => h.id !== id)) } })
  }
  return (
    <Section
      title="Don't restart"
      note={list.length ? undefined : "for a while, when you need Docker to stay up"}
      plain
      actions={
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button variant="outline" size="sm">
              Hold off restarts
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" className="w-auto min-w-40">
            <DropdownMenuItem onSelect={() => add(30 * MIN)}>For 30 minutes</DropdownMenuItem>
            <DropdownMenuItem onSelect={() => add(2 * HOUR)}>For 2 hours</DropdownMenuItem>
            <DropdownMenuItem onSelect={() => add(8 * HOUR)}>For 8 hours</DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      }
    >
      {list.length ? (
        <Table aria-label="Who holds off a restart" className="border-t">
          <TableBody>
            {list.map((h) => (
              <TableRow key={h.id}>
                <TableCell className="whitespace-normal">
                  <div className="font-medium">{h.who}</div>
                  <div className="text-xs text-muted-foreground">
                    {h.why && `${h.why}. `}Ends at {clock(h.until, now)}
                  </div>
                </TableCell>
                <TableCell className="w-0">
                  <Button
                    variant="outline"
                    size="sm"
                    aria-label={`Release the hold of ${h.who}`}
                    onClick={() => {
                      const before = holds.get()
                      holds.set(before.filter((x) => x.id !== h.id))
                      toast.success("Released: Docker may be restarted", { action: { label: "Undo", onClick: () => holds.set(before) } })
                    }}
                  >
                    Release
                  </Button>
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      ) : (
        <Nothing>Nobody is holding off a restart</Nothing>
      )}
    </Section>
  )
}

// Countdown is what one sees before a restart; here only an example.
function Countdown({ n, onDone }: { n: number; onDone: () => void }) {
  const [left, setLeft] = React.useState(60)
  React.useEffect(() => {
    const id = window.setInterval(() => setLeft((x) => Math.max(0, x - 1)), 1000)
    return () => window.clearInterval(id)
  }, [])
  const end = (said: string) => {
    onDone()
    toast.success(said, { description: "This was only an example. Nothing was restarted." })
  }
  return (
    <>
      <AlertDialogHeader>
        <AlertDialogTitle>
          {left > 0 ? (
            <>
              Docker restarts in <span className="tabular-nums">{left}</span> s
            </>
          ) : (
            "Docker restarts now"
          )}
        </AlertDialogTitle>
        <AlertDialogDescription>The gentle fix did not help. {n ? `${plural(n, "container")} will stop for about a minute, then start again.` : "No container is running."} This is an example.</AlertDialogDescription>
      </AlertDialogHeader>
      <AlertDialogFooter>
        <Button variant="outline" onClick={() => end("Repairing now")}>
          Repair now
        </Button>
        <Button onClick={() => end("Restart cancelled")}>Cancel the restart</Button>
      </AlertDialogFooter>
    </>
  )
}
