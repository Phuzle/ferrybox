// The host page's "Server setup": what ferrybox knows of the server, and the
// one next thing to do.

import * as React from "react"
import { ArrowRightIcon, PlusIcon, WandSparklesIcon } from "lucide-react"

import { Section } from "@/components/page"
import {
  LookButton,
  LookProgress,
  useHostSetup,
  useLook,
} from "@/components/server-setup-bits"
import { State } from "@/components/state"
import { Button } from "@/components/ui/button"
import { Skeleton } from "@/components/ui/skeleton"
import { errorMessage } from "@/lib/actions"
import { routeMissing } from "@/lib/aws-databases"
import { sentence, timeAgo } from "@/lib/format"
import { Link } from "@/lib/router"
import {
  appliedAt,
  lastRun,
  runWords,
  setupKeys,
  setupPath,
  staleLook,
  verdict,
  type Plugin,
} from "@/lib/server-setup"
import type { Tone } from "@/lib/tone"
import { useQuery } from "@/lib/use-query"

export function ServerSetupCard({ name }: { name: string }) {
  const setup = useHostSetup(name)
  const looking = useLook(name)
  const plugins = useQuery<{ plugins: Plugin[] }>(
    setup.data?.look?.applied?.length ? setupKeys.plugins : null,
    { staleMs: 300_000 }
  )
  // An older daemon has no server setup.
  if (routeMissing(setup.error)) return null

  const { look } = setup.data ?? {}
  const run = lastRun(setup.data)
  // A run that did not end well is what matters until somebody looks again.
  const open =
    run &&
    run.state !== "done" &&
    (run.state === "running" ||
      !look ||
      Date.parse(look.at) < Date.parse(run.ended ?? run.started))
      ? run
      : undefined

  let body: React.ReactNode
  if (!setup.data)
    body = setup.error ? (
      <Line tone="idle" title="Could not read it">
        {errorMessage(setup.error)}
      </Line>
    ) : (
      <Skeleton className="h-10 w-full max-w-md" />
    )
  else if (open) {
    const w = runWords(open)
    body = (
      <Line
        tone={w.tone}
        spin={open.state === "running"}
        title={w.title}
        action={
          <Button
            asChild
            variant={open.state === "running" ? "outline" : "default"}
          >
            <Link href={setupPath(name, { run: open.id })}>
              {open.state === "running" ? "Watch it" : "Open the setup"}
              <ArrowRightIcon data-icon="inline-end" />
            </Link>
          </Button>
        }
      >
        {w.what}
      </Line>
    )
  } else if (looking.busy || looking.error) body = null
  else if (!look)
    body = (
      <Line action={<LookButton looking={looking} variant="outline" />}>
        New server? ferrybox can give it a login user, a firewall, automatic
        updates, and tools such as Docker. Looking logs in and reads; it changes
        nothing.
      </Line>
    )
  else {
    const v = verdict(look)
    const stale = staleLook(setup.data)
    const again = <LookButton looking={looking} again variant="ghost" />
    const names = (look.applied ?? []).map(
      (a) => plugins.data?.plugins.find((p) => p.id === a.id)?.name ?? a.id
    )
    const at = appliedAt(look)
    if (v.id === "ready")
      body = (
        <Line
          tone="ok"
          title={at ? `Set up ${timeAgo(at)}` : v.title}
          action={
            <>
              {again}
              <Button asChild variant="outline">
                <Link href={setupPath(name, { stage: "choose" })}>
                  <PlusIcon data-icon="inline-start" />
                  Add addons
                </Link>
              </Button>
            </>
          }
        >
          {names.join(", ")}
          {look.reboot_needed && (
            <State tone="warn" className="mt-1.5 flex whitespace-normal">
              <span>
                It needs a restart to finish its updates. Restart it when that
                suits you.
              </span>
            </State>
          )}
        </Line>
      )
    else
      body = (
        <Line
          tone={v.tone}
          title={v.title}
          action={
            <>
              {again}
              {v.id !== "unsupported" && (
                <Button
                  asChild
                  variant={v.id === "new" ? "default" : "outline"}
                >
                  <Link href={setupPath(name)}>
                    {!v.stop && <WandSparklesIcon data-icon="inline-start" />}
                    {v.stop ? "What to do" : "Set it up"}
                  </Link>
                </Button>
              )}
            </>
          }
        >
          {v.id === "new" && look.reasons?.length ? (
            <Reasons items={look.reasons} />
          ) : (
            v.why
          )}
        </Line>
      )
    if (stale)
      body = (
        <>
          {body}
          <p className="text-muted-foreground">
            Changed since: a setup ran after this look, {timeAgo(look.at)}. Look
            again to see how it is now.
          </p>
        </>
      )
  }
  return (
    <Section title="Server setup" plain>
      <div className="flex flex-col gap-3 border-t pt-3">
        {body}
        {!open && <LookProgress name={name} looking={looking} />}
      </div>
    </Section>
  )
}

export function Reasons({ items }: { items: string[] }) {
  return (
    <ul className="flex flex-wrap gap-x-5 gap-y-0.5">
      {items.map((r) => (
        <li key={r}>{sentence(r)}</li>
      ))}
    </ul>
  )
}

function Line({
  tone,
  spin,
  title,
  action,
  children,
}: {
  tone?: Tone
  spin?: boolean
  title?: string
  action?: React.ReactNode
  children?: React.ReactNode
}) {
  return (
    <div className="flex flex-wrap items-start justify-between gap-x-8 gap-y-3">
      <div className="min-w-0 flex-1 basis-72">
        {title && (
          <State
            tone={tone ?? "idle"}
            spin={spin}
            className="font-medium whitespace-normal"
          >
            {title}
          </State>
        )}
        {children && (
          <div
            className={
              title
                ? "mt-0.5 max-w-2xl text-muted-foreground"
                : "max-w-2xl text-muted-foreground"
            }
          >
            {children}
          </div>
        )}
      </div>
      {action && (
        <div className="flex flex-wrap items-center gap-2">{action}</div>
      )}
    </div>
  )
}
