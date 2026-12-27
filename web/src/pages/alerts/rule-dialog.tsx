// A rule as a sentence with fields in it: what, how much, where, and who is
// told.

import * as React from "react"

import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Select, SelectContent, SelectGroup, SelectItem, SelectLabel, SelectTrigger, SelectValue } from "@/components/ui/select"
import { Spinner } from "@/components/ui/spinner"
import { errorMessage, runAction } from "@/lib/actions"
import { alertsAll, alertsApi, channelsPath, matches, ruleKinds, ruleText, thisMac, type Channel, type Rule } from "@/lib/alerts"
import type { HostsResponse } from "@/lib/api"
import { nameList } from "@/lib/docker"
import { hostsKeys } from "@/lib/hosts"
import { monitored, monitorKeys, type MonitorList } from "@/lib/monitor"
import { visible } from "@/lib/overview"
import { Link } from "@/lib/router"
import { canSetUp } from "@/lib/server-setup"
import { visibleText } from "@/lib/untrusted"
import { usePlaces } from "@/lib/use-places"
import { useQuery } from "@/lib/use-query"
import { iconOf } from "@/pages/alerts/bits"

// Num is empty while one types; 0 is what it counts as then.
function Num({ label, value, max, onChange }: { label: string; value: number; max: number; onChange: (n: number) => void }) {
  return <Input type="number" inputMode="numeric" aria-label={label} className="w-18" min={1} max={max} value={value || ""} aria-invalid={!value} onChange={(e) => onChange(Math.max(0, Math.min(max, Math.round(Number(e.target.value) || 0))))} />
}

// bodyOf is a rule without what the daemon says of it.
const bodyOf = (r: Rule): Omit<Rule, "id" | "last"> => ({ kind: r.kind, by: r.by, value: r.value, minutes: r.minutes, days: r.days, hosts: r.hosts, channels: r.channels, urgent: r.urgent, on: r.on })

// removeRule can be taken back: the same rule again.
export async function removeRule(r: Rule) {
  const again = () => alertsApi.addRule(bodyOf(r))
  return runAction(() => alertsApi.removeRule(r.id), {
    success: { title: "The rule is removed", description: ruleText(r), undo: { undo: () => void runAction(again, { success: "The rule is back", error: "Could not bring it back", invalidate: alertsAll }) } },
    error: "Could not remove the rule",
    invalidate: alertsAll,
  })
}

const whole = "all"

