import { RotateCcwIcon } from "lucide-react"

import { Failed, PageHeader, Reading, Section } from "@/components/page"
import { Button } from "@/components/ui/button"
import { NavTabs, type NavTab } from "@/components/nav-tabs"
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
import { aboutPage, isActivePath, settingsTabs } from "@/lib/nav"
import { queryCache } from "@/lib/query"
import { useQuery, type Query } from "@/lib/use-query"
import { AboutSettings } from "@/pages/about"
import { GeneralSettings } from "@/pages/settings-general"
import { ShortcutsSettings } from "@/pages/settings-shortcuts"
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
    description: "A key was added to a host's authorized_keys.",
  },
  "key.install_failed": {
    title: "Key install failed",
    description: "Adding a key to a host did not work.",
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
  "setup.failed": {
    title: "Server setup failed",
    description: "Setting a server up failed or was cut off, or ferrybox does not know how it ended.",
  },
  "setup.done": {
    title: "Server set up",
    description: "The setup of a server is done.",
  },
  "docker.alert": {
    title: "Docker needs a look",
    description: "Docker does not answer or runs out of room, or a container has a problem. Alerts, Rules says which of these to tell.",
  },
  "docker.recovered": {
    title: "Docker is fine again",
    description: "Something you were told about is over.",
  },
  "server.alert": {
    title: "A server needs a look",
    description: "A monitored server runs out of room, or one of its containers has a problem. Alerts, Rules says which of these to tell.",
  },
  "server.recovered": {
    title: "A server is fine again",
    description: "Something you were told about is over.",
  },
  "docker.rule": {
    title: "A Docker rule did something",
    description: "One of your rules stopped, restarted or limited a container, or tells you what it was made to tell.",
  },
  "apps.deploy.live": {
    title: "An app is live",
    description: "A deployment ended and the new version is running.",
  },
  "apps.deploy.went_back": {
    title: "An app went back",
    description: "A new version failed after the switch, so the old one runs again.",
  },
  "apps.deploy.stopped": {
    title: "A deployment stopped",
    description: "A deployment stopped before the switch. The old version still runs.",
  },
  "apps.deploy.broken": {
    title: "An app needs a person",
    description: "Going back to the old version failed too.",
  },
  "apps.deploy.unknown": {
    title: "A deployment is not heard from",
    description: "The host has not answered for 10 minutes during a deployment.",
  },
  "apps.version.new": {
    title: "A new version is out",
    description: "An app's source has something new to deploy.",
  },
  "apps.cert.renew_failed": {
    title: "A certificate did not renew",
    description: "Renewing an app domain's HTTPS certificate failed.",
  },
  "apps.cert.expiring": {
    title: "A certificate ends soon",
    description: "An app domain's certificate ends in less than 14 days.",
  },
  "apps.login.expiring": {
    title: "An image login ends soon",
    description: "A registry login of an app ends in less than 14 days.",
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
  "px-2.5 text-muted-foreground data-[state=on]:bg-secondary data-[state=on]:text-foreground"

function NotificationsCard() {
  const q = useQuery<{ prefs: NotifyPref[] }>(prefsKey, { pollMs: 60_000 })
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
    <Section
      title="Notifications"
      note="In-app keeps it in the bell. Alert also shows it on the desktop."
      plain
      actions={
        custom.length > 1 && (
          <Button variant="outline" size="sm" onClick={resetAll}>
            <RotateCcwIcon data-icon="inline-start" />
            Reset all
          </Button>
        )
      }
    >
        {error && (
          <Failed title={prefs ? "Settings may be out of date" : "Could not read the settings"} error={q.error} onRetry={() => void q.refresh()} />
        )}
        {!prefs ? (
          !error && (
            <Reading what="the settings" />
          )
        ) : (
          <div className="min-w-0">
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
                              <span title={`Default: ${modeText[p.default]}`}>Changed</span>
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
    </Section>
  )
}

const tabs: NavTab[] = settingsTabs.map((t) => ({ label: t.title, href: t.path, icon: t.icon }))

// SettingsPage is Settings with its tab group: each tab is its own page
// (/settings/general, /settings/notifications...; lib/nav settingsTabs).
export function SettingsPage({ status, path, onLock }: { status: Query<Status>; path: string; onLock: () => void }) {
  const tab = settingsTabs.find((t) => isActivePath(t.path, path))?.path
  return (
    <>
      <PageHeader title="Settings" />
      <NavTabs tabs={tabs} path={path} label="Settings" listed />
      {tab === "/settings/notifications" ? (
        <NotificationsCard />
      ) : tab === "/settings/updates" ? (
        <UpdatesSettings status={status} />
      ) : tab === "/settings/shortcuts" ? (
        <ShortcutsSettings />
      ) : tab === aboutPage.path ? (
        <AboutSettings status={status} />
      ) : (
        <GeneralSettings onLock={onLock} />
      )}
    </>
  )
}
