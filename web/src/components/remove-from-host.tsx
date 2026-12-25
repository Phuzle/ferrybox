import * as React from "react"
import { InfoIcon, TriangleAlertIcon } from "lucide-react"
import { toast } from "sonner"

import { Command } from "@/components/pull-bits"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Field, FieldDescription, FieldError, FieldGroup, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Select, SelectContent, SelectGroup, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { Spinner } from "@/components/ui/spinner"
import { runAction } from "@/lib/actions"
import { ApiError, type HostStatus } from "@/lib/api"
import { sentence } from "@/lib/format"
import { hostPath, hostsKeys } from "@/lib/hosts"
import { destinationProblem, keyHosts, listed, removalRisk, type RemovalRisk } from "@/lib/key-hosts"
import { keysKeys } from "@/lib/keys"
import { keysApi, type KeyDetail, type KeyJob } from "@/lib/keys-api"
import { queryCache } from "@/lib/query"
import { Link } from "@/lib/router"
import { jobDone, JobStatus, useKeyJob } from "@/pages/keys"

// A question the daemon gave a token for. again: the last token ran out.
type Asked = { host: string; token: string; again?: boolean }

type Step =
  | { step: "pick" }
  | (Asked & { step: "ask" })
  // The daemon refused to leave no key there: forcing it is asked by itself.
  | (Asked & { step: "last" })
  | { step: "run"; host: string }
  | (Asked & { step: "forget" })

const staleToken = (e: unknown) => e instanceof ApiError && e.status === 409

