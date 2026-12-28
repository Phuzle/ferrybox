// MOCKUP (T-109): one deployment (/apps/:app/deployments/:id), live while it
// runs. A lost connection shows what the host was doing and that it goes on
// alone; ferrybox reads the result when the host answers again.

import * as React from "react"
import {
  CheckIcon,
  CircleIcon,
  RefreshCwIcon,
  Undo2Icon,
  UnplugIcon,
  XIcon,
} from "lucide-react"
import { toast } from "sonner"

import { Facts, PageHeader, Section } from "@/components/page"
import { Spinner } from "@/components/ui/spinner"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { clockText } from "@/lib/format"
import { Link } from "@/lib/router"
import { cn } from "@/lib/utils"
import {
  ago,
  appPath,
  Beta,
  EnvState,
  MockupBar,
  running,
} from "@/pages/apps/bits"
import { changeEnv, findDeployment, steps, useApps } from "@/pages/apps/data"

export function DeploymentPage({ id }: { id: string }) {
  const d = useApps()
  const found = findDeployment(d, id)
  const logEnd = React.useRef<HTMLDivElement>(null)
  const lines = found?.dep.log.length ?? 0
  // A new line scrolls the log, not the page, and only while it runs.
  const first = React.useRef(lines)
  React.useEffect(() => {
    const box = logEnd.current?.parentElement
    if (box && lines !== first.current) box.scrollTop = box.scrollHeight
  }, [lines])
  if (!found)
    return (
      <PageHeader
        title="No such deployment"
        summary="It may be from before the mockup was reloaded."
      />
    )
  const { app, env, dep } = found
  const live = running(dep.state) && !dep.lost
  const tone = (i: number) =>
    i < dep.at || dep.state === "live"
      ? "done"
      : i === dep.at
        ? dep.state === "went_back"
          ? "bad"
          : dep.lost
            ? "lost"
            : live
              ? "now"
              : "done"
        : "todo"

  const readAgain = () => {
    changeEnv(app.name, env.name, (e) => ({
      ...e,
      state: "live",
      current: dep.to,
      versions: e.versions.map((v) => ({
        ...v,
        state: v.n === dep.to ? "live" : v.state === "live" ? "old" : v.state,
      })),
      deployments: e.deployments.map((x) =>
        x.id !== dep.id
          ? x
          : {
              ...x,
              lost: false,
              state: "live",
              at: steps.length - 1,
              ended: x.started + 70_000,
              why: undefined,
              log: [
                ...x.log,
                {
                  at: Date.now(),
                  text: "Read state.json on the host: the switch had ended well while we were away",
                  tone: "ok",
                },
                { at: Date.now(), text: "Live", tone: "ok" },
              ],
            }
      ),
    }))
    toast.success(`${app.name} is live on version ${dep.to}`, {
      description: "The host had finished alone.",
    })
  }

  return (
    <>
      <PageHeader
        title={`${dep.from ? "Version " + dep.from + " to " : "Version "}${dep.to}`}
        badges={
          <>
            <EnvState e={dep.lost ? { state: "unknown" } : dep} />
            <Beta />
          </>
        }
        summary={
          <>
            <Link
              href={appPath(app.name, undefined, env.name)}
              className="underline-offset-4 hover:underline"
            >
              {app.name}
            </Link>
            {app.envs.length > 1 && ` ${env.name}`} on {env.hosts[0]}, started
            by {dep.by} {ago(dep.started)}
          </>
        }
        actions={
          dep.state === "went_back" ? (
            <Button variant="outline" asChild>
              <Link href={appPath(app.name, "versions", env.name)}>
                <Undo2Icon data-icon="inline-start" />
                See versions
              </Link>
            </Button>
          ) : null
        }
      />
      {dep.lost && (
        <Alert>
          <UnplugIcon />
          <AlertTitle>Connection to {env.hosts[0]} lost</AlertTitle>
          <AlertDescription>
            <p>
              The host goes on alone and writes how it ended. ferrybox reads it
              when the host answers again. Nothing is broken by the lost
              connection.
            </p>
            <Button
              variant="outline"
              size="sm"
              className="mt-2"
              onClick={readAgain}
            >
              <RefreshCwIcon data-icon="inline-start" />
              Mockup: the host answers again
            </Button>
          </AlertDescription>
        </Alert>
      )}
      {dep.state === "went_back" && (
        <Alert>
          <Undo2Icon />
          <AlertTitle>Went back to version {dep.from}</AlertTitle>
          <AlertDescription>{dep.why}</AlertDescription>
        </Alert>
      )}
      <Facts
        items={[
          ["Started", clockText(new Date(dep.started).toISOString(), true)],
          [
            "Took",
            dep.ended
              ? `${Math.max(1, Math.round((dep.ended - dep.started) / 1000))} s`
              : live
                ? "Running"
                : "Not known yet",
          ],
          ["Version", `${dep.to}`],
        ]}
      />
      <Section title="Steps" plain>
        <ol className="flex flex-col border-t" aria-label="Steps">
          {steps.map((s, i) => {
            const t = tone(i)
            return (
              <li
                key={s.state}
                className="flex h-11 items-center gap-3 border-b"
                aria-current={t === "now" ? "step" : undefined}
              >
                <span className="flex size-5 shrink-0 items-center justify-center">
                  {t === "done" ? (
                    <CheckIcon
                      className="size-4 text-ok-text"
                      aria-label="Done"
                    />
                  ) : t === "now" ? (
                    <Spinner className="size-4" />
                  ) : t === "bad" ? (
                    <XIcon
                      className="size-4 text-bad-text"
                      aria-label="Failed"
                    />
                  ) : t === "lost" ? (
                    <UnplugIcon
                      className="size-4 text-warn-text"
                      aria-label="Not known"
                    />
                  ) : (
                    <CircleIcon
                      className="size-3 text-muted-foreground/50"
                      aria-hidden
                    />
                  )}
                </span>
                <span
                  className={cn(
                    t === "todo" && "text-muted-foreground",
                    t === "bad" && "text-bad-text",
                    t === "lost" && "text-warn-text"
                  )}
                >
                  {t === "now" ? s.doing + "…" : s.name}
                </span>
              </li>
            )
          })}
        </ol>
      </Section>
      <Section title="Log" note={live ? "live" : undefined} plain>
        <div
          className="max-h-96 overflow-y-auto rounded-md bg-muted p-3 font-mono text-xs leading-5"
          role="log"
          aria-live="polite"
        >
          {dep.log.map((l, i) => (
            <div
              key={i}
              className={cn(
                "flex gap-3",
                l.tone === "bad" && "text-bad-text",
                l.tone === "warn" && "text-warn-text",
                l.tone === "ok" && "text-ok-text"
              )}
            >
              <span className="shrink-0 text-muted-foreground tabular-nums">
                {clockText(new Date(l.at).toISOString(), true)}
              </span>
              <span className="wrap-anywhere">{l.text}</span>
            </div>
          ))}
          <div ref={logEnd} />
        </div>
      </Section>
      <MockupBar />
    </>
  )
}
