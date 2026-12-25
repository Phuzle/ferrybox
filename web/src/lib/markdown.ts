// Our guides' Markdown as data (no HTML at any point): what docs/site uses
// and nothing more. components/markdown.tsx draws it. Raw HTML in a guide is
// text here, so it shows as it is written.

export type Inline =
  | { t: "text"; text: string }
  | { t: "code"; text: string }
  | { t: "strong" | "em"; kids: Inline[] }
  | { t: "link"; href: string; kids: Inline[] }
  | { t: "image"; src: string; alt: string }
  | { t: "br" }

export type Block =
  | { t: "heading"; level: number; id: string; kids: Inline[] }
  | { t: "p"; kids: Inline[] }
  | { t: "code"; lang: string; text: string }
  | { t: "list"; ordered: boolean; start: number; items: Block[][] }
  | { t: "table"; head: Inline[][]; align: Align[]; rows: Inline[][][] }
  | { t: "quote"; kids: Block[] }
  | { t: "callout"; kind: Callout; kids: Block[] }
  | { t: "hr" }

export type Align = "left" | "right" | "center"
export type Callout = "tip" | "note" | "warning"

export type Heading = { id: string; text: string; level: number }
// GuideHead is what the command box knows of a guide before it is read.
export type GuideHead = { title: string; description: string; headings: Heading[] }
export type GuideText = GuideHead & { blocks: Block[] }

// ---- inline

const escapable = /[\\`*_{}[\]()#+\-.!|<>~]/

// closing finds where the bracket opened at i ends, or -1.
function closing(s: string, i: number, open: string, close: string): number {
  let depth = 0
  for (let j = i; j < s.length; j++) {
    if (s[j] === "\\") j++
    else if (s[j] === open) depth++
    else if (s[j] === close && --depth === 0) return j
  }
  return -1
}

export function parseInline(s: string, depth = 0): Inline[] {
  const out: Inline[] = []
  let text = ""
  const flush = () => {
    if (text) out.push({ t: "text", text })
    text = ""
  }
  const put = (x: Inline) => {
    flush()
    out.push(x)
  }
  if (depth > 8) return [{ t: "text", text: s }]
  for (let i = 0; i < s.length; ) {
    const c = s[i]
    if (c === "\\" && i + 1 < s.length && escapable.test(s[i + 1])) {
      text += s[i + 1]
      i += 2
      continue
    }
    if (c === "\n") {
      // Two spaces or a backslash at the end of a line break it.
      if (/( {2,}|\\)$/.test(text)) {
        text = text.replace(/( {2,}|\\)$/, "")
        put({ t: "br" })
      } else text += " "
      i++
      continue
    }
    if (c === "`") {
      const ticks = /^`+/.exec(s.slice(i))![0]
      let end = s.indexOf(ticks, i + ticks.length)
      while (end >= 0 && s[end + ticks.length] === "`") {
        while (s[end] === "`") end++
        end = s.indexOf(ticks, end)
      }
      if (end >= 0) {
        const code = s.slice(i + ticks.length, end).replaceAll("\n", " ")
        put({ t: "code", text: /^ .*[^ ].* $/.test(code) ? code.slice(1, -1) : code })
        i = end + ticks.length
      } else {
        text += ticks
        i += ticks.length
      }
      continue
    }
    if (c === "[" || (c === "!" && s[i + 1] === "[")) {
      const image = c === "!"
      const from = image ? i + 1 : i
      const mid = closing(s, from, "[", "]")
      const end = mid > 0 && s[mid + 1] === "(" ? closing(s, mid + 1, "(", ")") : -1
      if (end > 0) {
        const label = s.slice(from + 1, mid)
        // A title after the address ("a.md "Title"") is left out.
        const href = s.slice(mid + 2, end).trim().replace(/\s+(".*"|'.*')$/s, "").replace(/^<(.*)>$/, "$1")
        put(image ? { t: "image", src: href, alt: label } : { t: "link", href, kids: parseInline(label, depth + 1) })
        i = end + 1
        continue
      }
    }
    if (c === "<") {
      const m = /^<(https?:\/\/[^\s<>]+)>/.exec(s.slice(i))
      if (m) {
        put({ t: "link", href: m[1], kids: [{ t: "text", text: m[1] }] })
        i += m[0].length
        continue
      }
    }
    if (c === "*" || c === "_") {
      const mark = s[i + 1] === c ? c + c : c
      const before = i > 0 ? s[i - 1] : " "
      const next = s[i + mark.length]
      // An underscore inside a word (known_hosts) is a letter.
      const opens = !!next && !/\s/.test(next) && !(c === "_" && /\w/.test(before))
      const end = opens ? emphasisEnd(s, i + mark.length, mark) : -1
      if (end > 0) {
        put({ t: mark.length === 2 ? "strong" : "em", kids: parseInline(s.slice(i + mark.length, end), depth + 1) })
        i = end + mark.length
      } else {
        text += mark
        i += mark.length
      }
      continue
    }
    text += c
    i++
  }
  flush()
  return out
}

