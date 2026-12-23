// A forward's actions, its state and last error, and the needs-tool alert,
// for a cluster's page (kubectl port-forwards, T-54). They follow the
// database page's (pages/aws-database.tsx) and say "port-forward" and
// "kubectl" for a kubectl forward. The sections, history and log are
// components/forward-sections.tsx.

import * as React from "react"
import { EllipsisIcon, LogInIcon, PowerIcon, PowerOffIcon, RefreshCwIcon, Trash2Icon, UserRoundCogIcon } from "lucide-react"

import { nextTry } from "@/components/forward-sections"
import { Field } from "@/components/page"
import { Button } from "@/components/ui/button"
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdown-menu"
import { Spinner } from "@/components/ui/spinner"
import { sessionPath, type Forward } from "@/lib/aws-databases"
import { sentence, timeAgo } from "@/lib/format"
import { Link } from "@/lib/router"
import {
  NeedsToolAlert,
  TunnelBadge,
  useTunnelControls,
} from "@/pages/aws-databases"

// ProfileLink is an AWS profile, linked to where its sign-in is shown.
export function ProfileLink({ profile }: { profile: string }) {
  return (
    <Link href={sessionPath(profile)} className="underline underline-offset-4">
      {profile}
    </Link>
  )
}

// TunnelActions switches the tunnel on or off, runs it as another profile
// (the Open tunnel dialog's picker), signs in, or removes it.
export function TunnelActions({
  f,
  onRunAs,
  onSignIn,
}: {
  f: Forward
  // Change profile (Pick a profile when its profile is gone).
  onRunAs?: () => void
  // Sign in, for a forward waiting on an AWS sign-in.
  onSignIn?: () => void
}) {
  const { busy, flip, askRemove, dialog } = useTunnelControls(f)
  return (
    <div className="flex flex-wrap items-center gap-2">
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button variant="ghost" size="icon" aria-label="More for the tunnel">
            <EllipsisIcon />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end" className="w-auto min-w-44">
          {onRunAs && (
            <DropdownMenuItem onSelect={onRunAs}>
              <UserRoundCogIcon />
              {f.profileMissing ? "Pick a profile" : "Change profile"}
            </DropdownMenuItem>
          )}
          <DropdownMenuItem variant="destructive" disabled={busy} onSelect={() => void askRemove()}>
            <Trash2Icon />
            Remove the tunnel
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
      {(f.state === "not-allowed" || f.state === "needs-tool") && (
        <Button variant="outline" disabled={busy} onClick={() => flip(true)}>
          <RefreshCwIcon data-icon="inline-start" />
          Try again
        </Button>
      )}
      {f.state === "needs-aws-sign-in" && onSignIn && (
        <Button onClick={onSignIn}>
          <LogInIcon data-icon="inline-start" />
          Sign in
        </Button>
      )}
      <Button variant={f.enabled ? "outline" : "default"} disabled={busy || (f.profileMissing && !f.enabled)} onClick={() => flip(!f.enabled)}>
        {busy ? <Spinner data-icon="inline-start" /> : f.enabled ? <PowerOffIcon data-icon="inline-start" /> : <PowerIcon data-icon="inline-start" />}
        {f.enabled ? "Close tunnel" : "Open tunnel"}
      </Button>
      {dialog}
    </div>
  )
}

// TunnelNeedsTool is the alert of a tunnel that cannot start because a
// program it needs (session-manager-plugin, kubectl) is not installed,
// with Try again.
export function TunnelNeedsTool({ f }: { f: Forward }) {
  const { busy, flip } = useTunnelControls(f)
  return <NeedsToolAlert f={f} busy={busy} onRetry={() => flip(true)} />
}

// TunnelFacts shows the tunnel's state with its last error in plain sight
// (not only in a tooltip); children are the facts of its kind between the
// two (who it runs as, what it goes through).
export function TunnelFacts({
  f,
  children,
}: {
  f: Forward
  children?: React.ReactNode
}) {
  return (
    <>
      <Field label="State">
        <span className="flex flex-wrap items-center gap-2">
          <TunnelBadge f={f} />
          {!f.enabled && f.state !== "off" ? "" : ""}
          {f.since && (
            <span className="text-muted-foreground">
              since {timeAgo(f.since)}
            </span>
          )}
          {f.state === "retrying" && f.nextTry && (
            <span className="text-muted-foreground">{nextTry(f.nextTry)}</span>
          )}
        </span>
      </Field>
      {children}
      {f.lastError && f.state !== "needs-tool" && (
        // needs-tool: the alert below the section says it, with the command.
        <Field label={f.state === "connected" ? "Last error" : "Why"}>
          <span
            className={
              f.state === "connected"
                ? "text-muted-foreground"
                : "text-destructive"
            }
          >
            {sentence(f.lastError)}
          </span>
          {f.lastErrorAt && (
            <span className="text-muted-foreground">
              {" "}
              · {timeAgo(f.lastErrorAt)}
            </span>
          )}
        </Field>
      )}
      {f.warning && <Field label="Warning">{sentence(f.warning)}</Field>}
    </>
  )
}
