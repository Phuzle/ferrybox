// Which page has which guide (lib/guides), and that those guides and the
// headings in them are in docs/site.

import { describe, expect, test } from "bun:test"
import { existsSync, readdirSync, readFileSync } from "node:fs"
import { join } from "node:path"

import { guideFor, guideURL, pageGuides } from "@/lib/guides"
import { linkTarget, parseGuide, type Block, type Inline } from "@/lib/markdown"
import { allPages, detailRoutes } from "@/lib/nav"
import { learnPages, tipsFor, type Know } from "@/lib/tips"

const web = join(import.meta.dirname, "..")
const site = join(web, "../docs/site")
const files = (dir: string, end: RegExp): string[] => (existsSync(dir) ? readdirSync(dir, { recursive: true }).map(String).filter((f) => end.test(f)) : [])

const guides = new Map(files(site, /\.md$/).map((f) => [f.replace(/\.md$/, ""), parseGuide(readFileSync(join(site, f), "utf8"))]))

// missing is what is asked for and not there: "sync/restore#restores-and-checks".
const missing = (refs: { slug: string; anchor?: string }[]) =>
  [...new Set(refs.filter(({ slug, anchor }) => !guides.has(slug) || (anchor && !guides.get(slug)!.headings.some((h) => h.id === anchor))).map(({ slug, anchor }) => (anchor ? `${slug}#${anchor}` : slug)))].sort()

describe("the table", () => {
  test("every page has a guide", () => {
    expect(allPages.map((p) => p.path).filter((p) => !guideFor(p))).toEqual([])
    expect(detailRoutes.map((d) => d.pattern).filter((p) => !guideFor(p))).toEqual([])
  })

  test("a page's own line wins, and the end of the address does not matter", () => {
    expect(guideFor("/sync/tasks/12")).toEqual({ slug: "sync/restore", anchor: "restores-and-checks" })
    expect(guideFor("/ssh/hosts/web-prod/setup")).toEqual({ slug: "ssh/server-setup", anchor: undefined })
    expect(guideFor("/keys/")).toEqual(guideFor("/keys"))
    expect(guideFor("/nowhere")).toBeUndefined()
  })

  test("no page is in it twice", () => {
    const patterns = pageGuides.map(([p]) => p)
    expect(new Set(patterns).size).toBe(patterns.length)
  })
})

test("a guide's public page", () => {
  expect(guideURL({ slug: "index" })).toBe("https://docs.phuzle.com/ferrybox")
  expect(guideURL({ slug: "sync/overview", anchor: "words" })).toBe("https://docs.phuzle.com/ferrybox/sync/overview#words")
})

describe("docs/site has", () => {
  test("the public pages that the READMEs link to", () => {
    const links = ["README.md", "SECURITY.md", "clients/js/README.md"].flatMap((f) => {
      const text = readFileSync(join(web, "..", f), "utf8")
      return [...text.matchAll(/docs\.phuzle\.com\/ferrybox(?:\/([\w/-]+))?(?:#([\w-]+))?/g)].map((m) => ({ slug: m[1] ?? "index", anchor: m[2] }))
    })
    expect(links.length).toBeGreaterThan(8)
    expect(missing(links)).toEqual([])
  })

  test("the guides of the table", () => {
    expect(missing(pageGuides.map(([, slug, anchor]) => ({ slug, anchor })))).toEqual([])
  })

  test("the guides of the tips", () => {
    const some: Know = { hosts: [], linked: true, profiles: 1, apps: 1, snapshots: 1, connections: [], pulls: [], schedules: [], forwards: 1 }
    const tips = [{}, some, { ...some, snapshots: 0 }].flatMap((k) => learnPages.flatMap((p) => tipsFor(p, k)))
    expect(missing(tips.flatMap((t) => ("guide" in t ? [{ slug: t.guide, anchor: t.anchor }] : [])))).toEqual([])
  })

  test("the guides that pages and parts name", () => {
    const src = join(web, "src")
    const refs = files(src, /\.tsx?$/).flatMap((f) => {
      const text = readFileSync(join(src, f), "utf8")
      return [
        ...[...text.matchAll(/<LearnMore slug="([^"]+)"(?: anchor="([^"]+)")?/g)].map((m) => ({ slug: m[1], anchor: m[2] })),
        ...[...text.matchAll(/\bguide="([^"]+)"/g)].map((m) => ({ slug: m[1] })),
        ...[...text.matchAll(/\bguide=?[:{]\s*\{\s*slug: "([^"]+)"(?:, anchor: "([^"]+)")?/g)].map((m) => ({ slug: m[1], anchor: m[2] })),
      ]
    })
    expect(refs.length).toBeGreaterThan(20)
    expect(missing(refs)).toEqual([])
  })

  test("no link that leads nowhere", () => {
    const dead: string[] = []
    const walk = (slug: string, x: Inline | Block | (Inline | Block)[] | unknown) => {
      if (Array.isArray(x)) return x.forEach((k) => walk(slug, k))
      if (!x || typeof x !== "object") return
      const l = x as Inline
      if (l.t === "link") {
        const to = linkTarget(l.href, slug, (s) => guides.has(s))
        if (!to || (to.to === "guide" && missing([to]).length)) dead.push(`${slug}: ${l.href}`)
      }
      Object.values(x).forEach((k) => walk(slug, k))
    }
    guides.forEach((g, slug) => walk(slug, g.blocks))
    expect(dead).toEqual([])
  })
})
