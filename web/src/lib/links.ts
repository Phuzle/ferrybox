// Links between objects (dashboard convention 1): where a host, a key, an
// AWS profile, a tunnel or a notification opens. Pages that only name an
// object (Home, the bell) link through these, so a detail page that lands
// later (a host's own page) is picked up in one place.

import type { Notification } from "@/lib/api"
import { keyPath } from "@/lib/keys"
import { detailRoutes, routeFor } from "@/lib/nav"
import { buildPath, withSearch } from "@/lib/paths"

// detailHref is pattern's page for params when the dashboard has that
// detail page (lib/nav detailRoutes), else fallback.
export function detailHref(pattern: string, params: Record<string, string>, fallback: string): string {
  return detailRoutes.some((d) => d.pattern === pattern) ? buildPath(pattern, params) : fallback
}

// hostHref is a host's page, or until it has one the Hosts list filtered
// to it.
export function hostHref(name: string): string {
  return detailHref("/ssh/hosts/:name", { name }, withSearch("/ssh/hosts", { q: name }))
}

// hostsHref is the Hosts list showing only hosts in state ("down", "slow",
// "unknown").
export function hostsHref(status?: string): string {
  return withSearch("/ssh/hosts", { status })
}

export function keyHref(id: string): string {
  return keyPath(id)
}

// profileHref is an AWS profile's page, or the Sessions page with the
// profile in the query.
export function profileHref(profile: string): string {
  return detailHref("/aws/sessions/:profile", { profile }, withSearch("/aws/sessions", { profile }))
}

// ssoHref is an SSO session's page (its sign-in), or the Sessions page
// with the session in the query.
export function ssoHref(name: string): string {
  return detailHref("/aws/sso/:name", { name }, withSearch("/aws/sessions", { session: name }))
}

// tunnelHref is the page of the database an SSM tunnel goes to: its
// target is the database's endpoint, whose first label is the database's
// id. A tunnel with no such target opens the Databases list.
export function tunnelHref(f: { host: string; targetHost?: string }): string {
  const id = f.targetHost?.split(".")[0]
  if (!id) return withSearch("/aws/databases", { profile: f.host })
  return withSearch(buildPath("/aws/databases/:id", { id }), { profile: f.host })
}

// kindPages is the page for each kind of notification, as Page in
// internal/notify/link.go (the desktop alerts): keep the two in step.
const kindPages: Record<string, string> = {
  "host.down": "/ssh/hosts",
  "host.up": "/ssh/hosts",
  // Saved forwards and SSM tunnels are listed on the databases page.
  "forward.dropped": "/aws/databases",
  "forward.back": "/aws/databases",
  "aws.session.expiring": "/aws/sessions",
  "aws.session.expired": "/aws/sessions",
  "key.installed": "/keys",
  "key.install_failed": "/keys",
  // prompt.waiting: Home lists waiting prompts.
}

// notificationPage is where a notification opens: its link when the
// dashboard has that page (a list or a detail page), else its kind's page,
// else Home. The bell, Home's Alerts card and the toasts all use it.
export function notificationPage(n: Pick<Notification, "kind" | "link">): string {
  const link = n.link ?? ""
  if (link.startsWith("/") && !link.startsWith("//") && routeFor(link.split("?")[0])) return link
  return kindPages[n.kind] ?? "/"
}
