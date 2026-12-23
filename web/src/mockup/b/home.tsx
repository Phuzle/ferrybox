import { cn } from "cn"
import { CloudIcon, LaptopIcon, PlusIcon, ServerIcon, type LucideIcon } from "lucide-react"

import { Button } from "@/components/ui/button"
import { plural } from "@/lib/format"
import { formatBytes } from "@/lib/sync"

import { NeedAction } from "../actions"
import { clock, Failed, Nothing, State, toneIcon, toneText, Waiting } from "../bits"
import { useOpen } from "../dialogs"
import { ProposedLinks } from "../proposed/links"
import { Go, to } from "../route"
import { backupJobs, firstError, hostTone, hostWords, list, needs, recent, servers, signIns, span, tunnelList, tunnelTone, unread, upcoming, useWorld, type Need, type Tone, type World } from "../world"
import { bParts } from "./parts"
import { legText, Line } from "./route-line"

const { Page, Section } = bParts

export function Home() {
  const w = useWorld()
  const open = useOpen()
  const all = needs(w)
  const loading = w.hosts.loading || w.signIns.loading
  const failed = unread(w)
  // Without these there is no map.
  const noMap = firstError(w.hosts, w.signIns)
  const bare = !loading && !failed && servers(w).length === 0 && signIns(w).length === 0
  return (
    <Page
      title="All places"
      lead={loading ? "Reading where this Mac can go." : bare ? "This Mac reaches nothing yet." : all.length ? `${plural(all.length, "of them needs", "things need")} you.` : failed ? "ferrybox could not read everything." : "Every place can be reached."}
      actions={
        <>
          <Button variant="outline" onClick={() => open({ kind: "tunnel" })} disabled={bare}>
            <PlusIcon data-icon="inline-start" />
            New tunnel
          </Button>
          <Button variant={bare ? "default" : "outline"} onClick={() => open({ kind: "server" })}>
            <PlusIcon data-icon="inline-start" />
            Add a server
          </Button>
        </>
      }
    >
      {all.length > 0 && (
        <ul aria-label="Needs you" className="overflow-hidden rounded-lg border-2 border-foreground bg-card">
          {all.map((n) => (
            <NeedRow key={n.id} n={n} now={w.now} />
          ))}
        </ul>
      )}
      {failed && <Failed what={failed.what} error={failed.error} />}
      {noMap ? null : loading ? <Waiting rows={6} what="places" /> : bare ? <Nothing title="No way out of this Mac yet">Add a server you log in to with ssh. Its tunnels and backups will be on its own page.</Nothing> : <PlaceMap w={w} />}
      {!loading && !bare && !noMap && <Days w={w} />}
      <ProposedLinks area="home" />
    </Page>
  )
}

function NeedRow({ n, now }: { n: Need; now: number }) {
  const Icon = toneIcon[n.tone]
  return (
    <li className={"flex flex-wrap items-center gap-x-4 gap-y-2 border-b border-border px-4 py-2.5 last:border-b-0"}>
      <Icon className={cn("size-5 shrink-0", toneText[n.tone])} aria-label={n.tone === "bad" ? "Broken" : "Soon"} />
      <div className="min-w-0 flex-1 basis-56">
        <Go to={n.to} className="font-semibold underline-offset-4 outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring">
          {n.title}
        </Go>
        <p className="text-sm text-muted-foreground">
          {n.since && <span className="tabular-nums">For {span(now - n.since)}. </span>}
          {n.why}
          {n.also.length > 0 && ` ${n.tone === "bad" ? "Waiting for it" : "Stops with it"}: ${list(n.also)}.`}
        </p>
      </div>
      <NeedAction need={n} variant="outline" />
    </li>
  )
}

// The map keeps its order whatever happens: a place is found where it was
// yesterday, and what is wrong is a broken line, not another position.
export function PlaceMap({ w, only }: { w: World; only?: "servers" | "aws" }) {
  const hosts = servers(w)
  const names = new Set(hosts.map((h) => h.name))
  const jobs = backupJobs(w)
  const tunnels = tunnelList(w)
  const host = (h: (typeof hosts)[number]): Branch => ({
    id: h.name,
    icon: ServerIcon,
    to: to.server(h.name),
    name: h.name,
    tone: hostTone(h),
    words: hostWords(h, w),
    has: has(tunnels.filter((f) => !f.via && f.host === h.name && f.enabled).map((f) => f.bindPort), jobs.filter((j) => j.host === h.name && j.schedule?.state !== "disabled").map((j) => j.app)),
    under: hosts.filter((x) => x.proxy_jump === h.name).map(host),
  })
  const branches: Branch[] = [
    ...(only === "aws" ? [] : hosts.filter((h) => !h.proxy_jump || !names.has(h.proxy_jump)).map(host)),
    ...(only === "servers"
      ? []
      : signIns(w).map((s): Branch => ({
          id: `aws-${s.session.name}`,
          icon: CloudIcon,
          to: to.signIn(s.session.name),
          name: `AWS ${s.session.name}`,
          tone: s.tone,
          words: s.words,
          has: has(tunnels.filter((f) => f.enabled && s.profiles.some((p) => p.profile === (f.awsProfile ?? f.host))).map((f) => f.bindPort), []),
          under: [],
        }))),
  ]
  const size = (w.apps.data?.tenants ?? []).reduce((n, a) => n + (a.storedBytes ?? 0), 0)
  return (
    <section aria-label="Map of places" className="rounded-lg border border-border bg-card px-4 py-5 md:px-6">
      <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
        <span className="grid size-10 shrink-0 place-items-center rounded-full bg-hull text-hull-foreground">
          <LaptopIcon className="size-5" aria-hidden />
        </span>
        <span className="text-lg font-semibold">This Mac</span>
        <span className="flex flex-wrap gap-x-4 text-sm">
          {w.tunnels.data && <Here to={to.tunnels}>{plural(tunnels.filter((f) => tunnelTone(f) === "ok").length, "open port")}</Here>}
          {w.apps.data && <Here to={to.backups}>{formatBytes(size)} of backups</Here>}
          {w.keys.data && <Here to={to.keys}>{plural(w.keys.data.keys.length, "key")}</Here>}
        </span>
      </div>
      <Branches list={branches} />
    </section>
  )
}

