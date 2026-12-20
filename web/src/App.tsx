import * as React from "react"
import {
  BellIcon,
  LockIcon,
  MoonIcon,
  PanelLeftIcon,
  RefreshCwIcon,
  SunIcon,
  UnplugIcon,
} from "lucide-react"

import { toast } from "sonner"

import { AppSidebar } from "@/components/app-sidebar"
import { CommandBox, useCommandShortcut } from "@/components/command-box"
import { CommandHint, InFlight, refreshPage, RefreshButton } from "@/components/header-actions"
import { NotificationBell, notificationTitle } from "@/components/notification-bell"
import { Breadcrumbs, crumbsFor } from "@/components/page-breadcrumbs"
import { useTheme } from "@/components/theme-provider"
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
  useSidebar,
} from "@/components/ui/sidebar"
import { Toaster } from "@/components/ui/sonner"
import { Spinner } from "@/components/ui/spinner"
import { api, setSignedOutHandler, type AWSStatus, type Notification, type SessionInfo } from "@/lib/api"
import type { CommandItem } from "@/lib/commands"
import { keysApi } from "@/lib/keys-api"
import { appTitle } from "@/lib/namespace"
import { routeFor } from "@/lib/nav"
import { needsFrom } from "@/lib/needs"
import { NotificationsProvider, useNotifications } from "@/lib/notifications"
import { queryCache } from "@/lib/query"
import { changeInvalidations, invalidationsFor } from "@/lib/query-events"
import { navigate, usePath, useSearch } from "@/lib/router"
import { usePoll } from "@/lib/use-poll"
import { useQuery } from "@/lib/use-query"
import { HomePage, visible } from "@/pages/home"
import { HostsPage } from "@/pages/hosts"
import { KeysPage } from "@/pages/keys"
import { KeyPage } from "@/pages/key"
import { LoginPage } from "@/pages/login"
import { AWSSessionsPage } from "@/pages/aws-sessions"
import { PlaceholderPage } from "@/pages/placeholder"
import { SettingsPage } from "@/pages/settings"
import { AWSDatabasesPage } from "@/pages/aws-databases"
import { AWSDatabasePage } from "@/pages/aws-database"
import { AWSSSOPage } from "@/pages/aws-sso"
import { AWSSSOSessionPage } from "@/pages/aws-sso-session"
import { AWSProfilePage } from "@/pages/aws-profile"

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
    <NotificationsProvider onEvent={showToast} onChange={(c) => queryCache.invalidate(changeInvalidations(c))}>
      <Dashboard
        onSignOut={() => {
          api.logout().finally(() => {
            queryCache.clear()
            setSession({ authenticated: false, password_set: true })
          })
        }}
      />
    </NotificationsProvider>
  )
}

// The sidebar's open state on a wide screen is kept in the stock shadcn
// cookie (convention 5); the provider writes it, this reads it back.
function sidebarOpenAtStart() {
  return !document.cookie.split(";").some((c) => c.trim() === "sidebar_state=false")
}

