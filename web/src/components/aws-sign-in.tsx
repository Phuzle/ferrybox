import * as React from "react"
import { CircleXIcon, ExternalLinkIcon } from "lucide-react"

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
import { ApiError } from "@/lib/api"
import { awsApi, awsKeys } from "@/lib/aws"
import { awsDB, type AWSLogin } from "@/lib/aws-databases"

// A sign-in in flight: `aws sso login` for one SSO session, followed until
// it ends. There is one per session; a dialog that opens while one runs
// (or opens again after Hide) follows it, and it goes on, with its toast,
// when no dialog shows it.
type Flight = {
  result: Promise<ActionResult<void>>
  watchers: Set<(st: AWSLogin) => void>
  last?: AWSLogin
}

const flights = new Map<string, Flight>()

const pause = (ms: number) => new Promise((r) => window.setTimeout(r, ms))

function signIn(session: string): Flight {
  const running = flights.get(session)
  if (running) return running
  const flight: Flight = { watchers: new Set(), result: Promise.resolve({ ok: true, value: undefined }) }
  const show = (st: AWSLogin) => {
    flight.last = st
    for (const w of flight.watchers) w(st)
  }
  flight.result = runAction(
    async () => {
      try {
        await awsDB.login(session)
      } catch (e) {
        // 409: a sign-in is already running; follow it.
        if (!(e instanceof ApiError && e.status === 409)) throw e
      }
      for (;;) {
        const st = await awsDB.loginState(session)
        show(st)
        if (!st.running) {
          if (st.error) throw new Error(st.error)
          return
        }
        await pause(1500)
      }
    },
    // Everything AWS answers may differ now.
    { success: `Signed in to ${session}`, error: `Could not sign in to ${session}`, invalidate: [awsKeys.all, "/v1/forwards"] }
  ).then((r) => {
    flights.delete(session)
    // Then aws is asked about the profiles again in the background, so
    // their identities and role expiry show at once.
    if (r.ok)
      void runAction(() => awsApi.refresh(""), {
        error: `Signed in to ${session}, but its profiles were not checked`,
        invalidate: awsKeys.all,
      })
    return r
  })
  flights.set(session, flight)
  return flight
}

// useSignIn starts (or follows) session's sign-in: its latest state, and
// its error once it failed. onDone runs when it worked.
function useSignIn(session: string, onDone: () => void) {
  const [state, setState] = React.useState<AWSLogin | undefined>(() => flights.get(session)?.last)
  const [error, setError] = React.useState<string>()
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
      if (r.ok) done.current()
      else setError(errorMessage(r.error))
    })
    return () => {
      live = false
      f.watchers.delete(watch)
    }
  }, [session])
  return { state, error }
}

// SignInView is the sign-in's dialog content (the add-SSO wizard shows it
// as a step): the portal's code and link while it waits, the error if it
// failed.
export function SignInView({ session, onDone, onCancel }: { session: string; onDone: () => void; onCancel: () => void }) {
  const { state, error } = useSignIn(session, onDone)
  const url = state?.output.match(/https:\/\/\S+/)?.[0]
  const code = state?.output.match(/\b[A-Z0-9]{4}-[A-Z0-9]{4}\b/)?.[0]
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
      ) : (
        <div className="flex flex-col gap-3">
          <div className="flex items-center gap-2 text-sm">
            <Spinner /> Waiting for you to approve in the browser…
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
        </div>
      )}
      <DialogFooter>
        <Button variant="outline" onClick={onCancel}>
          {error ? "Close" : "Hide"}
        </Button>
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
