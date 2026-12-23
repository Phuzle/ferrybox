import * as React from "react"
import { PlusIcon, ServerIcon, Trash2Icon } from "lucide-react"

import { Field, Section } from "@/components/forward-sections"
import { HealthDot, healthLabel } from "@/components/health-dot"
import { JobFlags, PullJobsTable, type PulledJob } from "@/components/pull-bits"
import { AddConnectionDialog, CommandDialog, PullAppDialog, PullJobDialog, ScheduleDialog, watchMs } from "@/components/pull-dialogs"
import { LoadError, NotHere, PageTitle, When } from "@/components/sync-bits"
import { Button } from "@/components/ui/button"
import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty"
import { Skeleton } from "@/components/ui/skeleton"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import type { HostsResponse } from "@/lib/api"
import { plural } from "@/lib/format"
import { hostHref } from "@/lib/links"
import { connectionPath, connectionsPath, hostName, needsALook, pullCommands, pullKeys, runPath, runProblem, runsAs, trouble, type Connection, type PullApp, type Run } from "@/lib/pulls"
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
      {h && <HealthDot state={h.health.state} />}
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
  return (
    <div className="flex flex-col gap-6">
      <PageTitle title="Connections" summary="Servers that ferrybox logs in to and backs up from. Nothing is installed on them." actions={add} />
      {q.error && <LoadError title="Could not read the connections" error={q.error} />}
      {pulls.error && !q.error && <LoadError title="Could not read the apps on them" error={pulls.error} />}
      {!q.data ? (
        q.error ? null : <Skeleton className="h-40" />
      ) : list.length === 0 ? (
        <Empty className="border border-dashed">
          <EmptyHeader>
            <EmptyMedia variant="icon">
              <ServerIcon />
            </EmptyMedia>
            <EmptyTitle>No connections yet</EmptyTitle>
            <EmptyDescription>Add a host you already reach over ssh, or this Mac. ferrybox then fetches the backups by itself, on a schedule.</EmptyDescription>
          </EmptyHeader>
          <EmptyContent>{add}</EmptyContent>
        </Empty>
      ) : (
        <div className="rounded-lg border">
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
                          <Link href={runPath(last.id)} className="text-muted-foreground hover:underline" title={runProblem(last)}>
                            <When at={last.started} />
                          </Link>
                        </span>
                      ) : (
                        <span className="text-muted-foreground">Never</span>
                      )}
                      {bad > 0 && <span className="mt-0.5 block text-xs text-status-down">{plural(bad, "job needs", "jobs need")} a look</span>}
                    </TableCell>
                  </TableRow>
                )
              })}
            </TableBody>
          </Table>
        </div>
      )}
      {adding && <AddConnectionDialog onClose={() => setAdding(false)} />}
    </div>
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
      <LoadError title={`Could not read ${name}`} error={q.error} />
    ) : (
      <div className="flex flex-col gap-4">
        <Skeleton className="h-10 w-64" />
        <Skeleton className="h-48 w-full" />
      </div>
    )
  if (!c)
    return (
      <NotHere icon={ServerIcon} title={`No connection ${name}`} back="All connections" href={connectionsPath}>
        ferrybox has no connection with that name. It may have been removed.
      </NotHere>
    )

  const apps = pulls.data?.apps.filter((a) => a.connection === name) ?? []
  const jobs = apps.flatMap((app) => app.jobs.map((job) => ({ app, job })))
  const h = hosts.data?.hosts.find((x) => x.name === c.host && !x.shadowed)
  const last = newestRun(apps)
  return (
    <div className="flex max-w-5xl flex-col gap-8">
      <PageTitle
        title={c.name}
        summary={
          last ? (
            <>
              {hostName(c.host)} · last run <When at={last.started} />
            </>
          ) : (
            `${hostName(c.host)} · no run yet`
          )
        }
        actions={
          <>
            <Button onClick={() => setOpen("app")}>
              <PlusIcon data-icon="inline-start" />
              Back up an app
            </Button>
            <Button variant="outline" className="text-destructive" onClick={() => setOpen("remove")}>
              <Trash2Icon data-icon="inline-start" />
              Remove
            </Button>
          </>
        }
      />
      {(q.error ?? pulls.error) && <LoadError title="This may be out of date" error={q.error ?? pulls.error} />}
      <Section title="About">
        <Field label="Host">
          <HostCell host={c.host} hosts={hosts.data} />
        </Field>
        {h && (
          <Field label="Health">
            {healthLabel[h.health.state]}
            {h.health.error && <span className="text-muted-foreground"> · {h.health.error}</span>}
          </Field>
        )}
        <Field label="Added">
          <When at={c.created} />
        </Field>
      </Section>

      <Section title="Apps" plain>
        {!pulls.data ? (
          pulls.error ? null : <Skeleton className="h-24" />
        ) : apps.length === 0 ? (
          <p className="text-sm text-muted-foreground">Nothing is backed up from here yet.</p>
        ) : (
          <div className="rounded-lg border">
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
          </div>
        )}
      </Section>

      {jobs.length > 0 && (
        <Section title="Jobs" plain>
          <PullJobsTable jobs={jobs} showApp onSchedule={setSchedule} onEdit={setEdit} />
        </Section>
      )}

      {open === "app" && <PullAppDialog connection={name} onClose={() => setOpen(undefined)} />}
      {open === "remove" && (
        <CommandDialog
          title={`Remove ${name}?`}
          description={
            apps.length > 0
              ? `First stop backing up ${apps.map((a) => a.tenant).join(", ")} from here, on each app's page. Until then ferrybox keeps the connection.`
              : "ferrybox forgets how to reach this server. The host and all backups stay."
          }
          command={pullCommands.removeConnection(name)}
          onClose={() => setOpen(undefined)}
        />
      )}
      {schedule && <ScheduleDialog app={schedule.app.tenant} job={schedule.job.job} schedule={schedule.job.schedule} onClose={() => setSchedule(undefined)} />}
      {edit && <PullJobDialog app={edit.app} old={edit.job} onClose={() => setEdit(undefined)} />}
    </div>
  )
}
