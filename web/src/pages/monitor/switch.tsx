// Switching monitoring on and off: what is put on the server, a yes, and the
// steps as they happen. And what is there while it is on.

import * as React from "react"
import { ChevronRightIcon, FeatherIcon, LockKeyholeIcon, PackageIcon, ShieldCheckIcon, Trash2Icon, UserRoundIcon, UsersRoundIcon, type LucideIcon } from "lucide-react"

import { useNow } from "@/components/aws-bits"
import { Field, Section } from "@/components/page"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Label } from "@/components/ui/label"
import { Skeleton } from "@/components/ui/skeleton"
import { Spinner } from "@/components/ui/spinner"
import { Switch } from "@/components/ui/switch"
import { errorMessage } from "@/lib/actions"
import { size } from "@/lib/docker"
import { dayText } from "@/lib/format"
import { monitorApi, monitorKeys, othersCount, otherText, timeOf, type MonitorCheck, type MonitorHost, type MonitorJob, type MonitorOther } from "@/lib/monitor"
import { visibleText } from "@/lib/untrusted"
import { useQuery } from "@/lib/use-query"
import { cn } from "@/lib/utils"
import { JobView, startJob } from "@/pages/monitor/job"

const about = ({ joins, installed, size: bytes }: MonitorCheck): { icon: LucideIcon; title: string; text: string }[] => [
  joins
    ? { icon: PackageIcon, title: "The program is there already", text: `ferrybox-probe${installed ? ` ${visibleText(installed)}` : ""}. It stays as it is. It only reads figures and starts nothing else.` }
    : { icon: PackageIcon, title: "One small program", text: `ferrybox-probe${bytes ? `, ${size(bytes)}` : ""}. It only reads figures and starts nothing else.${installed ? " It takes the place of the one that is there now." : ""}` },
  { icon: UserRoundIcon, title: "A user of its own, without rights", text: "It cannot log in, read your files or use Docker." },
  { icon: LockKeyholeIcon, title: "No open port", text: "ferrybox fetches the figures over ssh, as you do." },
  { icon: FeatherIcon, title: "Hardly any load, and held to it", text: "Normally under 0.1% of a core. The system stops it at 5% of a core and 32 MB of memory, and its files at 11 MB." },
]

// The dialog itself has the focus first: no field in it is the question.
const calm = (e: Event) => {
  e.preventDefault()
  ;(e.currentTarget as HTMLElement).focus()
}

// useStart sends what begins a job, and keeps why it could not.
function useStart(host: string) {
  const [busy, setBusy] = React.useState(false)
  const [failed, setFailed] = React.useState<string>()
  const start = async (send: () => Promise<MonitorJob>) => {
    setBusy(true)
    setFailed(undefined)
    try {
      startJob(host, await send())
      return true
    } catch (e) {
      setFailed(errorMessage(e))
      return false
    } finally {
      setBusy(false)
    }
  }
  return { busy, failed, start }
}

const NotSent = ({ text }: { text?: string }) =>
  text ? (
    <p role="alert" className="wrap-anywhere text-bad-text">
      {text}
    </p>
  ) : null

const HealthText = () => (
  <>Docker tells them only to root. So a second, tiny part would run as root, without network, and ask Docker this one question a minute. Use, kills and restarts are seen without it.</>
)

function Files({ files }: { files: { path: string; what: string }[] }) {
  return (
    <ul className="flex flex-col gap-2">
      {files.map((f) => (
        <li key={f.path}>
          <code className="block font-mono text-xs wrap-anywhere">{visibleText(f.path)}</code>
          <span className="text-xs text-muted-foreground">{visibleText(f.what)}</span>
        </li>
      ))}
    </ul>
  )
}

// Others are the other ferryboxes there, one a line.
function Others({ list }: { list: MonitorOther[] }) {
  const now = useNow()
  return (
    <ul>
      {list.map((o, i) => (
        <li key={i} className="wrap-anywhere">
          {otherText({ ...o, user: o.user || "Somebody" }, now, "last seen ")}
        </li>
      ))}
    </ul>
  )
}

