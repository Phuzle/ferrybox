import * as React from "react"
import { toast } from "sonner"

import { useCommandShortcut } from "@/components/command-box"
import { notificationTitle } from "@/components/notification-bell"
import { useTheme } from "@/components/theme-provider"
import { Toaster } from "@/components/ui/sonner"
import type { Notification } from "@/lib/api"
import { notificationPage } from "@/lib/links"
import { pageTitle, redirectFor, routeFor } from "@/lib/nav"
import { NotificationsProvider } from "@/lib/notifications"
import { matchPath } from "@/lib/paths"
import { queryCache } from "@/lib/query"
import { changeInvalidations } from "@/lib/query-events"
import { navigate } from "@/lib/router"

import { Dialogs, useOpen } from "./dialogs"
import { Finder } from "./finder"
import { NewTunnel } from "./new-tunnel"
import { screens } from "./night"
import { Shell } from "./night/shell"
import { proposed } from "./proposed"
import { Feature, Proposals } from "./proposed/pages"
import { address, useRoute } from "./route"
import { Switcher } from "./switcher"
import { TodaysPage } from "./today"

function showToast(n: Notification) {
  if (n.dismissed) return
  const show = { error: toast.error, warning: toast.warning, success: toast.success, info: toast.info }[n.severity] ?? toast
  show(notificationTitle(n), { id: n.id, description: n.body, action: { label: "Open", onClick: () => navigate(notificationPage(n)) } })
}

const start = new URLSearchParams(window.location.search)
const bare = start.has("bare")
// The example data the page was opened with; changing it loads the page anew.
const fixture = start.get("fixture") ?? "mockup-busy"

export function App() {
  const { path, search } = useRoute()
  const { theme } = useTheme()

  // The address always has the data and the theme, so that it can be sent.
  const redirect = redirectFor(path)
  React.useEffect(() => {
    const q = new URLSearchParams(search)
    const shown = theme === "system" ? (document.documentElement.classList.contains("dark") ? "dark" : "light") : theme
    if (!redirect && q.get("theme") === shown && q.get("fixture") === fixture) return
    q.set("theme", shown)
    q.set("fixture", fixture)
    navigate(address(`${redirect ?? path}?${q}`, ""), { replace: true })
  }, [search, path, redirect, theme])

  return (
    <NotificationsProvider onEvent={showToast} onChange={(c) => queryCache.invalidate(changeInvalidations(c))}>
      <a href="#content" className="sr-only z-50 rounded bg-foreground px-3 py-2 text-background focus:not-sr-only focus:fixed focus:top-10 focus:left-2">
        Skip to the content
      </a>
      {!bare && <Switcher />}
      <Toaster position="bottom-right" mobileOffset={{ bottom: 80 }} />
      <Dialogs newTunnel={NewTunnel} find={(onClose, open) => <Finder open={open} onClose={onClose} />}>
        <Shortcut />
        <Shell>
          <Screen path={redirect ?? path} />
        </Shell>
      </Dialogs>
    </NotificationsProvider>
  )
}

function Shortcut() {
  const open = useOpen()
  useCommandShortcut(() => open({ kind: "find" }))
  return null
}

/** Screen is the new design's screen for a path, else today's page. */
function Screen({ path }: { path: string }) {
  const route = routeFor(path)
  const feature = proposed.find((p) => p.id === matchPath("/proposed/:id", path)?.id)
  const title = feature?.title ?? (path === "/proposed" ? "Proposed" : pageTitle(route) || "Overview")
  React.useEffect(() => {
    document.title = `${title} · ferrybox mockup`
  }, [title])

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

  if (feature) return <Feature key={feature.id} feature={feature} />
  if (path === "/proposed") return <Proposals />
  for (const [pattern, Drawn] of screens) {
    const p = matchPath(pattern, path)
    if (p) return <Drawn key={path} name={Object.values(p)[0] ?? ""} />
  }
  return <TodaysPage key={path} path={path} />
}
