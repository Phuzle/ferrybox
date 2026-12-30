// PlanView is what a deployment will do, in order, before anything
// changes: for a new app (New app's last step) and for a new version of
// one (/apps/:app/plan). The daemon makes the plan; this only says it.

import * as React from "react"
import { ArrowRightIcon, CircleAlertIcon, DatabaseIcon, FileTextIcon, GlobeIcon, KeyRoundIcon, LockIcon, PackageIcon, PlayIcon, RotateCcwIcon, XIcon } from "lucide-react"

import { Details, Facts, Section } from "@/components/page"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { formatBytes } from "@/lib/sync"
import { plural } from "@/lib/format"
import type { Domain, Plan, PlanChange } from "@/pages/apps/api"
import { CodeBox } from "@/pages/apps/bits"
import { kindWord, record } from "@/pages/apps/words"

type Step = { icon: typeof PlayIcon; text: React.ReactNode; note?: React.ReactNode; warn?: boolean }

const changeWord = (c: PlanChange) => (c.change === "new" ? "new" : c.change === "removed" ? "goes" : c.change === "same" ? "the same" : c.change === "config" ? "new settings" : c.change === "kept" ? "left as it is" : "a new image")

export function planSteps(p: Plan): Step[] {
  const first = !p.from
  const dir = `/opt/ferrybox/apps/${p.app}/${p.environment}`
  const images = p.to?.images ?? []
  // A refused plan may come with null lists from an older daemon.
  const services = p.services ?? []
  const data = services.filter((s) => s.kind === "data")
  const jobs = services.filter((s) => s.kind === "job" && s.change !== "removed")
  const run = services.filter((s) => (s.kind === "web" || s.kind === "worker") && s.change !== "removed")
  const gone = services.filter((s) => s.change === "removed")
  const room = p.room && p.room.memory_needed > 0 ? `about ${formatBytes(p.room.memory_needed)} of memory and ${formatBytes(p.room.disk_needed)} of disk` : undefined
  return [
    { icon: LockIcon, text: <>Take the lock on {p.host}</>, note: "One deployment at a time on a host." },
    ...(room ? [{ icon: PackageIcon, text: <>Check room: one more copy needs {room}</>, note: `${p.host} has ${formatBytes(p.room.memory_free)} of memory and ${formatBytes(p.room.disk_free)} of disk free.` }] : []),
    ...(first
      ? [
          {
            icon: FileTextIcon,
            text: (
              <>
                Make <code className="font-mono text-xs">{dir}</code>
              </>
            ),
            note: "The compose file, the variables (only root can read them) and the state of each deployment.",
          },
        ]
      : []),
    ...(images.length ? [{ icon: PackageIcon, text: <>Fetch {plural(images.length, "image")}, pinned to their digests</>, note: <span className="wrap-anywhere">{images.map((i) => i.ref).join(", ")}</span> }] : []),
    ...(first ? data.map((s) => ({ icon: DatabaseIcon, text: <>Start {s.service}, with its own volume</>, note: "A deployment never touches it again." })) : []),
    ...(p.variables?.length ? [{ icon: KeyRoundIcon, text: <>{plural(p.variables.length, "variable")} changed</>, note: p.variables.map((v) => `${v.name} ${v.change}`).join(", ") }] : []),
    ...jobs.map((s) => ({ icon: PlayIcon, text: <>Run the job {s.service} once</>, note: "If it fails, nothing else changes." })),
    ...run.map((s) => ({
      icon: ArrowRightIcon,
      // gap: the old copy stops before the new one starts, also when nothing in it changed.
      text: first ? <>Start {s.service}</> : s.change === "same" && !s.gap ? <>{s.service} stays as it is</> : <>{s.service}: stop the old one, start the new one</>,
      warn: !first && (s.change !== "same" || !!s.gap) && s.kind === "web",
      note: first ? `${kindWord[s.kind]}, ${changeWord(s)}` : s.change === "same" && !s.gap ? undefined : s.kind === "web" ? "A short gap: visitors see an “Updating” page for a few seconds." : "A short pause in background work.",
    })),
    ...gone.map((s) => ({ icon: XIcon, text: <>Stop {s.service}: it is not in this version</> })),
    ...(p.domains ?? []).map(domainStep),
  ]
}