const Here = ({ to: path, children }: { to: string; children: React.ReactNode }) => (
  <Go to={path} className="text-muted-foreground underline underline-offset-4 outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring">
    {children}
  </Go>
)

type Branch = { id: string; icon: LucideIcon; to: string; name: string; tone: Tone; words: string; has: string; under: Branch[] }

const has = (ports: number[], apps: string[]) => [ports.length && `${ports.length === 1 ? "port" : "ports"} ${list(ports.map(String))}`, apps.length && `backs up ${list([...new Set(apps)])}`].filter(Boolean).join(", ")

function Branches({ list: all, nested }: { list: Branch[]; nested?: boolean }) {
  return (
    <ul className={nested ? "ml-[19px]" : "ml-[19px] pt-1"}>
      {all.map((b, i) => (
        <li key={b.id} className="relative pl-9 md:pl-16">
          <span aria-hidden className={cn("absolute left-0 w-0.5 bg-foreground", "top-0", i < all.length - 1 ? "bottom-0" : "h-[30px]")} />
          <Line tone={b.tone} className={cn("absolute left-0.5 w-8 md:w-14", b.tone === "bad" ? "top-[21px]" : "top-[27px]")} />
          <div className="relative grid min-h-14 grid-cols-[auto_minmax(0,1fr)] items-center gap-x-3 pb-2.5 md:pb-0 md:grid-cols-[auto_calc(11rem-var(--in,0px))_10rem_minmax(0,1fr)]">
            {b.under.length > 0 && <span aria-hidden className="absolute top-11 bottom-0 left-[15px] w-0.5 bg-foreground" />}
            <span className="mt-3 mb-1 grid size-8 md:m-0 place-items-center rounded-full border-2 border-foreground bg-card">
              <b.icon className="size-4" aria-hidden />
            </span>
            <Go to={b.to} className="mt-2 font-medium break-words underline-offset-4 outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring md:mt-0">
              {b.name}
              <span className="sr-only">: the way there {legText[b.tone]}</span>
            </Go>
            <State tone={b.tone} className="col-start-2 md:col-start-auto">{b.words}</State>
            {b.has && <span className="col-start-2 text-sm text-muted-foreground md:col-start-auto">{b.has[0].toUpperCase() + b.has.slice(1)}</span>}
          </div>
          {b.under.length > 0 && <div className="-ml-1 [--in:79px]"><Branches list={b.under} nested /></div>}
        </li>
      ))}
    </ul>
  )
}

function Days({ w }: { w: World }) {
  const next = upcoming(w).slice(0, 5)
  const was = recent(w).filter((m) => m.kind !== "backup" || m.tone === "bad").slice(0, 5)
  return (
    <div className="grid gap-9 md:grid-cols-2 md:gap-6">
      <Section title="Coming up">
        <ul>
          {next.map((m) => (
            <DayRow key={m.id} at={clock(m.at, w.now)} to={m.to} what={m.what} note={`in ${span(m.at - w.now)}`} />
          ))}
          {next.length === 0 && <li className="px-4 py-3 text-sm text-muted-foreground">Nothing is planned.</li>}
        </ul>
      </Section>
      <Section title="Changed today">
        <ul>
          {was.map((m) => (
            <DayRow key={m.id} at={clock(m.at, w.now)} to={m.to} what={m.what} note={m.detail} />
          ))}
          {was.length === 0 && <li className="px-4 py-3 text-sm text-muted-foreground">Nothing changed in the last 24 hours.</li>}
        </ul>
      </Section>
    </div>
  )
}

export function DayRow({ at, to: path, what, note }: { at: string; to: string; what: string; note: string }) {
  return (
    <li className="flex items-baseline gap-3 border-b border-border px-4 py-2.5 text-sm last:border-b-0">
      <span className="w-28 shrink-0 text-muted-foreground tabular-nums">{at}</span>
      <span className="min-w-0">
        <Go to={path} className="font-medium underline-offset-4 outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring">
          {what}
        </Go>{" "}
        <span className="text-muted-foreground">{note}</span>
      </span>
    </li>
  )
}
