// Alerts: of hosts, Docker and backups on one page. Now, Earlier, Rules,
// Channels.

import * as React from "react"
import { MoonIcon, PlusIcon } from "lucide-react"

import { useNow } from "@/components/aws-bits"
import { Band } from "@/components/band"
import { NavTabs } from "@/components/nav-tabs"
import { Failed, Nothing, PageHeader, Reading } from "@/components/page"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Spinner } from "@/components/ui/spinner"
import { Switch } from "@/components/ui/switch"
import { errorMessage, runAction } from "@/lib/actions"
import { alertCount, alertsAll, channelsPath, earlierPath, keyEnds, newRule, nowPath, quietText, realChannels, rulesPath, type Alerting, type Channel, type Rule, hereWord } from "@/lib/alerts"
import { routeMissing } from "@/lib/aws-databases"
import { clock } from "@/lib/chart"
import { plural, fullStop, sentence } from "@/lib/format"
import { monitored, monitorKeys, timeOf, type MonitorList } from "@/lib/monitor"
import { Link } from "@/lib/router"
import { visibleText } from "@/lib/untrusted"
import { useAlerting, useAlertList, useChannels, useRules } from "@/lib/use-alerts"
import { useQuery } from "@/lib/use-query"
import { Channels } from "@/pages/alerts/channels"
import { EditChannel } from "@/pages/alerts/channel-dialog"
import { Earlier, Now } from "@/pages/alerts/lists"
import { ConnectRelay } from "@/pages/alerts/relay"
import { RuleDialog } from "@/pages/alerts/rule-dialog"
import { Rules } from "@/pages/alerts/rules"
import { saveAlerting } from "@/pages/alerts/save"

export function AlertsPage({ path }: { path: string }) {
  const list = useAlertList()
  const rules = useRules()
  const channels = useChannels()
  const settings = useAlerting()
  const [rule, setRule] = React.useState<Rule>()
  const [quiet, setQuiet] = React.useState(false)
  const n = alertCount(list.data)
  const tabs = [
    { label: n ? `Now ${n}` : "Now", href: nowPath },
    { label: "Earlier", href: earlierPath },
    { label: "Rules", href: rulesPath },
    { label: "Channels", href: channelsPath },
  ]
  // An older ferrybox answers none of this.
  const old = routeMissing(list.error) && !list.data
  const part = path === rulesPath ? rules : path === channelsPath ? channels : list
  return (
    <>
      <PageHeader
        title="Alerts"
        summary="What needs a look on your hosts and in Docker, and how you hear of it."
        actions={
          !old && (
            <>
              {settings.data && (
                <Button variant="outline" onClick={() => setQuiet(true)}>
                  <MoonIcon data-icon="inline-start" />
                  {quietText(settings.data)}
                </Button>
              )}
              {path === rulesPath && rules.list && (
                <Button onClick={() => setRule(newRule(firstChannels(channels.list)))}>
                  <PlusIcon data-icon="inline-start" />
                  New rule
                </Button>
              )}
            </>
          )
        }
      />
      <NavTabs listed label="Alerts" path={path} tabs={tabs} />
      {old ? (
        <Nothing>This ferrybox is older than this page and does not know alerts for everything yet. Update it, then they show here. Until then its notifications come as before.</Nothing>
      ) : (
        <>
          <Failing channels={channels.list} onChannels={path === channelsPath} />
          {part.data === undefined ? (
            part.error ? (
              <Failed title="Could not read this" error={part.error} onRetry={() => void part.refresh()} />
            ) : (
              <Reading what="the alerts" />
            )
          ) : path === rulesPath ? (
            <Rules rules={rules.list!} channels={channels.list} settings={settings.data} onEdit={setRule} />
          ) : path === channelsPath ? (
            <Channels channels={channels.list!} rules={rules.list} settings={settings.data} />
          ) : path === earlierPath ? (
            <Earlier list={list.data!} channels={channels.list} />
          ) : (
            <Now list={list.data!} channels={channels.list} rules={rules.list} />
          )}
        </>
      )}
      {rule && <RuleDialog key={rule.id} rule={rule} channels={channels.list ?? []} onClose={() => setRule(undefined)} />}
      {quiet && settings.data && <QuietHours saved={settings.data} onClose={() => setQuiet(false)} />}
    </>
  )
}

// firstChannels is where a new rule goes at first: the phone, else the only
// channel there is.
const firstChannels = (list: Channel[] | undefined) => {
  const all = realChannels(list)
  const phone = all.filter((c) => c.kind === "relay")
  return (phone.length ? phone : all.length === 1 ? all : []).map((c) => c.id)
}

