// Links between objects (dashboard convention 1): where a host, a key, an
// AWS profile, a tunnel or a notification opens. Pages that only name an
// object (Home, the bell) link through these, so a detail page that lands
// later (a host's own page) is picked up in one place.

import type { Notification } from "@/lib/api"
import { profilePath, ssoPath } from "@/lib/aws"
import { hostPath } from "@/lib/hosts"
import { keyPath } from "@/lib/keys"
import { forwardPath, listedHere } from "@/lib/forwards"
import { alertsPage, allPages, detailRoutes } from "@/lib/nav"
import { buildPath, withSearch } from "@/lib/paths"

// detailHref is pattern's page for params when the dashboard has that
// detail page (lib/nav detailRoutes), else fallback.
export function detailHref(pattern: string, params: Record<string, string>, fallback: string): string {
  return detailRoutes.some((d) => d.pattern === pattern) ? buildPath(pattern, params) : fallback
}

// hostHref is a host's own page.
export function hostHref(name: string): string {
  return hostPath(name)
}

// hostsHref is the Hosts list showing only hosts in state ("down", "slow",
// "unknown").
export function hostsHref(status?: string): string {
  return withSearch("/ssh/hosts", { status })
}

export function keyHref(id: string): string {
  return keyPath(id)
}

// profileHref is an AWS profile's own page.
export function profileHref(profile: string): string {
  return profilePath(profile)
}

// ssoHref is an SSO session's own page (with its sign-in).
export function ssoHref(name: string): string {
  return ssoPath(name)
}

// tunnelHref is the page of the database an SSM tunnel goes to: its
// target is the database's endpoint, whose first label is the database's
// id. A tunnel with no such target opens the Databases list. A kubectl
// port-forward opens its EKS cluster's page when the daemon knows the
// cluster and its AWS profile, else the Clusters list (as notify's link).
export function tunnelHref(f: {
  host: string
  targetHost?: string
  via?: string
  kubeCluster?: string
  awsProfile?: string
}): string {
  if (f.via === "kubectl") {
    if (!f.kubeCluster || !f.awsProfile) return "/aws/clusters"
    return withSearch(buildPath("/aws/clusters/:name", { name: f.kubeCluster }), { profile: f.awsProfile })
  }
  const id = f.targetHost?.split(".")[0]
  if (!id) return withSearch("/aws/databases", { profile: f.host })
  return withSearch(buildPath("/aws/databases/:id", { id }), { profile: f.host })
}

// forwardHref is a saved forward's page: an SSM tunnel's database, any
// other forward's own page (/tunnels/:id), as the daemon's
// forwardLink.
export function forwardHref(f: { id: number; host: string; via?: string; targetHost?: string }): string {
  return listedHere(f) ? forwardPath(f.id) : tunnelHref(f)
}

// kindPages is the page for each kind of notification, as Page in
// internal/notify/link.go (the desktop alerts): keep the two in step
// (internal/notify/testdata/pages.json runs the same cases on both).
const kindPages: Record<string, string> = {
  "host.down": "/ssh/hosts",
  "host.up": "/ssh/hosts",
  // Saved forwards and SSM tunnels are listed on the databases page.
  "forward.dropped": "/aws/databases",
  "forward.back": "/aws/databases",
  "aws.session.expiring": "/aws/profiles",
  "aws.session.expired": "/aws/profiles",
  "key.installed": "/keys",
  "key.install_failed": "/keys",
  "sync.backup.failed": "/sync/apps",
  "sync.backup.late": "/sync/apps",
  "sync.backup.recovered": "/sync/apps",
  "sync.test.failed": "/sync/apps",
  "setup.failed": "/ssh/hosts",
  "setup.done": "/ssh/hosts",
  "docker.alert": "/docker/alerts", // leads on to /alerts/now
  "docker.recovered": "/docker/alerts",
  "docker.rule": "/docker/rules",
  "server.alert": "/alerts/now",
  "server.recovered": "/alerts/now",
  "ferrybox.update": "/settings/updates",
  "apps.cert.renew_failed": "/apps/domains",
  "apps.cert.expiring": "/apps/domains",
  "apps.login.expiring": "/apps/code",
  // prompt.waiting: Home lists waiting prompts.
}

// The other apps.* kinds (deployments, a new version) open
// the Apps list when their link is not known.

// linkPages are the dashboard's pages, and detailPrefixes the paths its
// detail pages sit under ("/ssh/hosts/" for /ssh/hosts/:name): the pages
// and details of notify.Page. A page below an object's own (its Restore)
// is not one: no alert links there, but for a host's setup (knownLink).
// Docker's alerts had pages of their own, and AWS's profiles were at
// /aws/sessions: links from then lead on (redirectFor in lib/nav). No alert links to /alerts itself.
export const linkPages = [...allPages.filter((p) => p !== alertsPage).map((p) => p.path), "/docker/alerts", "/aws/sessions"]
export const detailPrefixes = [...detailRoutes.filter((d) => /^[^:]*\/:\w+$/.test(d.pattern)).map((d) => d.pattern.replace(/[^/]*$/, "")), "/docker/alerts/", "/aws/sessions/"]

// detailSegment is one escaped path segment, as notify.Page's.
const detailSegment = /^[A-Za-z0-9._~%@+-]+$/

// knownLink says whether the dashboard has link's page: a page, or one
// plain segment (no "/", "..", or fragment) under a detail page's path,
// with any query. Exactly notify.Page's known.
function knownLink(link: string): boolean {
  const q = link.indexOf("?")
  let path = q < 0 ? link : link.slice(0, q)
  if (linkPages.includes(path)) return true
  // A host's setup: its name is checked like that of its own page.
  if (path.startsWith("/ssh/hosts/") && path.slice("/ssh/hosts/".length).endsWith("/setup")) path = path.slice(0, -"/setup".length)
  return detailPrefixes.some((d) => {
    if (!path.startsWith(d)) return false
    const rest = path.slice(d.length)
    return rest !== "." && rest !== ".." && detailSegment.test(rest)
  })
}

// linkPage is a link the daemon sent (the timeline's), when the dashboard has
// that page.
export const linkPage = (link: string | undefined): string | undefined => (link && knownLink(link) ? link : undefined)

// notificationPage is where a notification opens: its link when the
// dashboard has that page (a list or a detail page: a host's, an SSO
// session's, a profile's, a key's, a database's), else its kind's page,
// else Home. The bell, Home's Alerts card and the toasts all use it.
export function notificationPage(n: Pick<Notification, "kind" | "link">): string {
  const link = n.link ?? ""
  if (knownLink(link)) return link
  return kindPages[n.kind] ?? (n.kind.startsWith("apps.") ? "/apps" : "/")
}