function emphasisEnd(s: string, from: number, mark: string): number {
  const c = mark[0]
  for (let j = from; j < s.length; j++) {
    if (s[j] === "\\") j++
    else if (s[j] === "`") {
      const end = s.indexOf("`", j + 1)
      if (end > 0) j = end
    } else if (s[j] === c) {
      let n = 1
      while (s[j + n] === c) n++
      const after = s[j + n]
      if (n >= mark.length && (mark.length === 2 || n !== 2) && !/\s/.test(s[j - 1]) && !(c === "_" && after && /\w/.test(after))) return j + n - mark.length
      j += n - 1
    }
  }
  return -1
}

// plain is what inline text says, without its marks.
export const plain = (kids: Inline[]): string =>
  kids.map((k) => (k.t === "text" || k.t === "code" ? k.text : k.t === "image" ? k.alt : k.t === "br" ? " " : plain(k.kids))).join("")

// ---- blocks

const fence = /^( {0,3})(`{3,}|~{3,})\s*([^\s`]*).*$/
const heading = /^ {0,3}(#{1,6})\s+(.*?)\s*#*\s*$/
const bullet = /^( {0,3})([-*+]|\d{1,9}[.)])(\s+|$)/
const rule = /^ {0,3}([-*_])(\s*\1){2,}\s*$/
const quote = /^ {0,3}> ?/
const tableRule = /^\s*\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)*\|?\s*$/

// headingId is the anchor GitHub gives a heading, or the one written after
// it as {#id}.
const headingId = (text: string) =>
  text
    .toLowerCase()
    .replace(/[^\p{L}\p{N}\s_-]/gu, "")
    .trim()
    .replace(/\s/g, "-")

function cells(line: string): string[] {
  const out: string[] = []
  let cell = ""
  const s = line.trim().replace(/^\|/, "").replace(/(^|[^\\])\|$/, "$1")
  for (let i = 0; i < s.length; i++) {
    if (s[i] === "\\" && s[i + 1] === "|") {
      cell += "|"
      i++
    } else if (s[i] === "|") {
      out.push(cell.trim())
      cell = ""
    } else cell += s[i]
  }
  return [...out, cell.trim()]
}

type Ids = Map<string, number>

