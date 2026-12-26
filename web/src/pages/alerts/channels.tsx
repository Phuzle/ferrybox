// Alerts, Channels: where alerts go, and what still works while this computer
// sleeps.

import * as React from "react"
import { PlusIcon, SmartphoneIcon } from "lucide-react"

import { useNow } from "@/components/aws-bits"
import { Panel } from "@/components/band"
import { Section } from "@/components/page"
import { State } from "@/components/state"
import { AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent, AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle } from "@/components/ui/alert-dialog"
import { Button } from "@/components/ui/button"
import { Label } from "@/components/ui/label"
import { Switch } from "@/components/ui/switch"
import { Table, TableBody, TableCell, TableRow } from "@/components/ui/table"
import { runAction } from "@/lib/actions"
import { alertsAll, alertsApi, hereWord, keyEnds, thisMac, type Alerting, type Channel, type ChannelKind, type Rule } from "@/lib/alerts"
import { clock } from "@/lib/chart"
import { dayText, plural, fullStop, sentence, timeAgo } from "@/lib/format"
import { timeOf } from "@/lib/monitor"
import { Link } from "@/lib/router"
import { visibleText } from "@/lib/untrusted"
import { ChannelMark } from "@/pages/alerts/bits"
import { EditChannel, others, TestButton } from "@/pages/alerts/channel-dialog"
import { saveAlerting } from "@/pages/alerts/save"
import { ConnectRelay } from "@/pages/alerts/relay"

