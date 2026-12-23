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

import { AboutPage } from "./about"
import { Nothing, Proposed } from "./bits"
import { Dialogs, useOpen } from "./dialogs"
import { Finder } from "./finder"
import { looks, lookNames, useLook } from "./looks"
import { NewTunnel } from "./new-tunnel"
import { useParts } from "./parts"
import { NotDrawn, Proposals } from "./plain"
import { proposed } from "./proposed"
import { aboutPath, address, split, to, translate, useRoute, type LookID } from "./route"
import { screenOf } from "./screens"
import { Switcher } from "./switcher"

function showToast(n: Notification) {
  if (n.dismissed) return
  const show = { error: toast.error, warning: toast.warning, success: toast.success, info: toast.info }[n.severity] ?? toast
  show(notificationTitle(n), { id: n.id, description: n.body, action: { label: "Open", onClick: () => navigate(notificationPage(n)) } })
}

export function App() {
  const pathname = usePath()
  const search = useSearch()
  const { theme } = useTheme()
  const last = React.useRef<LookID>("ledger")
  const asked = split(pathname).look
  const look = asked && looks[asked] ? asked : undefined
  React.useEffect(() => {
    if (look) last.current = look
  }, [look])
  React.useLayoutEffect(() => {
    document.documentElement.dataset.look = look ?? "ledger"
  }, [look])

  // A dialog or a toast of today's opened one of today's paths.
  const foreign = !look && pathname !== aboutPath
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
      <a href="#content" className="sr-only z-50 rounded bg-foreground px-3 py-2 text-background focus:not-sr-only focus:fixed focus:top-10 focus:left-2">
        Skip to the content
      </a>
      {!bare && <Switcher />}
      <Toaster position="bottom-right" mobileOffset={{ bottom: 80 }} />
      {look ? <InLook key={look} id={look} /> : <AboutPage />}
    </NotificationsProvider>
  )
}

// The previews on the about page are the looks themselves, without the strip.
const bare = new URLSearchParams(window.location.search).has("bare")

// The example data the page was opened with; changing it loads the page anew.
const fixture = new URLSearchParams(window.location.search).get("fixture") ?? "mockup-busy"

function InLook({ id }: { id: LookID }) {
  const { Shell } = useLook()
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

function Screen({ id }: { id: LookID }) {
  const { path } = useRoute()
  const screen = screenOf(path)
  const { Page } = useParts()
  const s = useLook().screens
  const feature = screen?.id === "proposed" ? proposed.find((p) => p.id === screen.name) : undefined
  const named = screen && (feature?.title ?? (screen.name || screen.id))
  React.useEffect(() => {
    document.title = `${named ?? "Nothing here"} · ${lookNames[id]} · ferrybox mockup`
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
    case "backups":
      return <s.backups />
    case "backup":
      return <s.backup key={screen.name} name={screen.name} />
    case "aws":
    case "keys":
    case "settings":
      return <NotDrawn id={screen.id} />
    case "proposals":
      return <Proposals />
  }
  if (feature)
    return (
      <Page
        title={feature.title}
        up={{ to: to.proposals, label: "Proposed" }}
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
