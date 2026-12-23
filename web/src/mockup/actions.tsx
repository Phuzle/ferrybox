// What a screen can do, with the words its button has. Each goes through
// today's runAction, so each has its toast.

import * as React from "react"
import { CloudIcon, KeyRoundIcon, PlayIcon, PlugZapIcon } from "lucide-react"

import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { runAction } from "@/lib/actions"
import { awsDB, awsDBKeys, type Forward } from "@/lib/aws-databases"
import { hostsApi, hostsKeys, loginLabel } from "@/lib/hosts"
import { pullApi, runData } from "@/lib/pulls"

import { useOpen } from "./dialogs"
import { useGo } from "./route"
import { tunnelTarget, type Need } from "./world"

function useBusy() {
  const [busy, setBusy] = React.useState(false)
  return [busy, async (f: () => Promise<unknown>) => { setBusy(true); await f(); setBusy(false) }] as const
}

type Look = Pick<React.ComponentProps<typeof Button>, "variant" | "size">

export function CheckButton({ host, ...look }: { host: string } & Look) {
  const [busy, during] = useBusy()
  const check = () =>
    runAction(() => hostsApi.check(host), {
      success: (r) => (r.result === "ok" ? `${host} answers` : { title: `${host}: ${loginLabel[r.result].toLowerCase()}`, description: r.message }),
      error: `Could not check ${host}`,
      invalidate: hostsKeys.list,
    })
  return (
    <Button {...look} disabled={busy} onClick={() => void during(check)}>
      {busy ? <Spinner data-icon="inline-start" /> : <PlugZapIcon data-icon="inline-start" />}
      Check again
    </Button>
  )
}

export function RunButton({ app, job, label = "Back up now", ...look }: { app: string; job: string; label?: string } & Look) {
  const [busy, during] = useBusy()
  const start = () => runAction(() => pullApi.run(app, job), { success: `Backing up ${app}/${job}`, error: `${app}/${job} was not started`, invalidate: runData })
  return (
    <Button {...look} disabled={busy} onClick={() => void during(start)}>
      {busy ? <Spinner data-icon="inline-start" /> : <PlayIcon data-icon="inline-start" />}
      {label}
    </Button>
  )
}

export function SignInButton({ session, label = "Sign in", ...look }: { session: string; label?: string } & Look) {
  const open = useOpen()
  return (
    <Button {...look} onClick={() => open({ kind: "sign-in", session })}>
      <CloudIcon data-icon="inline-start" />
      {label}
    </Button>
  )
}

/** NeedAction is the one button that deals with a need, or takes you there. */
export function NeedAction({ need, ...look }: { need: Need } & Look) {
  const go = useGo()
  switch (need.act?.kind) {
    case "sign-in":
      return <SignInButton session={need.act.session} label={need.tone === "warn" ? "Sign in again" : "Sign in"} {...look} />
    case "run":
      return <RunButton app={need.act.app} job={need.act.job} {...look} />
    case "check":
      return <CheckButton host={need.act.host} {...look} />
    case "answer":
      return (
        <Button {...look} onClick={() => go(need.to)}>
          <KeyRoundIcon data-icon="inline-start" />
          Answer
        </Button>
      )
  }
  return (
    <Button {...look} onClick={() => go(need.to)}>
      Look at it
    </Button>
  )
}

/** useFlip switches a tunnel on or off. */
export function useFlip(f: Forward) {
  const [busy, during] = useBusy()
  const name = `${f.bindPort} to ${tunnelTarget(f).name}`
  const flip = (on: boolean) =>
    during(() =>
      runAction(() => awsDB.switchForward(f.id, on), {
        success: on ? `Opening ${name}` : `Closed ${name}`,
        error: `Could not ${on ? "open" : "close"} ${name}`,
        invalidate: awsDBKeys.forwards,
      })
    )
  return { busy, flip, name }
}


