import * as React from "react"
import { toast } from "sonner"

import { useCommandShortcut } from "@/components/command-box"
import { notificationTitle } from "@/components/notification-bell"
import { Toaster } from "@/components/ui/sonner"
import { useTheme } from "@/components/theme-provider"
import type { Notification } from "@/lib/api"
import { notificationPage } from "@/lib/links"
import { NotificationsProvider } from "@/lib/notifications"
import { queryCache } from "@/lib/query"
import { changeInvalidations } from "@/lib/query-events"
import { navigate, usePath, useSearch } from "@/lib/router"

import * as a from "./a"
import * as b from "./b"
import { Nothing, Proposed } from "./bits"
import { Dialogs, useOpen } from "./dialogs"
import { DirectionsPage } from "./directions"
import { Finder } from "./finder"
import { useParts } from "./parts"
import { proposed } from "./proposed"
import { address, directionsPath, split, translate, useRoute, type DirectionID } from "./route"
import { screenOf } from "./screens"
import { SettingsPage } from "./settings"
import { directions, Switcher } from "./switcher"

const all = { a, b }

function showToast(n: Notification) {
  if (n.dismissed) return
  const show = { error: toast.error, warning: toast.warning, success: toast.success, info: toast.info }[n.severity] ?? toast
  show(notificationTitle(n), { id: n.id, description: n.body, action: { label: "Open", onClick: () => navigate(notificationPage(n)) } })
}

export function App() {
  const pathname = usePath()
  const search = useSearch()
  const { theme } = useTheme()
  const last = React.useRef<DirectionID>("a")
  const { direction } = split(pathname)
  React.useEffect(() => {
    if (direction) last.current = direction
  }, [direction])

  // A dialog or a toast of today's opened one of today's paths.
  const foreign = !direction && pathname !== directionsPath
  React.useEffect(() => {
    if (foreign) navigate(address(last.current, translate(pathname, search) ?? "/", window.location.search), { replace: true })
  }, [foreign, pathname, search])

  // The address always has the data and the theme, so that it can be sent.
  React.useEffect(() => {
    const q = new URLSearchParams(search)
    const shown = theme === "system" ? (document.documentElement.classList.contains("dark") ? "dark" : "light") : theme
    if (q.get("theme") === shown && q.get("fixture") === fixture) return
    q.set("theme", shown)
    q.set("fixture", fixture)
    navigate(`${pathname}?${q}`, { replace: true })
  }, [search, pathname, theme])

  return (
    <NotificationsProvider onEvent={showToast} onChange={(c) => queryCache.invalidate(changeInvalidations(c))}>
      <a href="#content" className="sr-only z-50 rounded bg-foreground px-3 py-2 text-background focus:not-sr-only focus:fixed focus:top-12 focus:left-2">
        Skip to the content
      </a>
      <Switcher />
      <Toaster position="bottom-right" mobileOffset={{ bottom: 80 }} />
      {direction ? <Direction key={direction} id={direction} /> : <DirectionsPage />}
    </NotificationsProvider>
  )
}

// The example data the page was opened with; changing it loads the page anew.
const fixture = new URLSearchParams(window.location.search).get("fixture") ?? "mockup-busy"

function Direction({ id }: { id: DirectionID }) {
  const { Shell, NewTunnel } = all[id]
  return (
    <Dialogs newTunnel={NewTunnel} find={(onClose, open) => <Finder open={open} onClose={onClose} />}>
      <Shortcut />
      <Shell>
        <Screen id={id} />
      </Shell>
    </Dialogs>
  )
}

function Shortcut() {
  const open = useOpen()
  useCommandShortcut(() => open({ kind: "find" }))
  return null
}

function Screen({ id }: { id: DirectionID }) {
  const { path } = useRoute()
  const screen = screenOf(path)
  const { Page } = useParts()
  const s = all[id].screens
  const feature = screen?.id === "proposed" ? proposed.find((p) => p.id === screen.name) : undefined
  const named = screen && (feature?.title ?? (screen.name || screen.id))
  React.useEffect(() => {
    document.title = `${named ?? "Nothing here"} · ${directions[id].name} · ferrybox mockup`
  }, [named, id])

  // On another screen, whoever uses the keyboard goes on from its top, not
  // from the start of the page. A link in the navigation keeps the focus.
  const from = React.useRef(path)
  React.useEffect(() => {
    if (from.current === path) return
    from.current = path
    const t = window.setTimeout(() => {
      const on = document.activeElement
      if (!on || on === document.body) document.getElementById("content")?.focus({ preventScroll: true })
    }, 50)
    return () => window.clearTimeout(t)
  }, [path])

  switch (screen?.id) {
    case "home":
      return <s.home />
    case "servers":
      return <s.servers />
    case "server":
      return <s.server key={screen.name} name={screen.name} />
    case "tunnels":
      return <s.tunnels />
    case "aws":
      return <s.aws />
    case "signIn":
      return <s.signIn key={screen.name} name={screen.name} />
    case "backups":
      return <s.backups />
    case "backup":
      return <s.backup key={screen.name} name={screen.name} />
    case "keys":
      return <s.keys />
    case "settings":
      return <SettingsPage />
  }
  if (feature)
    return (
      <Page
        title={feature.title}
        lead={
          <span className="flex flex-wrap items-center gap-x-3 gap-y-1">
            <Proposed />
            {feature.summary}
          </span>
        }
      >
        <feature.component />
      </Page>
    )
  return (
    <Page title="Nothing here">
      <Nothing title="The mockup has no such screen">Pick one from the navigation, or search with Cmd-K.</Nothing>
    </Page>
  )
}