function Dashboard({ onSignOut }: { onSignOut: () => void }) {
  const path = usePath()
  const search = useSearch()
  const route = routeFor(path)
  const page = route?.page
  const status = usePoll(api.status, 30_000)
  const hosts = usePoll(api.hosts, 15_000)
  const aws = useQuery<AWSStatus>("/v1/aws/status", { pollMs: 60_000 })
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
  // Data in the query cache is invalidated by the event's kind; pages
  // still on usePoll are asked again by hand.
  const { last } = useNotifications()
  const refreshHosts = hosts.refresh
  const refreshPrompts = prompts.refresh
  React.useEffect(() => {
    if (!last) return
    queryCache.invalidate(invalidationsFor(last.kind))
    if (last.kind.startsWith("host.")) refreshHosts()
    if (last.kind === "prompt.waiting" || last.kind.startsWith("key.")) refreshPrompts()
  }, [last, refreshHosts, refreshPrompts])
  const [commandOpen, setCommandOpen] = React.useState(false)
  useCommandShortcut(() => setCommandOpen((o) => !o))

  const badges: Record<string, React.ReactNode> = {}
  if (needs.length > 0) badges["/"] = needs.length
  if (hosts.data) badges["/ssh/hosts"] = visible(hosts.data).length

  const title = appTitle(status.data?.namespace)
  const crumbs = crumbsFor(route, search)
  const pageTitle = route?.detail
    ? `${route.detail.title(route.params)} · ${route.page.title}`
    : page && page.path !== "/"
      ? page.title
      : ""
  React.useEffect(() => {
    document.title = pageTitle ? `${pageTitle} · ${title}` : title
  }, [pageTitle, title])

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
    <SidebarProvider defaultOpen={sidebarOpenAtStart()}>
      <ShellCommandBox
        open={commandOpen}
        onOpenChange={setCommandOpen}
        onOpenNotifications={() => setBellOpen(true)}
        onSignOut={onSignOut}
      />
      <AppSidebar
        current={page?.path ?? ""}
        badges={badges}
        status={status}
        onSignOut={onSignOut}
      />
      <SidebarInset className="min-w-0">
        <header className="flex h-16 shrink-0 items-center gap-2 pr-4">
          <div className="flex min-w-0 flex-1 items-center gap-2 px-4">
            <SidebarTrigger className="-ml-1" />
            <Separator
              orientation="vertical"
              className="mr-2 data-[orientation=vertical]:h-4"
            />
            <Breadcrumbs crumbs={crumbs} />
          </div>
          <div className="flex items-center gap-1">
            <CommandHint onOpen={() => setCommandOpen(true)} />
            <InFlight />
            <RefreshButton />
            <NotificationBell open={bellOpen} onOpenChange={setBellOpen} />
          </div>
        </header>
        <div className="flex flex-1 flex-col gap-4 p-4 pt-0 md:px-8">
          {route?.detail?.pattern === "/aws/databases/:id" ? (
            <AWSDatabasePage key={route.params.id} id={route.params.id} />
          ) : route?.detail?.pattern === "/aws/sso/:name" ? (
            <AWSSSOSessionPage key={route.params.name} name={route.params.name} />
          ) : route?.detail?.pattern === "/aws/sessions/:profile" ? (
            <AWSProfilePage key={route.params.profile} profile={route.params.profile} />
          ) : route?.detail?.pattern === "/keys/:id" ? (
            <KeyPage key={route.params.id} id={route.params.id} hosts={hosts} prompts={prompts} />
          ) : !page || route?.detail ? (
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
          ) : page.path === "/aws/sso" ? (
            <AWSSSOPage />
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

// ShellCommandBox is the command box with the shell's own actions; inside
// the sidebar's provider, which one of them toggles.
function ShellCommandBox({
  open,
  onOpenChange,
  onOpenNotifications,
  onSignOut,
}: {
  open: boolean
  onOpenChange: (open: boolean) => void
  onOpenNotifications: () => void
  onSignOut: () => void
}) {
  const { toggleSidebar } = useSidebar()
  const { theme, setTheme } = useTheme()
  const dark =
    theme === "dark" ||
    (theme === "system" && window.matchMedia("(prefers-color-scheme: dark)").matches)
  const actions = React.useMemo<CommandItem[]>(
    () => [
      { id: "act:refresh", group: "Actions", label: "Refresh this page", icon: RefreshCwIcon, keywords: ["reload"], run: () => void refreshPage() },
      { id: "act:notifications", group: "Actions", label: "Open notifications", icon: BellIcon, keywords: ["bell", "alerts"], run: onOpenNotifications },
      { id: "act:sidebar", group: "Actions", label: "Toggle the sidebar", icon: PanelLeftIcon, keywords: ["collapse", "expand"], run: toggleSidebar },
      {
        id: "act:theme",
        group: "Actions",
        label: dark ? "Light mode" : "Dark mode",
        icon: dark ? SunIcon : MoonIcon,
        keywords: ["theme", "appearance"],
        run: () => setTheme(dark ? "light" : "dark"),
      },
      { id: "act:lock", group: "Actions", label: "Lock dashboard", icon: LockIcon, keywords: ["sign out", "log out"], run: onSignOut },
    ],
    [dark, onOpenNotifications, onSignOut, setTheme, toggleSidebar]
  )
  return <CommandBox open={open} onOpenChange={onOpenChange} actions={actions} />
}

export default App