// useRemoveFromHost takes a key off a host: "Remove from host" on the key's
// page, in the Keys list and on the host's page, and the Undo of an
// install. open asks (without a host, first which one); render dialog once.
// shown: its own dialog has ssh's question, so the page leaves that out.
export function useRemoveFromHost({ keys = [], hosts = [] }: { keys?: KeyDetail[]; hosts?: HostStatus[] }) {
  // The key as it was when asked: once it is off the host, the list has it
  // without the host.
  const [target, setTarget] = React.useState<KeyDetail>()
  const [step, setStep] = React.useState<Step>()
  const [shown, setShown] = React.useState(false)
  const [asking, setAsking] = React.useState(false)
  const run = useKeyJob((j: KeyJob) => {
    queryCache.invalidate([keysKeys.list, hostsKeys.list, "/v1/timeline"])
    if (shown) return
    if (j.state === "done") toast.success(jobDone(j).title)
    else toast.error(`${j.key} was not removed from ${j.host}`, { description: j.error ? sentence(j.error) : undefined })
  })

  const ask = async (k: KeyDetail, host: string, what: "ask" | "last" | "forget", again = false) => {
    setAsking(true)
    const r = await runAction(() => (what === "forget" ? keysApi.askForget(k.id, host) : keysApi.askUninstall(k.id, host, what === "last")), {
      error: `Could not ask to take ${k.name} off ${host}`,
    })
    setAsking(false)
    if (!r.ok) return
    setStep({ step: what, host, token: r.value.confirm, again })
    setShown(true)
  }

  // Closing gives the focus back to what opened it; a dialog without a
  // trigger does not do that by itself.
  const opener = React.useRef<HTMLElement>(null)
  const open = (k: KeyDetail, host?: string) => {
    if (document.activeElement instanceof HTMLElement) opener.current = document.activeElement
    // A removal still at work keeps its dialog.
    if (run.live) return setShown(true)
    run.reset()
    setTarget(k)
    if (host) return void ask(k, host, "ask")
    setStep({ step: "pick" })
    setShown(true)
  }

  const remove = async (a: Asked, force: boolean) => {
    if (!target) return
    const r = await run.startRemoval(target, a.host, force, a.token)
    if (r.ok) setStep({ step: "run", host: a.host })
    else if (staleToken(r.error)) {
      run.reset()
      await ask(target, a.host, force ? "last" : "ask", true)
    }
  }

  const forget = async (a: Asked) => {
    if (!target) return
    setAsking(true)
    const r = await runAction(() => keysApi.forget(target.id, a.host, a.token), {
      success: { title: `Took ${a.host} off the list of ${target.name}`, description: "Nothing was changed on the host." },
      error: `${a.host} is still on the list`,
      invalidate: [keysKeys.list],
    })
    setAsking(false)
    if (r.ok) setShown(false)
    else if (staleToken(r.error)) await ask(target, a.host, "forget", true)
  }

  const busy = asking || run.busy
  const close = () => !busy && setShown(false)

  const body = () => {
    if (!target || !step) return null
    if (step.step === "pick") return <Pick k={target} hosts={hosts} busy={busy} onPick={(h) => void ask(target, h, "ask")} onClose={close} />
    const risk = removalRisk(target, step.host, hosts, keys)
    if (step.step === "ask")
      return <Ask k={target} asked={step} risk={risk} hosts={hosts} busy={busy} error={run.error} onRemove={() => void remove(step, false)} onClose={close} />
    if (step.step === "last") return <Last key={step.token} k={target} asked={step} busy={busy} error={run.error} onRemove={() => void remove(step, true)} onClose={close} />
    if (step.step === "forget") return <Forget k={target} asked={step} busy={busy} onForget={() => void forget(step)} onClose={close} />
    const { job, live, error } = run
    if (!job) return null
    if (job.last_key)
      return (
        <>
          <Header title={`${target.name} is the last key on ${step.host}`}>ferrybox changed nothing.</Header>
          <p className="text-sm">
            No other key is in ~/.ssh/authorized_keys there. Without this one you can only get in with a password, if the host takes one, or from its console.
            Install another key first, then remove this one.
          </p>
          <DialogFooter>
            <Button variant="outline" onClick={() => void ask(target, step.host, "last")} disabled={busy} className="text-destructive">
              {busy && <Spinner data-icon="inline-start" />}
              Remove it anyway…
            </Button>
            <Button onClick={close}>Keep it</Button>
          </DialogFooter>
        </>
      )
    const failed = job.state === "failed"
    return (
      <>
        <Header title={job.state === "done" ? `Removed from ${step.host}` : `Remove ${target.name} from ${step.host}`}>
          {live ? "You can close this: it goes on, and ferrybox tells you when it is done." : failed ? "ferrybox could not finish it." : "To put it back, install it on the host again."}
        </Header>
        <JobStatus job={job} prompts={run.prompts} now={run.now} onAnswered={run.clearPrompts} />
        {error && live && <p className="text-sm text-muted-foreground">ferrybox did not answer: {error}</p>}
        {job.state === "done" && risk.loses.length > 0 && (
          <p className="text-sm">
            <HostLinks names={risk.loses} /> still {risk.loses.length === 1 ? "names" : "name"} this key as the one to log in with. Give {risk.loses.length === 1 ? "it" : "them"} another key.
          </p>
        )}
        {failed && !job.host_key_changed && (
          <div className="flex flex-col gap-2 text-sm">
            <p>
              {risk.unknown && `${step.host} is not in your SSH config, so ssh was given it as it is. `}
              If the host answers again later, try again. Or remove this line from ~/.ssh/authorized_keys there yourself:
            </p>
            <Command text={target.public_key} what="the line" />
            {(target.hosts ?? []).includes(step.host) && (
              <p>
                Is the host gone for good, or did you remove the line?{" "}
                <button type="button" className="font-medium underline underline-offset-4" disabled={busy} onClick={() => void ask(target, step.host, "forget")}>
                  Take it off the list
                </button>
              </p>
            )}
          </div>
        )}
        <DialogFooter>
          {failed && (
            <Button
              variant="outline"
              disabled={busy}
              onClick={() => {
                run.reset()
                void ask(target, step.host, "ask")
              }}
            >
              {busy && <Spinner data-icon="inline-start" />}
              Try again
            </Button>
          )}
          <Button onClick={close}>Close</Button>
        </DialogFooter>
      </>
    )
  }

  const dialog = (
    <Dialog open={shown} onOpenChange={(o) => !o && close()}>
      <DialogContent
        className="max-h-[calc(100svh-2rem)] overflow-y-auto sm:max-w-lg"
        onCloseAutoFocus={(e) => {
          e.preventDefault()
          if (opener.current?.isConnected) opener.current.focus()
        }}
      >{body()}</DialogContent>
    </Dialog>
  )
  return { open, shown, dialog }
}

function Header({ title, children }: { title: string; children: React.ReactNode }) {
  return (
    <DialogHeader>
      <DialogTitle className="wrap-anywhere">{title}</DialogTitle>
      <DialogDescription>{children}</DialogDescription>
    </DialogHeader>
  )
}