export function Channels({ channels, rules, settings }: { channels: Channel[]; rules?: Rule[]; settings?: Alerting }) {
  const now = useNow()
  const [adding, setAdding] = React.useState<{ kind: ChannelKind; channel?: Channel }>()
  const [removing, setRemoving] = React.useState<Channel>()
  const relay = channels.find((c) => c.kind === "relay")
  const desktop = channels.find((c) => c.kind === "desktop")
  const rest = channels.filter((c) => c.kind !== "relay" && c.kind !== "desktop")
  const end = relay && keyEnds(relay, now)
  const alone = relay?.no_phone === true
  const ends = timeOf(relay?.ends)
  const last = timeOf(relay?.last)
  const next = relay || rest.length ? "Pick it in the rules that should use it." : "All rules use it now."
  return (
    <>
      <Panel label="Relay" className="gap-4 sm:flex-row sm:items-center sm:p-5">
        <span className="flex size-11 shrink-0 items-center justify-center rounded-xl bg-secondary text-primary">
          <SmartphoneIcon className="size-5" aria-hidden />
        </span>
        <div className="min-w-0 flex-1">
          <h2 className="flex flex-wrap items-center gap-x-2.5 text-[0.9375rem] font-medium">
            Relay
            {relay ? (
              <State tone={relay.failed ? "bad" : (end?.tone ?? (alone ? "warn" : "ok"))} className="text-sm font-normal whitespace-normal wrap-anywhere">
                {relay.failed ? "Does not take alerts" : alone ? "Connected, but no phone has it yet" : `Connected${relay.to ? ` to ${visibleText(relay.to)}` : ""}`}
              </State>
            ) : (
              <span className="text-sm font-normal text-muted-foreground">Recommended</span>
            )}
          </h2>
          <p className="mt-0.5 max-w-xl text-pretty text-muted-foreground">
            A push on your phone, encrypted on the server: Relay passes it on and cannot read it.
            {last !== undefined && <span className="whitespace-nowrap"> Last alert {timeAgo(relay!.last!, now)}.</span>}
            {ends !== undefined && !end && ` Its key is good until ${dayText(relay!.ends!)}.`}
          </p>
          {relay?.shared && <p className="mt-0.5 text-pretty text-muted-foreground">This Relay has one key for everything, so all your servers have the same one.</p>}
          {end && <p className={end.tone === "bad" ? "mt-0.5 text-bad-text" : "mt-0.5 text-warn-text"}>{end.text}</p>}
        </div>
        <div className="flex flex-wrap items-center gap-1.5">
          {relay ? (
            <>
              <TestButton c={relay} size="default" />
              <Button variant="ghost" className="text-muted-foreground" onClick={() => setRemoving(relay)}>
                Disconnect
              </Button>
            </>
          ) : (
            <Button onClick={() => setAdding({ kind: "relay" })}>Connect</Button>
          )}
        </div>
      </Panel>

      <Section title="Other channels" plain>
        <Table aria-label="Other channels" className="border-t">
          <TableBody>
            {rest.map((c) => {
              const since = timeOf(c.failed?.since)
              const name = visibleText(c.name)
              return (
                <TableRow key={c.id} className="max-sm:flex max-sm:flex-col">
                  <TableCell className="whitespace-normal max-sm:pb-0">
                    <span className="flex items-center gap-3">
                      <ChannelMark kind={c.kind} />
                      <span className="min-w-0">
                        <span className="font-medium wrap-anywhere">{name}</span> <span className="wrap-anywhere text-muted-foreground">{c.to && visibleText(c.to)}</span>
                        <span className="block text-xs text-pretty text-muted-foreground">
                          {c.failed ? (
                            <span className="wrap-anywhere text-bad-text">
                              Fails{since !== undefined && ` since ${clock(since, now)}`}. {fullStop(sentence(visibleText(c.failed.fix || c.failed.why || "")))}
                            </span>
                          ) : timeOf(c.last) ? (
                            `Last alert ${timeAgo(c.last!, now)}`
                          ) : (
                            "Not used yet"
                          )}
                        </span>
                      </span>
                    </span>
                  </TableCell>
                  <TableCell className="sm:w-0">
                    <span className="flex items-center gap-1.5 max-sm:pl-11 sm:justify-end">
                      <Button variant="ghost" size="sm" className="text-muted-foreground max-sm:order-1" aria-label={`Remove ${name}`} onClick={() => setRemoving(c)}>
                        Remove
                      </Button>
                      <Button variant="ghost" size="sm" className="text-muted-foreground max-sm:order-1" aria-label={`Change ${name}`} onClick={() => setAdding({ kind: c.kind, channel: c })}>
                        Change
                      </Button>
                      <TestButton c={c} />
                    </span>
                  </TableCell>
                </TableRow>
              )
            })}
            <TableRow className="max-sm:flex max-sm:flex-col">
              <TableCell className="whitespace-normal max-sm:pb-0">
                <span className="flex items-center gap-3">
                  <ChannelMark kind="desktop" />
                  <span className="min-w-0">
                    <span className="font-medium">{thisMac}</span> <span className="text-muted-foreground">Notifications</span>
                    <span className="block text-xs text-pretty text-muted-foreground">Only while it is awake.</span>
                  </span>
                </span>
              </TableCell>
              <TableCell className="sm:w-0">
                <span className="flex items-center gap-1.5 max-sm:pl-11 sm:justify-end">
                  <Button asChild variant="ghost" size="sm" className="text-muted-foreground max-sm:order-1">
                    <Link href="/settings/notifications">Settings</Link>
                  </Button>
                  {desktop && <TestButton c={desktop} />}
                </span>
              </TableCell>
            </TableRow>
          </TableBody>
        </Table>
        <ul className="mt-2 grid gap-3 sm:grid-cols-2" aria-label="Add a channel">
          {others.map((o) => (
            <li key={o.kind}>
              <button
                type="button"
                onClick={() => setAdding({ kind: o.kind })}
                className="group flex w-full items-center gap-3 rounded-lg border border-dashed p-3 text-left transition-colors outline-none hover:border-input hover:bg-secondary/40 focus-visible:ring-2 focus-visible:ring-ring"
              >
                <ChannelMark kind={o.kind} className="border-0 bg-secondary" />
                <span className="min-w-0 flex-1">
                  <span className="block font-medium">{rest.some((c) => c.kind === o.kind) ? `Another ${o.name}` : o.name}</span>
                  <span className="block text-xs text-muted-foreground">{o.text}</span>
                </span>
                <PlusIcon className="size-4 shrink-0 text-muted-foreground group-hover:text-foreground" aria-hidden />
              </button>
            </li>
          ))}
        </ul>
      </Section>

      {settings && <Asleep s={settings} relay={!!relay} />}
      {adding?.kind === "relay" ? <ConnectRelay next={next} onClose={() => setAdding(undefined)} /> : adding && <EditChannel next={next} key={adding.channel?.id ?? adding.kind} {...adding} onClose={() => setAdding(undefined)} />}
      {removing && <Remove c={removing} rules={rules} onClose={() => setRemoving(undefined)} />}
    </>
  )
}

