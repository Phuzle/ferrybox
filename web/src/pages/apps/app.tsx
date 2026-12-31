// One app (/apps/:app and /apps/:app/:tab). An app has environments
// (?env=staging); the switch shows only once there is a second one.

import { CircleAlertIcon, ExternalLinkIcon, UnplugIcon } from "lucide-react"

import { Failed, PageHeader, Reading } from "@/components/page"
import { NavTabs } from "@/components/nav-tabs"
import { Segments } from "@/components/segments"
import { Alert, AlertAction, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { ApiError } from "@/lib/api"
import { Link, setSearchParams, usePath, useSearchParam } from "@/lib/router"
import { useQuery } from "@/lib/use-query"
import { appPath, appsKeys, deploymentPath, domainHref, hostForAppsPath, type App, type Environment } from "@/pages/apps/api"
import { AppBackups } from "@/pages/apps/backups"
import { Beta, DeployState, link, TryAgain, useAppsHosts } from "@/pages/apps/bits"
import { AppDomains } from "@/pages/apps/app-domains"
import { AppLogs } from "@/pages/apps/logs"
import { Overview } from "@/pages/apps/overview"
import { AppSettings } from "@/pages/apps/settings"
import { AppVariables } from "@/pages/apps/variables"
import { Versions } from "@/pages/apps/versions"
import { deploymentWhy, envState } from "@/pages/apps/words"

export const appTabs: { id: string; name: string }[] = [
  { id: "", name: "Overview" },
  { id: "versions", name: "Versions" },
  { id: "logs", name: "Logs" },
  { id: "variables", name: "Variables" },
  { id: "domains", name: "Domains" },
  { id: "backups", name: "Backups" },
  { id: "settings", name: "Settings" },
]

// envOf is the environment the address asks for, else production, else the first.
export const envOf = (a: App, name?: string): Environment | undefined => a.environments.find((e) => e.name === (name ?? "production")) ?? a.environments.find((e) => e.name === "production") ?? a.environments[0]

export function AppPage({ app, tab = "" }: { app: string; tab?: string }) {
  const path = usePath()
  const q = useQuery<App>(appsKeys.app(app), { pollMs: 30_000 })
  const hosts = useAppsHosts()
  const env = useSearchParam("env")
  const a = q.data
  if (q.error && !a)
    return (
      <>
        <PageHeader title={app} badges={<Beta />} />
        {q.error instanceof ApiError && q.error.status === 404 ? (
          <p className="text-muted-foreground">
            There is no app called {app}.{" "}
            <Link href="/apps" className="underline underline-offset-4">
              All apps
            </Link>
          </p>
        ) : (
          <Failed title={`Could not read ${app}`} error={q.error} onRetry={() => void q.refresh()} />
        )}
      </>
    )
  if (!a)
    return (
      <>
        <PageHeader title={app} badges={<Beta />} />
        <Reading what="the app" />
      </>
    )
  const e = envOf(a, env)
  if (!e)
    return (
      <>
        <PageHeader title={a.name} badges={<Beta />} />
        <p className="text-muted-foreground">This app has no environment.</p>
      </>
    )
  const host = e.hosts[0]?.host ?? ""
  const away = hosts.data?.hosts.find((h) => h.host === host)?.unreachable
  const url = e.domains.find((d) => !d.redirect_to)
  const dep = e.deployment
  const s = envState(e)
  return (
    <>
      <PageHeader
        title={a.name}
        badges={
          <>
            <DeployState state={s} />
            <Beta />
          </>
        }
        summary={
          <>
            {a.title && a.title !== a.name ? `${a.title}, on ` : "On "}
            <Link href={hostForAppsPath(host)} className={link}>
              {host}
            </Link>
          </>
        }
        actions={
          url && (
            <Button variant="outline" asChild>
              <a href={domainHref(url)} target="_blank" rel="noreferrer">
                <ExternalLinkIcon data-icon="inline-start" />
                Open
              </a>
            </Button>
          )
        }
      />
      {away && (
        <Alert>
          <UnplugIcon />
          <AlertTitle>{host} does not answer</AlertTitle>
          <AlertDescription>{away} The app goes on running there; ferrybox reads its state when the host answers again.</AlertDescription>
          <AlertAction>
            <TryAgain host={host} />
          </AlertAction>
        </Alert>
      )}
      {dep && (dep.state === "unknown" || dep.state === "broken" || dep.state === "went_back") && (
        <Alert>
          <CircleAlertIcon />
          <AlertTitle>{dep.state === "unknown" ? "Not known how the last deployment ended" : dep.state === "broken" ? "The last deployment broke and could not go back" : `The last deployment went back to version ${dep.from}`}</AlertTitle>
          <AlertDescription>
            {deploymentWhy(dep)}{" "}
            <Link href={deploymentPath(dep.id)} className="underline underline-offset-4">
              See the deployment
            </Link>
          </AlertDescription>
        </Alert>
      )}
      {a.environments.length > 1 && (
        <Segments label="Environment" value={e.name} options={a.environments.map((x) => ({ id: x.name, name: x.name[0].toUpperCase() + x.name.slice(1) }))} onPick={(v) => setSearchParams({ env: v === "production" ? undefined : v })} />
      )}
      <NavTabs label={a.name} path={path} tabs={appTabs.map((t) => ({ label: t.name, href: appPath(a.name, t.id || undefined, e.name), end: t.id === "" }))} />
      {tab === "" && <Overview a={a} e={e} />}
      {tab === "versions" && <Versions a={a} e={e} />}
      {tab === "logs" && <AppLogs a={a} e={e} />}
      {tab === "variables" && <AppVariables a={a} e={e} />}
      {tab === "domains" && <AppDomains a={a} e={e} />}
      {tab === "backups" && <AppBackups a={a} e={e} />}
      {tab === "settings" && <AppSettings a={a} e={e} />}
      {!appTabs.some((t) => t.id === tab) && <p className="text-muted-foreground">This app has no page called {tab}.</p>}
    </>
  )
}