function HostLinks({ names }: { names: string[] }) {
  return names.map((n, i) => (
    <React.Fragment key={n}>
      {i > 0 && (i === names.length - 1 ? " and " : ", ")}
      <Link href={hostPath(n)} className="font-medium underline underline-offset-4">
        {n}
      </Link>
    </React.Fragment>
  ))
}

function Again() {
  return (
    <Alert>
      <TriangleAlertIcon className="text-status-slow" />
      <AlertTitle>Confirm once more</AlertTitle>
      <AlertDescription>The question ran out, or the key changed since you were asked.</AlertDescription>
    </Alert>
  )
}

const elsewhere = "an address"

// Pick says which host: one the key is on, or an address by hand (a key
// put there without ferrybox).
function Pick({ k, hosts, busy, onPick, onClose }: { k: KeyDetail; hosts: HostStatus[]; busy: boolean; onPick: (host: string) => void; onClose: () => void }) {
  const on = keyHosts(k, hosts)
  const [host, setHost] = React.useState(on.length === 0 ? elsewhere : on.length === 1 ? on[0].dest : undefined)
  const [typed, setTyped] = React.useState("")
  const [tried, setTried] = React.useState(false)
  const byHand = host === elsewhere
  const problem = byHand ? destinationProblem(typed.trim()) : undefined
  return (
    <form
      className="contents"
      onSubmit={(e) => {
        e.preventDefault()
        if (problem || !host) return setTried(true)
        onPick(byHand ? typed.trim() : host)
      }}
    >
      <Header title={`Remove ${k.name} from a host`}>The key stays in ferrybox. The next step says what changes on the host.</Header>
      <FieldGroup>
        {on.length > 0 && (
          <Field>
            <FieldLabel htmlFor="remove-host">Host</FieldLabel>
            <Select value={host} onValueChange={setHost}>
              <SelectTrigger id="remove-host" className="w-full">
                <SelectValue placeholder="Choose a host" />
              </SelectTrigger>
              <SelectContent>
                <SelectGroup>
                  {on.map((h) => (
                    <SelectItem key={h.dest} value={h.dest}>
                      {h.dest}
                      {h.logsIn && <span className="text-muted-foreground"> · logs in with it</span>}
                    </SelectItem>
                  ))}
                  <SelectItem value={elsewhere}>Another host…</SelectItem>
                </SelectGroup>
              </SelectContent>
            </Select>
          </Field>
        )}
        {byHand && (
          <Field data-invalid={(tried && !!problem) || undefined}>
            <FieldLabel htmlFor="remove-address">{on.length > 0 ? "Its name or address" : "Host"}</FieldLabel>
            <Input id="remove-address" value={typed} onChange={(e) => setTyped(e.target.value)} placeholder="vps or me@203.0.113.7" autoComplete="off" spellCheck={false} aria-invalid={(tried && !!problem) || undefined} />
            {tried && problem ? (
              <FieldError>{problem}</FieldError>
            ) : (
              <FieldDescription>{on.length > 0 ? "As you would type it after ssh." : "ferrybox did not install this key anywhere. If it is on a host, say which, as you would type it after ssh."}</FieldDescription>
            )}
          </Field>
        )}
      </FieldGroup>
      <DialogFooter>
        <Button type="button" variant="outline" onClick={onClose} disabled={busy}>
          Cancel
        </Button>
        <Button type="submit" disabled={busy || !host}>
          {busy && <Spinner data-icon="inline-start" />}
          Next
        </Button>
      </DialogFooter>
    </form>
  )
}