function parse(lines: string[], ids: Ids, depth: number): Block[] {
  const out: Block[] = []
  let para: string[] = []
  const flush = () => {
    if (para.length) out.push({ t: "p", kids: parseInline(para.join("\n").trim()) })
    para = []
  }
  // Deeper than anyone writes: text.
  if (depth > 12) return [{ t: "p", kids: [{ t: "text", text: lines.join(" ") }] }]
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i]
    if (!line.trim()) {
      flush()
      continue
    }
    let m = fence.exec(line)
    if (m) {
      flush()
      const [, indent, marks, lang] = m
      const body: string[] = []
      while (++i < lines.length && !(lines[i].trim().startsWith(marks) && !lines[i].trim().slice(marks.length).replaceAll(marks[0], ""))) body.push(lines[i].startsWith(indent) ? lines[i].slice(indent.length) : lines[i])
      out.push({ t: "code", lang, text: body.join("\n") })
      continue
    }
    m = heading.exec(line)
    if (m) {
      flush()
      const own = /^(.*?)\s*\{#([\w-]+)\}$/.exec(m[2])
      const kids = parseInline(own ? own[1] : m[2])
      const base = own ? own[2] : headingId(plain(kids))
      const seen = ids.get(base) ?? 0
      ids.set(base, seen + 1)
      out.push({ t: "heading", level: m[1].length, id: seen ? `${base}-${seen}` : base, kids })
      continue
    }
    if (rule.test(line)) {
      flush()
      out.push({ t: "hr" })
      continue
    }
    // A comment on lines of its own is for who edits the guide.
    if (!para.length && /^\s*<!--/.test(line)) {
      let end = i
      while (end < lines.length && !lines[end].includes("-->")) end++
      if (end < lines.length && /-->\s*$/.test(lines[end])) {
        i = end
        continue
      }
    }
    if (quote.test(line)) {
      flush()
      const body: string[] = []
      for (; i < lines.length && lines[i].trim() && (quote.test(lines[i]) || !startsBlock(lines[i])); i++) body.push(lines[i].replace(quote, ""))
      i--
      const kind = /^\s*\[!(TIP|NOTE|WARNING|IMPORTANT|CAUTION)\]\s*$/i.exec(body[0])?.[1].toLowerCase()
      if (kind) out.push({ t: "callout", kind: kind === "tip" ? "tip" : kind === "note" || kind === "important" ? "note" : "warning", kids: parse(body.slice(1), ids, depth + 1) })
      else out.push({ t: "quote", kids: parse(body, ids, depth + 1) })
      continue
    }
    m = bullet.exec(line)
    // "2019. was a year" in the middle of a paragraph is not a list.
    if (m && !(para.length && /\d/.test(m[2]) && parseInt(m[2]) !== 1)) {
      flush()
      const ordered = /\d/.test(m[2])
      const items: Block[][] = []
      const start = ordered ? parseInt(m[2]) : 1
      while (i < lines.length) {
        const b = bullet.exec(lines[i])
        if (!b || /\d/.test(b[2]) !== ordered || rule.test(lines[i])) break
        // What belongs to the item is indented to its text.
        const width = b[1].length + b[2].length + Math.min(b[3].length || 1, 4)
        const body = [lines[i].slice(b[0].length)]
        for (i++; i < lines.length; i++) {
          const l = lines[i]
          const indent = l.search(/\S/)
          if (indent < 0) {
            // A blank line ends the item unless an indented one follows.
            const more = lines.slice(i + 1).find((x) => x.trim())
            if (!more || more.search(/\S/) < Math.min(width, 2)) break
            body.push("")
          } else if (indent >= Math.min(width, 2)) body.push(l.slice(Math.min(indent, width)))
          else if (startsBlock(l) || !lines[i - 1].trim()) break
          else body.push(l.trim())
        }
        items.push(parse(body, ids, depth + 1))
        // Blank lines between items.
        let j = i
        while (j < lines.length && !lines[j].trim()) j++
        if (j < lines.length && bullet.test(lines[j])) i = j
      }
      i--
      out.push({ t: "list", ordered, start, items })
      continue
    }
    if (line.includes("|") && !para.length && i + 1 < lines.length && lines[i + 1].includes("-") && tableRule.test(lines[i + 1]) && cells(line).length === cells(lines[i + 1]).length) {
      const head = cells(line)
      const align = cells(lines[i + 1]).map((c): Align => (/^:-+:$/.test(c) ? "center" : /-:$/.test(c) ? "right" : "left"))
      const rows: Inline[][][] = []
      for (i += 2; i < lines.length && lines[i].trim() && lines[i].includes("|"); i++) {
        const row = cells(lines[i])
        rows.push(head.map((_, n) => parseInline(row[n] ?? "")))
      }
      i--
      out.push({ t: "table", head: head.map((c) => parseInline(c)), align, rows })
      continue
    }
    para.push(para.length ? line.trimStart() : line)
  }
  flush()
  return out
}

