// Adding or changing a channel, and sending a test to one.

import * as React from "react"
import { toast } from "sonner"

import { State } from "@/components/state"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Field, FieldDescription, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Spinner } from "@/components/ui/spinner"
import { errorMessage, runAction } from "@/lib/actions"
import { alertsAll, alertsApi, hereWord, thisMac, type Channel, type ChannelInput, type ChannelKind, type TestResult } from "@/lib/alerts"
import { plural, fullStop, sentence } from "@/lib/format"
import { visibleText } from "@/lib/untrusted"

export const others: { kind: ChannelKind; name: string; text: string; url: string; example: string; note: string; hint: string }[] = [
  { kind: "slack", name: "Slack", text: "A message in a channel", url: "Webhook address", example: "https://hooks.slack.com/services/…", hint: "#ops", note: "In Slack: Apps, Incoming Webhooks, Add to Slack. It can only write into that one channel." },
  { kind: "discord", name: "Discord", text: "A message in a channel", url: "Webhook address", example: "https://discord.com/api/webhooks/…", hint: "#alerts", note: "In Discord: the channel's settings, Integrations, Webhooks." },
  { kind: "ntfy", name: "ntfy", text: "A push, also from your own server", url: "Topic address", example: "https://ntfy.sh/a-long-random-name", hint: "My phone", note: "Anyone who knows the address can read it, so take a long random name or your own server." },
  { kind: "email", name: "Email", text: "Through your own mail account", url: "", example: "", hint: "My mail", note: "Use a mail password made only for this. The server's own firewall must let mail out." },
  { kind: "webhook", name: "Webhook", text: "To a program of yours, signed", url: "Address", example: "https://example.com/alerts", hint: "My program", note: "Each call is signed, so your program can check that it comes from ferrybox." },
]

const infoOf = (kind: ChannelKind) => others.find((x) => x.kind === kind)

// ---- a test

const failures = (r: TestResult) => [...(r.mac && !r.mac.ok ? [{ from: thisMac, error: r.mac.error }] : []), ...(r.hosts ?? []).filter((h) => !h.ok).map((h) => ({ from: visibleText(h.host), error: h.error }))]
const senders = (r: TestResult) => {
  const n = (r.hosts ?? []).filter((h) => h.ok).length
  return [r.mac?.ok && hereWord, n > 0 && plural(n, "server")].filter(Boolean).join(" and ")
}

export function TestButton({ c, size = "sm" }: { c: Channel; size?: "sm" | "default" }) {
  const [busy, setBusy] = React.useState(false)
  const [result, setResult] = React.useState<TestResult>()
  const name = visibleText(c.name)
  const test = async () => {
    setBusy(true)
    const r = await runAction(() => alertsApi.test(c.id), { error: `The test did not reach ${name}`, invalidate: alertsAll })
    setBusy(false)
    if (!r.ok) return
    const got = r.value ?? {}
    if (failures(got).length) setResult(got)
    else toast.success(c.kind === "desktop" ? `Sent to ${hereWord}'s notifications` : `The test is in ${name}`, { description: c.kind === "desktop" || !senders(got) ? undefined : `Sent from ${senders(got)}.` })
  }
  return (
    <>
      <Button variant="outline" size={size} disabled={busy} onClick={() => void test()} aria-label={`Send test to ${name}`}>
        {busy && <Spinner data-icon="inline-start" />}
        {busy ? "Sending" : "Send test"}
      </Button>
      {result && <TestFailed name={name} result={result} onClose={() => setResult(undefined)} />}
    </>
  )
}

