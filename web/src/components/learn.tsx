// What fills a page with little in it: a picture and how to begin when there
// is nothing, and a few tips under a short list. A page that is full has
// neither.

import * as React from "react"
import { ArrowRightIcon, BookOpenIcon } from "lucide-react"
import { toast } from "sonner"

import { Illustration, type IllustrationName } from "@/components/illustrations"
import { Button } from "@/components/ui/button"
import { guideExists, guideURL, missingGuide, openGuide, type GuideRef } from "@/lib/guides"
import { queryCache } from "@/lib/query"
import { Link, plainClick } from "@/lib/router"
import { hideTips, knowFrom, tipsFor, tipsShow, unhideTips, useTips, useTipsHidden, type LearnPage, type Tip } from "@/lib/tips"
import { useCacheVersion } from "@/lib/use-query"
import { cn } from "@/lib/utils"

const quietLink = "rounded-xs text-foreground underline decoration-muted-foreground/40 underline-offset-4 outline-none hover:decoration-current focus-visible:ring-2 focus-visible:ring-ring"

// GuideAnchor opens a guide beside the page; with a middle click, its public
// page. Without that guide it is nothing (a note in the console says so).
function GuideAnchor({ slug, anchor, className, children }: GuideRef & { className?: string; children: React.ReactNode }) {
  if (!guideExists(slug)) {
    missingGuide(slug)
    return null
  }
  return (
    <a
      href={guideURL({ slug, anchor })}
      className={className}
      onClick={(e) => {
        if (!plainClick(e)) return
        e.preventDefault()
        openGuide(slug, anchor)
      }}
    >
      {children}
    </a>
  )
}

// LearnMore ends a page's one line under its title. what says of what, to
// a screen reader.
export function LearnMore({ slug, anchor, what }: GuideRef & { what?: string }) {
  return (
    <GuideAnchor slug={slug} anchor={anchor} className={cn(quietLink, "whitespace-nowrap")}>
      Learn more{what && <span className="sr-only"> about {what}</span>}
    </GuideAnchor>
  )
}

// EmptyPage is a list without anything in it: what it is for, how it works
// in at most three steps, and where to begin.
export function EmptyPage({
  illustration,
  title,
  text,
  steps = [],
  action,
  guide,
}: {
  illustration: IllustrationName
  title: string
  // text is one more sentence, if the title does not say it all.
  text?: React.ReactNode
  steps?: React.ReactNode[]
  action?: React.ReactNode
  // guide is this page's: a slug, or a slug and a heading in it.
  guide?: string | GuideRef
}) {
  const ref = typeof guide === "string" ? { slug: guide } : guide
  return (
    // The room for it depends on the guide beside the page, not on the window.
    <section className="@container pt-2 pb-6 lg:pt-6" aria-label={title}>
      <div className="grid items-center gap-x-10 gap-y-6 @xl:grid-cols-[minmax(0,1fr)_13rem] @4xl:gap-x-14 @4xl:grid-cols-[minmax(0,1fr)_24rem]">
        <Illustration name={illustration} className="w-full max-w-60 justify-self-center @xl:order-last @xl:max-w-none" />
        <div className="flex max-w-xl min-w-0 flex-col items-start">
          <h2 className="text-lg font-medium tracking-[-0.01em]">{title}</h2>
          {text && <p className="mt-1.5 leading-6 text-pretty text-muted-foreground">{text}</p>}
          {steps.length > 0 && (
            <ol className="mt-5 flex flex-col gap-3">
              {steps.map((s, i) => (
                <li key={i} className="flex gap-3 leading-6">
                  <span aria-hidden className="mt-0.5 flex size-5 shrink-0 items-center justify-center rounded-full border text-[0.6875rem] text-muted-foreground tabular-nums">
                    {i + 1}
                  </span>
                  <span className="min-w-0 text-pretty">{s}</span>
                </li>
              ))}
            </ol>
          )}
          {(action || ref) && (
            <div className="mt-7 flex flex-wrap items-center gap-2">
              {action}
              {ref && guideExists(ref.slug) && (
                <Button variant={action ? "ghost" : "outline"} className={action ? "text-muted-foreground" : undefined} onClick={() => openGuide(ref.slug, ref.anchor)}>
                  <BookOpenIcon data-icon="inline-start" />
                  Read the guide
                </Button>
              )}
            </div>
          )}
        </div>
      </div>
    </section>
  )
}

const picture: Record<LearnPage, IllustrationName> = {
  keys: "keys",
  key: "keys",
  hosts: "hosts",
  host: "hosts",
  usage: "hosts",
  tunnels: "tunnels",
  apps: "apps",
  app: "apps",
  connections: "connections",
  connection: "connections",
  runs: "runs",
  snapshots: "snapshots",
  tasks: "tasks",
  task: "tasks",
  integrity: "integrity",
  tests: "tests",
  storage: "storage",
  sso: "aws",
  sessions: "aws",
  databases: "databases",
  clusters: "clusters",
  contexts: "clusters",
  timeline: "timeline",
  history: "timeline",
}

// Learn is the band of tips under a list of count rows; a long list has
// none.
export function Learn({ page, count }: { page: LearnPage; count: number }) {
  const [on] = useTips()
  const hidden = useTipsHidden(page)
  // What the tips go by is read after the page.
  useCacheVersion()
  if (!tipsShow({ count, on, hidden })) return null
  const tips = tipsFor(page, knowFrom(queryCache))
  if (tips.length === 0) return null
  const hide = () => {
    hideTips(page)
    toast.success("Tips hidden on this page", { description: "Settings, General brings them back.", action: { label: "Undo", onClick: () => unhideTips(page) } })
  }
  return (
    <aside aria-label="Tips" className="group/tips mt-4 flex items-start gap-7 rounded-xl bg-muted/60 py-5 pr-4 pl-5 sm:pl-8 dark:bg-card">
      <Illustration name={picture[page]} size="spot" className="hidden w-28 self-center sm:block" />
      <div className="min-w-0 flex-1">
        <div className="flex items-center justify-between gap-3">
          <h2 className="section-title">Good to know</h2>
          <Button variant="ghost" size="xs" className="text-muted-foreground" onClick={hide}>
            Hide<span className="sr-only"> the tips on this page</span>
          </Button>
        </div>
        <ul className="mt-1.5 flex flex-col gap-2.5 sm:gap-1.5">
          {tips.map((t) => (
            <li key={t.text} className="max-w-3xl leading-6 text-pretty text-muted-foreground">
              {t.text} <TipLink tip={t} />
            </li>
          ))}
        </ul>
      </div>
    </aside>
  )
}

function TipLink({ tip }: { tip: Tip }) {
  if (!tip.label) return null
  const className = cn(quietLink, "inline-flex items-center gap-1 whitespace-nowrap")
  if ("guide" in tip)
    return (
      <GuideAnchor slug={tip.guide} anchor={tip.anchor} className={className}>
        {tip.label}
      </GuideAnchor>
    )
  return (
    <Link href={tip.href} className={className}>
      {tip.label}
      <ArrowRightIcon className="size-3 text-muted-foreground" aria-hidden />
    </Link>
  )
}
