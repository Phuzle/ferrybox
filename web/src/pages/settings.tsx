import * as React from "react"
import { CircleXIcon, RotateCcwIcon } from "lucide-react"

import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import {
  Card,
  CardAction,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card"
import {
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemSeparator,
  ItemTitle,
} from "@/components/ui/item"
import { NavTabs, type NavTab } from "@/components/nav-tabs"
import { Skeleton } from "@/components/ui/skeleton"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group"
import {
  api,
  type NotificationKind,
  type NotifyMode,
  type NotifyPref,
  type Status,
} from "@/lib/api"
import { runAction } from "@/lib/actions"
import { sentence } from "@/lib/format"
import { isActivePath, settingsTabs } from "@/lib/nav"
import { queryCache } from "@/lib/query"
import { useQuery, type Query } from "@/lib/use-query"
import { UpdatesSettings } from "@/pages/settings-updates"

// What each kind is, in the order the daemon lists them.
const kindText: Record<
  NotificationKind,
  { title: string; description: string }
> = {
  "prompt.waiting": {
    title: "A prompt is waiting",
    description:
      "A password, host key or security-key touch that ssh waits on.",
  },
  "host.down": {
    title: "Host down",
    description: "A host stops answering on its SSH port.",
  },
  "host.up": {
    title: "Host back up",
    description: "A host that was down answers again.",
  },
  "forward.dropped": {
    title: "Tunnel dropped",
    description: "A saved forward or SSM tunnel went down.",
  },
  "forward.back": {
    title: "Tunnel back",
    description: "A dropped forward or tunnel is up again.",
  },
  "aws.session.expiring": {
    title: "AWS sign-in expiring",
    description: "An SSO sign-in runs out soon.",
  },
  "aws.session.expired": {
    title: "AWS sign-in expired",
    description: "An SSO sign-in has run out.",
  },
  "key.installed": {
    title: "Key installed",
    description: "A key was added to a server's authorized_keys.",
  },
  "key.install_failed": {
    title: "Key install failed",
    description: "Adding a key to a server did not work.",
  },
  "sync.backup.failed": {
    title: "Backup failed",
    description: "A scheduled backup failed, and trying again did not help.",
  },
  "sync.backup.late": {
    title: "Backup late",
    description: "A job has had no good backup for too long.",
  },
  "sync.backup.recovered": {
    title: "Backup works again",
    description: "A failing or late job has a new backup.",
  },
  "sync.test.failed": {
    title: "Test restore failed",
    description: "A test restore found that a backup does not work, or that something in it looks odd.",
  },
  "ferrybox.update": {
    title: "ferrybox updated",
    description: "A new version is installed, ferrybox restarts into it, or the upgrade failed.",
  },
}

const modeText: Record<NotifyMode, string> = {
  off: "Off",
  "in-app": "In-app",
  alert: "Alert",
}

const terminalText: Record<string, string> = {
  terminal: "Terminal",
  iterm2: "iTerm2",
  ghostty: "Ghostty",
  warp: "Warp",
  print: "Print the command",
}

// The query cache's key for the notification settings (a GET of it).
const prefsKey = "/v1/notifications/prefs"

// customPrefs are the kinds not set to their default.
export function customPrefs(prefs: NotifyPref[]): NotifyPref[] {
  return prefs.filter((p) => p.mode !== p.default)
}

// defaultModes is the change that puts prefs back to their defaults.
export function defaultModes(prefs: NotifyPref[]): Partial<Record<NotificationKind, NotifyMode>> {
  return Object.fromEntries(customPrefs(prefs).map((p) => [p.kind, p.default]))
}

// The segmented control: the chosen segment filled, the others muted.
const segment =
  "px-2.5 text-muted-foreground data-[state=on]:border-primary data-[state=on]:bg-primary data-[state=on]:text-primary-foreground data-[state=on]:hover:bg-primary/90"

function NotificationsCard() {
  const q = useQuery<{ prefs: NotifyPref[] }>(prefsKey)
  const prefs = q.data?.prefs
  const error = q.error?.message
  const custom = prefs ? customPrefs(prefs) : []

  // save shows the change at once; the toast says it was saved, or the
  // daemon's message, and the old settings come back.
  const save = (modes: Partial<Record<NotificationKind, NotifyMode>>, success: string, error: string) => {
    const before = q.data
    queryCache.set<{ prefs: NotifyPref[] }>(prefsKey, (old) => ({
      prefs: (old?.prefs ?? []).map((x) => (modes[x.kind] ? { ...x, mode: modes[x.kind]! } : x)),
    }))
    void runAction(() => api.setNotifyPrefs(modes), { success, error }).then((r) => {
      if (r.ok) queryCache.set(prefsKey, r.value)
      else if (before) queryCache.set(prefsKey, before)
    })
  }
  const titleOf = (kind: NotificationKind) => kindText[kind]?.title ?? kind
  const set = (kind: NotificationKind, mode: NotifyMode) =>
    save({ [kind]: mode }, `${titleOf(kind)}: ${modeText[mode].toLowerCase()}`, `Could not change ${titleOf(kind).toLowerCase()}`)
  const reset = (p: NotifyPref) =>
    save(
      { [p.kind]: p.default },
      `${titleOf(p.kind)}: back to ${modeText[p.default].toLowerCase()}`,
      `Could not reset ${titleOf(p.kind).toLowerCase()}`
    )
  const resetAll = () =>
    prefs && save(defaultModes(prefs), "Notifications are back to their defaults", "Could not reset the notifications")

  return (
    <Card>
      <CardHeader>
        <CardTitle>Notifications</CardTitle>
        <CardDescription>
          In-app keeps it in the bell; Alert also shows a desktop notification; Off drops it. Repeats are held back,
          except a waiting prompt.
        </CardDescription>
        {custom.length > 1 && (
          <CardAction>
            <Button variant="outline" size="sm" onClick={resetAll}>
              <RotateCcwIcon data-icon="inline-start" />
              Reset all to defaults
            </Button>
          </CardAction>
        )}
      </CardHeader>
      <CardContent className="flex flex-col gap-4">
        {error && (
          <Alert variant="destructive">
            <CircleXIcon />
            <AlertTitle>{prefs ? "Settings may be out of date" : "Could not read the settings"}</AlertTitle>
            <AlertDescription>{sentence(error)}</AlertDescription>
          </Alert>
        )}
        {!prefs ? (
          !error && (
            <div className="flex flex-col gap-2">
              <Skeleton className="h-10 w-full" />
              <Skeleton className="h-10 w-full" />
              <Skeleton className="h-10 w-full" />
            </div>
          )
        ) : (
          <div className="rounded-lg border">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>Event</TableHead>
                  <TableHead className="w-0 text-right">Delivery</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {prefs.map((p) => {
                  const text = kindText[p.kind] ?? { title: p.kind, description: "" }
                  const isCustom = p.mode !== p.default
                  return (
                    <TableRow key={p.kind}>
                      <TableCell className="py-2 whitespace-normal">
                        <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5">
                          <span className="font-medium">{text.title}</span>
                          {isCustom && (
                            <span className="inline-flex items-center gap-1.5 text-xs text-muted-foreground">
                              <Badge variant="secondary" className="h-4 px-1.5 text-[0.65rem]" title={`Default: ${modeText[p.default]}`}>
                                Custom
                              </Badge>
                              <Button
                                variant="link"
                                size="xs"
                                className="h-auto p-0 text-xs text-muted-foreground"
                                onClick={() => reset(p)}
                                aria-label={`Reset ${text.title.toLowerCase()} to its default, ${modeText[p.default].toLowerCase()}`}
                              >
                                Reset
                              </Button>
                            </span>
                          )}
                        </div>
                        {text.description && <p className="text-xs text-muted-foreground">{text.description}</p>}
                      </TableCell>
                      <TableCell className="py-2 text-right">
                        <ToggleGroup
                          type="single"
                          variant="outline"
                          size="sm"
                          spacing={0}
                          value={p.mode}
                          onValueChange={(v) => v && v !== p.mode && set(p.kind, v as NotifyMode)}
                          aria-label={`${text.title}: delivery`}
                          className="ml-auto"
                        >
                          {(["off", "in-app", "alert"] as const).map((m) => (
                            <ToggleGroupItem key={m} value={m} className={segment}>
                              {modeText[m]}
                            </ToggleGroupItem>
                          ))}
                        </ToggleGroup>
                      </TableCell>
                    </TableRow>
                  )
                })}
              </TableBody>
            </Table>
          </div>
        )}
      </CardContent>
    </Card>
  )
}

function Command({ children }: { children: React.ReactNode }) {
  return (
    <code className="rounded-md bg-muted px-2 py-1 font-mono text-xs">
      {children}
    </code>
  )
}

// CLIRow is a setting changed from the command line in v0.1.
function CLIRow({
  title,
  description,
  value,
  command,
}: {
  title: string
  description: React.ReactNode
  value?: React.ReactNode
  command: string
}) {
  return (
    <Item size="sm" className="flex-wrap px-0">
      <ItemContent className="min-w-56">
        <ItemTitle>
          {title}
          {value}
        </ItemTitle>
        <ItemDescription>{description}</ItemDescription>
      </ItemContent>
      <ItemActions>
        <Command>{command}</Command>
      </ItemActions>
    </Item>
  )
}

// GeneralSettings: the terminal app, keep-alive and the dashboard
// password, set from the command line in this release.
function GeneralSettings({ status }: { status: Query<Status> }) {
  const st = status.data
  return (
    <Card>
      <CardHeader>
        <CardTitle>Connections and the dashboard</CardTitle>
        <CardDescription>
          In this first release these are set from the command line.
        </CardDescription>
      </CardHeader>
      <CardContent>
        <ItemGroup>
          <CLIRow
            title="Terminal app"
            value={
              st ? (
                <Badge variant="secondary">
                  {terminalText[st.terminal] ?? st.terminal}
                </Badge>
              ) : (
                <Skeleton className="h-5 w-16" />
              )
            }
            description={
              'Where ferrybox ssh -open starts sessions. Set "terminal" in the workspace\'s config.json, then restart the daemon.'
            }
            command="ferrybox ssh -open <host>"
          />
          <ItemSeparator />
          <CLIRow
            title="Keep-alive"
            description="Keeps idle sessions open on ferrybox's hosts (ServerAliveInterval 60). With no arguments it shows which have it."
            command="ferrybox hosts keepalive on"
          />
          <ItemSeparator />
          <CLIRow
            title="Dashboard password"
            description="Changes this dashboard's password and signs every browser out, this one too."
            command="ferrybox password"
          />
        </ItemGroup>
      </CardContent>
    </Card>
  )
}

const tabs: NavTab[] = settingsTabs.map((t) => ({ label: t.title, href: t.path, icon: t.icon }))

// SettingsPage is Settings with its tab group: each tab is its own page
// (/settings/general, /settings/notifications...; lib/nav settingsTabs).
export function SettingsPage({ status, path }: { status: Query<Status>; path: string }) {
  const tab = settingsTabs.find((t) => isActivePath(t.path, path))?.path
  return (
    <div className="flex max-w-4xl min-w-0 flex-col gap-6">
      <header className="flex flex-col gap-4">
        <div className="flex flex-col gap-1">
          <h1 className="text-3xl font-semibold tracking-tight">Settings</h1>
          <p className="text-muted-foreground">
            How ferrybox tells you things, how it opens your sessions, and its updates.
          </p>
        </div>
        <NavTabs tabs={tabs} path={path} label="Settings" />
      </header>
      {tab === "/settings/notifications" ? (
        <NotificationsCard />
      ) : tab === "/settings/updates" ? (
        <UpdatesSettings status={status} />
      ) : (
        <GeneralSettings status={status} />
      )}
    </div>
  )
}
