// The in-app guides: which page has which, and which one is open beside it.
// Their text is docs/site, the same files as the public docs.

import * as React from "react"

import { guideHeads, guideTexts } from "@/lib/guide-files"
import { parseGuide, type GuideText } from "@/lib/markdown"
import { matchPath } from "@/lib/paths"

export type GuideRef = { slug: string; anchor?: string }

// pageGuides is the one table of which page has which guide; a page's own
// line stands before the pattern that also fits it.
export const pageGuides: [pattern: string, slug: string, anchor?: string][] = [
  ["/", "dashboard"],
  ["/alerts", "alerts"],
  ["/alerts/now", "alerts"],
  ["/alerts/earlier", "alerts"],
  ["/alerts/rules", "alerts"],
  ["/alerts/channels", "alerts"],
  ["/alerts/:id", "alerts"],
  ["/timeline", "dashboard", "timeline"],
  ["/activity", "dashboard", "activity"],
  ["/about", "index"],
  ["/settings", "dashboard", "settings"],
  ["/settings/about", "index"],
  ["/settings/shortcuts", "dashboard", "keyboard-shortcuts"],
  ["/settings/:tab", "dashboard", "settings"],
  ["/keys", "keys/overview"],
  ["/keys/:id", "keys/install"],
  ["/ssh/hosts", "ssh/hosts"],
  ["/ssh/hosts/:name", "ssh/hosts"],
  ["/ssh/hosts/:name/setup", "ssh/server-setup"],
  ["/tunnels", "ssh/tunnels"],
  ["/tunnels/:id", "ssh/tunnels"],
  ["/apps", "apps/overview"],
  ["/apps/new", "apps/overview", "first-app"],
  ["/apps/domains", "apps/domains"],
  ["/apps/domains/:zone", "apps/domains", "dns-records"],
  ["/apps/code", "apps/code"],
  ["/apps/hosts", "apps/hosts"],
  ["/apps/hosts/:name", "apps/hosts", "use-this-host-for-apps"],
  ["/apps/deployments/:id", "apps/deployments"],
  ["/apps/:app/backups/restore", "apps/backups", "restore-with-a-button"],
  ["/apps/:app/:tab", "apps/overview", "the-apps-page"],
  ["/apps/:app", "apps/overview", "the-apps-page"],
  ["/sync/apps", "sync/overview"],
  ["/sync/apps/:app", "sync/overview"],
  ["/sync/apps/:app/restore", "sync/restore"],
  ["/sync/new", "sync/overview", "make-a-backup"],
  ["/sync/connections", "sync/connections"],
  ["/sync/connections/:name", "sync/connections"],
  ["/sync/runs", "sync/runs"],
  ["/sync/runs/:id", "sync/runs"],
  ["/sync/snapshots", "sync/restore"],
  ["/sync/snapshots/:tag", "sync/restore"],
  ["/sync/tasks", "sync/restore", "restores-and-checks"],
  ["/sync/tasks/:id", "sync/restore", "restores-and-checks"],
  ["/sync/integrity", "sync/checks", "integrity"],
  ["/sync/tests", "sync/checks", "test-restores"],
  ["/sync/tests/:id", "sync/checks", "test-restores"],
  ["/sync/storage", "sync/storage"],
  ["/docker/overview", "docker-dashboard"],
  ["/docker/containers", "docker-dashboard", "containers"],
  ["/docker/containers/:name", "docker-dashboard", "one-container"],
  ["/docker/colima", "docker-dashboard", "colima"],
  ["/docker/rules", "docker-rules"],
  ["/docker/rules/:id", "docker-rules"],
  ["/docker/cleanup", "docker-cleanup"],
  ["/aws/sso", "aws/sign-in"],
  ["/aws/sso/:name", "aws/sign-in"],
  ["/aws/profiles", "aws/sign-in"],
  ["/aws/profiles/:profile", "aws/sign-in"],
  ["/aws/databases", "aws/databases"],
  ["/aws/databases/:id", "aws/databases"],
  ["/aws/clusters", "aws/clusters"],
  ["/aws/clusters/:name", "aws/clusters"],
  ["/aws/contexts", "aws/clusters"],
  ["/aws/history", "undo"],
]

// guideFor is the guide of the page at path, if it has one.
export function guideFor(path: string): GuideRef | undefined {
  const p = path.length > 1 ? path.replace(/\/+$/, "") : path
  const hit = pageGuides.find(([pattern]) => pattern === p) ?? pageGuides.find(([pattern]) => matchPath(pattern, p))
  return hit && { slug: hit[1], anchor: hit[2] }
}

export const guideExists = (slug: string) => guideTexts.has(slug)

// docsURL is the public docs: docs/site of the last release (docs/release.md).
export const docsURL = "https://docs.phuzle.com/ferrybox"

// guideURL is a guide's public page.
export const guideURL = ({ slug, anchor }: GuideRef) => `${docsURL}${slug === "index" ? "" : `/${slug}`}${anchor ? `#${anchor}` : ""}`

// missingGuide tells who works on the dashboard; nobody else needs to know.
const told = new Set<string>()
export function missingGuide(what: string) {
  if (!import.meta.env?.DEV || told.has(what)) return
  told.add(what)
  console.info(`No guide ${what} in docs/site`)
}

export async function readGuide(slug: string): Promise<GuideText | undefined> {
  const read = guideTexts.get(slug)
  return read && parseGuide(await read())
}

// allGuides are every guide's title and headings, the ones that are here.
export const allGuides = () => [...guideHeads].map(([slug, head]) => ({ slug, ...head }))

// ---- the open guide

export type OpenGuide = GuideRef & {
  // at changes with every link, so the same one scrolls there again.
  at: number
  // back are the guides that led here.
  back: GuideRef[]
}

let current: OpenGuide | undefined
// opener is what had the focus when the panel opened: it gets it back.
let opener: Element | null = null
let count = 0
const listeners = new Set<() => void>()
const set = (g: OpenGuide | undefined) => {
  current = g
  listeners.forEach((f) => f())
}

export const openedFrom = () => opener

// openGuide shows a guide beside the page. A guide that is not in docs/site
// opens nothing.
export function openGuide(slug: string, anchor?: string) {
  if (!guideExists(slug)) return missingGuide(slug)
  if (!current) opener = typeof document === "undefined" ? null : document.activeElement
  const back = current && current.slug !== slug ? [...current.back, { slug: current.slug, anchor: current.anchor }] : (current?.back ?? [])
  set({ slug, anchor, at: ++count, back })
}

export function guideBack() {
  const to = current?.back.at(-1)
  if (current && to) set({ ...to, at: ++count, back: current.back.slice(0, -1) })
}

export const closeGuide = () => set(undefined)

const subscribe = (f: () => void) => {
  listeners.add(f)
  return () => void listeners.delete(f)
}

// useGuide is the guide that is open now.
export const useGuide = () => React.useSyncExternalStore(subscribe, () => current)