// SwitchOn asks, then shows the steps. check is what a look at the server
// found.
export function SwitchOn({ host, check, job, onClose }: { host: string; check: MonitorCheck; job?: MonitorJob; onClose: () => void }) {
  // What somebody chose; until then it is as it is there.
  const [chosen, setChosen] = React.useState<boolean>()
  const health = chosen ?? !!check.health
  const others = othersCount(check.others)
  // Others use that part too, so it is not taken from them here.
  const shared = !!others && !!check.health
  // Only what was begun here shows here.
  const [begun, setBegun] = React.useState(false)
  const { busy, failed, start } = useStart(host)
  const id = React.useId()
  const go = async () => setBegun(await start(() => monitorApi.on(host, health === !!check.health ? undefined : health)))
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="max-h-[calc(100svh-2rem)] overflow-y-auto sm:max-w-xl" onOpenAutoFocus={calm}>
        {begun && job ? (
          <JobView job={job} host={host} onClose={onClose} onRetry={() => void go()} />
        ) : (
          <>
            <DialogHeader>
              <DialogTitle className="pr-8 leading-snug wrap-anywhere">Monitor {host}?</DialogTitle>
              <DialogDescription>{check.joins ? "ferrybox only adds your alert rules there." : "This is what ferrybox puts there."} Nothing has run yet.</DialogDescription>
            </DialogHeader>
            {others && (
              <div className="flex gap-3 border-b pb-3.5">
                <UsersRoundIcon className="mt-0.5 size-4 shrink-0 text-muted-foreground" aria-hidden />
                <div className="min-w-0">
                  <h3 className="font-medium">It is monitored already by {others}</h3>
                  <div className="text-pretty text-muted-foreground">
                    <Others list={check.others!} />
                    <p className="mt-1">The charts are the same for all. Your alert rules and channels are your own: nobody else sees or changes them.</p>
                  </div>
                </div>
              </div>
            )}
            <ul className="flex flex-col gap-3.5">
              {about(check).map((w) => (
                <li key={w.title} className="flex gap-3">
                  <w.icon className="mt-0.5 size-4 shrink-0 text-muted-foreground" aria-hidden />
                  <span className="min-w-0">
                    <span className="block font-medium">{w.title}</span>
                    <span className="block text-pretty text-muted-foreground">{w.text}</span>
                  </span>
                </li>
              ))}
            </ul>
            {(check.docker || check.health) && (
              <div className="flex items-start justify-between gap-4 border-t pt-3.5">
                <div className="min-w-0">
                  <Label htmlFor={`${id}h`}>Watch health checks too</Label>
                  <p id={`${id}hd`} className="mt-0.5 text-pretty text-muted-foreground">
                    {shared ? "This is on already. Everybody who monitors this server shares it, so it stays on." : <HealthText />}
                  </p>
                </div>
                <Switch id={`${id}h`} aria-describedby={`${id}hd`} checked={health} disabled={shared} onCheckedChange={setChosen} />
              </div>
            )}
            {!!check.files?.length && (
              <details className="group border-t pt-3">
                <summary className="flex list-none items-center gap-1.5 rounded text-muted-foreground outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring [&::-webkit-details-marker]:hidden">
                  <ChevronRightIcon className="size-4 transition-transform group-open:rotate-90" aria-hidden />
                  {check.joins ? "Exactly what is there" : "Exactly what is added"}
                </summary>
                <div className="mt-2.5 pl-5.5">
                  <Files files={check.files} />
                </div>
              </details>
            )}
            <p className="flex items-start gap-2 text-pretty text-muted-foreground">
              <ShieldCheckIcon className="mt-0.5 size-4 shrink-0 text-ok-text" aria-hidden />
              <span className="min-w-0">
                {check.os ? `${visibleText(check.os)} with systemd: it can run here. ` : "It can run here. "}
                {check.root === "password" && `${check.joins ? "Adding your rules" : "Installing"} needs root once, so ${host} will ask for your sudo password here. `}
                {others ? "Switching off removes only your part. Who switches off last removes the program too." : "Switching off removes all of it, except what the list says stays."}
              </span>
            </p>
            <NotSent text={failed} />
            <DialogFooter>
              <Button variant="outline" onClick={onClose}>
                Cancel
              </Button>
              <Button disabled={busy} onClick={() => void go()}>
                {busy && <Spinner data-icon="inline-start" />}
                Switch on
              </Button>
            </DialogFooter>
          </>
        )}
      </DialogContent>
    </Dialog>
  )
}

