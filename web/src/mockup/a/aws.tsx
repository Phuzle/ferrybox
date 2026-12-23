import { Button } from "@/components/ui/button"
import { copyText } from "@/lib/actions"
import type { AWSProfile } from "@/lib/api"
import { CopyIcon } from "lucide-react"

import { SignInButton } from "../actions"
import { clock, Failed, Nothing, State, Waiting } from "../bits"
import { ProposedLinks } from "../proposed/links"
import { to } from "../route"
import { signIns, tunnelList, useWorld, type SignIn, type World } from "../world"
import { aParts } from "./parts"
import { Quiet } from "./servers"
import { Axis, RangePicker, SignInLane, useRange, type Range } from "./timeline"
import { TunnelRow } from "./tunnels"

const { Page, Section, Row, Facts } = aParts

export function AWS() {
  const w = useWorld()
  const range = useRange(w.now)
  const all = signIns(w)
  const keys = (w.aws.data?.profiles ?? []).filter((p) => !p.sso_session)
  const next = all.find((s) => s.ends && s.ends > w.now)
  return (
    <Page title="AWS" lead={next ? `Next to end: ${next.session.name}, at ${clock(next.ends!, w.now)}.` : "Your sign-ins, and the profiles each one covers."} actions={<RangePicker range={range} />}>
      {w.signIns.error && !w.signIns.data ? (
        <Failed what="your AWS config" error={w.signIns.error} />
      ) : w.signIns.loading ? (
        <Waiting rows={5} what="AWS sign-ins" />
      ) : all.length === 0 && keys.length === 0 ? (
        <Nothing title="No AWS sign-ins">ferrybox reads ~/.aws/config. Sign-ins and profiles you have there show up here with the time they have left.</Nothing>
      ) : (
        <div className="flex flex-col gap-7">
          <div className="-mb-7">
            <Axis range={range} />
          </div>
          {all.map((s) => (
            <Session key={s.session.name} s={s} w={w} range={range} />
          ))}
          {keys.length > 0 && (
            <Section title="With saved access keys" note="These never end by themselves">
              {keys.map((p) => (
                <ProfileRow key={p.profile} p={p} signedIn />
              ))}
            </Section>
          )}
        </div>
      )}
      <ProposedLinks area="aws" />
    </Page>
  )
}

function Session({ s, w, range }: { s: SignIn; w: World; range: Range }) {
  const name = s.session.name
  return (
    <Section title={name}>
      <Row
        to={to.signIn(name)}
        title={s.tone === "bad" ? "Sign-in ended" : s.tone === "idle" ? "Not signed in" : "Signed in"}
        detail={s.ends ? `${s.ends > w.now ? "Until" : "Since"} ${clock(s.ends, w.now)}` : undefined}
        middle={<SignInLane s={s} w={w} range={range} />}
        state={<State tone={s.tone}>{s.words}</State>}
        actions={<SignInButton session={name} label={s.tone === "ok" || s.tone === "warn" ? "Sign in again" : "Sign in"} variant={s.tone === "ok" ? "outline" : "default"} />}
      />
      {s.profiles.map((p) => (
        <ProfileRow key={p.profile} p={p} signedIn={s.tone === "ok" || s.tone === "warn"} />
      ))}
    </Section>
  )
}

function ProfileRow({ p, signedIn }: { p: AWSProfile; signedIn: boolean }) {
  return (
    <Row
      title={p.profile}
      detail={p.default ? "The default profile" : undefined}
      middle={
        <span className="text-sm text-muted-foreground">
          {p.role} in account <span className="tabular-nums">{p.account}</span>
        </span>
      }
      state={signedIn ? <State tone="ok">Ready</State> : <State tone="idle">Waits for sign-in</State>}
      actions={
        <Button variant="outline" onClick={() => void copyText(`export AWS_PROFILE=${p.profile}`, "the command")} aria-label={`Copy export AWS_PROFILE=${p.profile}`}>
          <CopyIcon data-icon="inline-start" />
          Copy export
        </Button>
      }
    />
  )
}

export function OneSignIn({ name }: { name: string }) {
  const w = useWorld()
  const range = useRange(w.now, 168)
  const s = signIns(w).find((x) => x.session.name === name)
  const up = { to: to.aws, label: "AWS" }
  if (!s)
    return (
      <Page title={name} up={up}>
        {w.signIns.loading ? <Waiting what={name} /> : w.signIns.error ? <Failed what={name} error={w.signIns.error} /> : <Nothing title="No such AWS sign-in">It is not in ~/.aws/config any more.</Nothing>}
      </Page>
    )
  const tunnels = tunnelList(w).filter((f) => s.profiles.some((p) => p.profile === (f.awsProfile ?? f.host)))
  const live = s.tone === "ok" || s.tone === "warn"
  return (
    <Page title={name} up={up} lead={<State tone={s.tone}>{s.words}</State>} actions={<><RangePicker range={range} /><SignInButton session={name} label={live ? "Sign in again" : "Sign in"} /></>}>
      <div>
        <Axis range={range} />
        <Section title="Sign-ins">
          <Row title={live ? "Signed in" : "Signed out"} detail={s.ends ? `${live ? "Until" : "Since"} ${clock(s.ends, w.now)}` : undefined} middle={<SignInLane s={s} w={w} range={range} />} />
        </Section>
      </div>
      <Section title="Profiles">{s.profiles.map((p) => <ProfileRow key={p.profile} p={p} signedIn={live} />)}</Section>
      <Section title="Tunnels that need it">{tunnels.length ? tunnels.map((f) => <TunnelRow key={f.id} f={f} w={w} range={range} />) : <Quiet>None.</Quiet>}</Section>
      <Section title="Where it signs in">
        <Facts items={[["Start page", s.session.start_url], ["Region", s.session.region]]} />
      </Section>
      <ProposedLinks area="aws" />
    </Page>
  )
}
