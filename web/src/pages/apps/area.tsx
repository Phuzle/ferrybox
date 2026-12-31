// Which Apps page an address shows. App.tsx hands every /apps address here.

import type { Route } from "@/lib/nav"
import { AppPage } from "@/pages/apps/app"
import { CodePage } from "@/pages/apps/code-page"
import { DeploymentPage } from "@/pages/apps/deployment"
import { DomainsPage } from "@/pages/apps/domains"
import { HostForAppsPage, HostsForAppsPage } from "@/pages/apps/hosts"
import { AppsListPage } from "@/pages/apps/list"
import { NewAppPage } from "@/pages/apps/new"
import { PlanPage } from "@/pages/apps/plan"
import { RestorePage } from "@/pages/apps/restore"
import { ZonePage } from "@/pages/domains/zone"

export const isAppsRoute = (r: Route | undefined) => !!r && (r.page.path === "/apps" || r.page.path.startsWith("/apps/"))

export function AppsArea({ route }: { route: Route }) {
  const p = route.params
  switch (route.detail?.pattern) {
    case "/apps/hosts/:name":
      return <HostForAppsPage key={p.name} name={p.name} />
    case "/apps/domains/:zone":
      return <ZonePage key={p.zone} id={p.zone} />
    case "/apps/deployments/:id":
      return <DeploymentPage key={p.id} id={p.id} />
    case "/apps/:app/backups/restore":
      return <RestorePage key={p.app} app={p.app} />
    case "/apps/:app/:tab":
      return p.tab === "plan" ? <PlanPage key={p.app} app={p.app} /> : <AppPage key={p.app} app={p.app} tab={p.tab} />
    case "/apps/:app":
      return <AppPage key={p.app} app={p.app} />
  }
  switch (route.page.path) {
    case "/apps/new":
      return <NewAppPage />
    case "/apps/domains":
      return <DomainsPage />
    case "/apps/code":
      return <CodePage />
    case "/apps/hosts":
      return <HostsForAppsPage />
    default:
      return <AppsListPage />
  }
}
