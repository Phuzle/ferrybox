// Alerts, Rules: what is told, to whom, and by whom.

import { useNow } from "@/components/aws-bits"
import { Section } from "@/components/page"
import { Switch } from "@/components/ui/switch"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { runAction } from "@/lib/actions"
import { alertsAll, alertsApi, behind, hereWord, hostsText, ruleText, thisMac, type Alerting, type Channel, type Rule } from "@/lib/alerts"
import { clock } from "@/lib/chart"
import { nameList } from "@/lib/docker"
import { sentence } from "@/lib/format"
import { timeOf } from "@/lib/monitor"
import { visibleText } from "@/lib/untrusted"
import { cn } from "@/lib/utils"
import { ChannelNames } from "@/pages/alerts/bits"
import { DockerTelling } from "@/pages/alerts/docker"

export function Rules({ rules, channels, settings, onEdit }: { rules: Rule[]; channels?: Channel[]; settings?: Alerting; onEdit: (r: Rule) => void }) {
  const waiting = behind(settings, "waiting")
  const old = behind(settings, "old")
  const left = behind(settings, "left")
  return (
    <>
      <RuleList title="Sent by the server itself" note="also while this computer sleeps" list={rules.filter((r) => r.by === "server")} channels={channels} onEdit={onEdit} />
      {(waiting.length > 0 || old.length > 0 || left.length > 0) && (
        <p role="status" className="-mt-2 max-w-3xl text-pretty wrap-anywhere text-muted-foreground">
          {waiting.length > 0 && `${nameList(waiting.map(visibleText))} ${waiting.length === 1 ? "does" : "do"} not have the newest rules yet, and ${waiting.length === 1 ? "gets" : "get"} them with the next answer. `}
          {old.length > 0 && `The probe on ${nameList(old.map(visibleText))} is too old for some of them: update it there. `}
          {left.length > 0 && `The probe on ${nameList(left.map(visibleText))} does not take your rules: open the server's Usage tab to change that.`}
        </p>
      )}
      <RuleList title={`Sent by ${hereWord}`} note="only while it is awake" list={rules.filter((r) => r.by !== "server")} channels={channels} onEdit={onEdit} />
      <DockerTelling />
      <p className="max-w-3xl text-pretty text-muted-foreground">You are told once when a problem starts and once when it is over. A value that goes up and down does not flood you.</p>
    </>
  )
}

function RuleList({ title, note, list, channels, onEdit }: { title: string; note: string; list: Rule[]; channels?: Channel[]; onEdit: (r: Rule) => void }) {
  const now = useNow()
  if (!list.length) return null
  const flip = (r: Rule, on: boolean) => {
    const send = (to: boolean) => () => alertsApi.saveRule({ ...r, on: to })
    void runAction(send(on), {
      success: { title: on ? "The rule is on" : "The rule is off", description: ruleText(r), undo: { undo: () => void runAction(send(!on), { success: "The rule is as before", error: "Could not take it back", invalidate: alertsAll }) } },
      error: "Could not change the rule",
      invalidate: alertsAll,
    })
  }
  return (
    <Section title={title} note={note} plain>
      <Table aria-label={title}>
        <TableHeader>
          <TableRow>
            <TableHead>Tell me when</TableHead>
            <TableHead className="hidden w-52 sm:table-cell">To</TableHead>
            <TableHead className="hidden w-40 md:table-cell">Last time</TableHead>
            <TableHead className="w-0 text-right last:pr-3">On</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {list.map((r) => {
            const mine = (r.channels ?? []).flatMap((id) => channels?.find((c) => c.id === id) ?? (id === "desktop" ? { id, kind: "desktop" as const, name: thisMac } : []))
            const to = mine.length ? <ChannelNames list={mine.map((c) => ({ ...c, name: visibleText(c.name), bad: "failed" in c && c.failed ? "fails" : undefined }))} /> : <span className={channels && r.on ? "text-warn-text" : "text-muted-foreground"}>{r.by === "server" ? `Only ${hereWord}` : "Only in ferrybox"}</span>
            const last = timeOf(r.last?.at)
            return (
              <TableRow
                key={r.id}
                className="cursor-pointer"
                onClick={(e) => {
                  if (!(e.target as HTMLElement).closest("[role=switch]")) onEdit(r)
                }}
              >
                <TableCell className={cn("whitespace-normal", !r.on && "text-muted-foreground")}>
                  <button type="button" aria-label={`Edit: ${ruleText(r)}`} className="text-left font-medium underline-offset-4 outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring">
                    {ruleText(r)}
                  </button>
                  <span className="mt-0.5 block text-xs wrap-anywhere text-muted-foreground">
                    On {hostsText(r)}
                    {r.urgent && ", in quiet hours too"}
                  </span>
                  <span className="mt-1 block text-xs sm:hidden">{to}</span>
                </TableCell>
                <TableCell className="hidden whitespace-normal sm:table-cell">{to}</TableCell>
                <TableCell className="hidden whitespace-normal text-muted-foreground md:table-cell">
                  {last !== undefined ? (
                    <>
                      {sentence(clock(last, now))}
                      <span className="block text-xs wrap-anywhere">{r.last?.host ? visibleText(r.last.host) : r.by === "mac" ? thisMac : ""}</span>
                    </>
                  ) : (
                    r.on && "Not yet"
                  )}
                </TableCell>
                <TableCell className="text-right last:pr-3">
                  <Switch checked={r.on} aria-label={ruleText(r)} onCheckedChange={(on) => flip(r, on)} />
                </TableCell>
              </TableRow>
            )
          })}
        </TableBody>
      </Table>
    </Section>
  )
}