// Failing: an alert that nobody got is the worst one, so every tab says it.
function Failing({ channels, onChannels }: { channels?: Channel[]; onChannels: boolean }) {
  const now = useNow()
  const monitor = useQuery<MonitorList>(monitorKeys.list, { pollMs: 60_000 })
  const [renew, setRenew] = React.useState<Channel>()
  if (!channels) return null
  const bad = channels.filter((c) => c.failed)
  const ending = channels.map((c) => ({ c, end: keyEnds(c, now) })).filter((x) => x.end && !x.c.failed)
  const servers = monitor.data?.hosts?.filter(monitored).length ?? 0
  const open = !onChannels && (
    <Button asChild variant="outline">
      <Link href={channelsPath}>Open channels</Link>
    </Button>
  )
  return (
    <>
      {bad.map((c) => {
        const f = c.failed!
        const name = visibleText(c.name)
        const since = timeOf(f.since)
        return (
          <Band
            key={c.id}
            tone="bad"
            title={f.lost ? `${plural(f.lost, "alert")} did not reach ${name}` : `Alerts do not reach ${name}`}
            action={
              <>
                {open}
                {c.kind !== "desktop" && <Button onClick={() => setRenew(c)}>{c.kind === "relay" ? "Connect again" : "Change it"}</Button>}
              </>
            }
          >
            {[f.why, f.fix].filter(Boolean).map((x) => fullStop(sentence(visibleText(x!)))).join(" ")}
            {since !== undefined && ` Since ${clock(since, now)}.`} All of them are here.
          </Band>
        )
      })}
      {ending.map(({ c, end }) => (
        <Band key={c.id} tone={end!.tone} title={`${visibleText(c.name)} has to be connected again`} action={<>{open}<Button onClick={() => setRenew(c)}>Connect again</Button></>}>
          {end!.text} Rules and servers stay as they are.
        </Band>
      ))}
      {!onChannels && servers > 0 && !realChannels(channels).length && (
        <Band
          tone="warn"
          title={`Alerts from your servers reach only ${hereWord}`}
          action={
            <Button asChild>
              <Link href={channelsPath}>Choose a channel</Link>
            </Button>
          }
        >
          The rules are on. With a channel, such as your phone, they also reach you while it sleeps.
        </Band>
      )}
      {renew && (renew.kind === "relay" ? <ConnectRelay next="Rules and servers stay as they are." onClose={() => setRenew(undefined)} /> : <EditChannel next="" kind={renew.kind} channel={renew} onClose={() => setRenew(undefined)} />)}
    </>
  )
}

function QuietHours({ saved, onClose }: { saved: Alerting; onClose: () => void }) {
  const [q, setQ] = React.useState(saved.quiet)
  const [busy, setBusy] = React.useState(false)
  const [failed, setFailed] = React.useState<string>()
  const id = React.useId()
  const same = q.on && q.from === q.to
  const save = async (e: React.FormEvent) => {
    e.preventDefault()
    if (busy || same) return
    setBusy(true)
    const r = await runAction(saveAlerting({ ...saved, quiet: q }), {
      success: { title: q.on ? `Quiet from ${q.from} to ${q.to}` : "Quiet hours are off", undo: { undo: () => void runAction(saveAlerting(saved), { success: "Quiet hours are as before", error: "Could not take it back", invalidate: alertsAll }) } },
      error: "Could not save the quiet hours",
      quiet: true,
      invalidate: alertsAll,
    })
    setBusy(false)
    if (r.ok) onClose()
    else setFailed(errorMessage(r.error))
  }
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Quiet hours</DialogTitle>
          <DialogDescription>Only rules marked “In quiet hours too” reach you then. What still goes on when they end is told then.</DialogDescription>
        </DialogHeader>
        <form onSubmit={(e) => void save(e)} className="flex flex-col gap-4">
          <div className="flex items-center justify-between">
            <Label htmlFor={`${id}on`}>Be quiet at night</Label>
            <Switch id={`${id}on`} checked={q.on} onCheckedChange={(on) => setQ({ ...q, on })} />
          </div>
          {q.on && (
            <div className="grid grid-cols-2 gap-3">
              {(["from", "to"] as const).map((end) => (
                <div key={end} className="flex min-w-0 flex-col gap-1.5">
                  <Label htmlFor={`${id}${end}`} className="font-normal">
                    {end === "from" ? "From" : "To"}
                  </Label>
                  <Input id={`${id}${end}`} type="time" required aria-invalid={same} className="dark:scheme-dark" value={q[end]} onChange={(e) => setQ({ ...q, [end]: e.target.value })} />
                </div>
              ))}
            </div>
          )}
          {(same || failed) && (
            <p role="alert" className="wrap-anywhere text-bad-text">
              {same ? "They cannot begin and end at the same time" : failed}
            </p>
          )}
          <DialogFooter>
            <Button type="button" variant="outline" onClick={onClose}>
              Cancel
            </Button>
            <Button type="submit" disabled={busy || same}>
              {busy && <Spinner data-icon="inline-start" />}
              Save
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