// TestFailed says from where the test arrived, and from where not.
function TestFailed({ name, result, onClose }: { name: string; result: TestResult; onClose: () => void }) {
  const bad = failures(result)
  const good = senders(result)
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="max-h-[calc(100svh-2rem)] overflow-y-auto sm:max-w-lg">
        <DialogHeader>
          <DialogTitle className="pr-8 leading-snug wrap-anywhere">{good ? `The test reached ${name} from some` : `The test did not reach ${name}`}</DialogTitle>
          <DialogDescription>{good ? `It arrived from ${good}. From these it did not:` : "This is what was in the way:"}</DialogDescription>
        </DialogHeader>
        <ul className="border-t">
          {bad.map((f) => (
            <li key={f.from} className="border-b py-2.5">
              <State tone="bad" className="font-medium whitespace-normal wrap-anywhere">
                {f.from}
              </State>
              <p className="pl-3.75 text-pretty wrap-anywhere text-muted-foreground">{fullStop(sentence(visibleText(f.error || "No reason was given.")))}</p>
            </li>
          ))}
        </ul>
        <DialogFooter>
          <Button variant="outline" onClick={onClose}>
            Close
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

// ---- adding and changing

type Fields = { name: string; url: string; secret: string; server: string; user: string; from: string; to: string }

function inputOf(kind: ChannelKind, f: Fields, changing: boolean): ChannelInput {
  const t = Object.fromEntries(Object.entries(f).map(([k, v]) => [k, v.trim()])) as Fields
  const name = t.name || infoOf(kind)!.name
  const secret = t.secret || undefined
  if (kind !== "email") return { kind, name, url: t.url || undefined, secret }
  // A changed mail account is sent whole; without a word about it, it stays.
  const mail = changing && !t.server && !t.user && !t.from && !t.to ? undefined : { server: t.server, user: t.user, from: t.from || t.user, to: t.to }
  return { kind, name, secret, mail }
}

function ready(kind: ChannelKind, f: Fields, changing: boolean): boolean {
  if (kind !== "email") return changing || (/^https?:\/\/\S+$/.test(f.url.trim()) && (kind !== "webhook" || !!f.secret.trim()))
  const mail = [f.server, f.user, f.to].map((x) => x.trim())
  if (changing && mail.every((x) => !x)) return true
  return mail.every(Boolean) && (changing || !!f.secret)
}

// next is what holds once it is there.
export function EditChannel({ kind, channel, next, onClose }: { kind: ChannelKind; channel?: Channel; next: string; onClose: () => void }) {
  const o = infoOf(kind)
  const [f, setF] = React.useState<Fields>({ name: channel?.name ?? "", url: "", secret: "", server: channel?.mail?.server ?? "", user: channel?.mail?.user ?? "", from: channel?.mail?.from ?? "", to: channel?.mail?.to ?? "" })
  const [busy, setBusy] = React.useState(false)
  const [failed, setFailed] = React.useState<{ text: string; saved: boolean }>()
  // It is saved before its test: what is typed then changes that one.
  const [saved, setSaved] = React.useState(channel)
  const id = React.useId()
  if (!o) return null
  const set = (x: Partial<Fields>) => {
    setF({ ...f, ...x })
    setFailed(undefined)
  }
  const ok = ready(kind, f, !!saved)
  const save = async (e: React.FormEvent) => {
    e.preventDefault()
    if (busy || !ok) return
    setBusy(true)
    const body = inputOf(kind, f, !!saved)
    const r = await runAction(
      async () => {
        const c = (saved ? await alertsApi.saveChannel(saved.id, body) : await alertsApi.addChannel(body)) ?? saved
        setSaved(c)
        const test = c ? await alertsApi.test(c.id).catch((x: unknown): TestResult => ({ mac: { ok: false, error: errorMessage(x) } })) : undefined
        return { c, bad: test && failures(test), good: test && senders(test) }
      },
      {
        success: (x) => (x.bad?.length ? undefined : { title: `${x.c?.name ? visibleText(x.c.name) : o.name} is ${channel ? "changed" : "connected"}`, description: `The test message is there.${channel ? "" : ` ${next}`}` }),
        error: `Could not save ${o.name}`,
        quiet: true,
        invalidate: alertsAll,
      }
    )
    setBusy(false)
    if (!r.ok) return setFailed({ text: errorMessage(r.error), saved: false })
    if (!r.value.bad?.length) return onClose()
    setFailed({ text: r.value.bad.map((b) => fullStop(visibleText(`From ${b.from}: ${b.error || "no reason was given"}`))).join(" "), saved: true })
  }
  const field = (k: keyof Fields, label: string, x: React.ComponentProps<typeof Input> & { help?: string } = {}) => {
    const { help, ...input } = x
    return (
      <Field className="min-w-0">
        <FieldLabel htmlFor={`${id}${k}`}>{label}</FieldLabel>
        <Input id={`${id}${k}`} value={f[k]} onChange={(e) => set({ [k]: e.target.value })} autoComplete="off" spellCheck={false} aria-describedby={help ? `${id}${k}h` : undefined} {...input} />
        {help && <FieldDescription id={`${id}${k}h`}>{help}</FieldDescription>}
      </Field>
    )
  }
  const kept = "Kept as it is"
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="max-h-[calc(100svh-2rem)] overflow-y-auto sm:max-w-lg">
        <DialogHeader>
          <DialogTitle className="pr-8 leading-snug wrap-anywhere">{channel ? `Change ${visibleText(channel.name)}` : o.name}</DialogTitle>
          <DialogDescription>{o.note}</DialogDescription>
        </DialogHeader>
        <form onSubmit={(e) => void save(e)} className="flex min-w-0 flex-col gap-4">
          {kind === "email" ? (
            <>
              {field("to", "Send to", { type: "email", placeholder: saved ? kept : "you@example.com", autoFocus: true })}
              <div className="grid gap-4 sm:grid-cols-2">
                {field("server", "Mail server", { placeholder: saved ? kept : "smtp.example.com:465", help: "With its port: 465 or 587." })}
                {field("from", "From", { type: "email", placeholder: "As the account" })}
                {field("user", "Account", { placeholder: saved ? kept : "you@example.com" })}
                {field("secret", "Its password", { type: "password", autoComplete: "new-password", placeholder: saved ? kept : undefined })}
              </div>
            </>
          ) : (
            <>
              {field("url", o.url, { inputMode: "url", placeholder: saved ? kept : o.example, autoFocus: true, help: saved ? "It is not shown again. Put in a new one to change it." : undefined })}
              {kind === "ntfy" && field("secret", "Access token, if the topic needs one", { type: "password", autoComplete: "new-password", placeholder: saved ? kept : undefined })}
              {kind === "webhook" && field("secret", "Secret for the signature", { type: "password", autoComplete: "new-password", placeholder: saved ? kept : undefined, help: "Make one up. Your program checks with it that a call is from ferrybox." })}
            </>
          )}
          {field("name", "Name", { placeholder: o.hint, help: `The secret stays in ${thisMac === "This Mac" ? "this Mac's Keychain" : "this computer's secret store"}. Your monitored servers get a copy, because they send their alerts themselves.` })}
          {failed && (
            <p role="alert" className="border-l-3 border-bad bg-bad-soft px-3 py-2 wrap-anywhere">
              {failed.saved && "It is saved, but the test did not arrive everywhere. "}
              {sentence(failed.text)}
            </p>
          )}
          <DialogFooter>
            <Button type="button" variant="outline" onClick={onClose}>
              {failed?.saved ? "Leave it so" : "Cancel"}
            </Button>
            <Button type="submit" disabled={busy || !ok}>
              {busy && <Spinner data-icon="inline-start" />}
              {failed?.saved ? "Test again" : "Save and send a test"}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
