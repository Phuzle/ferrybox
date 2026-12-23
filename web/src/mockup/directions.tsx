// The page that asks for the decision: both directions beside each other,
// what each is good at, what it costs, and the builder's pick.

import { cn } from "cn"
import { ArrowRightIcon, CableIcon, CloudIcon, DatabaseIcon, LaptopIcon, ServerIcon } from "lucide-react"

import { buttonVariants } from "@/components/ui/button"
import { navigate, plainClick } from "@/lib/router"

import { Lane, Proposed } from "./bits"
import { Line, RouteLine } from "./b/route-line"
import { proposed } from "./proposed"
import { address, to, useRoute, type DirectionID } from "./route"
import { datas, directions, openWith } from "./switcher"

const screens = [
  { name: "Home", path: to.home },
  { name: "Servers", path: to.servers },
  { name: "A server", path: to.server("web-prod") },
  { name: "A server that is down", path: to.server("staging") },
  { name: "Tunnels, and the form for a new one", path: to.tunnels },
  { name: "AWS", path: to.aws },
  { name: "An AWS sign-in", path: to.signIn("work") },
  { name: "Backups", path: to.backups },
  { name: "A backup app with its history", path: to.backup("shop") },
  { name: "Keys", path: to.keys },
]

type Words = { idea: string; why: string; better: string[]; costs: string[] }
const words: Record<DirectionID, Words> = {
  a: {
    idea: "What just happened, what is under way and what is due, on one line of time.",
    why: "ferrybox's work happens while you look elsewhere: backups at night, sign-ins that run out, tunnels that drop and come back. So every list is a timetable, and all of them share one axis with a line for now.",
    better: [
      "You see that staging was restarting each time its backup failed, because the two rows are read against each other.",
      "You see that a sign-in ends this evening before the three tunnels on it drop.",
      "What needs you is first, one thing larger than the rest, each with the one button that deals with it.",
      "Six words lead everywhere, instead of 16 links in 7 groups. All background work is shown on one timetable.",
    ],
    costs: [
      "Without a record of the past the lanes start empty and fill up over a week. The daemon has to keep that record first.",
      "On a phone a lane has 340 pixels. It shows that something broke, not exactly when.",
      "Everything about one server is spread over the screens until you open that server.",
      "It needs the full width, so there is no column at the side.",
    ],
  },
  b: {
    idea: "The places you reach from this Mac, and the way to each.",
    why: "You think \"I need something on staging\", not \"I need the tunnels feature\". So the column lists your own servers and sign-ins, a page is one place with all there is about it, and the way there is drawn.",
    better: [
      "One click from anywhere to a server, with its tunnels, backups, key and past on one page.",
      "A broken way shows where it is broken: the sign-in, the server on the way, or the last stretch.",
      "The state of every place is in sight on every page.",
      "Nearly all of it works with what the daemon knows today. On a phone the home screen is the menu.",
    ],
    costs: [
      "With 40 servers the column is long, and search takes over from it.",
      "Two things that went wrong at the same time are on two pages. You have to notice it yourself.",
      "Tunnels take twice the height of a row, so fewer fit on a screen.",
      "\"All backups\" and \"all tunnels\" are second to the places, though some days that is the question.",
    ],
  },
}