export function RuleDialog({ rule, channels, onClose }: { rule: Rule; channels: Channel[]; onClose: () => void }) {
  const [d, setD] = React.useState(rule)
  const [busy, setBusy] = React.useState(false)
  const [failed, setFailed] = React.useState<string>()
  const monitor = useQuery<MonitorList>(monitorKeys.list)
  const hosts = useQuery<HostsResponse>(hostsKeys.list)
  const { places } = usePlaces()
  const id = React.useId()
  const set = (x: Partial<Rule>) => {
    setD({ ...d, ...x })
    setFailed(undefined)
  }
  const isNew = !rule.id
  const servers = (monitor.data?.hosts ?? []).filter(monitored).map((m) => m.host)
  const some = d.hosts === "all" ? [] : d.hosts
  // Those that were picked and are gone show, too, so that they can be taken
  // out.
  const known = d.by === "server" ? servers : d.kind === "docker" ? (places ?? []).map((p) => p.at) : hosts.data ? visible(hosts.data).filter(canSetUp).map((h) => h.name) : []
  const names = [...new Set([...known, ...some])].sort()
  const to = d.channels ?? []
  const open = [...channels.filter((c) => c.kind !== "desktop"), ...(d.by === "mac" ? [channels.find((c) => c.kind === "desktop") ?? { id: "desktop", kind: "desktop" as const, name: thisMac, to: "Notifications" }] : [])]
  const empty = (["value", "minutes", "days"] as const).some((k) => d[k] === 0)
  const save = async (e: React.FormEvent) => {
    e.preventDefault()
    if (busy) return
    setBusy(true)
    const r = await runAction(() => (isNew ? alertsApi.addRule(bodyOf(d)) : alertsApi.saveRule(d)), {
      success: (saved) => ({
        title: isNew ? "The rule is added" : "The rule is saved",
        description: d.by === "server" ? "Each server gets it within a minute, or when it answers again." : undefined,
        undo: isNew ? (saved?.id ? { undo: () => void removeRule(saved) } : undefined) : { undo: () => void runAction(() => alertsApi.saveRule(rule), { success: "The rule is as before", error: "Could not take it back", invalidate: alertsAll }) },
      }),
      error: "Could not save the rule",
      quiet: true,
      invalidate: alertsAll,
    })
    setBusy(false)
    if (r.ok) onClose()
    else setFailed(errorMessage(r.error))
  }
  const remove = async () => {
    setBusy(true)
    const r = await removeRule(rule)
    setBusy(false)
    if (r.ok) onClose()
  }
  const now = matches(d, monitor.data?.hosts)
  const minutes = (
    <>
      <span>for</span>
      <Num label="For how many minutes" value={d.minutes ?? 0} max={1440} onChange={(minutes) => set({ minutes })} />
      <span>min</span>
    </>
  )
  // A kind this list does not have (another server's silence, a newer one)
  // stays what it is.
  const listed = ruleKinds.some((k) => k.kind === d.kind && k.by === d.by)
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="max-h-[calc(100svh-2rem)] overflow-y-auto sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{isNew ? "New rule" : "Edit rule"}</DialogTitle>
          <DialogDescription>{d.by === "server" ? "Sent by the server itself, also while this computer sleeps." : "Sent by this computer, while it is awake."}</DialogDescription>
        </DialogHeader>
        <form onSubmit={(e) => void save(e)} className="flex min-w-0 flex-col gap-5">
          <div className="flex flex-col gap-2.5">
            <span className="text-muted-foreground">Tell me when</span>
            {listed ? (
              <Select
                value={`${d.by}:${d.kind}`}
                onValueChange={(v) => {
                  const k = ruleKinds.find((x) => `${x.by}:${x.kind}` === v)!
                  // The other side's hosts are others.
                  set({ kind: k.kind, by: k.by, value: undefined, minutes: undefined, days: undefined, ...k.fresh, ...((k.by !== d.by || k.kind === "docker" || d.kind === "docker") && { hosts: "all" as const }), ...(k.by !== d.by && { channels: k.by === "server" ? to.filter((c) => c !== "desktop" && channels.find((x) => x.id === c)?.kind !== "desktop") : to }) })
                }}
              >
                <SelectTrigger aria-label="What happens" className="w-full">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {(["server", "mac"] as const).map((by) => (
                    <SelectGroup key={by}>
                      <SelectLabel>{by === "server" ? "Seen on the server" : "Seen from this computer"}</SelectLabel>
                      {ruleKinds
                        .filter((k) => k.by === by)
                        .map((k) => (
                          <SelectItem key={k.kind} value={`${by}:${k.kind}`}>
                            {k.name}
                          </SelectItem>
                        ))}
                    </SelectGroup>
                  ))}
                </SelectContent>
              </Select>
            ) : (
              <p className="font-medium">{ruleText(d)}</p>
            )}
            {(d.value !== undefined || d.minutes !== undefined || d.days !== undefined) && (
              <div className="flex flex-wrap items-center gap-2">
                {d.kind === "container" && d.value !== undefined ? (
                  <>
                    <span>It restarts</span>
                    <Num label="How many times" value={d.value} max={100} onChange={(value) => set({ value })} />
                    <span>times in</span>
                    <Num label="In how many minutes" value={d.minutes ?? 0} max={1440} onChange={(m) => set({ minutes: m })} />
                    <span>min</span>
                  </>
                ) : d.days !== undefined ? (
                  <>
                    <span>Within</span>
                    <Num label="Within how many days" value={d.days} max={365} onChange={(days) => set({ days })} />
                    <span>days</span>
                  </>
                ) : (
                  <>
                    {d.value !== undefined && (
                      <>
                        <span>Over</span>
                        <Num label="Over how many percent" value={d.value} max={99} onChange={(value) => set({ value })} />
                        <span>%</span>
                      </>
                    )}
                    {d.minutes !== undefined && minutes}
                  </>
                )}
              </div>
            )}
            {d.kind === "health" && d.by === "server" && <p className="text-xs text-pretty text-muted-foreground">Only on servers where “Watch health checks too” is on: a host's Usage, What is installed.</p>}
            {d.kind === "docker" && <p className="text-xs text-pretty text-muted-foreground">Which of its alerts are told is under About Docker, on the page behind this.</p>}
          </div>

          {d.kind !== "backup" && (
            <fieldset className="flex min-w-0 flex-col">
              <legend className="mb-2.5 text-muted-foreground">On</legend>
              <Select value={d.hosts === "all" ? whole : "some"} onValueChange={(v) => set({ hosts: v === whole ? "all" : names.slice(0, 1) })}>
                <SelectTrigger aria-label="Which hosts" className="w-full">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectGroup>
                    <SelectItem value={whole}>{d.by === "server" ? "All monitored hosts" : d.kind === "docker" ? "Everywhere with Docker" : "All hosts"}, and those I add later</SelectItem>
                    <SelectItem value="some">Only some</SelectItem>
                  </SelectGroup>
                </SelectContent>
              </Select>
              {d.hosts !== "all" && (
                <div className="mt-3 grid max-h-48 grid-cols-2 gap-2 overflow-y-auto p-0.5">
                  {names.map((h) => (
                    <div key={h} className="flex min-w-0 items-start gap-2">
                      <Checkbox id={`${id}${h}`} className="mt-0.5" checked={some.includes(h)} onCheckedChange={(v) => set({ hosts: v === true ? [...some, h] : some.filter((x) => x !== h) })} />
                      <Label htmlFor={`${id}${h}`} className="min-w-0 leading-5 font-normal wrap-anywhere">
                        {visibleText(h || thisMac)}
                      </Label>
                    </div>
                  ))}
                  {!names.length && <p className="col-span-2 text-muted-foreground">No host is monitored yet.</p>}
                </div>
              )}
            </fieldset>
          )}

          <fieldset className="min-w-0">
            <legend className="mb-2.5 text-muted-foreground">Send it to</legend>
            <ul className="flex flex-col rounded-lg border">
              {open.map((c) => {
                const Icon = iconOf(c.kind)
                return (
                  <li key={c.id} className="flex items-center gap-2.5 border-b px-3 py-2 last:border-b-0">
                    <Checkbox id={`${id}c${c.id}`} checked={to.includes(c.id)} onCheckedChange={(v) => set({ channels: v === true ? [...to, c.id] : to.filter((x) => x !== c.id) })} />
                    <Label htmlFor={`${id}c${c.id}`} className="flex min-w-0 flex-1 items-center gap-2 font-normal">
                      <Icon className="size-3.5 shrink-0 text-muted-foreground" aria-hidden />
                      <span className="shrink-0">{visibleText(c.name)}</span>
                      <span className="truncate text-muted-foreground">{c.to && visibleText(c.to)}</span>
                    </Label>
                  </li>
                )
              })}
              {!open.length && (
                <li className="px-3 py-2 text-muted-foreground">
                  No channel yet, so it shows in ferrybox only.{" "}
                  <Link href={channelsPath} onClick={onClose} className="text-foreground underline underline-offset-4">
                    Add one
                  </Link>
                </li>
              )}
            </ul>
            <div className="mt-3 flex items-center gap-2.5">
              <Checkbox id={`${id}u`} checked={!!d.urgent} onCheckedChange={(v) => set({ urgent: v === true })} />
              <Label htmlFor={`${id}u`} className="font-normal">
                In quiet hours too
              </Label>
            </div>
          </fieldset>

          {now && !empty && (
            <p aria-live="polite" className="rounded-lg bg-secondary/60 px-3 py-2 text-pretty wrap-anywhere text-muted-foreground">
              {now.length ? (
                <>
                  Right now it would tell you about <span className="text-foreground">{nameList(now)}</span>.
                </>
              ) : (
                "Right now it would tell you nothing."
              )}
            </p>
          )}
          {failed && (
            <p role="alert" className="wrap-anywhere text-bad-text">
              {failed}
            </p>
          )}
          <DialogFooter>
            {!isNew && (
              <Button type="button" variant="ghost" disabled={busy} className="text-destructive hover:text-destructive sm:mr-auto" onClick={() => void remove()} aria-label={`Remove the rule: ${ruleText(rule)}`}>
                Remove
              </Button>
            )}
            <Button type="button" variant="outline" onClick={onClose}>
              Cancel
            </Button>
            <Button type="submit" disabled={busy || empty || (d.hosts !== "all" && !d.hosts.length)}>
              {busy && <Spinner data-icon="inline-start" />}
              {isNew ? "Add rule" : "Save"}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
