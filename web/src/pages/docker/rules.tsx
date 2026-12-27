// Rules (/docker/rules): what ferrybox does with containers by itself.

import * as React from "react"
import { PlusIcon } from "lucide-react"

import { useNow } from "@/components/aws-bits"
import { Failed, Nothing, PageHeader, Reading, Section } from "@/components/page"
import { Button } from "@/components/ui/button"
import { Switch } from "@/components/ui/switch"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { clock } from "@/lib/chart"
import { ruleKeys, rulePath, waiting, type Rule, type RuleList } from "@/lib/docker-rules"
import { sentence } from "@/lib/format"
import { Link, rowLink } from "@/lib/router"
import { useDocker } from "@/lib/use-docker"
import { usePlace } from "@/lib/use-place"
import { useQuery } from "@/lib/use-query"
import { DockerPage } from "@/pages/docker/bits"
import { flipRule } from "@/pages/docker/rule-actions"
import { NewRule } from "@/pages/docker/rule-new"
import { TurnOnRepair } from "@/pages/docker/rule-repair"

export function DockerRulesPage() {
  const v = useDocker()
  const rules = useQuery<RuleList>(ruleKeys(v.place).list, { pollMs: 10_000 })
  const [adding, setAdding] = React.useState(false)
  const [asking, setAsking] = React.useState(false)
  const list = rules.data?.rules ?? []
  const plain = list.filter((r) => r.kind !== "repair")
  // A server's connection comes back by itself anyway.
  const repair = v.place ? undefined : list.find((r) => r.kind === "repair")
  const wait = waiting(v.health)
  return (
    <DockerPage
      v={v}
      what="the rules"
      header={
        <PageHeader
          title="Automation"
          summary={v.place ? `What ferrybox does with the containers of ${v.place} by itself.` : "What ferrybox does with your containers by itself."}
          actions={
            <Button disabled={!rules.data || v.loading || v.health === "absent"} onClick={() => setAdding(true)}>
              <PlusIcon data-icon="inline-start" />
              New rule
            </Button>
          }
        />
      }
    >
      {!rules.data ? (
        rules.error ? (
          <Failed title="Could not read the rules" error={rules.error} onRetry={() => void rules.refresh()} />
        ) : (
          <Reading what="the rules" />
        )
      ) : (
        <>
          {wait && <p className="text-muted-foreground">{wait}</p>}
          <RuleTable label="Rules" list={plain} />
          {!plain.some((r) => !r.built_in) && <Nothing className="-mt-3 border-t-0 pt-0">No rules of your own yet. One can turn a project off at night, or tell you when a container uses too much.</Nothing>}
          {repair && (
            <Section title="Automatic repair" plain>
              <RuleTable label="Automatic repair" list={[repair]} headless onTurnOn={() => setAsking(true)} />
              <TurnOnRepair r={repair} open={asking} onOpenChange={setAsking} />
            </Section>
          )}
        </>
      )}
      <NewRule v={v} open={adding} onOpenChange={setAdding} />
    </DockerPage>
  )
}

function RuleTable({ label, list, headless, onTurnOn }: { label: string; list: Rule[]; headless?: boolean; onTurnOn?: () => void }) {
  const { at } = usePlace()
  const now = useNow()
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
          const href = rulePath(r.id, at)
          const last = r.last ? clock(Date.parse(r.last.at), now) : undefined
          return (
            <TableRow key={r.id} {...rowLink(href)}>
              <TableCell className="whitespace-normal">
                <Link href={href} className="font-medium underline-offset-4 wrap-anywhere hover:underline">
                  {r.text}
                </Link>
                {r.on && <span className="mt-0.5 block text-xs text-muted-foreground sm:hidden">Last did something: {last ?? "not yet"}</span>}
              </TableCell>
              <TableCell className="hidden w-44 text-muted-foreground tabular-nums sm:table-cell">{last ? sentence(last) : r.on ? "Not yet" : ""}</TableCell>
              <TableCell className="w-12 text-right">
                {/* Its touch area ends with the table, or the table scrolls sideways. */}
                <Switch className="after:right-0" checked={r.on} aria-label={r.text} onCheckedChange={(on) => (on && onTurnOn ? onTurnOn() : void flipRule(at, r, on))} />
              </TableCell>
            </TableRow>
          )
        })}
      </TableBody>
    </Table>
  )
}