// Watching shows a job that began elsewhere, or before the page was opened.
export function Watching({ host, job, onClose }: { host: string; job: MonitorJob; onClose: () => void }) {
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="max-h-[calc(100svh-2rem)] overflow-y-auto sm:max-w-lg" onOpenAutoFocus={calm}>
        <JobView job={job} host={host} onClose={onClose} />
      </DialogContent>
    </Dialog>
  )
}

export function SwitchOff({ m, job, onClose }: { m: MonitorHost; job?: MonitorJob; onClose: () => void }) {
  const [keep, setKeep] = React.useState(true)
  const [gone, setGone] = React.useState(false)
  const [everyone, setEveryone] = React.useState(false)
  const [begun, setBegun] = React.useState(false)
  const { busy, failed, start } = useStart(m.host)
  const id = React.useId()
  // Without an answer nothing can be removed there.
  const silent = m.state === "quiet" || (begun && job?.state === "failed")
  const others = othersCount(m.others)
  const one = m.others?.length === 1
  // Only yours goes, and the program stays for the others.
  const mine = !!others && !everyone
  const go = async (forget: boolean) => setBegun(await start(() => monitorApi.off(m.host, keep, forget ? "forget" : others && everyone ? "everyone" : undefined)))
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="max-h-[calc(100svh-2rem)] overflow-y-auto sm:max-w-lg" onOpenAutoFocus={calm}>
        {begun && job ? (
          <JobView
            job={job}
            host={m.host}
            onClose={onClose}
            onRetry={() => void go(false)}
            more={
              <Button variant="ghost" className="text-muted-foreground sm:mr-auto" onClick={() => void go(true)}>
                Remove it only here
              </Button>
            }
          />
        ) : (
          <>
            <DialogHeader>
              <DialogTitle className="pr-8 leading-snug wrap-anywhere">Stop monitoring {m.host}?</DialogTitle>
              <DialogDescription>{mine ? "The server sends you no alerts any more." : "The server sends no alerts of its own any more."} ferrybox still checks from here that it answers.</DialogDescription>
            </DialogHeader>
            {!gone && (
              <div>
                <h3 className="font-medium">Removed from the server</h3>
                <ul className="mt-2 flex flex-col gap-1.5 text-muted-foreground">
                  {(mine ? ["Your alert rules, quiet hours and snoozes", "The secrets of your channels"] : ["The program and its service", "Its user", `Its figures, and the ${others ? "rules and channel secrets of everybody" : "channel secrets it had"}`]).map((x) => (
                    <li key={x} className="flex items-center gap-2.5">
                      <Trash2Icon className="size-3.5 shrink-0" aria-hidden />
                      {x}
                    </li>
                  ))}
                </ul>
                {mine && (
                  <p className="mt-2.5 text-pretty text-muted-foreground">
                    The program stays, as {others} {one ? "uses" : "use"} it.
                  </p>
                )}
              </div>
            )}
            <div className="flex flex-col gap-3 border-t pt-3.5">
              <div className="flex items-center gap-2.5">
                <Checkbox id={`${id}k`} checked={keep} onCheckedChange={(v) => setKeep(v === true)} />
                <Label htmlFor={`${id}k`} className="font-normal">
                  Keep the history on this computer
                </Label>
              </div>
              {others && !gone && (
                <div className="flex items-start gap-2.5">
                  <Checkbox id={`${id}e`} aria-describedby={`${id}ed`} className="mt-0.5" checked={everyone} onCheckedChange={(v) => setEveryone(v === true)} />
                  <div className="min-w-0">
                    <Label htmlFor={`${id}e`} className="font-normal">
                      Take it off for everybody
                    </Label>
                    <p id={`${id}ed`} className={cn("mt-0.5 text-pretty", everyone ? "text-warn-text" : "text-muted-foreground")}>
                      The {one ? "other ferrybox then gets" : `${others} then get`} no alerts from this server and no new figures. Useful if nobody uses {one ? "it" : "them"} any more.
                    </p>
                  </div>
                </div>
              )}
              {silent && (
                <div className="flex items-start gap-2.5">
                  <Checkbox id={`${id}g`} aria-describedby={`${id}gd`} className="mt-0.5" checked={gone} onCheckedChange={(v) => setGone(v === true)} />
                  <div className="min-w-0">
                    <Label htmlFor={`${id}g`} className="font-normal">
                      The server is gone for good: remove it only here
                    </Label>
                    <p id={`${id}gd`} className="mt-0.5 text-pretty text-muted-foreground">
                      It does not answer now, so nothing can be removed there. If it comes back, the program still runs on it.
                    </p>
                  </div>
                </div>
              )}
            </div>
            <NotSent text={failed} />
            <DialogFooter>
              <Button variant="outline" onClick={onClose}>
                Cancel
              </Button>
              <Button variant="destructive" disabled={busy} onClick={() => void go(gone)}>
                {busy && <Spinner data-icon="inline-start" />}
                {gone ? "Remove it here" : others && everyone ? "Switch off for everybody" : "Switch off"}
              </Button>
            </DialogFooter>
          </>
        )}
      </DialogContent>
    </Dialog>
  )
}

