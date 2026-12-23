// Proposed: ferrybox restores a backup by itself, opens it, and says whether
// it is any good (T-94).

import * as React from "react"
import { PlayIcon } from "lucide-react"

import { Button } from "@/components/ui/button"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { Ago, Nothing, State } from "@/mockup/bits"
import { useParts } from "@/mockup/parts"
import { Go, to } from "@/mockup/route"
import { useWorld } from "@/mockup/world"

import { exampleTests, testSteps, type RestoreTest } from "./model"
import { Choice, Pad, useNothing } from "./shared"

const often = [
  { id: "each", name: "After each backup" },
  { id: "week", name: "Every week" },
  { id: "month", name: "Every month" },
  { id: "off", name: "Never" },
] as const
type Often = (typeof often)[number]["id"]

const number = (n: number) => n.toLocaleString("en-GB")

export function TestRestores() {
  const { Section, Row, Facts } = useParts()
  const { now } = useWorld()
  const nothing = useNothing()
  const [when, setWhen] = React.useState<Often>("each")
  const [step, setStep] = React.useState<number>()
  const [mine, setMine] = React.useState<RestoreTest[]>([])
  const [open, setOpen] = React.useState<string>()

  React.useEffect(() => {
    if (step === undefined) return
    const id = window.setTimeout(() => {
      if (step < testSteps.length - 1) return setStep(step + 1)
      const at = Date.now()
      const base = exampleTests(at)[0]
      setMine((m) => [{ ...base, id: `mine${m.length}`, at, tables: base.tables.map((t) => ({ ...t, before: t.rows })) }, ...m])
      setOpen(undefined)
      setStep(undefined)
    }, 900)
    return () => window.clearTimeout(id)
  }, [step])

  if (nothing) return <Nothing title="Nothing to test yet">After an app's first backup, ferrybox can restore it to a private folder, open it, and tell you whether it works.</Nothing>

  const tests = [...mine, ...exampleTests(now)]
  const last = tests[0]
  const shown = tests.find((t) => t.id === open) ?? last
  const running = step !== undefined

  return (
    <>
      <Section
        title="photos"
        action={
          // Not disabled: that would drop the focus of who pressed it.
          <Button aria-disabled={running} className="aria-disabled:opacity-60" onClick={() => !running && setStep(0)}>
            <PlayIcon data-icon="inline-start" />
            {running ? "Testing" : "Test now"}
          </Button>
        }
      >
        <div role="status">
          {running ? (
            <Pad className="gap-1">
              <p className="font-medium">
                Step {step + 1} of {testSteps.length}: {testSteps[step]}
              </p>
              <p className="text-sm text-muted-foreground">You can leave this page. The test goes on.</p>
            </Pad>
          ) : (
            <Facts
              items={[
                ["Last test", <State key="s" tone={last.passed ? "ok" : "bad"}>{last.passed ? "Passed" : "Failed"}</State>],
                ["What it found", last.summary],
                ["When", <Ago key="a" at={last.at} now={Math.max(now, last.at)} />],
              ]}
            />
          )}
        </div>
        <Pad>
          <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
            <span className="text-sm font-medium">Test it</span>
            <Choice label="How often to test" value={when} options={often} onPick={setWhen} />
          </div>
          <p className="max-w-[70ch] text-sm text-muted-foreground">
            {when === "off" ? "Nobody checks that these backups open. You find out on the day you need one." : "A test needs room for one copy of the database, and deletes the copy at the end. You get a notification when a test fails."}
          </p>
        </Pad>
      </Section>

      <Section title="Tests" note="Kept with the backup">
        {tests.map((t) => (
          <Row
            key={t.id}
            title={t.passed ? "Passed" : "Failed"}
            detail={<Ago at={t.at} now={Math.max(now, t.at)} />}
            middle={<span className="text-sm">{t.summary}</span>}
            state={<State tone={t.passed ? "ok" : "bad"} className="min-w-24">{t.passed ? `${t.took} s` : "Look at it"}</State>}
            actions={
              <Button variant={t.id === shown.id ? "secondary" : "outline"} aria-pressed={t.id === shown.id} aria-label={`Show the test: ${t.summary}`} onClick={() => setOpen(t.id)}>
                {t.id === shown.id ? "Shown" : "Show"}
              </Button>
            }
          />
        ))}
      </Section>

      <Section title={shown.passed ? "What it did" : "What went wrong"} note={<Ago at={shown.at} now={Math.max(now, shown.at)} />}>
        {!shown.passed && (
          <Pad className="gap-2">
            <p className="max-w-[70ch]">
              The file is intact and the database opens, but <strong>{shown.summary.toLowerCase().includes("photos") ? "photos" : "a table"}</strong> has no rows. The app may have been starting afresh while the backup ran. Do not count on this one.
            </p>
            <p>
              <Go to={to.proposed("restore")} className="font-medium underline underline-offset-4 outline-none focus-visible:ring-2 focus-visible:ring-ring">
                Go back to an older backup
              </Go>
            </p>
          </Pad>
        )}
        {shown.steps.map((s) => (
          <Row key={s.title} title={s.title} middle={<span className="text-sm text-muted-foreground">{s.detail}</span>} state={<State tone={s.result === "ok" ? "ok" : "bad"}>{s.result === "ok" ? "Done" : "Failed"}</State>} />
        ))}
      </Section>

      <Section title="Rows in each table" note="Against the last test that passed">
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>Table</TableHead>
              <TableHead className="text-right">Rows</TableHead>
              <TableHead className="text-right">Before</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {shown.tables.map((t) => (
              <TableRow key={t.name}>
                <TableCell className="font-medium">{t.name}</TableCell>
                <TableCell className="text-right tabular-nums">{t.rows < t.before / 2 ? <State tone="bad">{number(t.rows)}</State> : number(t.rows)}</TableCell>
                <TableCell className="text-right text-muted-foreground tabular-nums">{number(t.before)}</TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      </Section>

      <Section title="Other apps">
        <Row title="shop" detail="A PostgreSQL dump" middle={<span className="text-sm text-muted-foreground">Needs Docker to load the dump. That would come second.</span>} state={<State tone="idle">Not tested</State>} />
        <Row title="wiki" detail="Files only" middle={<span className="text-sm text-muted-foreground">Restored and compared file by file</span>} state={<State tone="ok">Passed</State>} />
      </Section>
    </>
  )
}
