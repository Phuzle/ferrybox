import * as React from "react"
import { CircleSlashIcon, CircleXIcon, ExternalLinkIcon, RotateCwIcon } from "lucide-react"

import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Spinner } from "@/components/ui/spinner"
import { errorMessage, runAction, type ActionResult } from "@/lib/actions"
import { ApiError, type AWSSSOSession } from "@/lib/api"
import { awsApi, awsKeys, signingIn } from "@/lib/aws"
import { awsDB, type AWSLogin } from "@/lib/aws-databases"

// A sign-in in flight: `aws sso login` for one SSO session, followed until
// it ends. There is one per session; a dialog that opens while one runs
// (or opens again after Hide, or after a reload while the daemon still
// runs it) follows it, and it goes on, with its toast, when no dialog
// shows it.
type Flight = {
  result: Promise<ActionResult<SignInEnd>>
  watchers: Set<(st: AWSLogin) => void>
  last?: AWSLogin
  // wake ends the wait before the next look (a cancel was just sent).
  wake: () => void
}

// How a sign-in that did not fail ended: signed in, or cancelled.
type SignInEnd = "signed-in" | "cancelled"

const flights = new Map<string, Flight>()

// signIn starts session's sign-in in the daemon and follows it; with
// start false it only follows one the daemon already runs (found after a
// reload). A running flight is returned as it is.
function signIn(session: string, { start = true }: { start?: boolean } = {}): Flight {
  const running = flights.get(session)
  if (running) return running
  let wake = () => {}
  const flight: Flight = {
    watchers: new Set(),
    result: Promise.resolve({ ok: true, value: "signed-in" }),
    wake: () => wake(),
  }
  const show = (st: AWSLogin) => {
    flight.last = st
    for (const w of flight.watchers) w(st)
  }
  const pause = (ms: number) =>
    new Promise<void>((r) => {
      const t = window.setTimeout(r, ms)
      wake = () => {
        window.clearTimeout(t)
        r()
      }
    })
  flight.result = runAction(
    async (): Promise<SignInEnd> => {
      if (start) {
        try {
          await awsDB.login(session)
        } catch (e) {
          // 409: a sign-in is already running; follow it.
          if (!(e instanceof ApiError && e.status === 409)) throw e
        }
      }
      for (;;) {
        const st = await awsDB.loginState(session)
        show(st)
        if (!st.running) {
          if (st.cancelled) return "cancelled"
          if (st.error) throw new Error(st.error)
          return "signed-in"
        }
        await pause(1500)
      }
    },
    // Everything AWS answers may differ now.
    {
      success: (end) => (end === "cancelled" ? `Cancelled the sign-in to ${session}` : `Signed in to ${session}`),
      error: `Could not sign in to ${session}`,
      invalidate: [awsKeys.all, "/v1/forwards"],
    }
  ).then((r) => {
    flights.delete(session)
    // Then aws is asked about the profiles again in the background, so
    // their identities and role expiry show at once.
    if (r.ok && r.value === "signed-in")
      void runAction(() => awsApi.refresh(""), {
        error: `Signed in to ${session}, but its profiles were not checked`,
        invalidate: awsKeys.all,
      })
    return r
  })
  flights.set(session, flight)
  return flight
}

// useFollowSignIns follows, in the background, the sign-ins the daemon
// runs for these sessions that no flight follows yet (the page was
// reloaded while one ran): their outcome toasts, and a dialog that opens
// shows them at once.
export function useFollowSignIns(sessions: Pick<AWSSSOSession, "name" | "login_running" | "login">[] | undefined) {
  const names = (sessions ?? [])
    .filter(signingIn)
    .map((s) => s.name)
    .join("\n")
  React.useEffect(() => {
    for (const name of names ? names.split("\n") : []) {
      if (!flights.has(name)) signIn(name, { start: false })
    }
  }, [names])
}

// useSignIn starts (or follows) session's sign-in: its latest state, its
// error once it failed, whether it was cancelled, and retry to start it
// again. onDone runs when it worked.
function useSignIn(session: string, onDone: () => void) {
  const [state, setState] = React.useState<AWSLogin | undefined>(() => flights.get(session)?.last)
  const [error, setError] = React.useState<string>()
  const [cancelled, setCancelled] = React.useState(false)
  const [attempt, setAttempt] = React.useState(0)
  const done = React.useRef(onDone)
  React.useEffect(() => {
    done.current = onDone
  })
  React.useEffect(() => {
    let live = true
    const f = signIn(session)
    const watch = (st: AWSLogin) => {
      if (live) setState(st)
    }
    f.watchers.add(watch)
    f.result.then((r) => {
      if (!live) return
      if (!r.ok) setError(errorMessage(r.error))
      else if (r.value === "cancelled") setCancelled(true)
      else done.current()
    })
    return () => {
      live = false
      f.watchers.delete(watch)
    }
  }, [session, attempt])
  const retry = () => {
    setError(undefined)
    setCancelled(false)
    setState(undefined)
    setAttempt((a) => a + 1)
  }
  const wake = () => flights.get(session)?.wake()
  return { state, error, cancelled, retry, wake }
}