// ownText is what the probe itself uses.
export const ownText = (m: MonitorHost) => (m.own ? `${size(m.own.memory)} of memory and ${m.own.cpu < 0.01 ? "under 0.01" : Number(m.own.cpu.toFixed(2))}% of a core` : undefined)

// Installed is what is on the server, and its one choice.
export function Installed({ m, job, onClose }: { m: MonitorHost; job?: MonitorJob; onClose: () => void }) {
  const [chosen, setChosen] = React.useState<boolean>()
  const health = chosen ?? !!m.health
  const [begun, setBegun] = React.useState(false)
  const { busy, failed, start } = useStart(m.host)
  const look = useQuery<MonitorCheck>(monitorKeys.check(m.host), { staleMs: 60_000 })
  const id = React.useId()
  const since = timeOf(m.since)
  const go = async () => setBegun(await start(() => monitorApi.on(m.host, health)))
  const docker = !!m.containers?.length || look.data?.docker || m.health
  const others = othersCount(m.others)
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="max-h-[calc(100svh-2rem)] overflow-y-auto sm:max-w-lg" onOpenAutoFocus={calm}>
        {begun && job ? (
          <JobView job={job} host={m.host} onClose={onClose} onRetry={() => void go()} />
        ) : (
          <>
            <DialogHeader>
              <DialogTitle className="pr-8 leading-snug wrap-anywhere">What is on {m.host}</DialogTitle>
              <DialogDescription>The program that measures there, and what belongs to it.</DialogDescription>
            </DialogHeader>
            <Section title="The probe">
              {m.version && <Field label="Version">{visibleText(m.version)}</Field>}
              {since && <Field label="On since">{dayText(m.since!)}</Field>}
              {m.own && <Field label="It uses">{ownText(m)}, and {size(m.own.disk)} on the disk</Field>}
              <Field label="Channel secrets">{m.encrypted ? "Encrypted with a key of that machine" : "In a file that only root and the probe can read. This server cannot encrypt it."}</Field>
              {others && (
                <Field label="Also used by">
                  <Others list={m.others!} />
                  <p className="mt-1 text-pretty text-muted-foreground">Each has its own alert rules and channels. The figures are the same for all.</p>
                </Field>
              )}
            </Section>
            {docker && (
              <div className="flex items-start justify-between gap-4 border-t pt-3.5">
                <div className="min-w-0">
                  <Label htmlFor={`${id}h`}>Watch health checks too</Label>
                  <p id={`${id}hd`} className="mt-0.5 text-pretty text-muted-foreground">
                    <HealthText />
                    {others && " Everybody who monitors this server shares it."}
                  </p>
                </div>
                <Switch id={`${id}h`} aria-describedby={`${id}hd`} checked={health} onCheckedChange={setChosen} />
              </div>
            )}
            <div className="border-t pt-3.5">
              <h3 className="mb-2.5 font-medium">Files</h3>
              {look.data?.files?.length ? <Files files={look.data.files} /> : look.loading ? <Skeleton className="h-4 w-60" /> : <p className="text-muted-foreground">The server does not say right now.</p>}
            </div>
            <NotSent text={failed} />
            <DialogFooter>
              <Button variant="outline" onClick={onClose}>
                Close
              </Button>
              {health !== !!m.health && (
                <Button disabled={busy} onClick={() => void go()}>
                  {busy && <Spinner data-icon="inline-start" />}
                  Save
                </Button>
              )}
            </DialogFooter>
          </>
        )}
      </DialogContent>
    </Dialog>
  )
}
