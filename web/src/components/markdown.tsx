// Our own guides as React elements (lib/markdown reads them). Nothing here
// ever sets HTML: what a guide cannot say in Markdown shows as text.

import * as React from "react"
import { ArrowUpRightIcon, CheckIcon, CopyIcon, InfoIcon, LightbulbIcon, TriangleAlertIcon } from "lucide-react"

import { Button } from "@/components/ui/button"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { copyText } from "@/lib/actions"
import { linkTarget, resolvePath, type Align, type Block, type Callout, type Inline } from "@/lib/markdown"
import { Link, plainClick } from "@/lib/router"
import { cn } from "@/lib/utils"

export type MarkdownLinks = {
  // slug is the guide the text is from: its links are relative to it.
  slug: string
  exists: (slug: string) => boolean
  onGuide: (slug: string, anchor?: string) => void
  // onPage is told that a link to a page of the dashboard was followed.
  onPage?: () => void
  // guideHref is where a link to a guide leads in a new tab.
  guideHref: (slug: string, anchor?: string) => string
  // picture is the address of an image in docs/site, by its path there.
  picture: (path: string) => string | undefined
}

export function Markdown({ blocks, links, className }: { blocks: Block[]; links: MarkdownLinks; className?: string }) {
  return (
    <div className={cn("flex flex-col gap-4 leading-6 text-pretty", className)}>
      <Blocks blocks={blocks} links={links} />
    </div>
  )
}

function Blocks({ blocks, links }: { blocks: Block[]; links: MarkdownLinks }) {
  return blocks.map((b, i) => <BlockView key={i} b={b} links={links} />)
}

const alignClass: Record<Align, string> = { left: "", right: "text-right", center: "text-center" }

