import * as React from "react"
import { RefreshCwIcon, UnplugIcon } from "lucide-react"

import { toast } from "sonner"

import { AppSidebar } from "@/components/app-sidebar"
import { NotificationBell, notificationTitle } from "@/components/notification-bell"
import {
  Breadcrumb,
  BreadcrumbItem,
  BreadcrumbList,
  BreadcrumbPage,
  BreadcrumbSeparator,
} from "@/components/ui/breadcrumb"
import { Button } from "@/components/ui/button"
import {
  Empty,
  EmptyContent,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "@/components/ui/empty"
import { Separator } from "@/components/ui/separator"
import {
  SidebarInset,
  SidebarProvider,
  SidebarTrigger,
} from "@/components/ui/sidebar"
import { Toaster } from "@/components/ui/sonner"
import { Spinner } from "@/components/ui/spinner"
import { api, setSignedOutHandler, type Notification, type SessionInfo } from "@/lib/api"
import { keysApi } from "@/lib/keys-api"
import { appTitle } from "@/lib/namespace"
import { pageFor } from "@/lib/nav"
import { needsFrom } from "@/lib/needs"
import { NotificationsProvider, useNotifications } from "@/lib/notifications"
import { navigate, usePath } from "@/lib/router"
import { usePoll } from "@/lib/use-poll"
import { HomePage, visible } from "@/pages/home"
import { HostsPage } from "@/pages/hosts"
import { KeysPage } from "@/pages/keys"
import { LoginPage } from "@/pages/login"
import { AWSSessionsPage } from "@/pages/aws-sessions"
import { PlaceholderPage } from "@/pages/placeholder"
import { SettingsPage } from "@/pages/settings"
import { AWSDatabasesPage } from "@/pages/aws-databases"

// showToast puts a notification that just arrived on the stream on screen.
// One toast per notification id: a folded repeat replaces it.
function showToast(n: Notification) {
  if (n.dismissed) return
  const show = { error: toast.error, warning: toast.warning, success: toast.success, info: toast.info }[n.severity] ?? toast
  show(notificationTitle(n), {
    id: n.id,
    description: n.body,
    action: n.link ? { label: "Open", onClick: () => navigate(n.link!) } : undefined,
  })
}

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
    setSignedOutHandler(() =>
      setSession((s) => (s ? { ...s, authenticated: false } : s))
    )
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
              <EmptyDescription>
                {error} Start it with ferrybox serve, or check ferrybox status.
              </EmptyDescription>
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
        onSignedIn={() =>
          setSession({ authenticated: true, password_set: true })
        }
        onRecheck={load}
      />
    )
  }
  return (
    <NotificationsProvider onEvent={showToast}>
      <Dashboard
        onSignOut={() => {
          api
            .logout()
            .finally(() =>
              setSession({ authenticated: false, password_set: true })
            )
        }}
      />
    </NotificationsProvider>
  )
}

function Dashboard({ onSignOut }: { onSignOut: () => void }) {
  const path = usePath()
  const page = pageFor(path)
  const status = usePoll(api.status, 30_000)
  const hosts = usePoll(api.hosts, 15_000)
  const aws = usePoll(api.awsStatus, 60_000)
  const prompts = usePoll(keysApi.prompts, 10_000)
  // A sign-in's countdown moves on between polls.
  const [now, setNow] = React.useState(() => Date.now())
  React.useEffect(() => {
    const id = window.setInterval(() => setNow(Date.now()), 30_000)
    return () => window.clearInterval(id)
  }, [])
  const needs = React.useMemo(
    () => needsFrom({ hosts: hosts.data, aws: aws.data, prompts: prompts.data?.prompts, now }),
    [hosts.data, aws.data, prompts.data, now]
  )
  const [bellOpen, setBellOpen] = React.useState(false)
  // A host went down or came back, a sign-in runs out, ssh asks for a
  // password: show it now, not at the next poll.
  const { last } = useNotifications()
  const refreshHosts = hosts.refresh
  const refreshAWS = aws.refresh
  const refreshPrompts = prompts.refresh
  React.useEffect(() => {
    if (last?.kind.startsWith("host.")) refreshHosts()
    if (last?.kind.startsWith("aws.session.")) refreshAWS()
    if (last?.kind === "prompt.waiting" || last?.kind.startsWith("key.")) refreshPrompts()
  }, [last, refreshHosts, refreshAWS, refreshPrompts])

  const badges: Record<string, React.ReactNode> = {}
  if (needs.length > 0) badges["/"] = needs.length
  if (hosts.data) badges["/ssh/hosts"] = visible(hosts.data).length

  const title = appTitle(status.data?.namespace)
  React.useEffect(() => {
    document.title =
      page && page.path !== "/" ? `${page.title} · ${title}` : title
  }, [page, title])

  return (
    <>
    {/* The bell's sheet opens on the right with its buttons at the bottom:
        while it is open, toasts go bottom left (on a phone, where they are
        full width, above the buttons). Outside the sidebar's wrapper, so
        they stay above the sheet's overlay. */}
    <Toaster
      position={bellOpen ? "bottom-left" : "bottom-right"}
      mobileOffset={bellOpen ? { bottom: 80 } : undefined}
    />
    <SidebarProvider>
      <AppSidebar
        current={page?.path ?? ""}
        badges={badges}
        status={status}
        onSignOut={onSignOut}
      />
      <SidebarInset className="min-w-0">
        <header className="flex h-16 shrink-0 items-center gap-2 pr-4">
          <div className="flex flex-1 items-center gap-2 px-4">
            <SidebarTrigger className="-ml-1" />
            <Separator
              orientation="vertical"
              className="mr-2 data-[orientation=vertical]:h-4"
            />
            <Breadcrumb>
              <BreadcrumbList>
                {page?.section && page.section !== page.title && (
                  <>
                    <BreadcrumbItem className="hidden md:block">
                      {page.section}
                    </BreadcrumbItem>
                    <BreadcrumbSeparator className="hidden md:block" />
                  </>
                )}
                <BreadcrumbItem>
                  <BreadcrumbPage>{page?.title ?? "Not found"}</BreadcrumbPage>
                </BreadcrumbItem>
              </BreadcrumbList>
            </Breadcrumb>
          </div>
          <NotificationBell open={bellOpen} onOpenChange={setBellOpen} />
        </header>
        <div className="flex flex-1 flex-col gap-4 p-4 pt-0 md:px-8">
          {!page ? (
            <Empty className="flex-1">
              <EmptyHeader>
                <EmptyTitle>Nothing here</EmptyTitle>
                <EmptyDescription>
                  There is no dashboard page at {path}.
                </EmptyDescription>
              </EmptyHeader>
            </Empty>
          ) : page.path === "/" ? (
            <HomePage
              hosts={hosts}
              aws={aws}
              prompts={prompts}
              needs={needs}
              onOpenNotifications={() => setBellOpen(true)}
            />
          ) : page.path === "/ssh/hosts" ? (
            <HostsPage hosts={hosts} />
          ) : page.path === "/keys" ? (
            <KeysPage hosts={hosts} prompts={prompts} />
          ) : page.path === "/aws/sessions" ? (
            <AWSSessionsPage />
          ) : page.path === "/settings" ? (
            <SettingsPage status={status} />
          ) : page.path === "/aws/databases" ? (
            <AWSDatabasesPage />
          ) : (
            <PlaceholderPage page={page} />
          )}
        </div>
      </SidebarInset>
    </SidebarProvider>
    </>
  )
}

export default App