export function DirectionsPage() {
  const { search } = useRoute()
  const open = (d: DirectionID, path: string) => ({
    href: address(d, path, search),
    onClick: (e: React.MouseEvent<HTMLAnchorElement>) => {
      if (!plainClick(e)) return
      e.preventDefault()
      navigate(address(d, path, search))
      window.scrollTo(0, 0)
    },
  })
  const link = "font-medium underline underline-offset-4 outline-none hover:decoration-2 focus-visible:ring-2 focus-visible:ring-ring"
  return (
    <main id="content" tabIndex={-1} className="mx-auto flex max-w-[76rem] flex-col gap-14 px-4 py-10 outline-none md:px-8">
      <header className="max-w-[44rem]">
        <h1 className="text-4xl font-semibold tracking-[-0.03em]">Two directions for ferrybox</h1>
        <p className="mt-3 text-lg text-muted-foreground">Both run on the same made-up data and use the same colours, so that you choose how it works and not how it is painted. The black strip on top switches between them and keeps the screen you are on.</p>
      </header>

      <div className="grid gap-x-12 gap-y-14 lg:grid-cols-2">
        {(["a", "b"] as const).map((d) => (
          <article key={d} aria-labelledby={`d-${d}`} className="flex flex-col gap-5">
            <div className="flex h-60 flex-col justify-center overflow-hidden border-y-2 border-foreground bg-card px-5">{d === "a" ? <SketchA /> : <SketchB />}</div>
            <div>
              <h2 id={`d-${d}`} className="text-2xl font-semibold tracking-[-0.02em]">
                {directions[d].letter}. {directions[d].name}
              </h2>
              <p className="mt-1 text-lg">{words[d].idea}</p>
              <p className="mt-2 text-muted-foreground">{words[d].why}</p>
            </div>
            <a {...open(d, to.home)} className={cn(buttonVariants({ size: "lg" }), "self-start")}>
              Open {directions[d].name}
              <ArrowRightIcon data-icon="inline-end" />
            </a>
            <Points title="What gets better" items={words[d].better} />
            <Points title="What it costs" items={words[d].costs} />
          </article>
        ))}
      </div>

      <section aria-labelledby="pick" className="border-l-4 border-ok pl-5 md:pl-8">
        <h2 id="pick" className="text-2xl font-semibold tracking-[-0.02em]">
          The builder's pick: A, with the way drawn as in B
        </h2>
        <div className="mt-2 flex max-w-[46rem] flex-col gap-3">
          <p>A answers the question you open ferrybox with: did everything work while I was away, and what is next? Today nothing in ferrybox shows time at all, and that is where the most is to be gained.</p>
          <p>From B, take the drawn way to a server and the form for a new tunnel. Both fit into A as they are. B is the better choice if you mostly come to ferrybox to go somewhere, and seldom to check on it.</p>
        </div>
      </section>

      <section aria-labelledby="screens">
        <h2 id="screens" className="text-xl font-semibold tracking-[-0.01em]">
          The same screen in both
        </h2>
        <table className="mt-3 w-full max-w-[46rem] text-left">
          <thead className="sr-only">
            <tr>
              <th scope="col">Screen</th>
              <th scope="col">Direction A</th>
              <th scope="col">Direction B</th>
            </tr>
          </thead>
          <tbody>
            {screens.map((s) => (
              <tr key={s.path} className="border-t border-border last:border-b">
                <th scope="row" className="py-2 pr-4 font-normal">
                  {s.name}
                </th>
                {(["a", "b"] as const).map((d) => (
                  <td key={d} className="w-28 py-2">
                    <a {...open(d, s.path)} className={link} aria-label={`${s.name} in ${directions[d].name}`}>
                      {directions[d].name}
                    </a>
                  </td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
        <p className="mt-4 flex flex-wrap items-center gap-x-4 gap-y-2">
          See them with other data:
          {datas.map((x) => (
            <button key={x.id} type="button" onClick={() => openWith({ fixture: x.id })} aria-pressed={(new URLSearchParams(search).get("fixture") ?? datas[0].id) === x.id} className={cn(link, "cursor-pointer aria-pressed:font-semibold aria-pressed:no-underline")}>
              {x.name}
            </button>
          ))}
        </p>
      </section>

      {proposed.length > 0 && (
        <section aria-labelledby="proposed">
          <h2 id="proposed" className="flex flex-wrap items-center gap-3 text-xl font-semibold tracking-[-0.01em]">
            Features ferrybox does not have <Proposed className="font-medium text-muted-foreground" />
          </h2>
          <ul className="mt-3 max-w-[60rem]">
            {proposed.map((p) => (
              <li key={p.id} className="grid gap-x-6 border-t border-border py-2.5 last:border-b md:grid-cols-[minmax(0,1fr)_7rem_7rem]">
                <span>
                  <span className="font-medium">{p.title}.</span> <span className="text-muted-foreground">{p.summary}</span>
                </span>
                <span className="flex gap-6 md:contents">
                  {(["a", "b"] as const).map((d) => (
                    <a key={d} {...open(d, to.proposed(p.id))} className={link} aria-label={`${p.title} in ${directions[d].name}`}>
                      {directions[d].name}
                    </a>
                  ))}
                </span>
              </li>
            ))}
          </ul>
        </section>
      )}

      <div className="grid gap-x-12 gap-y-10 lg:grid-cols-2">
        <Notes
          title="What changes from the rules we have"
          items={[
            ["The sidebar", "A replaces sidebar-08 with a bar on top, and on a phone with six buttons at the bottom. B keeps a column, but fills it with your places."],
            ["Tables for every list", "Neither uses them. A has rows on a shared line of time, B has rows and drawn ways."],
            ["Breadcrumbs", "Both have one link up instead. No page is more than two deep."],
            ["Tasks, Runs, Activity", "These three words are gone. A run is shown at the thing it belongs to."],
            ["The bell", "In neither. What it says is on Home, and the toasts still come."],
            ["Settings", "One page without tabs. It is not drawn here."],
            ["What stays", "A page and an address for each thing, dialogs and not sheets, a toast for each action, Cmd-K, and a question before anything is destroyed."],
          ]}
        />
        <Notes
          title="What it needs from the daemon"
          items={[
            ["To read", "A record of the last 7 days: when each server was up, slow or down, how long it took to answer, and when each AWS sign-in began and ended. Today the daemon knows only how it is now. The mockup makes this up."],
            ["To write", "Nothing. No design here needs a new route that changes something, and no security rule changes."],
            ["Not drawn", "Settings, EKS clusters, the AWS database list, the key pages behind the list, and setting up a new backup. They open today's page, or are not linked."],
            ["Still today's", "The dialogs for signing in, restoring, schedules and adding a server. Only the new tunnel's form is redrawn."],
          ]}
        />
      </div>
    </main>
  )
}

function Points({ title, items }: { title: string; items: string[] }) {
  return (
    <div>
      <h3 className="font-semibold">{title}</h3>
      <ul className="mt-1">
        {items.map((x) => (
          <li key={x} className="border-t border-border py-2 first:border-t-0">
            {x}
          </li>
        ))}
      </ul>
    </div>
  )
}

function Notes({ title, items }: { title: string; items: [string, string][] }) {
  return (
    <section>
      <h2 className="text-xl font-semibold tracking-[-0.01em]">{title}</h2>
      <dl className="mt-3">
        {items.map(([k, v]) => (
          <div key={k} className="grid gap-x-4 border-t border-border py-2.5 sm:grid-cols-[9rem_minmax(0,1fr)]">
            <dt className="font-medium">{k}</dt>
            <dd className="text-muted-foreground">{v}</dd>
          </div>
        ))}
      </dl>
    </section>
  )
}

// Fixed hours, so that the drawings do not depend on the example data.
function SketchA() {
  const lane = { from: 0, to: 36, now: 24, grid: [6, 12, 18, 30] }
  const ok = "ok" as const
  const bad = "bad" as const
  return (
    <div role="img" aria-label="Four rows on one line of time: a server that was down twice, its backup that failed at the same times, a sign-in that ends soon, and a tunnel" className="flex flex-col [&_[role=img]]:h-11">
      <Lane {...lane} label="" spans={[{ from: 0, to: 5, tone: ok }, { from: 5, to: 6.5, tone: bad }, { from: 6.5, to: 17, tone: ok }, { from: 17, to: 18.5, tone: bad }, { from: 18.5, tone: ok }]} />
      <Lane {...lane} label="" marks={[...[2, 9, 13, 21].map((at) => ({ at, tone: ok })), ...[5.75, 17.75].map((at) => ({ at, tone: bad })), ...[25.5, 29.5, 33.5].map((at) => ({ at, tone: "idle" as const, planned: true }))]} />
      <Lane {...lane} label="" spans={[{ from: 1, to: 9, tone: ok }, { from: 19, to: 24, tone: ok }, { from: 24, to: 27, tone: ok, planned: true }]} />
      <Lane {...lane} label="" spans={[{ from: 11, tone: ok }]} />
    </div>
  )
}

function SketchB() {
  const row = "flex items-center"
  const dot = "grid size-8 shrink-0 place-items-center rounded-full border-2 border-foreground bg-card"
  return (
    <div role="img" aria-label="This Mac with lines to three places: one works, one is broken, and one leads on to a database">
      <div className="hidden sm:block" aria-hidden>
        <RouteLine
          label=""
          stops={[
            { icon: LaptopIcon, name: "This Mac" },
            { icon: ServerIcon, name: "web-prod", leg: { tone: "ok" } },
            { icon: DatabaseIcon, name: "db-prod", leg: { tone: "warn" } },
          ]}
        />
      </div>
      <div className="flex flex-col gap-4 sm:mt-7 sm:ml-[18px]" aria-hidden>
        {[
          { icon: ServerIcon, tone: "bad" as const, name: "staging" },
          { icon: CloudIcon, tone: "ok" as const, name: "AWS work" },
          { icon: CableIcon, tone: "idle" as const, name: "localhost:8080" },
        ].map((x) => (
          <div key={x.name} className={row}>
            <Line tone={x.tone} className="w-28" />
            <span className={dot}>
              <x.icon className="size-4" />
            </span>
            <span className="ml-2.5 text-sm font-medium">{x.name}</span>
          </div>
        ))}
      </div>
    </div>
  )
}
