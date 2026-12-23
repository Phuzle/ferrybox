// The pages that are not drawn yet: today's own, inside the new shell. Their
// colours are the shell's already; mockup.css gives them its type and spacing
// (.todays).

import type * as React from "react"

import type { HostsResponse, Status } from "@/lib/api"
import { hostsKeys } from "@/lib/hosts"
import { routeFor } from "@/lib/nav"
import { useQuery } from "@/lib/use-query"
import { AboutPage } from "@/pages/about"
import { ActivityPage } from "@/pages/activity"
import { AWSClusterPage } from "@/pages/aws-cluster"
import { ClustersPage } from "@/pages/aws-clusters"
import { AWSDatabasePage } from "@/pages/aws-database"
import { AWSDatabasesPage } from "@/pages/aws-databases"
import { AWSHistoryPage } from "@/pages/aws-history"
import { AWSProfilePage } from "@/pages/aws-profile"
import { AWSSessionsPage } from "@/pages/aws-sessions"
import { AWSSSOSessionPage } from "@/pages/aws-sso-session"
import { SettingsPage } from "@/pages/settings"
import { SSHForwardPage } from "@/pages/ssh-forward"
import { SyncConnectionPage, SyncConnectionsPage } from "@/pages/sync-connections"
import { SyncIntegrityPage } from "@/pages/sync-integrity"
import { SyncRunPage, SyncRunsPage } from "@/pages/sync-runs"
import { SyncSnapshotPage } from "@/pages/sync-snapshot"
import { SyncSnapshotsPage } from "@/pages/sync-snapshots"
import { SyncTaskPage, SyncTasksPage } from "@/pages/sync-tasks"

import { Quiet } from "./night/parts"
import { Bar, Crumbs } from "./night/shell"

const pages: Record<string, (p: Record<string, string>) => React.ReactNode> = {
  "/tunnels/:id": (p) => <SSHForwardPage id={p.id} />,
  "/sync/connections": () => <SyncConnectionsPage />,
  "/sync/connections/:name": (p) => <SyncConnectionPage name={p.name} />,
  "/sync/runs": () => <SyncRunsPage />,
  "/sync/runs/:id": (p) => <SyncRunPage id={p.id} />,
  "/sync/snapshots": () => <SyncSnapshotsPage />,
  "/sync/snapshots/:tag": (p) => <SyncSnapshotPage tag={p.tag} />,
  "/sync/tasks": () => <SyncTasksPage />,
  "/sync/tasks/:id": (p) => <SyncTaskPage id={p.id} />,
  "/sync/integrity": () => <SyncIntegrityPage />,
  "/aws/sso/:name": (p) => <AWSSSOSessionPage name={p.name} />,
  "/aws/sessions": () => <AWSSessionsPage />,
  "/aws/sessions/:profile": (p) => <AWSProfilePage profile={p.profile} />,
  "/aws/databases": () => <AWSDatabasesPage />,
  "/aws/databases/:id": (p) => <AWSDatabasePage id={p.id} />,
  "/aws/clusters": () => <ClustersPage path="/aws/clusters" />,
  "/aws/clusters/:name": (p) => <AWSClusterPage name={p.name} />,
  "/aws/contexts": () => <ClustersPage path="/aws/contexts" />,
  "/aws/history": () => <AWSHistoryPage />,
  "/activity": () => <ActivityPage />,
}

export function TodaysPage({ path }: { path: string }) {
  const status = useQuery<Status>("/v1/status", { pollMs: 30_000 })
  // The sidebar's count; read here too, for the pages that look a host up.
  useQuery<HostsResponse>(hostsKeys.list, { pollMs: 15_000 })
  const route = routeFor(path)
  const page = route && pages[route.detail?.pattern ?? route.page.path]
  return (
    <>
      <Bar><Crumbs /></Bar>
      <main id="content" tabIndex={-1} className="todays arrive mx-auto flex w-full max-w-[72rem] flex-1 flex-col px-4 py-6 outline-none lg:px-10 lg:py-9">
        {page ? page(route.params) : route?.page.parent === "/settings" ? <SettingsPage status={status} path={path} /> : path === "/about" ? <AboutPage status={status} /> : <Quiet>Nothing here</Quiet>}
      </main>
    </>
  )
}
