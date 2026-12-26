// Connecting Relay: ferrybox asks for a key, and the yes is given in the
// browser, at Relay.

import * as React from "react"
import { CheckIcon, ExternalLinkIcon } from "lucide-react"
import { toast } from "sonner"

import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Spinner } from "@/components/ui/spinner"
import { errorMessage } from "@/lib/actions"
import { alertsAll, alertsApi, alertsKeys, type RelayConnect } from "@/lib/alerts"
import { fullStop, sentence } from "@/lib/format"
import { queryCache } from "@/lib/query"
import { visibleText } from "@/lib/untrusted"
import { useQuery } from "@/lib/use-query"

const about = ["The alert is encrypted on the server for your phone. Relay passes it on and cannot read it.", "Relay also tells you when a server goes silent.", "You need the app, for Android so far, paired with your account."]

const ended: Partial<Record<RelayConnect["state"], { title: string; text: string }>> = {
  refused: { title: "You said no at Relay", text: "Nothing was connected. If that was a slip, ask again." },
  expired: { title: "Nobody said yes in time", text: "The request at Relay has ended. Ask again, then say yes in the browser." },
  no_phone: { title: "Relay is connected, but no phone is", text: "Install the Relay app on your phone and pair it with your account. ferrybox sees it when it is there." },
}

// webURL: only a web address is opened, whatever was sent.
const webURL = (s: string | undefined) => {
  try {
    const u = new URL(s ?? "")
    return u.protocol === "https:" || (u.protocol === "http:" && /^(localhost|127\.0\.0\.1)$/.test(u.hostname)) ? u.href : undefined
  } catch {
    return undefined
  }
}

// next is what holds once it is connected.
export function ConnectRelay({ next, onClose }: { next: string; onClose: () => void }) {
  const [asked, setAsked] = React.useState<RelayConnect>()
  const [busy, setBusy] = React.useState(false)
  const [failed, setFailed] = React.useState<string>()
  const q = useQuery<RelayConnect>(asked?.state === "waiting" || asked?.state === "no_phone" ? alertsKeys.connect(asked.id) : null, { pollMs: 2_000 })
  const now = q.data ?? asked
  const start = async () => {
    setBusy(true)
    setFailed(undefined)
    try {
      setAsked(await alertsApi.connect())
    } catch (e) {
      setAsked(undefined)
      setFailed(errorMessage(e))
    }
    setBusy(false)
  }
  const done = now?.state === "done"
  React.useEffect(() => {
    if (!done) return
    queryCache.invalidate(alertsAll)
    toast.success("Relay is connected", { description: next })
    onClose()
  }, [done, next, onClose])
  const end = now && ended[now.state]
  const alone = now?.state === "no_phone"
  const url = webURL(now?.url)
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{(now?.state === "refused" && now.error ? "Relay is not connected" : end?.title) ?? (now ? "Say yes at Relay" : "Connect Relay")}</DialogTitle>
          <DialogDescription>{(now?.state === "refused" && now.error && fullStop(sentence(visibleText(now.error)))) || end?.text || (now ? "Relay asks you there whether ferrybox may send you alerts." : "Relay is Phuzle's own app for alerts on the phone.")}</DialogDescription>
        </DialogHeader>
        {!now && (
          <ul className="flex flex-col gap-2.5">
            {about.map((t) => (
              <li key={t} className="flex gap-2.5 text-pretty">
                <CheckIcon className="mt-0.5 size-4 shrink-0 text-ok-text" aria-hidden />
                {t}
              </li>
            ))}
          </ul>
        )}
        {now && !end && (
          <div className="flex flex-col gap-3">
            {now.code && (
              <div className="rounded-lg border px-4 py-3">
                <p className="text-muted-foreground">Relay shows this code. Say yes only if it is the same.</p>
                <p className="mt-1 font-mono text-xl font-medium tracking-[0.12em] wrap-anywhere" aria-label={`The code: ${[...visibleText(now.code)].join(" ")}`}>
                  {visibleText(now.code)}
                </p>
              </div>
            )}
            <p role="status" className="flex items-center gap-2 text-muted-foreground">
              <Spinner className="size-3.5" />
              Waiting for your yes
            </p>
          </div>
        )}
        {alone && (
          <p role="status" className="flex items-center gap-2 text-muted-foreground">
            <Spinner className="size-3.5" />
            Looking for your phone
          </p>
        )}
        {failed && (
          <p role="alert" className="wrap-anywhere text-bad-text">
            {failed}
          </p>
        )}
        <DialogFooter>
          <Button variant="outline" onClick={onClose}>
            {alone ? "Later" : "Cancel"}
          </Button>
          {alone ? null : now && !end ? (
            url && (
              <Button asChild>
                <a href={url} target="_blank" rel="noreferrer" autoFocus>
                  Open Relay
                  <ExternalLinkIcon data-icon="inline-end" />
                </a>
              </Button>
            )
          ) : (
            <Button disabled={busy} onClick={() => void start()}>
              {busy && <Spinner data-icon="inline-start" />}
              {end || failed ? "Ask again" : "Connect"}
            </Button>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
