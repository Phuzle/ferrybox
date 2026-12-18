import * as React from "react"
import { RefreshCwIcon, UnplugIcon } from "lucide-react"

import { AppSidebar } from "@/components/app-sidebar"
import {
  Breadcrumb,
  BreadcrumbItem,
  BreadcrumbList,
  BreadcrumbPage,
  BreadcrumbSeparator,
} from "@/components/ui/breadcrumb"
import { Button } from "@/components/ui/button"
import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty"
import { Separator } from "@/components/ui/separator"
import { SidebarInset, SidebarProvider, SidebarTrigger } from "@/components/ui/sidebar"
import { Spinner } from "@/components/ui/spinner"
import { api, setSignedOutHandler, type SessionInfo } from "@/lib/api"
import { pageFor } from "@/lib/nav"
import { needsFrom } from "@/lib/needs"
import { usePath } from "@/lib/router"
import { usePoll } from "@/lib/use-poll"
import { HomePage } from "@/pages/home"
import { LoginPage } from "@/pages/login"
import { PlaceholderPage } from "@/pages/placeholder"

export function App() {
  const [session, setSession] = React.useState<SessionInfo>()
  const [error, setError] = React.useState<string>()

  const load = React.useCallback(() => {
    api.session().then(
      (s) => {
        setSession(s)
        setError(undefined)
      },
      (e: Error) => setError(e.message)
    )
  }, [])

  React.useEffect(() => {
    load()
    setSignedOutHandler(() => setSession((s) => (s ? { ...s, authenticated: false } : s)))
  }, [load])

  if (!session) {
    return (
      <div className="flex min-h-svh items-center justify-center p-6">
        {error ? (
          <Empty>
            <EmptyHeader>
              <EmptyMedia variant="icon">
                <UnplugIcon />
              </EmptyMedia>
              <EmptyTitle>The daemon is not answering</EmptyTitle>
              <EmptyDescription>{error} Start it with ferrybox serve, or check ferrybox status.</EmptyDescription>
            </EmptyHeader>
            <EmptyContent>
              <Button variant="outline" onClick={load}>
                <RefreshCwIcon data-icon="inline-start" />
                Try again
              </Button>
            </EmptyContent>
          </Empty>
        ) : (
          <Spinner className="size-6" />
        )}
      </div>
    )
  }
  if (!session.authenticated) {
    return (
      <LoginPage
        passwordSet={session.password_set}
        onSignedIn={() => setSession({ authenticated: true, password_set: true })}
        onRecheck={load}
      />
    )
  }
  return (
    <Dashboard
      onSignOut={() => {
        api.logout().finally(() => setSession({ authenticated: false, password_set: true }))
      }}
    />
  )
}

function Dashboard({ onSignOut }: { onSignOut: () => void }) {
  const path = usePath()
  const page = pageFor(path)
  const status = usePoll(api.status, 30_000)
  const hosts = usePoll(api.hosts, 15_000)
  const needs = React.useMemo(() => needsFrom(hosts.data), [hosts.data])

  const badges: Record<string, React.ReactNode> = {}
  if (needs.length > 0) badges["/"] = needs.length
  if (hosts.data) badges["/ssh/hosts"] = hosts.data.hosts.length

  React.useEffect(() => {
    document.title = page && page.path !== "/" ? `${page.title} · ferrybox` : "ferrybox"
  }, [page])

  return (
    <SidebarProvider>
      <AppSidebar current={page?.path ?? ""} badges={badges} status={status} onSignOut={onSignOut} />
      <SidebarInset>
        <header className="flex h-16 shrink-0 items-center gap-2">
          <div className="flex items-center gap-2 px-4">
            <SidebarTrigger className="-ml-1" />
            <Separator orientation="vertical" className="mr-2 data-[orientation=vertical]:h-4" />
            <Breadcrumb>
              <BreadcrumbList>
                {page?.section && (
                  <>
                    <BreadcrumbItem className="hidden md:block">{page.section}</BreadcrumbItem>
                    <BreadcrumbSeparator className="hidden md:block" />
                  </>
                )}
                <BreadcrumbItem>
                  <BreadcrumbPage>{page?.title ?? "Not found"}</BreadcrumbPage>
                </BreadcrumbItem>
              </BreadcrumbList>
            </Breadcrumb>
          </div>
        </header>
        <main className="flex flex-1 flex-col gap-4 p-4 pt-0 md:px-8">
          {!page ? (
            <Empty className="flex-1">
              <EmptyHeader>
                <EmptyTitle>Nothing here</EmptyTitle>
                <EmptyDescription>There is no dashboard page at {path}.</EmptyDescription>
              </EmptyHeader>
            </Empty>
          ) : page.path === "/" ? (
            <HomePage hosts={hosts} needs={needs} />
          ) : (
            <PlaceholderPage page={page} />
          )}
        </main>
      </SidebarInset>
    </SidebarProvider>
  )
}

export default App
