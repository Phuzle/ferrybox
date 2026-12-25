// Rules (/docker/rules): what ferrybox does with containers by itself.

import * as React from "react"
import { PlusIcon } from "lucide-react"

import { Nothing, PageHeader, Section } from "@/components/page"
import { Button } from "@/components/ui/button"
import { Switch } from "@/components/ui/switch"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { DockerPage } from "@/docker/bits"
import { now } from "@/docker/data"
import { flipRule } from "@/docker/rule-log"
import { NewRule } from "@/docker/rule-new"
import { TurnOnRepair } from "@/docker/rule-repair-on"
import { lastTime, rules, rulesFor, sentenceOf, waits, type Rule } from "@/docker/rule-store"
import { useDocker } from "@/docker/store"
import { sentence } from "@/lib/format"
import { Link, rowLink } from "@/lib/router"

export function RulesPage() {
  const s = useDocker()
  const list = rulesFor(rules.use(), s)
  const [adding, setAdding] = React.useState(false)
  const [asking, setAsking] = React.useState(false)
  const plain = list.filter((r) => r.kind !== "repair")
  const repair = list.find((r) => r.kind === "repair")
  const wait = waits(s)
  return (
    <DockerPage
      what="the rules"
      header={
        <PageHeader
          title="Rules"
          summary="What ferrybox does with your containers by itself."
          actions={
            <Button onClick={() => setAdding(true)}>
              <PlusIcon data-icon="inline-start" />
              New rule
            </Button>
          }
        />
      }
    >
      {wait && <p className="text-muted-foreground">{wait}</p>}
      <RuleTable label="Rules" list={plain} />
      {!plain.some((r) => !r.builtIn) && <Nothing className="-mt-3 border-t-0 pt-0">No rules of your own yet. One can turn a project off at night, or tell you when a container uses too much.</Nothing>}
      {repair && (
        <Section title="Automatic repair" plain>
          <RuleTable label="Automatic repair" list={[repair]} headless why="It may have to stop every container, so it is off until you turn it on." onTurnOn={() => setAsking(true)} />
        </Section>
      )}
      <NewRule open={adding} onOpenChange={setAdding} />
      <TurnOnRepair open={asking} onOpenChange={setAsking} />
    </DockerPage>
  )
}

function RuleTable({ label, list, headless, why, onTurnOn }: { label: string; list: Rule[]; headless?: boolean; why?: string; onTurnOn?: () => void }) {
  return (
    <Table aria-label={label} className={headless ? "border-t" : undefined}>
      {!headless && (
        <TableHeader>
          <TableRow>
            <TableHead>Rule</TableHead>
            <TableHead className="hidden sm:table-cell">Last did something</TableHead>
            <TableHead className="w-0 text-right">On</TableHead>
          </TableRow>
        </TableHeader>
      )}
      <TableBody>
        {list.map((r) => {
          const href = `/docker/rules/${r.id}`
          const text = sentenceOf(r.kind, r.settings)
          const last = lastTime(r, now)
          return (
            <TableRow key={r.id} {...rowLink(href)}>
              <TableCell className="whitespace-normal">
                <Link href={href} className="font-medium underline-offset-4 wrap-anywhere hover:underline">
                  {text}
                </Link>
                {why && !r.on && <span className="mt-0.5 block text-xs text-muted-foreground">{why}</span>}
                {r.on && <span className="mt-0.5 block text-xs text-muted-foreground sm:hidden">Last did something: {last ?? "not yet"}</span>}
              </TableCell>
              <TableCell className="hidden w-44 text-muted-foreground sm:table-cell">{last ? sentence(last) : r.on ? "Not yet" : ""}</TableCell>
              <TableCell className="w-12 text-right">
                <Switch checked={r.on} aria-label={text} onCheckedChange={(on) => (on && onTurnOn ? onTurnOn() : flipRule(r, on))} />
              </TableCell>
            </TableRow>
          )
        })}
      </TableBody>
    </Table>
  )
}
