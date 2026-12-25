import * as React from "react"
import { PlusIcon, Trash2Icon } from "lucide-react"

import { HealthDot } from "@/components/health-dot"
import { EmptyPage, Learn, LearnMore } from "@/components/learn"
import { Facts, Failed, Nothing, PageHeader, Reading, Section } from "@/components/page"
import { JobFlags, PullJobsTable, type PulledJob } from "@/components/pull-bits"
import { AddConnectionDialog, CommandDialog, PullAppDialog, PullJobDialog, ScheduleDialog, watchMs } from "@/components/pull-dialogs"
import { Why } from "@/components/state"
import { NotHere, When } from "@/components/sync-bits"
import { Button } from "@/components/ui/button"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import type { HostsResponse } from "@/lib/api"
import { plural, sentence } from "@/lib/format"
import { hostHref } from "@/lib/links"
import { shownHealth } from "@/lib/overview"
import { connectionPath, connectionsPath, needsALook, pullCommands, pullKeys, runPath, runProblem, runsAs, trouble, type Connection, type PullApp, type Run } from "@/lib/pulls"
import { Link, rowLink, setSearchParams, useSearchParam } from "@/lib/router"
import { appPath, syncKeys, type SyncApps } from "@/lib/sync"
import { useQuery } from "@/lib/use-query"

// newestRun is the last run of apps' jobs.
const newestRun = (apps: PullApp[]): Run | undefined =>
  apps
    .flatMap((a) => a.jobs.flatMap((j) => (j.lastRun ? [j.lastRun] : [])))
    .sort((a, b) => b.id - a.id)
    .at(0)

// HostCell is a connection's host: a link to its page, and its health.
function HostCell({ host, hosts }: { host: string; hosts?: HostsResponse }) {
  if (!host) return <span className="text-muted-foreground">This Mac</span>
  const h = hosts?.hosts.find((x) => x.name === host && !x.shadowed)
  if (hosts && !h) return <span title="No Host with that name in your SSH config">{host} (not in your SSH config)</span>
  return (
    <span className="flex items-center gap-2">
      {h && <HealthDot state={shownHealth(h).state} />}
      <Link href={hostHref(host)} className="hover:underline">
        {host}
      </Link>
    </span>
  )
}

// SyncConnectionsPage lists the servers backups are pulled from
// (/sync/connections); a row opens the connection's page.
export function SyncConnectionsPage() {
  // The command line's changes send no event: a slow poll finds them.
  const q = useQuery<{ connections: Connection[] }>(pullKeys.connections, { pollMs: 30_000 })
  const pulls = useQuery<{ apps: PullApp[] }>(pullKeys.pulls, { pollMs: 30_000 })
  const hosts = useQuery<HostsResponse>("/v1/hosts")
  const disabled = new Set(useQuery<SyncApps>(syncKeys.apps).data?.tenants.filter((t) => t.disabled).map((t) => t.name))
  const [adding, setAdding] = React.useState(false)
  // ?new=connection opens the dialog (the command box), then leaves the
  // address.
  const asked = useSearchParam("new")
  const [seen, setSeen] = React.useState<string>()
  if (asked !== seen) {
    setSeen(asked)
    if (asked === "connection") setAdding(true)
  }
  React.useEffect(() => {
    if (asked) setSearchParams({ new: undefined }, { replace: true })
  }, [asked])

  const add = (
    <Button onClick={() => setAdding(true)}>
      <PlusIcon data-icon="inline-start" />
      Add connection
    </Button>
  )
  const list = q.data?.connections ?? []
  const none = !!q.data && list.length === 0
  return (
    <>
      <PageHeader title="Connections" summary={<>The hosts that ferrybox fetches backups from, over ssh. <LearnMore slug="sync/connections" what="connections" /></>} actions={!none && add} />
      {q.error && <Failed title="Could not read the connections" error={q.error} />}
      {pulls.error && !q.error && <Failed title="Could not read the apps on them" error={pulls.error} />}
      {!q.data ? (
        q.error ? null : <Reading what="the list" />
      ) : list.length === 0 ? (
        <EmptyPage
          illustration="connections"
          title="Fetch backups from a host you already have"
          steps={["Add a connection: pick a host that you reach with ssh, or this Mac.", "Say which app to back up there, and what of it.", "ferrybox logs in with your own ssh and fetches it. Nothing is installed there."]}
          action={add}
          guide="sync/connections"
        />
      ) : (
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>Name</TableHead>
              <TableHead>Host</TableHead>
              <TableHead className="hidden md:table-cell">Apps</TableHead>
              <TableHead>Last run</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {list.map((c) => {
              const apps = pulls.data?.apps.filter((a) => a.connection === c.name) ?? []
              const last = newestRun(apps)
              // A newer run of another job must not hide one that fails.
              const bad = apps.flatMap((a) => a.jobs.filter((j) => needsALook(j, disabled.has(a.tenant)) && (trouble(j.schedule).late || trouble(j.schedule).failing || j.lastRun !== last))).length
              return (
                <TableRow key={c.name} {...rowLink(connectionPath(c.name))}>
                  <TableCell className="font-medium">
                    <Link href={connectionPath(c.name)} className="hover:underline">
                      {c.name}
                    </Link>
                  </TableCell>
                  <TableCell className="whitespace-normal">
                    <HostCell host={c.host} hosts={hosts.data} />
                  </TableCell>
                  <TableCell className="hidden whitespace-normal md:table-cell">
                    {!pulls.data
                      ? c.apps
                      : apps.length === 0
                        ? "None yet"
                        : apps.map((a, i) => (
                            <React.Fragment key={a.tenant}>
                              {i > 0 && ", "}
                              <Link href={appPath(a.tenant)} className="hover:underline">
                                {a.tenant}
                              </Link>
                            </React.Fragment>
                          ))}
                  </TableCell>
                  <TableCell className="whitespace-normal">
                    {last ? (
                      <span className="flex flex-wrap items-center gap-2">
                        <JobFlags job={{ lastRun: last }} />
                        <Link href={runPath(last.id)} className="text-muted-foreground hover:underline">
                          <When at={last.started} />
                        </Link>
                      </span>
                    ) : (
                      <span className="text-muted-foreground">Never</span>
                    )}
                    <Why text={last && runProblem(last)} />
                    {bad > 0 && <span className="mt-0.5 block text-xs text-status-down">{plural(bad, "job needs", "jobs need")} a look</span>}
                  </TableCell>
                </TableRow>
              )
            })}
          </TableBody>
        </Table>
      )}
      <Learn page="connections" count={list.length} />
      {adding && <AddConnectionDialog onClose={() => setAdding(false)} />}
    </>
  )
}

