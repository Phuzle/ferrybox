// The guides' Markdown (lib/markdown, components/markdown): what docs/site
// uses is drawn, and whatever else stands in a file is shown as text.

import { describe, expect, test } from "bun:test"
import { renderToStaticMarkup } from "react-dom/server"

import { Markdown } from "@/components/markdown"
import { guideHead, linkTarget, parseGuide, parseMarkdown, resolvePath } from "@/lib/markdown"

const slugs = new Set(["index", "undo", "keys/install", "sync/connections", "sync/runs"])
const exists = (slug: string) => slugs.has(slug)

const html = (md: string, slug = "sync/connections") =>
  renderToStaticMarkup(
    <Markdown
      blocks={parseMarkdown(md)}
      links={{
        slug,
        exists,
        onGuide: () => {},
        guideHref: (s, a) => `https://docs.example/${s}${a ? `#${a}` : ""}`,
        picture: (p) => (p === "img/quay.png" ? "/assets/quay-1.png" : undefined),
      }}
    />
  )

describe("links", () => {
  test("a dashboard link opens that page", () => {
    expect(linkTarget("dashboard:/sync/runs?app=shop", "undo", exists)).toEqual({ to: "page", path: "/sync/runs?app=shop" })
    expect(html("Open [Runs](dashboard:/sync/runs).")).toContain('href="/sync/runs"')
  })

  test("a link to another guide stays in the guides, whatever folder it is in", () => {
    expect(linkTarget("runs.md", "sync/connections", exists)).toEqual({ to: "guide", slug: "sync/runs", anchor: undefined })
    expect(linkTarget("../keys/install.md#remove", "sync/connections", exists)).toEqual({ to: "guide", slug: "keys/install", anchor: "remove" })
    expect(linkTarget("#remove", "keys/install", exists)).toEqual({ to: "guide", slug: "keys/install", anchor: "remove" })
    expect(linkTarget("../README.md", "undo", exists)).toBeUndefined()
    expect(linkTarget("no-such.md", "undo", exists)).toBeUndefined()
    expect(resolvePath("undo", "../../etc/passwd")).toBeUndefined()
  })

  test("the web opens in a new tab that cannot reach this one", () => {
    const out = html("See [Docker](https://docs.docker.com/).")
    expect(out).toContain('href="https://docs.docker.com/"')
    expect(out).toContain('target="_blank"')
    expect(out).toContain("noopener")
  })

  test("any other address is text", () => {
    for (const href of ["javascript:alert(1)", "JavaScript:alert(1)", "java\tscript:alert(1)", " javascript:alert(1)", "data:text/html,x", "file:///etc/passwd", "vbscript:x", "//evil.example", "dashboard://evil.example", "dashboard:javascript:alert(1)", "\\\\evil", "https://"]) {
      expect(linkTarget(href, "undo", exists)).toBeUndefined()
      const out = html(`[press me](${href})`)
      expect(out.includes("<a")).toBeFalse()
      expect(out).toContain("press me")
    }
  })
})

describe("what a guide may not do", () => {
  test("HTML shows as it is written", () => {
    const out = html('<script>alert(1)</script>\n\nHi <img src=x onerror="alert(1)"> there\n\n# <b>x</b>\n\n`<i>`')
    expect(out).toContain("&lt;script&gt;alert(1)&lt;/script&gt;")
    expect(out).toContain("&lt;img src=x onerror=")
    expect(out).toContain("&lt;b&gt;x&lt;/b&gt;")
    for (const tag of ["<script", "<img", "<b>", "<i>"]) expect(out.includes(tag)).toBeFalse()
  })

  test("a picture comes from docs/site or not at all", () => {
    expect(html("![A quay](../img/quay.png)")).toContain('<img src="/assets/quay-1.png" alt="A quay"')
    for (const src of ["https://evil.example/t.png", "//evil.example/t.png", "data:image/svg+xml,x", "../img/none.png", "../../../x.png"]) {
      const out = html(`![A quay](${src})`)
      expect(out.includes("<img")).toBeFalse()
      expect(out).toContain("A quay")
    }
  })

  test("odd input ends", () => {
    for (const md of ["*".repeat(5000), "[".repeat(3000), "> ".repeat(500) + "x", "- ".repeat(500) + "x", "```\nopen", "| a |\n| - |", "<!-- open", "**a _b** c_", "`".repeat(999), "[a](b", "![", "\\"]) html(md)
  })
})

describe("text", () => {
  test("bold, italic, code and names with underscores", () => {
    const out = html("**Bold** and *so*, `a_b` in ~/.ssh/known_hosts and authorized_keys")
    expect(out).toContain(">Bold</strong>")
    expect(out).toContain("<em>so</em>")
    expect(out).toContain(">a_b</code>")
    expect(out).toContain("known_hosts and authorized_keys")
  })

  test("a code block keeps its lines and can be copied", () => {
    const out = html("```bash\nferrybox hosts ls\n  # <two>\n```")
    expect(out).toContain("<code>ferrybox hosts ls\n  # &lt;two&gt;</code>")
    expect(out).toContain('aria-label="Copy the code"')
  })

  test("lists, with a list and code inside", () => {
    const blocks = parseMarkdown("1. One\n2. Two\n   - in it\n\n   ```\n   ls\n   ```\n3. Three")
    expect(blocks).toHaveLength(1)
    const [list] = blocks
    if (list.t !== "list") throw new Error(list.t)
    expect(list.ordered).toBeTrue()
    expect(list.items.map((i) => i.map((b) => b.t))).toEqual([["p"], ["p", "list", "code"], ["p"]])
  })

  test("headings get the anchors GitHub gives them, or their own", () => {
    const g = parseGuide("# Undo\n\n## Take it back\n\n## Take it back\n\n### The app's ID?\n\n## All of it {#table}")
    expect(g.title).toBe("Undo")
    expect(g.headings.map((h) => h.id)).toEqual(["take-it-back", "take-it-back-1", "the-apps-id", "table"])
    expect(html("## Take it back")).toContain('id="guide-take-it-back"')
  })

  test("a callout says what it is", () => {
    const out = html("> [!WARNING]\n> This **deletes** it.")
    expect(out).toContain('role="note"')
    expect(out).toContain("Careful")
    expect(out.includes("[!WARNING]")).toBeFalse()
    expect(html("> Just a quote")).toContain("<blockquote")
  })

  test("two columns are a table; three, a list that fits beside a page", () => {
    const two = html("| A | B |\n| --- | ---: |\n| `a \\| b` | 2 |")
    expect(two).toContain("<table")
    expect(two).toContain(">a | b</code>")
    const three = html("| Change | Dashboard | Command |\n| --- | --- | --- |\n| Added a key | Remove | `ferrybox keys rm` |\n| Other | | `x` |")
    expect(three.includes("<table")).toBeFalse()
    expect(three).toContain(">Added a key</p>")
    expect(three.split(">Command</dt>")).toHaveLength(3)
    // An empty cell needs no name.
    expect(three.split(">Dashboard</dt>")).toHaveLength(2)
  })

  test("front matter is read, not shown", () => {
    const raw = '---\ntitle: "Runs"\ndescription: Every trip: when and what.\n---\n\nA run is one trip.\n\n## Logs\n'
    expect(guideHead(raw)).toEqual({ title: "Runs", description: "Every trip: when and what.", headings: [{ id: "logs", text: "Logs", level: 2 }] })
    expect(parseGuide(raw).blocks).toHaveLength(2)
  })
})
