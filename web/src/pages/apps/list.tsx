// MOCKUP (T-109): the Apps list (/apps). Trouble first, then by name; many
// healthy rows fold. ?host= filters by host (SSH's host page links here).

import * as React from "react"
import { PlusIcon, SearchIcon, XIcon } from "lucide-react"

import { EmptyPage } from "@/components/learn"
import { Nothing, PageHeader, Reading, ShowRest } from "@/components/page"
import { State, Why } from "@/components/state"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table"
import { Link, rowLink, setSearchParams, useSearchParam } from "@/lib/router"
import { byTone, folded, type Tone } from "@/lib/tone"
import {
  ago,
  appPath,
  Beta,
  EnvState,
  hostForAppsPath,
  MockupBar,
  running,
  stateTone,
  useReading,
} from "@/pages/apps/bits"
import { useApps, type App, type Environment } from "@/pages/apps/data"
import { SourceMark } from "@/pages/apps/new"

// worst is the environment a row speaks for: the one with trouble, else
// the one deploying, else production.
function worst(a: App): Environment {
  const order = (e: Environment) =>
    stateTone(e.state) !== "ok" ? 0 : running(e.state) ? 1 : 2
  return [...a.envs].sort((x, y) => order(x) - order(y))[0]
}

function rowTone(a: App): Tone {
  const e = worst(a)
  const t = stateTone(e.state)
  if (t !== "ok") return t
  if (e.services.some((s) => s.state === "restarting" || s.state === "failed"))
    return "bad"
  if (e.domains.some((d) => d.dns === "wrong" || d.cert === "renew_failed"))
    return "warn"
  return "ok"
}

function why(a: App): string | undefined {
  const e = worst(a)
  const dep = e.deployments[0]
  if (e.state === "unknown") return dep?.why ?? "The host did not answer"
  if (e.state === "went_back") return dep?.why
  const s = e.services.find((x) => x.why)
  if (s) return `${s.name}: ${s.why}`
  const d = e.domains.find((x) => x.dns === "wrong")
  if (d) return `${d.name}: DNS points elsewhere`
  const c = e.domains.find((x) => x.cert === "renew_failed")
  if (c) return `${c.name}: certificate renewal failed`
  return undefined
}

