import * as React from "react"
import {
  ActivityIcon,
  BellIcon,
  BookOpenIcon,
  CheckCheckIcon,
  CircleArrowUpIcon,
  KeyboardIcon,
  LockIcon,
  MoonIcon,
  PanelLeftIcon,
  RefreshCwIcon,
  SunIcon,
  TerminalIcon,
  UnplugIcon,
} from "lucide-react"

import { toast } from "sonner"

import { ActivityButton } from "@/components/activity"
import { AppSidebar, AppSidebarProvider, AppSidebarTrigger } from "@/components/app-sidebar"
import { CommandBox, useCommandShortcut } from "@/components/command-box"
import { GuideButton, GuidePanel } from "@/components/guide-panel"
import { CommandHint, InFlight } from "@/components/header-actions"
import { NotificationBell, notificationTitle } from "@/components/notification-bell"
import { Breadcrumbs, crumbsFor } from "@/components/page-breadcrumbs"
import { Cli } from "@/components/page"
import { Shortcuts } from "@/components/shortcuts"
import { TerminalButton, TerminalDock, useDockCovers, useToastPlace } from "@/components/terminal-dock"
import { useTheme } from "@/components/theme-provider"
import { UpgradeButton, UpgradeDialog, useReloadOnUpdate } from "@/components/upgrade-dialog"
import { Button } from "@/components/ui/button"
import {
  Empty,
  EmptyContent,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "@/components/ui/empty"
import {
  SidebarInset,
  useSidebar,
} from "@/components/ui/sidebar"
import { Toaster } from "@/components/ui/sonner"
import { Spinner } from "@/components/ui/spinner"
import { runAction } from "@/lib/actions"
import {
  api,
  setSignedOutHandler,
  type AWSStatus,
  type HostsResponse,
  type Notification,
  type SessionInfo,
  type Status,
} from "@/lib/api"
import { commandBoxHeld, onCommandBoxHold, type CommandItem } from "@/lib/commands"
import { allGuides, openGuide } from "@/lib/guides"
import { hostsKeys } from "@/lib/hosts"
import type { Prompt } from "@/lib/keys-api"
import { notificationPage } from "@/lib/links"
import { appTitle, releaseNamespace } from "@/lib/namespace"
import { alertCount } from "@/lib/alerts"
import { monitorKeys, type MonitorList } from "@/lib/monitor"
import { useAlertList } from "@/lib/use-alerts"
import { pageTitle as titleFor, redirectFor, routeFor } from "@/lib/nav"
import { needsFrom } from "@/lib/needs"
import { NotificationsProvider, useNotifications } from "@/lib/notifications"
import { queryCache } from "@/lib/query"
import { changeInvalidations, invalidationsFor } from "@/lib/query-events"
import { navigate, usePath, useSearch } from "@/lib/router"
import { statusUpdate, v, type UpdateInfo } from "@/lib/update"
import { pullKeys, type PullApp, type Schedule } from "@/lib/pulls"
import { keysText, openShortcuts, useSingleKeys } from "@/lib/shortcuts"
import { syncKeys, type SyncApps } from "@/lib/sync"
import { terminals, useTerminals } from "@/lib/terminals"
import { placeIn } from "@/lib/docker-place"
import { placesKey, type PlaceList } from "@/lib/docker-places"
import { useQuery } from "@/lib/use-query"
import { cn } from "@/lib/utils"
import { HomePage } from "@/pages/home"
import { visible } from "@/lib/overview"
import type { Forward } from "@/lib/aws-databases"
import { forwardsKeys } from "@/lib/forwards"
import { HostPage } from "@/pages/host"
import { HostsPage } from "@/pages/hosts"
import { ServerSetupPage } from "@/pages/server-setup"
import { SSHForwardPage } from "@/pages/ssh-forward"
import { SSHForwardsPage } from "@/pages/ssh-forwards"
import { KeysPage } from "@/pages/keys"
import { KeyPage } from "@/pages/key"
import { LoginPage } from "@/pages/login"
import { PlaceholderPage } from "@/pages/placeholder"
import { SettingsPage } from "@/pages/settings"
import { openUpdates } from "@/pages/settings-updates"
import { AWSDatabasesPage } from "@/pages/aws-databases"
import { AWSDatabasePage } from "@/pages/aws-database"
import { ClustersPage } from "@/pages/aws-clusters"
import { AlertPage } from "@/pages/alerts/alert"
import { AlertsPage } from "@/pages/alerts/page"
import { DockerArea } from "@/pages/docker/area"
import { DockerCleanupPage } from "@/pages/docker/cleanup"
import { ColimaPage } from "@/pages/docker/colima"
import { ContainerPage } from "@/pages/docker/container"
import { ContainersPage } from "@/pages/docker/containers"
import { DockerOverviewPage } from "@/pages/docker/overview"
import { DockerRulePage } from "@/pages/docker/rule"
import { DockerRulesPage } from "@/pages/docker/rules"
import { AWSClusterPage } from "@/pages/aws-cluster"
import { AWSSSOPage } from "@/pages/aws-sso"
import { AWSHistoryPage } from "@/pages/aws-history"
import { AWSSSOSessionPage } from "@/pages/aws-sso-session"
import { AWSProfilePage } from "@/pages/aws-profile"
import { AWSProfilesPage } from "@/pages/aws-profiles"
import { SyncStoragePage } from "@/pages/sync-storage"
import { SyncTestPage, SyncTestsPage } from "@/pages/sync-tests"
import { SyncNewPage } from "@/pages/sync-new"
import { TimelinePage } from "@/pages/timeline"
import { SyncRestorePage } from "@/pages/sync-restore"
import { SyncAppPage } from "@/pages/sync-app"
import { SyncAppsPage } from "@/pages/sync-apps"
import { SyncConnectionPage, SyncConnectionsPage } from "@/pages/sync-connections"
import { SyncIntegrityPage } from "@/pages/sync-integrity"
import { SyncRunPage, SyncRunsPage } from "@/pages/sync-runs"
import { SyncSnapshotPage } from "@/pages/sync-snapshot"
import { SyncSnapshotsPage } from "@/pages/sync-snapshots"
import { SyncTaskPage, SyncTasksPage } from "@/pages/sync-tasks"
import { ActivityPage } from "@/pages/activity"
import { AppsArea, isAppsRoute } from "@/pages/apps/area"

// showToast puts a notification that just arrived on the stream on screen.
// One toast per notification id: a folded repeat replaces it.
function showToast(n: Notification) {
  if (n.dismissed) return
  const show = { error: toast.error, warning: toast.warning, success: toast.success, info: toast.info }[n.severity] ?? toast
  show(notificationTitle(n), {
    id: n.id,
    description: n.body,
    action: { label: "Open", onClick: () => navigate(notificationPage(n)) },
  })
}

export function App() {
  const [session, setSession] = React.useState<SessionInfo>()
  const [error, setError] = React.useState<string>()
  // The bell's panel is open: toasts move out of its way (see Toaster).
  const [bellOpen, setBellOpen] = React.useState(false)

  const load = React.useCallback(() => {
    return api.session().then(
      (s) => {
        setSession(s)
        setError(undefined)
        return s
      },
      (e: Error) => {
        setError(e.message)
        throw e
      }
    )
  }, [])

  // recheck is the "Try again" / "Check again" buttons: ask the daemon
  // again, with a toast.
  const recheck = React.useCallback(() => {
    void runAction(load, {
      success: (s) =>
        !s.password_set
          ? { title: "Still no dashboard password", description: `Set one with ${s.program && s.program !== releaseNamespace ? `the password command of ${s.program}` : `${releaseNamespace} password`}.` }
          : "The daemon answers",
      error: "The daemon is not answering",
    })
  }, [load])

  const signOut = React.useCallback(() => {
    void runAction(api.logout, {
      success: "Dashboard locked",
      error: "Could not lock the dashboard on the daemon",
    }).finally(() => {
      queryCache.clear()
      setBellOpen(false)
      setSession((s) => ({ ...s, authenticated: false, password_set: true }))
    })
  }, [])

  const toastPlace = useToastPlace()
  // One Toaster for every screen, so a toast outlives the screen that
  // showed it (signing out, signing in). The bell's sheet opens on the
  // right with its buttons at the bottom: while it is open, toasts go
  // bottom left (on a phone, where they are full width, above the
  // buttons).
  const toaster = (
    <Toaster
      position={bellOpen ? "bottom-left" : "bottom-right"}
      mobileOffset={bellOpen ? { bottom: 80 } : undefined}
      {...(bellOpen ? {} : toastPlace)}
    />
  )

  React.useEffect(() => {
    load().catch(() => {})
    // A refused call: ask whether this browser is still signed in, which it is
    // when only its session changed (a new password).
    setSignedOutHandler(() => void load().catch(() => {}))
  }, [load])

  // However this browser was signed out, this page's key goes with it.
  const signedOut = session?.authenticated === false
  React.useEffect(() => {
    if (signedOut) terminals.signedOut()
  }, [signedOut])

  if (!session) {
    return (
      <div className="flex min-h-svh items-center justify-center p-6">
        {toaster}
        {error ? (
          <Empty>
            <EmptyHeader>
              <EmptyMedia variant="icon">
                <UnplugIcon />
              </EmptyMedia>
              <EmptyTitle>The daemon is not answering</EmptyTitle>
              <EmptyDescription>
                {error} Start it with <Cli args="serve" />, or check <Cli args="status" />.
              </EmptyDescription>
            </EmptyHeader>
            <EmptyContent>
              <Button variant="outline" onClick={recheck}>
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
      <>
        {toaster}
        <LoginPage
          passwordSet={session.password_set}
          program={session.program}
          onSignedIn={() =>
            setSession((s) => ({ ...s, authenticated: true, password_set: true }))
          }
          onRecheck={recheck}
        />
      </>
    )
  }
  return (
    <NotificationsProvider onEvent={showToast} onChange={(c) => queryCache.invalidate(changeInvalidations(c))}>
      {toaster}
      <Dashboard bellOpen={bellOpen} setBellOpen={setBellOpen} onSignOut={signOut} />
    </NotificationsProvider>
  )
}

// The sidebar's open state on a wide screen is kept in the stock shadcn
// cookie (convention 5); the provider writes it, this reads it back.
function sidebarOpenAtStart() {
  return !document.cookie.split(";").some((c) => c.trim() === "sidebar_state=false")
}

function Dashboard({
  bellOpen,
  setBellOpen,
  onSignOut,
}: {
  bellOpen: boolean
  setBellOpen: (open: boolean) => void
  onSignOut: () => void
}) {
  const here = usePath()
  const search = useSearch()
  // A redirect (/settings to its first tab) shows its target at once and
  // replaces the address, so Back skips it.
  const redirect = redirectFor(here, search)
  const path = redirect?.split("?")[0] ?? here
  React.useEffect(() => {
    if (redirect) navigate(redirect, { replace: true })
  }, [redirect])
  const route = routeFor(path)
  const page = route?.page
  // The status is polled faster while an upgrade runs or waits to restart,
  // so the page reloads soon after the new version answers.
  const [upgradeOpen, setUpgradeOpen] = React.useState(false)
  const [fastStatus, setFastStatus] = React.useState(false)
  const status = useQuery<Status>("/v1/status", { pollMs: fastStatus ? 5_000 : 30_000 })
  const update = statusUpdate(status.data)
  const waiting = !!(update?.upgrading || update?.pending_restart)
  if (waiting !== fastStatus) setFastStatus(waiting)
  useReloadOnUpdate(status.data?.version)
  const hosts = useQuery<HostsResponse>(hostsKeys.list, { pollMs: 15_000 })
  const aws = useQuery<AWSStatus>("/v1/aws/status", { pollMs: 60_000 })
  const prompts = useQuery<{ prompts: Prompt[] }>("/v1/prompts", { pollMs: 10_000 })
  // For the command box and the hosts' pages.
  useQuery<PlaceList>(placesKey, { pollMs: 60_000 })
  // For Home, what needs you, and the command box's apps.
  const backups = useQuery<SyncApps>(syncKeys.apps, { pollMs: 60_000 })
  const schedules = useQuery<{ schedules: Schedule[] }>(pullKeys.schedules, { pollMs: 60_000 })
  const pulls = useQuery<{ apps: PullApp[] }>(pullKeys.pulls, { pollMs: 60_000 })
  const forwards = useQuery<{ forwards: Forward[] }>(forwardsKeys.list, { pollMs: 15_000 })
  const monitor = useQuery<MonitorList>(monitorKeys.list, { pollMs: 30_000 })
  const alerts = useAlertList()
  // A sign-in's countdown moves on between polls.
  const [now, setNow] = React.useState(() => Date.now())
  React.useEffect(() => {
    const id = window.setInterval(() => setNow(Date.now()), 30_000)
    return () => window.clearInterval(id)
  }, [])
  const needs = React.useMemo(
    () => needsFrom({ hosts: hosts.data, aws: aws.data, prompts: prompts.data?.prompts, apps: backups.data?.tenants, schedules: schedules.data?.schedules, pulls: pulls.data?.apps, forwards: forwards.data?.forwards, monitor: monitor.data?.hosts ?? undefined, now }),
    [hosts.data, aws.data, prompts.data, backups.data, schedules.data, pulls.data, forwards.data, monitor.data, now]
  )
  // A host went down or came back, a sign-in runs out, ssh asks for a
  // password: show it now, not at the next poll. The event's kind says
  // which of the cache's keys are stale.
  const { last } = useNotifications()
  React.useEffect(() => {
    if (!last) return
    queryCache.invalidate(invalidationsFor(last.kind))
  }, [last])
  const covered = useDockCovers()
  const [commandOpen, setCommandOpen] = React.useState(false)
  const [activityOpen, setActivityOpen] = React.useState(false)
  // While a token shows, the box stays closed, and closes if it was open.
  const commandHeld = React.useSyncExternalStore(onCommandBoxHold, commandBoxHeld)
  if (commandHeld && commandOpen) setCommandOpen(false)
  useCommandShortcut(() => setCommandOpen((o) => !o && !commandHeld))

  const badges: Record<string, number> = {}
  if (needs.length > 0) badges["/"] = needs.length
  if (alertCount(alerts.data) > 0) badges["/alerts/now"] = alertCount(alerts.data)
  if (hosts.data) badges["/ssh/hosts"] = visible(hosts.data).length

  const title = appTitle(status.data?.namespace)
  const crumbs = crumbsFor(route, search)
  const pageTitle = titleFor(route)
  // Docker's pages also say of which server they are.
  const place = placeIn(path, search) ?? ""
  const fullTitle = [pageTitle, place, title].filter(Boolean).join(" · ")
  React.useEffect(() => {
    document.title = fullTitle
  }, [fullTitle])

  return (
    <AppSidebarProvider defaultOpen={sidebarOpenAtStart()}>
      <ShellCommandBox
        open={commandOpen}
        onOpenChange={setCommandOpen}
        onOpenNotifications={() => setBellOpen(true)}
        onOpenActivity={() => setActivityOpen(true)}
        onSignOut={onSignOut}
        update={update}
        onOpenUpgrade={() => setUpgradeOpen(true)}
      />
      <Shortcuts onSearch={() => setCommandOpen(!commandHeld)} />
      <UpgradeDialog open={upgradeOpen} onOpenChange={setUpgradeOpen} />
      <AppSidebar
        badges={badges}
        status={status}
        onSignOut={onSignOut}
      />
      <SidebarInset className="min-w-0">
        <header inert={covered === "all"} className="top-bar sticky top-0 z-20 flex h-14 shrink-0 items-center gap-2 border-b bg-background/90 px-3 backdrop-blur-md lg:px-4">
          <AppSidebarTrigger />
          {/* The crumbs give way, never run under the buttons beside them. */}
          <div className="min-w-0 flex-1 overflow-hidden">
            <Breadcrumbs crumbs={crumbs} />
          </div>
          <div className="flex shrink-0 items-center gap-1">
            <UpgradeButton update={update} onOpen={() => setUpgradeOpen(true)} />
            <CommandHint onOpen={() => setCommandOpen(true)} />
            <InFlight />
            <TerminalButton />
            <GuideButton path={path} />
            <ActivityButton open={activityOpen} onOpenChange={setActivityOpen} />
            <NotificationBell open={bellOpen} onOpenChange={setBellOpen} />
          </div>
        </header>
        {/* The Overview fills the width; every other page is a column with free
            space (convention 10). */}
        <div
          data-page
          inert={!!covered}
          className={cn(
            "flex w-full flex-1 flex-col",
            page?.path === "/" && !route?.detail ? "gap-4 p-4 lg:p-5" : "mx-auto max-w-[72rem] gap-6 px-4 py-6 lg:px-10 lg:py-9"
          )}
        >
          {route && isAppsRoute(route) ? (
            <AppsArea route={route} />
          ) : route?.detail?.pattern === "/aws/databases/:id" ? (
            <AWSDatabasePage key={route.params.id} id={route.params.id} />
          ) : route?.detail?.pattern === "/aws/clusters/:name" ? (
            <AWSClusterPage key={route.params.name} name={route.params.name} />
          ) : route?.detail?.pattern === "/docker/containers/:name" ? (
            <DockerArea at={place}>
              <ContainerPage key={route.params.name} name={route.params.name} />
            </DockerArea>
          ) : route?.detail?.pattern === "/alerts/:id" ? (
            <AlertPage key={route.params.id} id={route.params.id} />
          ) : route?.detail?.pattern === "/docker/rules/:id" ? (
            <DockerArea at={place}>
              <DockerRulePage key={route.params.id} id={route.params.id} />
            </DockerArea>
          ) : route?.detail?.pattern === "/ssh/hosts/:name" ? (
            <HostPage key={route.params.name} name={route.params.name} />
          ) : route?.detail?.pattern === "/ssh/hosts/:name/setup" ? (
            <ServerSetupPage key={route.params.name} name={route.params.name} />
          ) : route?.detail?.pattern === "/tunnels/:id" ? (
            <SSHForwardPage key={route.params.id} id={route.params.id} />
          ) : route?.detail?.pattern === "/aws/sso/:name" ? (
            <AWSSSOSessionPage key={route.params.name} name={route.params.name} />
          ) : route?.detail?.pattern === "/aws/profiles/:profile" ? (
            <AWSProfilePage key={route.params.profile} profile={route.params.profile} />
          ) : route?.detail?.pattern === "/keys/:id" ? (
            <KeyPage key={route.params.id} id={route.params.id} hosts={hosts} prompts={prompts} />
          ) : route?.detail?.pattern === "/sync/apps/:app/restore" ? (
            <SyncRestorePage key={route.params.app} app={route.params.app} />
          ) : route?.detail?.pattern === "/sync/apps/:app" ? (
            <SyncAppPage key={route.params.app} app={route.params.app} />
          ) : route?.detail?.pattern === "/sync/connections/:name" ? (
            <SyncConnectionPage key={route.params.name} name={route.params.name} />
          ) : route?.detail?.pattern === "/sync/runs/:id" ? (
            <SyncRunPage key={route.params.id} id={route.params.id} />
          ) : route?.detail?.pattern === "/sync/snapshots/:tag" ? (
            <SyncSnapshotPage tag={route.params.tag} />
          ) : route?.detail?.pattern === "/sync/tasks/:id" ? (
            <SyncTaskPage key={route.params.id} id={route.params.id} />
          ) : route?.detail?.pattern === "/sync/tests/:id" ? (
            <SyncTestPage key={route.params.id} id={route.params.id} />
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
              backups={backups}
              schedules={schedules}
              pulls={pulls}
              forwards={forwards}
              needs={needs}
              now={now}
            />
          ) : page.path === "/ssh/hosts" ? (
            <HostsPage />
          ) : page.path === "/tunnels" ? (
            <SSHForwardsPage />
          ) : page.path === "/keys" ? (
            <KeysPage hosts={hosts} prompts={prompts} />
          ) : page.path === "/aws/history" ? (
            <AWSHistoryPage />
          ) : page.path === "/aws/sso" ? (
            <AWSSSOPage />
          ) : page.path === "/aws/profiles" ? (
            <AWSProfilesPage />
          ) : page.parent === "/settings" ? (
            <SettingsPage status={status} path={page.path} onLock={onSignOut} />
          ) : page.path === "/aws/databases" ? (
            <AWSDatabasesPage />
          ) : page.path === "/aws/clusters" || page.parent === "/aws/clusters" ? (
            <ClustersPage path={page.path} />
          ) : page.path === "/docker/overview" ? (
            <DockerArea at={place}>
              <DockerOverviewPage />
            </DockerArea>
          ) : page.path === "/docker/containers" ? (
            <DockerArea at={place}>
              <ContainersPage />
            </DockerArea>
          ) : page.parent === "/alerts" ? (
            <AlertsPage path={page.path} />
          ) : page.path === "/docker/rules" ? (
            <DockerArea at={place}>
              <DockerRulesPage />
            </DockerArea>
          ) : page.path === "/docker/cleanup" ? (
            <DockerArea at={place}>
              <DockerCleanupPage />
            </DockerArea>
          ) : page.path === "/docker/colima" ? (
            <DockerArea at={place}>
              <ColimaPage />
            </DockerArea>
          ) : page.path === "/sync/apps" ? (
            <SyncAppsPage />
          ) : page.path === "/sync/connections" ? (
            <SyncConnectionsPage />
          ) : page.path === "/sync/runs" ? (
            <SyncRunsPage />
          ) : page.path === "/sync/snapshots" ? (
            <SyncSnapshotsPage />
          ) : page.path === "/sync/tasks" ? (
            <SyncTasksPage />
          ) : page.path === "/sync/new" ? (
            <SyncNewPage />
          ) : page.path === "/sync/tests" ? (
            <SyncTestsPage />
          ) : page.path === "/sync/storage" ? (
            <SyncStoragePage />
          ) : page.path === "/timeline" ? (
            <TimelinePage />
          ) : page.path === "/sync/integrity" ? (
            <SyncIntegrityPage />
          ) : page.path === "/activity" ? (
            <ActivityPage />
          ) : (
            <PlaceholderPage page={page} />
          )}
        </div>
        <TerminalDock />
      </SidebarInset>
      <GuidePanel />
    </AppSidebarProvider>
  )
}

// ShellCommandBox is the command box with the shell's own actions; inside
// the sidebar's provider, which one of them toggles.
function ShellCommandBox({
  open,
  onOpenChange,
  onOpenNotifications,
  onOpenActivity,
  onSignOut,
  update,
  onOpenUpgrade,
}: {
  open: boolean
  onOpenChange: (open: boolean) => void
  onOpenNotifications: () => void
  onOpenActivity: () => void
  onSignOut: () => void
  update: UpdateInfo | undefined
  onOpenUpgrade: () => void
}) {
  const { toggleSidebar } = useSidebar()
  const { theme, setTheme } = useTheme()
  const { list, readAll } = useNotifications()
  const unread = list?.unread ?? 0
  const terminalsShown = useTerminals().shown
  const [singleKeys] = useSingleKeys()
  const dark =
    theme === "dark" ||
    (theme === "system" && window.matchMedia("(prefers-color-scheme: dark)").matches)
  const actions = React.useMemo<CommandItem[]>(
    () => [
      { id: "act:notifications", group: "Actions", label: "Open notifications", icon: BellIcon, keywords: ["bell", "alerts"], run: onOpenNotifications },
      {
        id: "act:activity",
        group: "Actions",
        label: "Show background activity",
        icon: ActivityIcon,
        keywords: ["activity", "running", "jobs", "tasks", "sign-in", "tunnels", "ps"],
        run: onOpenActivity,
      },
      ...(unread > 0
        ? [{ id: "act:read-all", group: "Actions", label: "Mark all notifications read", icon: CheckCheckIcon, keywords: ["bell", "alerts", "clear"], run: readAll }]
        : []),
      {
        id: "act:check-updates",
        group: "Actions",
        label: "Check for updates",
        icon: CircleArrowUpIcon,
        keywords: ["upgrade", "version", "release", "new"],
        run: openUpdates,
      },
      {
        id: "act:terminals",
        group: "Actions",
        label: terminalsShown ? "Hide the terminals" : "Show the terminals",
        icon: TerminalIcon,
        keywords: ["ssh", "shell", "console", "dock"],
        takesFocus: true,
        run: terminals.toggle,
      },
      { id: "act:sidebar", group: "Actions", label: "Toggle the sidebar", icon: PanelLeftIcon, keywords: ["collapse", "expand"], run: toggleSidebar },
      {
        id: "act:theme",
        group: "Actions",
        label: dark ? "Light mode" : "Dark mode",
        icon: dark ? SunIcon : MoonIcon,
        keywords: ["theme", "appearance"],
        run: () => setTheme(dark ? "light" : "dark"),
      },
      {
        id: "act:shortcuts",
        group: "Actions",
        label: "Keyboard shortcuts",
        hint: singleKeys ? keysText("help") : undefined,
        icon: KeyboardIcon,
        keywords: ["keys", "hotkeys", "help"],
        takesFocus: true,
        run: openShortcuts,
      },
      { id: "act:lock", group: "Actions", label: "Lock dashboard", icon: LockIcon, keywords: ["sign out", "log out", "sign off"], run: onSignOut },
      // A development build has no update status and does not update itself.
      ...(update
        ? [
            {
              id: "act:upgrade",
              group: "Actions",
              label: update.available ? `Upgrade ferrybox to ${v(update.latest)}` : "Upgrade ferrybox",
              icon: CircleArrowUpIcon,
              keywords: ["update", "brew", "version", "release"],
              run: onOpenUpgrade,
            },
          ]
        : []),
      ...allGuides().map((g) => ({
        id: `guide:${g.slug}`,
        group: "Guides",
        label: `Guide: ${g.title}`,
        icon: BookOpenIcon,
        keywords: ["help", "docs", g.description, ...g.headings.map((h) => h.text)],
        takesFocus: true,
        run: () => openGuide(g.slug),
      })),
    ],
    [dark, onOpenActivity, onOpenNotifications, onOpenUpgrade, onSignOut, readAll, setTheme, singleKeys, terminalsShown, toggleSidebar, unread, update]
  )
  return <CommandBox open={open} onOpenChange={onOpenChange} actions={actions} />
}

export default App
