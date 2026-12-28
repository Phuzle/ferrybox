// The Apps list (/apps). Trouble first, then by name; many live rows fold,
// search still finds them. ?host= shows one host's apps (SSH's host page
// links here).

import * as React from "react"
import { PlusIcon, SearchIcon, XIcon } from "lucide-react"

import { EmptyPage } from "@/components/learn"
import { Failed, Nothing, PageHeader, Reading, ShowRest } from "@/components/page"
import { State, Why } from "@/components/state"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { timeAgo } from "@/lib/format"
import { Link, rowLink, setSearchParams, useSearchParam } from "@/lib/router"
import { folded } from "@/lib/tone"
import { appPath, hostForAppsPath, newAppPath } from "@/pages/apps/api"
import { Beta, DeployState, link, SourceMark, useApps, useAppsHosts } from "@/pages/apps/bits"
import { appWhy, envState, sortApps, stateTone, worst } from "@/pages/apps/words"

export function AppsListPage() {
  const apps = useApps()
  const hosts = useAppsHosts()
  const host = useSearchParam("host")
  const [q, setQ] = React.useState("")
  const [more, setMore] = React.useState(false)
  const usable = (hosts.data?.hosts ?? []).filter((h) => h.on)
  const all = apps.data?.apps ?? []
  const find = q.trim().toLowerCase()

  const rows = sortApps(all.filter((a) => !host || a.environments.some((e) => e.hosts.some((h) => h.host === host)))).filter(
    ({ a }) => !find || a.name.includes(find) || a.environments.some((e) => e.domains.some((d) => d.name.includes(find)))
  )
  const { shown, rest } = folded(rows, (x) => x.tone === "ok" && !x.busy, more || !!find)

  const newApp = (
    <Button asChild>
      <Link href={newAppPath(host)}>
        <PlusIcon data-icon="inline-start" />
        New app
      </Link>
    </Button>
  )

  let body: React.ReactNode
  if (apps.error && !apps.data) body = <Failed title="Could not read the apps" error={apps.error} onRetry={() => void apps.refresh()} />
  else if (apps.loading) body = <Reading what="the apps" />
  else if (all.length === 0)
    body = (
      <EmptyPage
        illustration="apps"
        title="Put your first app online"
        text="No terminal needed. What runs on the host stays plain Docker and Caddy, so it works without ferrybox too."
        steps={[
          ...(usable.length === 0 ? ["Pick a host and switch on “Use this host for apps”. ferrybox checks it first and shows what it will change."] : []),
          "Pick a template, an image or a compose file.",
          "Say the domain. ferrybox checks the DNS before it asks for a certificate.",
          "Look at the plan, then deploy.",
        ]}
        action={
          usable.length === 0 ? (
            <Button asChild>
              <Link href="/apps/hosts">Pick a host</Link>
            </Button>
          ) : (
            newApp
          )
        }
        guide="apps/overview"
      />
    )
  else
    body = (
      <>
        <div className="flex flex-wrap items-center gap-2">
          <div className="relative w-full sm:max-w-72">
            <SearchIcon className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" aria-hidden />
            <Input value={q} onChange={(e) => setQ(e.target.value)} placeholder="Find an app or a domain" aria-label="Find an app or a domain" className="pl-8" />
          </div>
          {usable.length > 1 && (
            <Select value={host ?? "all"} onValueChange={(v) => setSearchParams({ host: v === "all" ? undefined : v })}>
              <SelectTrigger aria-label="Host" className="w-44">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="all">All hosts</SelectItem>
                {usable.map((h) => (
                  <SelectItem key={h.host} value={h.host}>
                    {h.host}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          )}
          {host && (
            <Button variant="ghost" size="sm" onClick={() => setSearchParams({ host: undefined })}>
              <XIcon data-icon="inline-start" />
              All hosts
            </Button>
          )}
        </div>
        {rows.length === 0 ? (
          <Nothing>{find ? `No app or domain has “${q.trim()}”.` : `No app runs on ${host} yet.`}</Nothing>
        ) : (
          <Table aria-label="Apps">
            <TableHeader>
              <TableRow>
                <TableHead>State</TableHead>
                <TableHead>Name</TableHead>
                <TableHead className="hidden md:table-cell">Domain</TableHead>
                <TableHead className="hidden sm:table-cell">Host</TableHead>
                <TableHead className="hidden xl:table-cell">Version</TableHead>
                <TableHead className="hidden lg:table-cell">Last deployment</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {shown.map(({ a, tone }) => {
                const e = worst(a)
                const s = e && envState(e)
                const href = appPath(a.name, undefined, e?.name)
                const on = e?.hosts[0]?.host
                return (
                  <TableRow key={a.name} {...rowLink(href)}>
                    <TableCell className="align-top">
                      {s && (tone === "ok" || stateTone(s) !== "ok") ? <DeployState state={s} /> : <State tone={tone}>{tone === "bad" ? "Broken" : tone === "idle" ? "Nothing yet" : "Needs a look"}</State>}
                    </TableCell>
                    <TableCell className="align-top">
                      <span className="flex flex-wrap items-center gap-x-2">
                        <Link href={href} className={`inline-flex items-center gap-2 font-medium ${link}`}>
                          <SourceMark source={a.source} />
                          {a.name}
                        </Link>
                        {a.environments.length > 1 && e && <span className="text-muted-foreground">{e.name}</span>}
                      </span>
                      <Why text={appWhy(a)} />
                    </TableCell>
                    <TableCell className="hidden align-top text-muted-foreground md:table-cell">
                      {e?.domains[0]?.name ?? "None"}
                      {(e?.domains.length ?? 0) > 1 && <span> and {e!.domains.length - 1} more</span>}
                    </TableCell>
                    <TableCell className="hidden align-top sm:table-cell">
                      {on && (
                        <Link href={hostForAppsPath(on)} className={link}>
                          {on}
                        </Link>
                      )}
                    </TableCell>
                    <TableCell className="hidden align-top tabular-nums xl:table-cell">{e?.current || "None"}</TableCell>
                    <TableCell className="hidden align-top text-muted-foreground lg:table-cell">{e?.deployment ? timeAgo(e.deployment.started) : "Never"}</TableCell>
                  </TableRow>
                )
              })}
            </TableBody>
          </Table>
        )}
        <ShowRest rest={rest} what="apps that are live" onShow={() => setMore(true)} />
      </>
    )

  return (
    <>
      <PageHeader title="Apps" badges={<Beta />} summary="What runs on your hosts, with its domains and versions." actions={all.length > 0 && usable.length > 0 && newApp} />
      {body}
    </>
  )
}