function BlockView({ b, links }: { b: Block; links: MarkdownLinks }) {
  const inline = (kids: Inline[]) => <Inlines kids={kids} links={links} />
  switch (b.t) {
    case "heading": {
      // The panel's title is the h2 above them.
      const H = b.level <= 2 ? "h3" : "h4"
      return (
        <H id={anchorId(b.id)} tabIndex={-1} className={cn("outline-none", b.level <= 2 ? "mt-4 text-[0.9375rem] font-medium first:mt-0" : "mt-1 font-medium")}>
          {inline(b.kids)}
        </H>
      )
    }
    case "p":
      return <p>{inline(b.kids)}</p>
    case "hr":
      return <hr className="border-border" />
    case "code":
      return <CodeBlock text={b.text} />
    case "list": {
      const L = b.ordered ? "ol" : "ul"
      return (
        <L start={b.ordered && b.start !== 1 ? b.start : undefined} className={cn("flex flex-col gap-1.5 pl-5 marker:text-muted-foreground", b.ordered ? "list-decimal marker:tabular-nums" : "list-disc")}>
          {b.items.map((item, i) => (
            <li key={i} className="pl-0.5">
              {/* A one-line item needs no paragraph around it. */}
              {item.map((x, n) => (x.t === "p" ? <p key={n} className={n > 0 ? "mt-2" : undefined}>{inline(x.kids)}</p> : <div key={n} className="mt-2 flex flex-col gap-2"><BlockView b={x} links={links} /></div>))}
            </li>
          ))}
        </L>
      )
    }
    case "table":
      // Three columns do not fit beside a page: each row is a small list
      // then, with the column's name before what stands in it.
      if (b.head.length > 2)
        return (
          <ul className="flex flex-col border-t">
            {b.rows.map((r, i) => (
              <li key={i} className="border-b py-3">
                <p className="font-medium">{inline(r[0] ?? [])}</p>
                <dl className="mt-1 grid grid-cols-[6.5rem_minmax(0,1fr)] gap-x-3 gap-y-1">
                  {r.slice(1).map((c, n) =>
                    c.length === 0 ? null : (
                      <React.Fragment key={n}>
                        <dt className="text-muted-foreground">{inline(b.head[n + 1] ?? [])}</dt>
                        <dd className="min-w-0">{inline(c)}</dd>
                      </React.Fragment>
                    )
                  )}
                </dl>
              </li>
            ))}
          </ul>
        )
      return (
        <Table>
          <TableHeader>
            <TableRow>
              {b.head.map((c, i) => (
                <TableHead key={i} className={cn("first:pl-0", alignClass[b.align[i]])}>
                  {inline(c)}
                </TableHead>
              ))}
            </TableRow>
          </TableHeader>
          <TableBody>
            {b.rows.map((r, i) => (
              <TableRow key={i} className="hover:bg-transparent">
                {r.map((c, n) => (
                  <TableCell key={n} className={cn("h-auto min-w-24 py-2 align-top whitespace-normal first:pl-0", alignClass[b.align[n]])}>
                    {inline(c)}
                  </TableCell>
                ))}
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )
    case "quote":
      return (
        <blockquote className="flex flex-col gap-2 border-l-2 pl-4 text-muted-foreground">
          <Blocks blocks={b.kids} links={links} />
        </blockquote>
      )
    case "callout":
      return <CalloutView kind={b.kind} kids={b.kids} links={links} />
  }
}

const callouts: Record<Callout, { word: string; icon: typeof InfoIcon; className: string }> = {
  tip: { word: "Tip", icon: LightbulbIcon, className: "text-primary" },
  note: { word: "Note", icon: InfoIcon, className: "text-muted-foreground" },
  warning: { word: "Careful", icon: TriangleAlertIcon, className: "text-warn-text" },
}

function CalloutView({ kind, kids, links }: { kind: Callout; kids: Block[]; links: MarkdownLinks }) {
  const { word, icon: Icon, className } = callouts[kind]
  return (
    <div role="note" className="flex gap-3 rounded-lg bg-muted px-3.5 py-3">
      <Icon className={cn("mt-1 size-4 shrink-0", className)} aria-hidden />
      <div className="flex min-w-0 flex-col gap-2">
        <span className="sr-only">{word}</span>
        <Blocks blocks={kids} links={links} />
      </div>
    </div>
  )
}

function CodeBlock({ text }: { text: string }) {
  const [copied, setCopied] = React.useState(false)
  return (
    <div className="group relative">
      {/* Long lines scroll, with the keyboard too. */}
      <pre tabIndex={0} aria-label="Code" className="overflow-x-auto rounded-lg border bg-card py-3 pr-11 pl-3.5 font-mono text-xs leading-5 outline-none focus-visible:ring-2 focus-visible:ring-ring">
        <code>{text}</code>
      </pre>
      <Button
        variant="ghost"
        size="icon-xs"
        aria-label="Copy the code"
        title="Copy"
        className="absolute top-2 right-2 bg-card text-muted-foreground"
        onClick={async () => {
          if (!(await copyText(text, "the code")).ok) return
          setCopied(true)
          window.setTimeout(() => setCopied(false), 1500)
        }}
      >
        {copied ? <CheckIcon /> : <CopyIcon />}
      </Button>
    </div>
  )
}

// anchorId keeps a guide's headings apart from the page's own ids.
export const anchorId = (id: string) => `guide-${id}`

const linkClass = "rounded-xs text-foreground underline decoration-muted-foreground/50 underline-offset-4 outline-none hover:decoration-current focus-visible:ring-2 focus-visible:ring-ring"

function Inlines({ kids, links }: { kids: Inline[]; links: MarkdownLinks }): React.ReactNode {
  return kids.map((k, i) => {
    switch (k.t) {
      case "text":
        return <React.Fragment key={i}>{k.text}</React.Fragment>
      case "br":
        return <br key={i} />
      case "code":
        return (
          <code key={i} className="rounded-sm bg-muted px-1 py-0.5 font-mono text-[0.92em] wrap-anywhere">
            {k.text}
          </code>
        )
      case "strong":
        return (
          <strong key={i} className="font-medium text-foreground">
            <Inlines kids={k.kids} links={links} />
          </strong>
        )
      case "em":
        return (
          <em key={i}>
            <Inlines kids={k.kids} links={links} />
          </em>
        )
      case "image":
        return <Picture key={i} src={k.src} alt={k.alt} links={links} />
      case "link":
        return <GuideLink key={i} href={k.href} kids={k.kids} links={links} />
    }
  })
}

function GuideLink({ href, kids, links }: { href: string; kids: Inline[]; links: MarkdownLinks }) {
  const to = linkTarget(href, links.slug, links.exists)
  const text = <Inlines kids={kids} links={links} />
  if (!to) return text
  if (to.to === "page")
    return (
      <Link href={to.path} className={linkClass} onClick={(e) => plainClick(e) && links.onPage?.()}>
        {text}
      </Link>
    )
  if (to.to === "web")
    return (
      <a href={to.href} target="_blank" rel="noopener noreferrer" className={linkClass}>
        {text}
        <ArrowUpRightIcon className="ml-0.5 inline size-3 align-baseline text-muted-foreground" aria-label="(new tab)" />
      </a>
    )
  return (
    <a
      href={links.guideHref(to.slug, to.anchor)}
      className={linkClass}
      onClick={(e) => {
        if (!plainClick(e)) return
        e.preventDefault()
        links.onGuide(to.slug, to.anchor)
      }}
    >
      {text}
    </a>
  )
}

function Picture({ src, alt, links }: { src: string; alt: string; links: MarkdownLinks }) {
  const path = /^[a-z][a-z\d+.-]*:|^\/\//i.test(src) ? undefined : resolvePath(links.slug, src)
  const url = path && links.picture(path)
  if (!url) return alt
  return <img src={url} alt={alt} loading="lazy" className="my-1 h-auto max-w-full rounded-lg border" />
}