const startsBlock = (l: string) => fence.test(l) || heading.test(l) || bullet.test(l) || quote.test(l) || rule.test(l)

export function parseMarkdown(md: string): Block[] {
  return parse(md.replace(/\r\n?/g, "\n").replaceAll("\t", "    ").split("\n"), new Map(), 0)
}

// ---- a guide: front matter, then Markdown

function frontMatter(raw: string): { data: Record<string, string>; body: string } {
  const m = /^---\n([\s\S]*?)\n---(?:\n|$)/.exec(raw.replace(/^\uFEFF/, "").replace(/\r\n?/g, "\n"))
  if (!m) return { data: {}, body: raw }
  const data: Record<string, string> = {}
  for (const line of m[1].split("\n")) {
    const kv = /^([\w-]+):\s*(.*?)\s*$/.exec(line)
    if (kv) data[kv[1]] = kv[2].replace(/^(["'])(.*)\1$/, "$2")
  }
  return { data, body: raw.replace(/^\uFEFF/, "").replace(/\r\n?/g, "\n").slice(m[0].length) }
}

export function parseGuide(raw: string): GuideText {
  const { data, body } = frontMatter(raw)
  let blocks = parseMarkdown(body)
  const first = blocks[0]
  const h1 = first?.t === "heading" && first.level === 1 ? plain(first.kids) : undefined
  // The panel shows the title itself.
  if (h1 !== undefined) blocks = blocks.slice(1)
  return {
    title: data.title || h1 || "Guide",
    description: data.description ?? "",
    headings: blocks.flatMap((b) => (b.t === "heading" ? [{ id: b.id, text: plain(b.kids), level: b.level }] : [])),
    blocks,
  }
}

export function guideHead(raw: string): GuideHead {
  const { title, description, headings } = parseGuide(raw)
  return { title, description, headings }
}

// ---- links

export type Target =
  | { to: "guide"; slug: string; anchor?: string }
  | { to: "page"; path: string }
  | { to: "web"; href: string }

// resolvePath joins a guide's relative path to where the guide is:
// ("sync/runs", "../keys/install.md") is "keys/install.md"; undefined
// outside of docs/site.
export function resolvePath(from: string, rel: string): string | undefined {
  const parts = rel.startsWith("/") ? [] : from.split("/").slice(0, -1)
  for (const p of rel.split("/")) {
    if (p === "..") {
      if (!parts.length) return undefined
      parts.pop()
    } else if (p && p !== ".") parts.push(p)
  }
  return parts.join("/")
}

// linkTarget is where a link in the guide `from` leads: another guide, a
// page of the dashboard (dashboard:/sync/runs) or the web. Undefined for
// anything else, which is then shown as text.
export function linkTarget(href: string, from: string, exists: (slug: string) => boolean): Target | undefined {
  // Control characters have no place in an address.
  if (/[\p{Cc}\s\\]/u.test(href)) return undefined
  const page = /^dashboard:(\/(?!\/).*)$/.exec(href)
  if (page) return { to: "page", path: page[1] }
  if (/^https?:\/\//i.test(href)) return URL.canParse(href) ? { to: "web", href } : undefined
  if (/^[a-z][a-z\d+.-]*:/i.test(href) || href.startsWith("//")) return undefined
  const [path, anchor] = href.split("#", 2)
  const slug = path ? resolvePath(from, path)?.replace(/\.md$/, "").replace(/(^|\/)index$/, "$1index") : from
  const known = slug === "" ? "index" : slug
  return known !== undefined && exists(known) ? { to: "guide", slug: known, anchor: anchor || undefined } : undefined
}
