import * as React from "react"
import { CircleXIcon } from "lucide-react"

import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Badge } from "@/components/ui/badge"
import {
  Card,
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
import { Skeleton } from "@/components/ui/skeleton"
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
import { queryCache } from "@/lib/query"
import { useQuery, type Query } from "@/lib/use-query"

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

function NotificationsCard() {
  const q = useQuery<{ prefs: NotifyPref[] }>(prefsKey)
  const prefs = q.data?.prefs
  const error = q.error?.message

  // set shows the change at once; the toast says it was saved, or the
  // daemon's message, and the old setting comes back.
  const set = (kind: NotificationKind, mode: NotifyMode) => {
    const title = kindText[kind]?.title ?? kind
    const before = q.data
    queryCache.set<{ prefs: NotifyPref[] }>(prefsKey, (old) => ({
      prefs: (old?.prefs ?? []).map((x) => (x.kind === kind ? { ...x, mode } : x)),
    }))
    void runAction(() => api.setNotifyPrefs({ [kind]: mode }), {
      success: `${title}: ${modeText[mode].toLowerCase()}`,
      error: `Could not change ${title.toLowerCase()}`,
    }).then((r) => {
      if (r.ok) queryCache.set(prefsKey, r.value)
      else if (before) queryCache.set(prefsKey, before)
    })
  }

  return (
    <Card>
      <CardHeader>
        <CardTitle>Notifications</CardTitle>
        <CardDescription>
          In-app keeps it in the bell. Alert also shows a desktop notification.
          Off drops it. A waiting prompt always alerts at once; the others are
          held back if they repeat.
        </CardDescription>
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
          <ItemGroup>
            {prefs.map((p, i) => {
              const text = kindText[p.kind] ?? {
                title: p.kind,
                description: "",
              }
              return (
                <React.Fragment key={p.kind}>
                  {i > 0 && <ItemSeparator />}
                  <Item size="sm" className="flex-wrap px-0">
                    <ItemContent className="min-w-56">
                      <ItemTitle>
                        {text.title}
                        {p.mode !== p.default && (
                          <Badge variant="outline">changed</Badge>
                        )}
                      </ItemTitle>
                      <ItemDescription>{text.description}</ItemDescription>
                    </ItemContent>
                    <ItemActions>
                      <ToggleGroup
                        type="single"
                        variant="outline"
                        size="sm"
                        value={p.mode}
                        onValueChange={(v) => v && set(p.kind, v as NotifyMode)}
                        aria-label={`${text.title}: how to notify`}
                      >
                        {(["off", "in-app", "alert"] as const).map((m) => (
                          <ToggleGroupItem key={m} value={m}>
                            {modeText[m]}
                          </ToggleGroupItem>
                        ))}
                      </ToggleGroup>
                    </ItemActions>
                  </Item>
                </React.Fragment>
              )
            })}
          </ItemGroup>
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

export function SettingsPage({ status }: { status: Query<Status> }) {
  const st = status.data
  return (
    <div className="flex max-w-4xl flex-col gap-6">
      <header className="flex flex-col gap-1">
        <h1 className="text-3xl font-semibold tracking-tight">Settings</h1>
        <p className="text-muted-foreground">
          How ferrybox tells you things, and how it opens your sessions.
        </p>
      </header>
      <NotificationsCard />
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
    </div>
  )
}