// Remove asks first: the secret cannot be brought back.
function Remove({ c, rules, onClose }: { c: Channel; rules?: Rule[]; onClose: () => void }) {
  const name = visibleText(c.name)
  const used = (rules ?? []).filter((r) => r.on && r.channels?.includes(c.id))
  const alone = used.filter((r) => r.channels?.length === 1).length
  return (
    <AlertDialog open onOpenChange={(o) => !o && onClose()}>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle className="wrap-anywhere">{c.kind === "relay" ? "Disconnect Relay?" : `Remove ${name}?`}</AlertDialogTitle>
          <AlertDialogDescription>
            {used.length ? `${plural(used.length, "rule")} ${used.length === 1 ? "sends" : "send"} to it.${alone ? ` ${alone === used.length ? (alone === 1 ? "It then shows" : "They then show") : `${alone} of them then ${alone === 1 ? "shows" : "show"}`} only in ferrybox.` : ""} ` : "No rule sends to it. "}
            Its secret is deleted here and on your servers. To use it again you connect it anew.
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel>Cancel</AlertDialogCancel>
          <AlertDialogAction variant="destructive" onClick={() => void runAction(() => alertsApi.removeChannel(c.id), { success: c.kind === "relay" ? "Relay is disconnected" : `${name} is removed`, error: `Could not remove ${name}`, invalidate: alertsAll })}>
            {c.kind === "relay" ? "Disconnect" : "Remove"}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}

// Asleep is what still works without this computer, and what does not.
function Asleep({ s, relay }: { s: Alerting; relay: boolean }) {
  const id = React.useId()
  const rows = [
    { key: "silent" as const, title: "Relay tells you when a server goes silent", text: relay ? "Each server checks in every minute. After 5 minutes without it, Relay sends the alert." : "Connect Relay first.", on: relay && s.silent, off: !relay },
    { key: "peers" as const, title: "Your servers watch each other", text: "Each checks that another one answers. No outside service, but they must be able to reach each other.", on: s.peers, off: false },
  ]
  const flip = (x: Partial<Alerting>) => void runAction(saveAlerting({ ...s, ...x }), { success: { title: "Saved", undo: { undo: () => void runAction(saveAlerting(s), { success: "As before", error: "Could not take it back", invalidate: alertsAll }) } }, error: "Could not save it", invalidate: alertsAll })
  return (
    <Section title={`Alerts come also while ${hereWord} sleeps`} plain>
      <div className="flex flex-col gap-4 border-t pt-3">
        <p className="max-w-3xl text-pretty text-muted-foreground">Each monitored server sends its own. One thing it cannot tell you: that it is dead itself. There are two ways to hear of that.</p>
        <ul className="border-t">
          {rows.map((r) => (
            <li key={r.key} className="flex items-center justify-between gap-6 border-b py-3">
              <div className="min-w-0">
                <Label htmlFor={`${id}${r.key}`}>{r.title}</Label>
                <p id={`${id}${r.key}d`} className="mt-0.5 text-pretty text-muted-foreground">
                  {r.text}
                </p>
              </div>
              <Switch id={`${id}${r.key}`} aria-describedby={`${id}${r.key}d`} checked={r.on} disabled={r.off} onCheckedChange={(on) => flip({ [r.key]: on })} />
            </li>
          ))}
        </ul>
        <details>
          <summary className="w-fit rounded text-muted-foreground underline decoration-muted-foreground/40 underline-offset-4 outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring">Who can read your alerts and channel secrets</summary>
          <ul className="mt-3 flex max-w-3xl list-disc flex-col gap-1.5 pl-5 text-pretty text-muted-foreground">
            <li>To send by itself, a server holds the channel's secret. Whoever is root there can read it, so it only gets secrets that can do nothing but send.</li>
            <li>It never gets an ssh key, a GitHub token or an AWS key.</li>
            <li>An alert holds the host's name and the figures, never a log. Slack, Discord, ntfy and your mail provider can read it. Relay cannot.</li>
          </ul>
        </details>
      </div>
    </Section>
  )
}