// Ask says exactly what goes and what stays, and what stops working.
function Ask({
  k,
  asked,
  risk,
  hosts,
  busy,
  error,
  onRemove,
  onClose,
}: {
  k: KeyDetail
  asked: Asked
  risk: RemovalRisk
  hosts: HostStatus[]
  busy: boolean
  error?: string
  onRemove: () => void
  onClose: () => void
}) {
  const user = hosts.find((h) => h.name === asked.host && !h.shadowed)?.user
  const rest = (k.hosts ?? []).filter((h) => h !== asked.host)
  return (
    <>
      <Header title={`Remove ${k.name} from ${asked.host}?`}>ferrybox logs in to the host over ssh to do it. ssh may ask for a password.</Header>
      {asked.again && <Again />}
      <dl className="grid grid-cols-[4.5rem_minmax(0,1fr)] gap-x-4 gap-y-2 text-sm">
        <dt className="text-muted-foreground">Removes</dt>
        <dd>
          Only this key's line in <span className="font-mono text-xs">~/.ssh/authorized_keys</span> {user ? `of ${user} ` : ""}on {asked.host}
        </dd>
        <dt className="text-muted-foreground">Keeps</dt>
        <dd className="wrap-anywhere">
          The key in ferrybox{rest.length > 0 && `, and on ${listed(rest)}`}. Every other key on {asked.host}.
        </dd>
      </dl>
      {risk.loses.length > 0 && (
        <Alert>
          <TriangleAlertIcon className="text-status-slow" />
          <AlertTitle className="wrap-anywhere">
            {listed(risk.loses)} {risk.loses.length === 1 ? "logs" : "log"} in with this key
          </AlertTitle>
          <AlertDescription className="wrap-anywhere">
            The next login fails, and with it the tunnels, backups and checks that use {risk.loses.length === 1 ? "that host" : "those hosts"}, until you pick another key for{" "}
            <HostLinks names={risk.loses} />.{" "}
            {risk.others.length > 0
              ? `Also on that host, as far as ferrybox knows: ${listed(risk.others)}.`
              : "ferrybox knows of no other key there: make sure that a password or another key still lets you in."}
          </AlertDescription>
        </Alert>
      )}
      {risk.unknown && (
        <Alert>
          <InfoIcon />
          <AlertTitle className="wrap-anywhere">{asked.host} is not in your SSH config</AlertTitle>
          <AlertDescription>ssh gets the name as it is. If the host is gone, this fails{(k.hosts ?? []).includes(asked.host) ? ", and you can then take it off the list" : ""}.</AlertDescription>
        </Alert>
      )}
      {error && (
        <Alert variant="destructive">
          <TriangleAlertIcon />
          <AlertTitle>Not started</AlertTitle>
          <AlertDescription>{error}</AlertDescription>
        </Alert>
      )}
      <DialogFooter>
        <Button variant="outline" onClick={onClose} disabled={busy}>
          Cancel
        </Button>
        <Button variant="destructive" onClick={onRemove} disabled={busy}>
          {busy && <Spinner data-icon="inline-start" />}
          Remove from host
        </Button>
      </DialogFooter>
    </>
  )
}

// Last is the second, explicit yes to leaving no key on the host.
function Last({ k, asked, busy, error, onRemove, onClose }: { k: KeyDetail; asked: Asked; busy: boolean; error?: string; onRemove: () => void; onClose: () => void }) {
  const [sure, setSure] = React.useState(false)
  return (
    <>
      <Header title={`Remove the last key from ${asked.host}?`}>After this, no key logs in there. If the host takes keys only, you are locked out.</Header>
      {asked.again && <Again />}
      <Field orientation="horizontal">
        <Checkbox id="last-key-sure" checked={sure} onCheckedChange={(v) => setSure(v === true)} disabled={busy} />
        <FieldLabel htmlFor="last-key-sure" className="font-normal wrap-anywhere">
          I can still get in to {asked.host} without {k.name}
        </FieldLabel>
      </Field>
      {error && (
        <Alert variant="destructive">
          <TriangleAlertIcon />
          <AlertTitle>Not started</AlertTitle>
          <AlertDescription>{error}</AlertDescription>
        </Alert>
      )}
      <DialogFooter>
        <Button variant="outline" onClick={onClose} disabled={busy}>
          Keep it
        </Button>
        <Button variant="destructive" onClick={onRemove} disabled={busy || !sure}>
          {busy && <Spinner data-icon="inline-start" />}
          Remove the last key
        </Button>
      </DialogFooter>
    </>
  )
}

// Forget takes a host off the key's list without going there.
function Forget({ k, asked, busy, onForget, onClose }: { k: KeyDetail; asked: Asked; busy: boolean; onForget: () => void; onClose: () => void }) {
  return (
    <>
      <Header title={`Take ${asked.host} off the list of ${k.name}?`}>ferrybox does not go to the host, and changes nothing on it.</Header>
      {asked.again && <Again />}
      <p className="text-sm">
        Do this when the host is gone, or when you removed the key there yourself. If the host still runs and has the key, {k.name} still logs in to it, and ferrybox no longer reminds you.
      </p>
      <DialogFooter>
        <Button variant="outline" onClick={onClose} disabled={busy}>
          Cancel
        </Button>
        <Button variant="destructive" onClick={onForget} disabled={busy}>
          {busy && <Spinner data-icon="inline-start" />}
          Take it off the list
        </Button>
      </DialogFooter>
    </>
  )
}