// SyncConnectionPage is one server's page (/sync/connections/:name): its
// host, and the apps and jobs pulled from it.
export function SyncConnectionPage({ name }: { name: string }) {
  const [open, setOpen] = React.useState<"app" | "remove">()
  const [schedule, setSchedule] = React.useState<PulledJob>()
  const [edit, setEdit] = React.useState<PulledJob>()
  const pollMs = open === "remove" ? watchMs : 30_000
  const q = useQuery<{ connections: Connection[] }>(pullKeys.connections, { pollMs })
  const pulls = useQuery<{ apps: PullApp[] }>(pullKeys.pulls, { pollMs })
  const hosts = useQuery<HostsResponse>("/v1/hosts")
  const c = q.data?.connections.find((x) => x.name === name)

  if (!q.data)
    return q.error ? (
      <Failed title={`Could not read ${name}`} error={q.error} />
    ) : <Reading what="it" />
  if (!c)
    return (
      <NotHere title={`No connection ${name}`} back="All connections" href={connectionsPath}>
        ferrybox has no connection with that name. It may have been removed.
      </NotHere>
    )

  const apps = pulls.data?.apps.filter((a) => a.connection === name) ?? []
  const jobs = apps.flatMap((app) => app.jobs.map((job) => ({ app, job })))
  const h = hosts.data?.hosts.find((x) => x.name === c.host && !x.shadowed)
  const last = newestRun(apps)
  return (
    <>
      <PageHeader
        title={c.name}
        actions={
          <>
            <Button variant="ghost" className="text-destructive" onClick={() => setOpen("remove")}>
              <Trash2Icon data-icon="inline-start" />
              Remove
            </Button>
            <Button onClick={() => setOpen("app")}>
              <PlusIcon data-icon="inline-start" />
              Back up an app
            </Button>
          </>
        }
      />
      {(q.error ?? pulls.error) && <Failed title="This may be out of date" error={q.error ?? pulls.error} />}
      <Facts
        items={[
          ["Host", <HostCell key="h" host={c.host} hosts={hosts.data} />],
          ["Last run", last ? <When key="l" at={last.started} /> : "Never"],
          ["Added", <When key="a" at={c.created} />],
        ]}
      />
      {h?.health.error && h.health.state !== "up" && <p className="text-muted-foreground">{sentence(h.health.error)}</p>}

      <Section title="Apps" plain>
        {!pulls.data ? (
          pulls.error ? null : <Reading what="the list" />
        ) : apps.length === 0 ? (
          <Nothing>Nothing is backed up from here yet. Choose Back up an app to say what to fetch.</Nothing>
        ) : (
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>App</TableHead>
                <TableHead>Runs as</TableHead>
                <TableHead className="text-right">Jobs</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {apps.map((a) => (
                <TableRow key={a.tenant} {...rowLink(appPath(a.tenant))}>
                  <TableCell className="font-medium">
                    <Link href={appPath(a.tenant)} className="hover:underline">
                      {a.tenant}
                    </Link>
                  </TableCell>
                  <TableCell className="break-all whitespace-normal">{runsAs(a)}</TableCell>
                  <TableCell className="text-right">{a.jobs.length === 0 ? "No job yet" : plural(a.jobs.length, "job")}</TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </Section>

      {jobs.length > 0 && (
        <Section title="Jobs" plain>
          <PullJobsTable jobs={jobs} showApp onSchedule={setSchedule} onEdit={setEdit} />
        </Section>
      )}
      {pulls.data && <Learn page="connection" count={Math.max(1, apps.length + jobs.length)} />}

      {open === "app" && <PullAppDialog connection={name} onClose={() => setOpen(undefined)} />}
      {open === "remove" && (
        <CommandDialog
          title={`Remove ${name}?`}
          description={
            apps.length > 0
              ? `First stop backing up ${apps.map((a) => a.tenant).join(", ")} from here, on each app's page. Until then ferrybox keeps the connection.`
              : "ferrybox forgets how to reach it. The host and all backups stay."
          }
          command={pullCommands.removeConnection(name)}
          onClose={() => setOpen(undefined)}
        />
      )}
      {schedule && <ScheduleDialog app={schedule.app.tenant} job={schedule.job.job} schedule={schedule.job.schedule} onClose={() => setSchedule(undefined)} />}
      {edit && <PullJobDialog app={edit.app} old={edit.job} onClose={() => setEdit(undefined)} />}
    </>
  )
}