// SignInView is the sign-in's dialog content (the add-SSO wizard shows it
// as a step): the portal's code and link while it waits, with Cancel
// sign-in (aws is stopped) and Hide (it goes on); the error, or the
// cancel, once it ended, with Try again.
export function SignInView({ session, onDone, onCancel }: { session: string; onDone: () => void; onCancel: () => void }) {
  const { state, error, cancelled, retry, wake } = useSignIn(session, onDone)
  const [stopping, setStopping] = React.useState(false)
  const url = state?.output.match(/https:\/\/\S+/)?.[0]
  const code = state?.output.match(/\b[A-Z0-9]{4}-[A-Z0-9]{4}\b/)?.[0]
  const ended = !!error || cancelled
  const stop = async () => {
    setStopping(true)
    // The flight toasts the cancel once it sees the sign-in end.
    const r = await runAction(() => awsApi.cancelLogin(session), { error: `Could not cancel the sign-in to ${session}` })
    // 409: it had ended meanwhile; the flight shows how.
    if (r.ok || (r.error instanceof ApiError && r.error.status === 409)) wake()
    setStopping(false)
  }
  return (
    <>
      <DialogHeader>
        <DialogTitle>Sign in to {session}</DialogTitle>
        <DialogDescription>
          Your browser opens the AWS access portal. Approve the request there; ferrybox continues on its own.
        </DialogDescription>
      </DialogHeader>
      {error ? (
        <Alert variant="destructive">
          <CircleXIcon />
          <AlertTitle>Sign-in did not finish</AlertTitle>
          <AlertDescription>{error}</AlertDescription>
        </Alert>
      ) : cancelled ? (
        <Alert>
          <CircleSlashIcon />
          <AlertTitle>Sign-in cancelled</AlertTitle>
          <AlertDescription>ferrybox stopped aws sso login. Try again when you are ready to approve.</AlertDescription>
        </Alert>
      ) : (
        <div className="flex flex-col gap-3">
          <div className="flex items-center gap-2 text-sm">
            <Spinner /> {stopping ? "Cancelling the sign-in…" : "Waiting for you to approve in the browser…"}
          </div>
          {code && (
            <div className="rounded-md border p-3 text-sm">
              <div className="text-muted-foreground">Check that the portal shows this code:</div>
              <div className="font-mono text-lg tracking-widest">{code}</div>
            </div>
          )}
          {url && (
            <a
              className="inline-flex items-center gap-1 text-sm underline underline-offset-4"
              href={url}
              target="_blank"
              rel="noreferrer noopener"
            >
              Browser did not open? Open the portal <ExternalLinkIcon className="size-3.5" />
            </a>
          )}
          <p className="text-xs text-muted-foreground">
            Hide keeps it running: the session shows Signing in… and opens this again.
          </p>
        </div>
      )}
      <DialogFooter>
        {ended ? (
          <>
            <Button variant="outline" onClick={onCancel}>
              Close
            </Button>
            <Button onClick={retry}>
              <RotateCwIcon data-icon="inline-start" />
              Try again
            </Button>
          </>
        ) : (
          <>
            <Button variant="outline" onClick={stop} disabled={stopping || !state?.running}>
              {stopping ? <Spinner data-icon="inline-start" /> : <CircleSlashIcon data-icon="inline-start" />}
              Cancel sign-in
            </Button>
            <Button variant="outline" onClick={onCancel}>
              Hide
            </Button>
          </>
        )}
      </DialogFooter>
    </>
  )
}

// AWSSignInDialog runs `aws sso login` for an SSO session in the daemon (it
// opens the browser) and follows it until it ends, through runAction: a
// toast when it worked or failed, even after Hide.
export function AWSSignInDialog({
  session,
  onClose,
  onDone,
}: {
  session: string
  onClose: () => void
  onDone: () => void
}) {
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <SignInView session={session} onDone={onDone} onCancel={onClose} />
      </DialogContent>
    </Dialog>
  )
}
