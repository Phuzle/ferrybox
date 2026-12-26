// A guide beside the page. On a wide screen (1280 px) the page makes room
// and both are used at once; below that the panel lies over the page, and on
// a phone it is all there is until it closes.

import * as React from "react"
import { ArrowLeftIcon, ArrowUpRightIcon, BookOpenIcon, XIcon } from "lucide-react"

import { anchorId, Markdown } from "@/components/markdown"
import { Button } from "@/components/ui/button"
import { Skeleton } from "@/components/ui/skeleton"
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip"
import { useIsMobile } from "@/hooks/use-mobile"
import { guidePictures } from "@/lib/guide-files"
import { closeGuide, guideBack, guideExists, guideFor, guideURL, missingGuide, openedFrom, openGuide, readGuide, useGuide, type OpenGuide } from "@/lib/guides"
import type { GuideText } from "@/lib/markdown"
import { pressed } from "@/lib/shortcuts"

const buttonId = "guide-button"

export function GuidePanel() {
  const guide = useGuide()
  const phone = useIsMobile()
  const open = !!guide
  // On a phone the panel covers the page: nothing under it takes the focus.
  React.useEffect(() => {
    if (!open || !phone) return
    const under = [...document.querySelectorAll<HTMLElement>("[data-slot=sidebar-inset]")]
    const scroll = document.body.style.overflow
    document.body.style.overflow = "hidden"
    under.forEach((e) => (e.inert = true))
    return () => {
      document.body.style.overflow = scroll
      under.forEach((e) => (e.inert = false))
    }
  }, [open, phone])
  return guide ? <Panel guide={guide} modal={phone} /> : null
}

function close() {
  const from = openedFrom()
  closeGuide()
  // After the page is no longer inert.
  window.setTimeout(() => (from instanceof HTMLElement && from.isConnected && from !== document.body ? from : document.getElementById(buttonId))?.focus({ preventScroll: true }), 0)
}