export function AppsListPage() {
  const d = useApps()
  const reading = useReading()
  const host = useSearchParam("host")
  const [q, setQ] = React.useState("")
  const [more, setMore] = React.useState(false)
  const useable = d.hosts.filter(
    (h) => h.state === "on" || h.state === "unreachable"
  )

  const list = d.apps
    .filter((a) => !host || a.envs.some((e) => e.hosts.includes(host)))
    .filter(
      (a) =>
        !q ||
        a.name.includes(q.toLowerCase()) ||
        a.envs.some((e) =>
          e.domains.some((x) => x.name.includes(q.toLowerCase()))
        )
    )
    .map((a) => ({ a, tone: rowTone(a) }))
    .sort(
      (x, y) =>
        byTone(x.tone, y.tone) ||
        // Deploying now comes after trouble, before the rest.
        Number(running(worst(y.a).state)) - Number(running(worst(x.a).state)) ||
        x.a.name.localeCompare(y.a.name)
    )
  const { shown, rest } = folded(
    list,
    (x) => x.tone === "ok" && !running(worst(x.a).state),
    more || !!q
  )

  const newApp = (
    <Button asChild>
      <Link
        href={host ? `/apps/new?host=${encodeURIComponent(host)}` : "/apps/new"}
      >
        <PlusIcon data-icon="inline-start" />
        New app
      </Link>
    </Button>
  )

  return (
    <>
      <PageHeader
        title="Apps"
        badges={<Beta />}
        summary="What runs on your hosts, with its domains and versions."
        actions={d.apps.length > 0 && useable.length > 0 && newApp}
      />
      {reading ? (
        <Reading what="the apps" />
      ) : d.apps.length === 0 ? (
        <EmptyPage
          illustration="apps"
          title="Put your first app online"
          text="No terminal needed. What runs on the host stays plain Docker and Caddy, so it works without ferrybox too."
          steps={
            useable.length === 0
              ? [
                  "Pick a host and switch on “Use this host for apps”. ferrybox checks it first and shows what it will change.",
                  "Pick a template, an image, a compose file or your code: a GitHub repo or a folder on this Mac.",
                  "Look at the plan, then deploy.",
                ]
              : [
                  "Pick a template, an image, a compose file or your code: a GitHub repo or a folder on this Mac.",
                  "Say the domain. ferrybox checks the DNS before it asks for a certificate.",
                  "Look at the plan, then deploy.",
                ]
          }
          action={
            useable.length === 0 ? (
              <Button asChild>
                <Link href="/apps/hosts">Pick a host</Link>
              </Button>
            ) : (
              newApp
            )
          }
        />
      ) : (
        <>
          <div className="flex flex-wrap items-center gap-2">
            <div className="relative w-full max-w-72">
              <SearchIcon
                className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground"
                aria-hidden
              />
              <Input
                value={q}
                onChange={(e) => setQ(e.target.value)}
                placeholder="Find an app or a domain"
                aria-label="Find an app or a domain"
                className="pl-8"
              />
            </div>
            <Select
              value={host ?? "all"}
              onValueChange={(v) =>
                setSearchParams({ host: v === "all" ? undefined : v })
              }
            >
              <SelectTrigger aria-label="Host" className="w-44">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="all">All hosts</SelectItem>
                {useable.map((h) => (
                  <SelectItem key={h.name} value={h.name}>
                    {h.name}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            {host && (
              <Button
                variant="ghost"
                size="sm"
                onClick={() => setSearchParams({ host: undefined })}
              >
                <XIcon data-icon="inline-start" />
                Clear
              </Button>
            )}
          </div>
          {list.length === 0 ? (
            <Nothing>
              {q
                ? `No app or domain has “${q}”.`
                : `No app runs on ${host} yet.`}
            </Nothing>
          ) : (
            <Table aria-label="Apps">
              <TableHeader>
                <TableRow>
                  <TableHead>State</TableHead>
                  <TableHead>Name</TableHead>
                  <TableHead className="hidden md:table-cell">Domain</TableHead>
                  <TableHead className="hidden sm:table-cell">Host</TableHead>
                  <TableHead className="hidden xl:table-cell">
                    Version
                  </TableHead>
                  <TableHead className="hidden lg:table-cell">
                    Last deployment
                  </TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {shown.map(({ a, tone }) => {
                  const e = worst(a)
                  const dep = e.deployments[0]
                  const w = why(a)
                  return (
                    <TableRow
                      key={a.name}
                      {...rowLink(appPath(a.name, undefined, e.name))}
                    >
                      <TableCell className="align-top">
                        {tone === "ok" || stateTone(e.state) !== "ok" ? (
                          <EnvState e={e} />
                        ) : (
                          <State tone={tone}>
                            {tone === "bad" ? "Broken" : "Needs a look"}
                          </State>
                        )}
                      </TableCell>
                      <TableCell className="align-top">
                        <span className="flex flex-wrap items-center gap-x-2">
                          <Link
                            href={appPath(a.name, undefined, e.name)}
                            className="inline-flex items-center gap-2 font-medium underline-offset-4 hover:underline"
                          >
                            <SourceMark
                              source={a.source}
                              className="text-muted-foreground"
                            />
                            {a.name}
                          </Link>
                          {a.envs.length > 1 && (
                            <span className="text-muted-foreground">
                              {e.name}
                            </span>
                          )}
                        </span>
                        <Why text={w} />
                      </TableCell>
                      <TableCell className="hidden align-top text-muted-foreground md:table-cell">
                        {e.domains[0]?.name ?? "None"}
                        {e.domains.length > 1 && (
                          <span> and {e.domains.length - 1} more</span>
                        )}
                      </TableCell>
                      <TableCell className="hidden align-top sm:table-cell">
                        <Link
                          href={hostForAppsPath(e.hosts[0])}
                          className="underline-offset-4 hover:underline"
                        >
                          {e.hosts[0]}
                        </Link>
                      </TableCell>
                      <TableCell className="hidden align-top tabular-nums xl:table-cell">
                        {e.current ?? "None"}
                      </TableCell>
                      <TableCell className="hidden align-top text-muted-foreground lg:table-cell">
                        {dep ? ago(dep.started) : "Never"}
                      </TableCell>
                    </TableRow>
                  )
                })}
              </TableBody>
            </Table>
          )}
          <ShowRest
            rest={rest}
            what="apps that are live"
            onShow={() => setMore(true)}
          />
        </>
      )}
      <MockupBar />
    </>
  )
}
