import * as React from "react"

import { State } from "@/components/state"
import type { AWSProfile, AWSSSOSession } from "@/lib/api"
import { signingIn, signInState, signInWords, type SignInState } from "@/lib/aws"
import { countdown } from "@/lib/format"
import type { Tone } from "@/lib/tone"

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

// SignInText is an SSO session's sign-in: a dot, and the time left or
// what is wrong.
export function SignInText({ session: s, now, warnMs }: { session: AWSSSOSession; now: number; warnMs: number }) {
  if (signingIn(s)) return <State tone="idle" spin>Signing in</State>
  const state = signInState(s, now, warnMs)
  return <State tone={signInTone[state]}>{signInWords[state]}</State>
}

export const signInTone: Record<SignInState, Tone> = { "signed-in": "ok", expiring: "warn", expired: "bad", "signed-out": "idle" }

// ProfileState is what aws last answered for a profile.
export function profileTone(p: AWSProfile): Tone {
  if (p.healthy) return "ok"
  if (p.needs_sign_in) return "warn"
  return (!p.checked_at && !p.error) || p.kind === "other" ? "idle" : "bad"
}

export function ProfileState({ p }: { p: AWSProfile }) {
  const words = p.healthy ? "Signed in" : p.needs_sign_in ? "Sign in" : !p.checked_at && !p.error ? "Not checked" : p.kind === "other" ? "No credentials" : "Refused"
  return (
    <span title={p.healthy ? undefined : p.error}>
      <State tone={profileTone(p)}>{words}</State>
    </span>
  )
}

export function Countdown({ iso, now, warnMs }: { iso?: string; now: number; warnMs: number }) {
  if (!iso) return <span className="text-muted-foreground">None</span>
  const left = (new Date(iso).getTime() - now) / 1000
  if (left <= 0) return <span className="text-destructive">Ended</span>
  return (
    <span className={"tabular-nums " + (left * 1000 < warnMs ? "text-warn-text" : "")}>
      {countdown(left)}
    </span>
  )
}
