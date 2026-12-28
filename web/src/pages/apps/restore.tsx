// MOCKUP (T-109): restore with a button (/apps/:app/backups/restore). Load a
// backup into a new, empty database, look at it, then swap. Nothing changes
// for visitors until the swap.

import * as React from "react"
import { ArrowLeftRightIcon, CheckIcon } from "lucide-react"
import { toast } from "sonner"

import { PageHeader, Section } from "@/components/page"
import { State } from "@/components/state"
import { Button } from "@/components/ui/button"
import { Progress } from "@/components/ui/progress"
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table"
import { Link, navigate, useSearchParam } from "@/lib/router"
import { cn } from "@/lib/utils"
import { ago, appPath, Beta, MockupBar } from "@/pages/apps/bits"
import { envOf, useApps } from "@/pages/apps/data"

const hour = 3_600_000

export function RestorePage({ app }: { app: string }) {
  const d = useApps()
  const a = d.apps.find((x) => x.name === app)
  const env = useSearchParam("env")
  const db = useSearchParam("db")
  const [pick, setPick] = React.useState<number>()
  // The backups are made up, relative to when the page opened.
  const [snaps] = React.useState(() =>
    Array.from({ length: 6 }, (_, i) => ({
      at: Date.now() - (9 + i * 24) * hour,
      size: `${48 - i} MB`,
    }))
  )
  const [stage, setStage] = React.useState<
    "pick" | "loading" | "look" | "swapped"
  >("pick")
  const [loaded, setLoaded] = React.useState(0)
  React.useEffect(() => {
    if (stage !== "loading") return
    const t = setInterval(
      () => setLoaded((p) => (p >= 100 ? 100 : p + 20)),
      500
    )
    return () => clearInterval(t)
  }, [stage])
  if (stage === "loading" && loaded >= 100) setStage("look")
  if (!a) return <PageHeader title="No such app" />
  const e = envOf(a, env)
  const b = e.backups.find((x) => x.service === db) ?? e.backups[0]
  if (!b) return <PageHeader title="No backups" />
  const at = pick !== undefined ? snaps[pick] : undefined
  const stages = ["Pick a backup", "Load into a new database", "Look", "Swap"]
  const now = { pick: 0, loading: 1, look: 2, swapped: 3 }[stage]

  return (
    <>
      <PageHeader
        title={`Restore ${b.service}`}
        badges={<Beta />}
        summary={
          <>
            {a.name}
            {a.envs.length > 1 && ` ${e.name}`}, {b.engine}. Visitors see
            nothing until the swap.
          </>
        }
      />
      <ol
        className="flex flex-wrap items-center gap-x-6 gap-y-2"
        aria-label="Steps"
      >
        {stages.map((s, i) => (
          <li
            key={s}
            aria-current={i === now ? "step" : undefined}
            className={cn(
              "flex items-center gap-2",
              i === now ? "text-foreground" : "text-muted-foreground"
            )}
          >
            <span
              className={cn(
                "flex size-5 items-center justify-center rounded-full border text-[0.6875rem]",
                i < now && "border-primary bg-primary text-primary-foreground",
                i === now && "border-foreground"
              )}
            >
              {i < now ? <CheckIcon className="size-3" /> : i + 1}
            </span>
            {s}
          </li>
        ))}
      </ol>
      {stage === "pick" && (
        <>
          <Table aria-label="Backups">
            <TableHeader>
              <TableRow>
                <TableHead className="w-10">
                  <span className="sr-only">Pick</span>
                </TableHead>
                <TableHead>Made</TableHead>
                <TableHead className="text-right">Size</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {snaps.map((s, i) => (
                <TableRow
                  key={i}
                  className="cursor-pointer"
                  onClick={() => setPick(i)}
                  aria-selected={pick === i}
                >
                  <TableCell>
                    <input
                      type="radio"
                      name="snap"
                      checked={pick === i}
                      onChange={() => setPick(i)}
                      aria-label={`Backup from ${ago(s.at)}`}
                      className="accent-primary"
                    />
                  </TableCell>
                  <TableCell>
                    {new Date(s.at).toLocaleString("en-GB", {
                      weekday: "short",
                      day: "numeric",
                      month: "short",
                      hour: "2-digit",
                      minute: "2-digit",
                    })}{" "}
                    <span className="text-muted-foreground">({ago(s.at)})</span>
                  </TableCell>
                  <TableCell className="text-right tabular-nums">
                    {s.size}
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
          <div className="flex gap-2">
            <Button variant="outline" asChild>
              <Link href={appPath(a.name, "backups", e.name)}>Cancel</Link>
            </Button>
            <Button
              disabled={pick === undefined}
              onClick={() => setStage("loading")}
            >
              Load into a new database
            </Button>
          </div>
        </>
      )}
      {stage === "loading" && (
        <Section title={`Loading into ${b.service}_restore`} plain>
          <Progress value={loaded} aria-label="Loaded" />
          <p className="text-muted-foreground">
            A new, empty database beside the real one. The real one keeps
            working.
          </p>
        </Section>
      )}
      {(stage === "look" || stage === "swapped") && at && (
        <>
          <Section
            title="Look before you swap"
            note={`Backup from ${ago(at.at)} against now`}
            plain
          >
            <Table aria-label="Tables">
              <TableHeader>
                <TableRow>
                  <TableHead>Table</TableHead>
                  <TableHead className="text-right">
                    Rows in the backup
                  </TableHead>
                  <TableHead className="text-right">Rows now</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {[
                  ["orders", 18_204, 18_391],
                  ["customers", 4_112, 4_130],
                  ["products", 312, 312],
                  ["sessions", 902, 1_440],
                ].map(([t, x, y]) => (
                  <TableRow key={t}>
                    <TableCell className="font-mono text-xs">{t}</TableCell>
                    <TableCell className="text-right tabular-nums">
                      {x.toLocaleString("en-US")}
                    </TableCell>
                    <TableCell className="text-right tabular-nums">
                      {y.toLocaleString("en-US")}
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
            <p className="text-muted-foreground">
              Rows written since the backup are lost after the swap. The
              database of now is kept as {b.service}_before for 7 days.
            </p>
          </Section>
          {stage === "look" ? (
            <div className="flex gap-2">
              <Button
                variant="outline"
                onClick={() => {
                  toast.success(
                    `Threw away ${b.service}_restore. Nothing changed.`
                  )
                  navigate(appPath(a.name, "backups", e.name))
                }}
              >
                Throw away
              </Button>
              <Button
                onClick={() => {
                  setStage("swapped")
                  toast.success(
                    `${b.service} now has the backup from ${ago(at.at)}`,
                    {
                      description:
                        "Web stopped for 4 seconds while the databases swapped.",
                      action: {
                        label: "Undo",
                        onClick: () =>
                          toast.success(`${b.service} is back as it was`),
                      },
                    }
                  )
                }}
              >
                <ArrowLeftRightIcon data-icon="inline-start" />
                Swap
              </Button>
            </div>
          ) : (
            <div className="flex flex-col items-start gap-3">
              <State tone="ok">
                Swapped. {b.service}_before is kept for 7 days.
              </State>
              <Button variant="outline" asChild>
                <Link href={appPath(a.name, undefined, e.name)}>
                  Back to {a.name}
                </Link>
              </Button>
            </div>
          )}
        </>
      )}
      <MockupBar />
    </>
  )
}
