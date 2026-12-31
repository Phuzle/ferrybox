// Review is the question before any change of a DNS record: old and new,
// what to know, then the yes. MX, TXT and NS ask twice. What it shows is
// what the daemon will do: the answer to the request without a yes.

import * as React from "react"
import { toast } from "sonner"

import { State } from "@/components/state"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Field, FieldLabel } from "@/components/ui/field"
import { Spinner } from "@/components/ui/spinner"
import { errorMessage, runAction } from "@/lib/actions"
import { cn } from "@/lib/utils"
import { dnsKeys, saysNo, type Asked, type DNSChange, type DNSPlan, type DNSRecord } from "@/pages/domains/api"
import { actionOf, differs, outcome, ttlText, yesWord } from "@/pages/domains/words"

export type Job = {
  title: string
  // send asks without a token, and does it with one.
  send: (token?: string) => Promise<Asked>
  undo?: boolean
  why?: string
  // after: what to look at again once it was sent.
  after?: (c: DNSChange) => void
}

function Side({ label, r, mark, ttl, proxy }: { label: string; r?: DNSRecord; mark: (v: string) => boolean; ttl: boolean; proxy: boolean }) {
  return (
    <div className="min-w-0">
      <div className="text-xs text-muted-foreground">{label}</div>
      {r ? (
        <>
          <ul className="mt-1 font-mono text-xs leading-5 wrap-anywhere">
            {r.values.map((v) => (
              <li key={v} className={cn(!mark(v) && "text-muted-foreground")}>
                <span className="mr-2 font-sans text-muted-foreground">{r.type}</span>
                {v}
              </li>
            ))}
          </ul>
          <div className="mt-1 text-xs text-muted-foreground">
            <span className={cn(ttl && "text-foreground")}>TTL {ttlText(r.ttl).toLowerCase()}</span>
            {(r.proxied || proxy) && <span className={cn("ml-3", proxy && "text-foreground")}>Proxy {r.proxied ? "on" : "off"}</span>}
          </div>
        </>
      ) : (
        <p className="mt-1 text-muted-foreground">No record</p>
      )}
    </div>
  )
}

export function OldAndNew({ plan }: { plan: Pick<DNSPlan, "was" | "want"> }) {
  const d = differs(plan.was, plan.want)
  return (
    <div className="grid gap-4 border-y py-3 sm:grid-cols-2">
      <Side label="Now" r={plan.was} mark={d.gone} ttl={d.ttl} proxy={d.proxy} />
      <Side label="After" r={plan.want} mark={d.fresh} ttl={d.ttl} proxy={d.proxy} />
    </div>
  )
}

// Review goes in a DialogContent. onBack: to the form before it.
export function Review({ job, onBack, onClose }: { job: Job; onBack?: () => void; onClose: () => void }) {
  const [plan, setPlan] = React.useState<DNSPlan>()
  const [problem, setProblem] = React.useState<string>()
  // A yes that got no answer of ferrybox itself: it may have been done.
  const [sent, setSent] = React.useState(false)
  const [busy, setBusy] = React.useState(false)
  // The second yes has a box of its own: its button is where the first one
  // was, and two clicks must not be two yeses.
  const [read, setRead] = React.useState(false)
  const box = React.useId()
  const { send } = job
  React.useEffect(() => {
    let gone = false
    send().then(
      (a) => !gone && setPlan(a.plan),
      (e) => !gone && setProblem(errorMessage(e))
    )
    return () => {
      gone = true
    }
  }, [send])

  const yes = async () => {
    if (!plan) return
    setBusy(true)
    const r = await runAction(() => send(plan.confirm), {
      success: ({ done }) => {
        const o = done && outcome(done)
        return o && !o.bad ? o : undefined
      },
      error: "No answer about the record",
      invalidate: [dnsKeys.all],
      quiet: true,
    })
    setBusy(false)
    if (!r.ok) {
      setPlan(undefined)
      setSent(!saysNo(r.error))
      return setProblem(errorMessage(r.error))
    }
    // The second question, or a first one that was too old: show it.
    if (!r.value.done) {
      setRead(false)
      return setPlan(r.value.plan)
    }
    const o = outcome(r.value.done)
    if (o.bad) toast.warning(o.title, { description: o.description, duration: 15_000 })
    job.after?.(r.value.done)
    onClose()
  }
  const destructive = !!plan && !job.undo && actionOf(plan) === "Delete"
  return (
    <>
      <DialogHeader>
        <DialogTitle className="wrap-anywhere">{plan?.step === 2 ? "Are you sure?" : job.title}</DialogTitle>
        <DialogDescription>
          {plan?.step === 2 ? `This is the second question, because it is ${plan.was?.type === "MX" || plan.want?.type === "MX" ? "about mail" : `a ${plan.want?.type ?? plan.was?.type} record`}. Read it once more.` : (job.why ?? "Nothing changes until you say yes.")}
        </DialogDescription>
      </DialogHeader>
      {plan ? (
        <div className="flex min-w-0 flex-col gap-3">
          <p className="font-medium wrap-anywhere">
            {(plan.want ?? plan.was)?.name} <span className="font-normal text-muted-foreground">at {plan.zone.provider_name}</span>
          </p>
          <OldAndNew plan={plan} />
          {plan.warnings.map((w) => (
            <p key={w}>{w}</p>
          ))}
          {plan.step === 2 && (
            <Field orientation="horizontal">
              <Checkbox id={box} checked={read} onCheckedChange={(v) => setRead(v === true)} />
              <FieldLabel htmlFor={box}>I have read old and new</FieldLabel>
            </Field>
          )}
        </div>
      ) : problem ? (
        <div role="alert" className="flex flex-col gap-1">
          <State tone={sent ? "warn" : "bad"}>{sent ? "Not known" : "Nothing was changed"}</State>
          <p className="wrap-anywhere text-muted-foreground">{problem}</p>
          {sent && <p>The yes was sent, and no answer came. Look at the zone's changes before you try again.</p>}
        </div>
      ) : (
        <p role="status" className="flex items-center gap-2 text-muted-foreground">
          <Spinner /> Reading what is there now
        </p>
      )}
      <DialogFooter>
        <Button variant="outline" onClick={onBack ?? onClose} disabled={busy}>
          {onBack ? "Back" : problem ? "Close" : "Cancel"}
        </Button>
        {!problem && (
          <Button variant={destructive ? "destructive" : "default"} disabled={!plan || busy || (plan.step === 2 && !read)} onClick={() => void yes()}>
            {busy && <Spinner data-icon="inline-start" />}
            {plan ? yesWord(plan, job.undo) : "Continue"}
          </Button>
        )}
      </DialogFooter>
    </>
  )
}

export function ReviewDialog({ job, onClose }: { job?: Job; onClose: () => void }) {
  return (
    <Dialog open={!!job} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-lg">{job && <Review job={job} onClose={onClose} />}</DialogContent>
    </Dialog>
  )
}
