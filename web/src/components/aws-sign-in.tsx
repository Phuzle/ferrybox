import * as React from "react"
import { CircleXIcon, ExternalLinkIcon } from "lucide-react"
import { toast } from "sonner"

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
import { ApiError } from "@/lib/api"
import { errorMessage } from "@/lib/actions"
import { awsDB, type AWSLogin } from "@/lib/aws-databases"
import { queryCache } from "@/lib/query"

// AWSSignInDialog runs `aws sso login` for an SSO session in the daemon (it
// opens the browser) and follows it until it ends. The same flow as the
// AWS Sessions screen's (T-51); one can import the other once both land.
export function AWSSignInDialog({
  session,
  onClose,
  onDone,
}: {
  session: string
  onClose: () => void
  onDone: () => void
}) {
  const [state, setState] = React.useState<AWSLogin>()
  const [error, setError] = React.useState<string>()
  const started = React.useRef(false)
  const done = React.useRef(onDone)
  React.useEffect(() => {
    done.current = onDone
  })

  React.useEffect(() => {
    let stop = false
    let timer = 0
    // fail shows the error in the dialog and as a toast (convention 8).
    const fail = (e: unknown) => {
      const msg = e instanceof Error ? e.message : String(e)
      setError(msg)
      toast.error(`Could not sign in to ${session}`, { description: errorMessage(msg) })
    }
    const poll = async () => {
      try {
        const st = await awsDB.loginState(session)
        if (stop) return
        setState(st)
        if (!st.running) {
          if (st.error) fail(st.error)
          else {
            toast.success(`Signed in to ${session}`)
            // Everything AWS answers may differ now.
            queryCache.invalidate("/v1/aws")
            done.current()
          }
          return
        }
      } catch (e) {
        if (!stop) fail(e)
        return
      }
      timer = window.setTimeout(poll, 1500)
    }
    const start = async () => {
      if (!started.current) {
        started.current = true
        try {
          await awsDB.login(session)
        } catch (e) {
          // 409: a sign-in is already running; follow it.
          if (!(e instanceof ApiError && e.status === 409)) {
            fail(e)
            return
          }
        }
      }
      poll()
    }
    start()
    return () => {
      stop = true
      window.clearTimeout(timer)
    }
  }, [session])

  const url = state?.output.match(/https:\/\/\S+/)?.[0]
  const code = state?.output.match(/\b[A-Z0-9]{4}-[A-Z0-9]{4}\b/)?.[0]
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>Sign in to {session}</DialogTitle>
          <DialogDescription>
            Your browser opens the AWS access portal. Approve the request there;
            ferrybox continues on its own.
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
                <div className="text-muted-foreground">
                  Check that the portal shows this code:
                </div>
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
                Browser did not open? Open the portal{" "}
                <ExternalLinkIcon className="size-3.5" />
              </a>
            )}
          </div>
        )}
        <DialogFooter>
          <Button variant="outline" onClick={onClose}>
            {error ? "Close" : "Hide"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
