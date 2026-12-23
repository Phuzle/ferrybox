import { CopyIcon } from "lucide-react"

import { Button } from "@/components/ui/button"
import { copyText } from "@/lib/actions"
import type { AWSProfile } from "@/lib/api"

import { SignInButton } from "../actions"
import { clock, dayName, Failed, Lane, Nothing, ticks, Waiting, type LaneSpan } from "../bits"
import { ProposedLinks } from "../proposed/links"
import { ms, signIns, tunnelList, useWorld, type SignIn, type World } from "../world"
import { PlaceMap } from "./home"
import { bParts } from "./parts"
import { RouteLine } from "./route-line"
import { Quiet } from "./servers"
import { TunnelWay } from "./tunnels"
import { wayToSignIn } from "./ways"

const { Page, Section, Row, Facts } = bParts
const live = (s: SignIn) => s.tone === "ok" || s.tone === "warn"

export function AWS() {
  const w = useWorld()
  const all = signIns(w)
  const keys = (w.aws.data?.profiles ?? []).filter((p) => !p.sso_session)
  return (
    <Page title="AWS" lead="Your sign-ins. The one that ends first is on top.">
      {w.signIns.error && !w.signIns.data ? (
        <Failed what="your AWS config" error={w.signIns.error} />
      ) : w.signIns.loading ? (
        <Waiting rows={5} what="AWS sign-ins" />
      ) : all.length === 0 && keys.length === 0 ? (
        <Nothing title="No AWS sign-ins">ferrybox reads ~/.aws/config. Sign-ins and profiles you have there show up here with the time they have left.</Nothing>
      ) : (
        <>
          {all.length > 0 && <PlaceMap w={w} only="aws" />}
          {keys.length > 0 && <Section title="With saved access keys" note="These never end by themselves">{keys.map((p) => <Profile key={p.profile} p={p} />)}</Section>}
        </>
      )}
      <ProposedLinks area="aws" />
    </Page>
  )
}

function Profile({ p }: { p: AWSProfile }) {
  return (
    <Row
      title={p.profile}
      detail={`${p.role} in account ${p.account}${p.default ? ". The default profile" : ""}`}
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
  const s = signIns(w).find((x) => x.session.name === name)
  if (!s)
    return (
      <Page title={`AWS ${name}`}>
        {w.signIns.loading ? <Waiting what={name} /> : w.signIns.error ? <Failed what={name} error={w.signIns.error} /> : <Nothing title="No such AWS sign-in">It is not in ~/.aws/config any more.</Nothing>}
      </Page>
    )
  const tunnels = tunnelList(w).filter((f) => s.profiles.some((p) => p.profile === (f.awsProfile ?? f.host)))
  return (
    <Page title={`AWS ${name}`} lead={s.ends && `${live(s) ? "Signed in until" : "Signed out since"} ${clock(s.ends, w.now)}`} actions={<SignInButton session={name} label={live(s) ? "Sign in again" : "Sign in"} />}>
      <section aria-label="The way there" className="rounded-lg border border-border bg-card px-4 py-6 md:px-6">
        <RouteLine label={`From this Mac to AWS ${name}`} stops={wayToSignIn(s)} />
      </section>
      <Section title="Profiles it opens">{s.profiles.map((p) => <Profile key={p.profile} p={p} />)}</Section>
      <Section title="Tunnels through it">{tunnels.length ? tunnels.map((f) => <TunnelWay key={f.id} f={f} w={w} />) : <Quiet>None.</Quiet>}</Section>
      <Week s={s} w={w} />
      <Section title="Where it signs in">
        <Facts items={[["Start page", s.session.start_url], ["Region", s.session.region]]} />
      </Section>
      <ProposedLinks area="aws" />
    </Page>
  )
}

function Week({ s, w }: { s: SignIn; w: World }) {
  const from = w.now - 7 * 86_400_000
  const past = w.history.data?.signIns[s.session.name] ?? []
  const to = Math.max(w.now, s.ends ?? 0) + 6 * 3_600_000
  const spans: LaneSpan[] = past.map((x) => ({ from: Date.parse(x.from), to: ms(x.to), tone: "ok" }))
  if (s.ends && s.ends > w.now) spans.push({ from: w.now, to: s.ends, tone: s.tone, planned: true })
  return (
    <Section title="Last 7 days">
      <div className="px-4 py-3">
        <Lane from={from} to={to} now={w.now} grid={ticks(from, to)} spans={spans} label={`Signed in ${past.length} times in the last 7 days`} className="h-14" />
        <div className="flex justify-between text-xs text-muted-foreground tabular-nums">
          <span>{dayName(from)}</span>
          <span>Now</span>
        </div>
      </div>
    </Section>
  )
}