function domainStep(d: Domain): Step {
  if (d.http) return { icon: GlobeIcon, text: <>{d.name}: plain HTTP on port 80</>, note: "No certificate. Only for a private network, or a proxy in front that does HTTPS." }
  if (d.dns.state === "wrong" || d.dns.state === "missing") return { icon: CircleAlertIcon, warn: true, text: <>{d.name}: no certificate yet</>, note: "The DNS is not right yet. Add the record below; ferrybox asks for a certificate only once it is." }
  return { icon: GlobeIcon, text: <>{d.name}: ask for a certificate</>, note: "The DNS is right. Let's Encrypt gives the certificate." }
}

export function PlanView({ p }: { p: Plan }) {
  const first = !p.from
  const wrong = (p.domains ?? []).filter((d) => !d.http && (d.dns.state === "wrong" || d.dns.state === "missing"))
  return (
    <>
      <Facts
        items={[
          ["Host", p.host],
          ["Now", first ? "Nothing yet" : `Version ${p.from}`],
          ["After", `Version ${p.to?.number ?? p.from + 1}`],
        ]}
      />
      {p.refused && (
        <Alert>
          <XIcon />
          <AlertTitle>This can't be deployed now</AlertTitle>
          <AlertDescription>{p.refused}</AlertDescription>
        </Alert>
      )}
      {(p.warnings ?? []).map((w) => (
        <Alert key={w}>
          <CircleAlertIcon />
          <AlertDescription>{w}</AlertDescription>
        </Alert>
      ))}
      <Section title="Steps" plain>
        <ol className="flex flex-col border-t">
          {planSteps(p).map((s, i) => (
            <li key={i} className="flex gap-3 border-b py-3">
              <s.icon className={s.warn ? "mt-0.5 size-4 shrink-0 text-warn-text" : "mt-0.5 size-4 shrink-0 text-muted-foreground"} aria-hidden />
              <div className="min-w-0">
                <div className={s.warn ? "text-warn-text" : undefined}>{s.text}</div>
                {s.note && <div className="wrap-anywhere text-muted-foreground">{s.note}</div>}
              </div>
            </li>
          ))}
        </ol>
      </Section>
      {wrong.length > 0 && (
        <Section title={wrong.length > 1 ? "Add these DNS records" : "Add this DNS record"} plain>
          {wrong.map((d) => (
            <div key={d.name} className="grid gap-x-8 gap-y-1 border-t pt-3 sm:grid-cols-[6rem_minmax(0,1fr)]">
              <span className="text-muted-foreground">Type</span>
              <code className="font-mono">{d.dns.want.type}</code>
              <span className="text-muted-foreground">Name</span>
              <code className="font-mono wrap-anywhere">{d.dns.want.name}</code>
              <span className="text-muted-foreground">Value</span>
              <code className="font-mono wrap-anywhere">{d.dns.want.values.join(" ")}</code>
              {d.dns.have?.length ? (
                <>
                  <span className="text-muted-foreground">Now</span>
                  <span className="wrap-anywhere text-muted-foreground">{d.dns.have.join(", ")}</span>
                </>
              ) : null}
              <span className="sr-only">{record(d)}</span>
            </div>
          ))}
        </Section>
      )}
      <Section title="If something goes wrong" plain>
        <p className="flex gap-3 border-t pt-3">
          <RotateCcwIcon className="mt-0.5 size-4 shrink-0 text-muted-foreground" aria-hidden />
          <span>{first ? "Nothing to go back to: ferrybox stops what it started and leaves the folder for you to look at." : `ferrybox starts version ${p.from} again by itself. Your data stays as it is.`}</span>
        </p>
      </Section>
      {p.to?.compose && (
        <Details title="What ferrybox writes">
          <CodeBox>{p.to.compose}</CodeBox>
          <p className="text-muted-foreground">
            Works by hand too: <code className="font-mono text-xs wrap-anywhere">docker compose -f /opt/ferrybox/apps/{p.app}/{p.environment}/current/compose.yaml up -d</code>
          </p>
        </Details>
      )}
    </>
  )
}
