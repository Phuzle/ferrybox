import * as React from "react"
import { PlusIcon } from "lucide-react"

import { AddSessionDialog } from "@/components/aws-sso-dialogs"
import { Button } from "@/components/ui/button"
import { countdown } from "@/lib/format"

import { SignInButton } from "../actions"
import { Failed } from "../bits"
import { to } from "../route"
import { anyLoading, firstError, signIns, useWorld, type Tone } from "../world"
import { act, Cell, Line, List, more, Nothing, Reading, RowLink, wide, Word } from "./parts"
import { Page } from "./shell"

const words: Record<Tone, string> = { ok: "Signed in", warn: "Ends soon", bad: "Ended", idle: "Signed out" }

export function SignInsScreen() {
  const w = useWorld()
  const [adding, setAdding] = React.useState(false)
  const error = firstError(w.signIns, w.aws)
  const list = signIns(w)
  return (
    <Page title="SSO" actions={<Button className={act} onClick={() => setAdding(true)}><PlusIcon data-icon="inline-start" />Add session</Button>}>
      {error ? <Failed what="AWS sign-ins" error={error} /> : anyLoading(w.signIns, w.aws) ? <Reading what="AWS sign-ins" /> : list.length === 0 ? <Nothing>No sign-ins yet</Nothing> : (
        <List label="AWS sign-ins" head={[{ name: "State" }, { name: "Name" }, { name: "Left", className: "max-sm:hidden" }, { name: "Profiles", className: "max-md:hidden" }, { name: "Sign in", hidden: true }]}>
          {list.map((s) => (
            <Line key={s.session.name}>
              <Cell><Word tone={s.tone}>{words[s.tone]}</Word></Cell>
              <Cell><RowLink to={to.signIn(s.session.name)}>{s.session.name}</RowLink></Cell>
              <Cell className="max-sm:hidden">{s.ends && s.ends > w.now ? countdown((s.ends - w.now) / 1000) : ""}</Cell>
              <Cell className={wide.md}><span className="block max-w-96 truncate">{s.profiles.map((p) => p.profile).join(", ")}</span></Cell>
              <Cell className="text-right">{s.tone !== "ok" && <SignInButton session={s.session.name} label={s.tone === "warn" ? "Renew" : "Sign in"} variant="outline" className={`${more} relative z-[1] h-7`} />}</Cell>
            </Line>
          ))}
        </List>
      )}
      {adding && <AddSessionDialog onClose={() => setAdding(false)} />}
    </Page>
  )
}
