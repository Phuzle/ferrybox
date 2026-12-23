// Proposed: a restore that starts from the app and a moment, not from a
// list of snapshots (T-94).

import * as React from "react"
import { FolderOpenIcon } from "lucide-react"
import { toast } from "sonner"

import { AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent, AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle, AlertDialogTrigger } from "@/components/ui/alert-dialog"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { formatBytes } from "@/lib/sync"
import { clock, dayName, DayBars, Nothing, State } from "@/mockup/bits"
import { useParts } from "@/mockup/parts"
import { useWorld, type Tone } from "@/mockup/world"

import { backupBefore, exampleRestores, restoreFolder, type Backup } from "./model"
import { Choice, Command, Pad, useArrive, useNothing } from "./shared"

const toneOf = (b: Backup): Tone => (b.damaged ? "bad" : b.test === "failed" ? "warn" : "ok")
const wordsOf = (b: Backup) => (b.damaged ? "Damaged, cannot be used" : b.test === "failed" ? "Its test restore failed" : b.test === "passed" ? "Its test restore passed" : "Intact, never tested")

// The value of a datetime-local field, in this Mac's time zone.
const local = (at: number) => new Date(at - new Date(at).getTimezoneOffset() * 60_000).toISOString().slice(0, 16)

export function Restore() {
  const { Section, Facts } = useParts()
  const world = useWorld()
  // The example does not move while someone picks from it.
  const [now] = React.useState(world.now)
  const nothing = useNothing()
  const [app, setApp] = React.useState("shop")
  const [pick, setPick] = React.useState<string>()
  const [before, setBefore] = React.useState("")
  const [left, setLeft] = React.useState<string[]>([])
  const [done, setDone] = React.useState(false)
  const arrived = useArrive<HTMLDivElement>(done)
  const ids = React.useId()

  if (nothing) return <Nothing title="No backups to go back to">Once an app has a backup, you pick a moment here and get its data in a new folder.</Nothing>

  const all = exampleRestores(now)
  const it = all.find((a) => a.app === app) ?? all[0]
  const moment = before ? Date.parse(before) : NaN
  const found = Number.isNaN(moment) ? undefined : backupBefore(it.backups, moment)
  const b = it.backups.find((x) => x.id === pick) ?? it.backups[0]
  const parts = it.parts.filter((p) => !left.includes(p.id))
  const bytes = parts.reduce((n, p) => n + p.share * b.bytes, 0)
  const folder = restoreFolder(it.app, b.at)
  const name = `${dayName(b.at)}, ${clock(b.at, now).split(" ").at(-1)}`
  const load = parts.find((p) => p.load)?.load

  const other = (id: string) => {
    setApp(id)
    setPick(undefined)
    setBefore("")
    setLeft([])
  }
  const at = (value: string) => {
    setBefore(value)
    const hit = value ? backupBefore(it.backups, Date.parse(value)) : undefined
    if (hit) setPick(hit.id)
  }

  if (done)
    return (
      <div ref={arrived} tabIndex={-1} className="flex flex-col gap-8 outline-none">
        <Section title={`${it.app} is back, in a new folder`} action={<State tone="ok">Restored</State>}>
          <Facts
            items={[
              ["Backup of", name],
              ["Folder", <code key="f" className="font-mono break-all">{folder}</code>],
              ["Holds", `${parts.map((p) => p.label).join(", ")}, ${formatBytes(bytes)}`],
            ]}
          />
          <Pad>
            <div className="flex flex-wrap gap-2">
              <Button onClick={() => toast.info("The mockup opens nothing. ferrybox would show the folder in Finder.")}>
                <FolderOpenIcon data-icon="inline-start" />
                Open the folder
              </Button>
              <Button variant="outline" onClick={() => setDone(false)}>
                Restore something else
              </Button>
            </div>
          </Pad>
        </Section>
        {load && (
          <Section title="Look at the database">
            <Pad>
              <p className="max-w-[70ch] text-muted-foreground">Run this in that folder. It loads the dump into a new, empty database on this Mac, so you can look before you change anything.</p>
              <Command label="the command that loads the database">{load}</Command>
            </Pad>
          </Section>
        )}
        <p className="max-w-[70ch] text-sm text-muted-foreground">Nothing was written to the server. Putting data back there can destroy what is live, so ferrybox leaves that to you.</p>
      </div>
    )

  return (
    <div ref={arrived} tabIndex={-1} className="flex flex-col gap-8 outline-none">
      <Section title="Go back to" action={<Choice label="App" value={it.app} options={all.map((a) => ({ id: a.app, name: a.app }))} onPick={other} />}>
        <Pad>
          <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
            <Label htmlFor={`${ids}at`}>It still worked at</Label>
            <Input id={`${ids}at`} type="datetime-local" className="w-56 dark:scheme-dark" max={local(now)} value={before} onChange={(e) => at(e.target.value)} aria-describedby={`${ids}hint`} />
            <span id={`${ids}hint`} role="status" className="text-sm text-muted-foreground">
              {!before ? "Or pick a backup below." : found ? "The last good backup before that is picked." : "No good backup is that old."}
            </span>
          </div>
          <DayBars
            label={`Backups of ${it.app}, oldest first`}
            picked={b.id}
            onPick={(id) => {
              setPick(id)
              setBefore("")
            }}
            bars={[...it.backups].reverse().map((x) => ({ id: x.id, tone: toneOf(x), value: x.bytes, title: `${dayName(x.at)}, ${clock(x.at, now).split(" ").at(-1)}: ${formatBytes(x.bytes)}. ${wordsOf(x)}` }))}
          />
          <div className="flex justify-between text-xs text-muted-foreground">
            <span>{dayName(it.backups[it.backups.length - 1].at)}</span>
            <span>{dayName(it.backups[0].at)}</span>
          </div>
        </Pad>
        <Facts
          items={[
            ["Picked", `${name}, ${formatBytes(b.bytes)}`],
            ["State", <State key="s" tone={b.test === "none" && !b.damaged ? "idle" : toneOf(b)}>{wordsOf(b)}</State>],
          ]}
        />
      </Section>

      <Section title="Take out">
        <fieldset>
          <legend className="sr-only">What to restore</legend>
          <Pad className="gap-3">
            {it.parts.map((p) => (
              <div key={p.id} className="flex items-start gap-3">
                <Checkbox id={`${ids}${p.id}`} className="mt-0.5" checked={!left.includes(p.id)} onCheckedChange={(on) => setLeft(on ? left.filter((x) => x !== p.id) : [...left, p.id])} />
                <Label htmlFor={`${ids}${p.id}`} className="flex flex-wrap gap-x-3 gap-y-0.5 leading-snug">
                  {p.label}
                  <span className="font-normal break-all text-muted-foreground">
                    {p.what}, {formatBytes(p.share * b.bytes)}
                  </span>
                </Label>
              </div>
            ))}
          </Pad>
        </fieldset>
      </Section>

      <Section title="Where it goes">
        <Facts
          items={[
            ["New folder", <code key="f" className="font-mono break-all">{folder}</code>],
            ["Needs", formatBytes(bytes)],
            ["The server", "Is not touched"],
          ]}
        />
        <Pad>
          <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
            <AlertDialog>
              <AlertDialogTrigger asChild>
                <Button disabled={b.damaged || parts.length === 0}>Restore {formatBytes(bytes)}</Button>
              </AlertDialogTrigger>
              <AlertDialogContent>
                <AlertDialogHeader>
                  <AlertDialogTitle>Restore {it.app}?</AlertDialogTitle>
                  <AlertDialogDescription>
                    The backup of {name} goes to {folder}, a new folder on this Mac. Nothing is overwritten.{b.test === "failed" && " Its test restore failed: it may not hold all your data."}
                  </AlertDialogDescription>
                </AlertDialogHeader>
                <AlertDialogFooter>
                  <AlertDialogCancel>Cancel</AlertDialogCancel>
                  <AlertDialogAction onClick={() => setDone(true)}>Restore</AlertDialogAction>
                </AlertDialogFooter>
              </AlertDialogContent>
            </AlertDialog>
            {(b.damaged || parts.length === 0) && <span className="text-sm text-muted-foreground">{b.damaged ? "This backup is damaged. Pick another one." : "Pick at least one thing to take out."}</span>}
          </div>
        </Pad>
      </Section>
    </div>
  )
}