function Panel({ guide, modal }: { guide: OpenGuide; modal: boolean }) {
  const { slug, anchor, at } = guide
  const [read, setRead] = React.useState<{ slug: string; text?: GuideText; failed?: boolean }>()
  // Once its title has scrolled away, the bar says which guide this is.
  const [scrolled, setScrolled] = React.useState(false)
  const title = React.useRef<HTMLHeadingElement>(null)
  const body = React.useRef<HTMLDivElement>(null)
  const text = read?.slug === slug ? read.text : undefined
  const failed = read?.slug === slug && read.failed

  React.useEffect(() => {
    let here = true
    readGuide(slug).then(
      (t) => here && setRead({ slug, text: t, failed: !t }),
      () => here && setRead({ slug, failed: true })
    )
    return () => {
      here = false
    }
  }, [slug])

  // The focus follows: to the title, or to the part that was asked for.
  React.useEffect(() => title.current?.focus({ preventScroll: true }), [at])
  React.useEffect(() => {
    if (!text) return
    const part = anchor ? document.getElementById(anchorId(anchor)) : null
    if (anchor && !part) missingGuide(`${slug}#${anchor}`)
    const scroller = body.current
    if (part && scroller) {
      // Not scrollIntoView: that would scroll the page beside it as well.
      scroller.scrollTop += part.getBoundingClientRect().top - scroller.getBoundingClientRect().top - 16
      part.focus({ preventScroll: true })
    } else scroller?.scrollTo({ top: 0 })
  }, [text, slug, anchor, at])

  React.useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      // A dialog or a menu that closed on this Escape has taken it, and a
      // field keeps its own.
      if (!pressed("guide.close", e) || e.defaultPrevented) return
      const t = e.target as HTMLElement
      if (t.closest?.("input,textarea,select,[contenteditable=true],[role=dialog]:not([data-guide])")) return
      close()
    }
    window.addEventListener("keydown", onKey)
    return () => window.removeEventListener("keydown", onKey)
  }, [])

  return (
    <aside
      data-guide
      role={modal ? "dialog" : undefined}
      aria-modal={modal || undefined}
      aria-label="Guide"
      className="fixed top-0 right-0 bottom-(--dock-h,0px) z-30 flex w-full flex-col bg-background shadow-2xl md:w-[27.5rem] md:border-l xl:sticky xl:bottom-auto xl:z-auto xl:h-svh xl:shrink-0 xl:shadow-none motion-safe:animate-in motion-safe:duration-150 motion-safe:fade-in motion-safe:max-xl:slide-in-from-right-4"
    >
      <div className="flex h-14 shrink-0 items-center gap-1 border-b pr-3 pl-5">
        {guide.back.length > 0 && (
          <IconButton label="Back" onClick={guideBack} className="-ml-2">
            <ArrowLeftIcon />
          </IconButton>
        )}
        <span className="flex min-w-0 flex-1 items-center gap-2 text-muted-foreground">
          {guide.back.length === 0 && <BookOpenIcon className="size-4 shrink-0" aria-hidden />}
          <span className="truncate">
            Guide{scrolled && text && <span className="text-foreground"> · {text.title}</span>}
          </span>
        </span>
        <Button variant="ghost" size="sm" className="text-muted-foreground" asChild>
          <a href={guideURL(guide)} target="_blank" rel="noopener noreferrer">
            Open in the browser
            <ArrowUpRightIcon data-icon="inline-end" aria-label="(new tab)" />
          </a>
        </Button>
        <IconButton label="Close the guide" onClick={close}>
          <XIcon />
        </IconButton>
      </div>
      <div ref={body} onScroll={(e) => setScrolled(e.currentTarget.scrollTop > 48)} className="relative min-h-0 flex-1 overflow-y-auto overscroll-contain">
        <div className="px-5 pt-6 pb-12">
          <h2 ref={title} tabIndex={-1} className="page-title outline-none">
            {text?.title ?? <span className="sr-only">Reading the guide</span>}
          </h2>
          {failed && <p className="mt-2 text-muted-foreground">This guide could not be read. Reload the page and try again.</p>}
          {!text && !failed && <GuideSkeleton />}
          {text && (
            <Markdown
              className="mt-3"
              blocks={text.blocks}
              links={{
                slug,
                exists: guideExists,
                onGuide: openGuide,
                // On a phone the panel covers the page that was asked for.
                onPage: modal ? closeGuide : undefined,
                guideHref: (s, a) => guideURL({ slug: s, anchor: a }),
                picture: (path) => guidePictures.get(path),
              }}
            />
          )}
          {text && slug !== "index" && guideExists("index") && (
            <Button variant="link" className="mt-8 h-auto p-0 text-muted-foreground" onClick={() => openGuide("index")}>
              All guides
            </Button>
          )}
        </div>
      </div>
    </aside>
  )
}

function GuideSkeleton() {
  return (
    <div className="flex flex-col gap-3 pt-2" aria-hidden>
      {[60, 95, 88, 92, 40].map((w) => (
        <Skeleton key={w} className="h-3" style={{ width: `${w}%` }} />
      ))}
    </div>
  )
}

function IconButton({ label, onClick, className, children }: { label: string; onClick: () => void; className?: string; children: React.ReactNode }) {
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <Button variant="ghost" size="icon" aria-label={label} className={className} onClick={onClick}>
          {children}
        </Button>
      </TooltipTrigger>
      <TooltipContent>{label}</TooltipContent>
    </Tooltip>
  )
}

// GuideButton is the header's: this page's guide, open or closed.
export function GuideButton({ path }: { path: string }) {
  const open = useGuide()
  const own = guideFor(path)
  const guide = own && guideExists(own.slug) ? own : { slug: "index" }
  const here = open?.slug === guide.slug
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <Button
          id={buttonId}
          variant="ghost"
          size="icon"
          aria-label="Guide"
          aria-expanded={here}
          onClick={() => {
            if (own && !guideExists(own.slug)) missingGuide(own.slug)
            if (here) close()
            else openGuide(guide.slug, "anchor" in guide ? guide.anchor : undefined)
          }}
        >
          <BookOpenIcon />
        </Button>
      </TooltipTrigger>
      <TooltipContent>{here ? "Close the guide" : "Guide to this page"}</TooltipContent>
    </Tooltip>
  )
}
