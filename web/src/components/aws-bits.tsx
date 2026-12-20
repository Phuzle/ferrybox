import * as React from "react"
import { AlertTriangleIcon, CircleXIcon, LogInIcon } from "lucide-react"

import { HealthDot } from "@/components/health-dot"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Separator } from "@/components/ui/separator"
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip"
import type { AWSProfile, AWSSSOSession, HealthState } from "@/lib/api"
import { signingIn, signInState, signInWords, type SignInState } from "@/lib/aws"
import { countdown } from "@/lib/format"

// Small parts the AWS SSO and profile pages share.

// useNow ticks every second, for countdowns.
export function useNow() {
  const [now, setNow] = React.useState(() => Date.now())
  React.useEffect(() => {
    const id = window.setInterval(() => setNow(Date.now()), 1000)
    return () => window.clearInterval(id)
  }, [])
  return now
}

export const signInDot: Record<SignInState, HealthState> = {
  "signed-in": "up",
  expiring: "slow",
  expired: "down",
  "signed-out": "unknown",
}

// SignInText is an SSO session's sign-in: a dot, and the time left or
// what is wrong.
export function SignInText({ session: s, now, warnMs }: { session: AWSSSOSession; now: number; warnMs: number }) {
  const state = signInState(s, now, warnMs)
  const left = s.token.expires_at ? (new Date(s.token.expires_at).getTime() - now) / 1000 : 0
  return (
    <span className="flex items-center gap-2">
      <HealthDot state={signInDot[state]} />
      {signingIn(s) ? (
        "Signing in…"
      ) : state === "signed-in" || state === "expiring" ? (
        <span className={"tabular-nums " + (state === "expiring" ? "text-amber-600 dark:text-amber-400" : "")}>
          {countdown(left)} left
        </span>
      ) : (
        <span className={state === "expired" ? "text-destructive" : "text-muted-foreground"}>{signInWords[state]}</span>
      )}
    </span>
  )
}

export function OwnerBadge({ owner }: { owner?: string }) {
  if (!owner) return null
  return owner === "ferrybox" ? <Badge variant="secondary">ferrybox</Badge> : <Badge variant="outline">yours</Badge>
}

// ProfileState is what aws last answered for a profile.
export function ProfileState({ p }: { p: AWSProfile }) {
  if (!p.checked_at && !p.error) {
    return (
      <span className="flex items-center gap-2 text-muted-foreground">
        <HealthDot state="unknown" /> not checked
      </span>
    )
  }
  if (p.healthy) {
    return (
      <span className="flex items-center gap-2">
        <HealthDot state="up" /> signed in
      </span>
    )
  }
  const label = p.needs_sign_in ? "sign in" : p.kind === "other" ? "no credentials" : "error"
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <span className="flex items-center gap-2">
          <HealthDot state={p.needs_sign_in || p.kind !== "other" ? "down" : "unknown"} /> {label}
        </span>
      </TooltipTrigger>
      {p.error && <TooltipContent className="max-w-sm">{p.error}</TooltipContent>}
    </Tooltip>
  )
}

export function Countdown({ iso, now, warnMs }: { iso?: string; now: number; warnMs: number }) {
  if (!iso) return <span className="text-muted-foreground">-</span>
  const left = (new Date(iso).getTime() - now) / 1000
  if (left <= 0) return <span className="text-destructive">expired</span>
  return (
    <span className={"tabular-nums " + (left * 1000 < warnMs ? "text-amber-600 dark:text-amber-400" : "")}>
      {countdown(left)}
    </span>
  )
}

// Section and Field lay out a detail page (convention 7): a heading with
// its actions, then a definition list (or, plain, the children as they
// are).
export function Section({
  title,
  actions,
  plain,
  children,
}: {
  title: string
  actions?: React.ReactNode
  plain?: boolean
  children: React.ReactNode
}) {
  return (
    <section className="flex flex-col gap-3" aria-label={title}>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 className="text-lg font-semibold tracking-tight">{title}</h2>
        {actions}
      </div>
      <Separator />
      {plain ? (
        children
      ) : (
        <dl className="grid grid-cols-1 gap-x-8 gap-y-3 text-sm sm:grid-cols-[10rem_minmax(0,1fr)]">{children}</dl>
      )}
    </section>
  )
}

export function Field({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <>
      <dt className="text-muted-foreground">{label}</dt>
      <dd className="min-w-0">{children}</dd>
    </>
  )
}

// ExpiryBanner warns about the first SSO sign-in that has ended or ends
// within the warning time.
export function ExpiryBanner({
  sessions,
  now,
  warnMs,
  onSignIn,
}: {
  sessions: AWSSSOSession[]
  now: number
  warnMs: number
  onSignIn: (name: string) => void
}) {
  const expired = sessions.filter((s) => signInState(s, now, warnMs) === "expired")
  const expiring = sessions.filter((s) => signInState(s, now, warnMs) === "expiring")
  if (expired.length > 0) {
    const first = expired[0]
    return (
      <Alert variant="destructive">
        <CircleXIcon />
        <AlertTitle>
          {expired.length === 1 ? `The sign-in for ${first.name} has expired` : `${expired.length} sign-ins have expired`}
        </AlertTitle>
        <AlertDescription>
          <p>Tunnels and tools using these profiles stop until you sign in again; ferrybox resumes them after.</p>
          <Button size="sm" variant="outline" className="mt-2" onClick={() => onSignIn(first.name)}>
            <LogInIcon data-icon="inline-start" />
            Sign in to {first.name}
          </Button>
        </AlertDescription>
      </Alert>
    )
  }
  if (expiring.length > 0) {
    const first = expiring[0]
    const left = (new Date(first.token.expires_at!).getTime() - now) / 1000
    return (
      <Alert className="border-amber-500/40 text-amber-900 dark:text-amber-200">
        <AlertTriangleIcon />
        <AlertTitle>
          {first.name} signs out in {countdown(left)}
        </AlertTitle>
        <AlertDescription>
          <p>Sign in again now to keep your tunnels and tools running.</p>
          <Button size="sm" variant="outline" className="mt-2" onClick={() => onSignIn(first.name)}>
            <LogInIcon data-icon="inline-start" />
            Sign in again
          </Button>
        </AlertDescription>
      </Alert>
    )
  }
  return null
}
