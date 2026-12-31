// An app's Overview tab: its version, domains and host, its services with
// their containers, and its last deployments.

import { ArrowUpRightIcon, PlayIcon } from "lucide-react"

import { Facts, Failed, Nothing, Reading, Section } from "@/components/page"
import { State, Why } from "@/components/state"
import { Button } from "@/components/ui/button"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip"
import { formatBytes } from "@/lib/sync"
import { timeAgo } from "@/lib/format"
import { buildPath, Link, rowLink, withSearch } from "@/lib/router"
import type { Tone } from "@/lib/tone"
import { useQuery } from "@/lib/use-query"
import { appPath, appsKeys, deploymentPath, domainHref, type App, type Container, type Deployment, type Environment, type Service } from "@/pages/apps/api"
import { DeployState, link, NotRunning, sourceText } from "@/pages/apps/bits"
import { isRunning, kindWhat, kindWord, seenNote } from "@/pages/apps/words"

export const containerHref = (name: string, host: string) => withSearch(buildPath("/docker/containers/:name", { name }), { at: host })

// Resources (part 8; agreed on T-113): memory and CPU (percent) per container.
type Resources = { containers: { name: string; memory: number; memory_limit?: number; cpu?: number }[] }

function containerState(c: Container | undefined, s: Service, seen: boolean): [string, Tone, string?] {
  if (!c && !seen) return ["Not known yet", "idle"]
  if (!c) return s.kind === "job" ? ["Not run", "idle"] : ["Not started", "idle"]
  if (c.state === "running") return c.health === "unhealthy" ? ["Unhealthy", "bad", "Its health check fails."] : c.health === "starting" ? ["Starting", "ok"] : ["Running", "ok"]
  if (c.state === "restarting") return ["Restarting", "bad", "It stops and starts again and again."]
  if (s.kind === "job" && c.state === "exited") return ["Done", "idle"]
  return [c.state === "exited" ? "Stopped" : c.state, c.state === "exited" ? "idle" : "warn"]
}

export function Overview({ a, e }: { a: App; e: Environment }) {
  const host = e.hosts[0]?.host ?? ""
  const deps = useQuery<{ deployments: Deployment[] }>(appsKeys.deployments(a.name, e.name))
  const res = useQuery<Resources>(appsKeys.resources(a.name, e.name), { pollMs: 30_000 })
  const busy = !!e.deployment && isRunning(e.deployment.state)
  const domains = e.domains.filter((d) => !d.redirect_to)
  return (
    <>
      <NotRunning a={a} e={e} />
      <Facts
        items={[
          [
            "Version",
            e.current ? (
              <Link key="v" href={appPath(a.name, "versions", e.name)} className={link}>
                {e.current}
              </Link>
            ) : (
              "None yet"
            ),
          ],
          [
            domains.length > 1 ? "Domains" : "Domain",
            domains[0] ? (
              <span key="d" className="inline-flex flex-wrap items-center gap-x-2">
                <a href={domainHref(domains[0])} target="_blank" rel="noreferrer" className={`inline-flex items-center gap-1 ${link}`}>
                  {domains[0].name}
                  <ArrowUpRightIcon className="size-3.5" aria-hidden />
                </a>
                {domains.length > 1 && (
                  <Link href={appPath(a.name, "domains", e.name)} className={`text-muted-foreground ${link}`}>
                    and {domains.length - 1} more
                  </Link>
                )}
              </span>
            ) : (
              "None"
            ),
          ],
          ["From", sourceText(a.source)],
        ]}
      />
      <Section title="Services" note={seenNote(e)} plain>
        {a.services.length === 0 ? (
          <Nothing>No services yet.</Nothing>
        ) : (
          <Table aria-label="Services">
            <TableHeader>
              <TableRow>
                <TableHead>State</TableHead>
                <TableHead>Name</TableHead>
                <TableHead className="hidden sm:table-cell">Kind</TableHead>
                <TableHead className="hidden text-right md:table-cell">CPU</TableHead>
                <TableHead className="hidden text-right md:table-cell">Memory</TableHead>
                <TableHead className="hidden lg:table-cell">Container</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {a.services.map((s) => {
                const c = s.containers?.find((x) => x.environment === e.name)
                const [word, tone, why] = containerState(c, s, !!e.seen)
                const r = c && res.data?.containers.find((x) => x.name === c.name)
                return (
                  <TableRow key={s.name}>
                    <TableCell className="align-top">
                      <State tone={tone}>{word}</State>
                    </TableCell>
                    <TableCell className="align-top">
                      <span className="font-medium">{s.name}</span>
                      <Why text={why} />
                    </TableCell>
                    <TableCell className="hidden align-top sm:table-cell">
                      <Tooltip>
                        <TooltipTrigger className="rounded-xs underline decoration-dotted underline-offset-4 outline-none focus-visible:ring-2 focus-visible:ring-ring">{kindWord[s.kind]}</TooltipTrigger>
                        <TooltipContent>{kindWhat[s.kind]}</TooltipContent>
                      </Tooltip>
                    </TableCell>
                    <TableCell className="hidden text-right align-top tabular-nums md:table-cell">{r?.cpu !== undefined ? `${r.cpu < 10 ? r.cpu.toFixed(1) : Math.round(r.cpu)}%` : ""}</TableCell>
                    <TableCell className="hidden text-right align-top tabular-nums md:table-cell">{r ? `${formatBytes(r.memory)}${r.memory_limit ? ` of ${formatBytes(r.memory_limit)}` : ""}` : ""}</TableCell>
                    <TableCell className="hidden align-top lg:table-cell">
                      {c ? (
                        <Link href={containerHref(c.name, c.host || host)} className={`font-mono text-xs ${link}`}>
                          {c.name}
                        </Link>
                      ) : (
                        <span className="text-muted-foreground">None</span>
                      )}
                    </TableCell>
                  </TableRow>
                )
              })}
            </TableBody>
          </Table>
        )}
      </Section>
      <Section
        title="Deployments"
        plain
        actions={
          !busy &&
          e.current > 0 && (
            <Button variant="outline" asChild>
              <Link href={appPath(a.name, "plan", e.name)}>
                <PlayIcon data-icon="inline-start" />
                Deploy again
              </Link>
            </Button>
          )
        }
      >
        {deps.error && !deps.data ? (
          <Failed title="Could not read the deployments" error={deps.error} onRetry={() => void deps.refresh()} />
        ) : deps.loading ? (
          <Reading what="the deployments" rows={3} />
        ) : deps.data!.deployments.length === 0 ? (
          <Nothing>Not deployed yet.</Nothing>
        ) : (
          <Table aria-label="Deployments">
            <TableBody>
              {deps.data!.deployments.slice(0, 5).map((x) => (
                <TableRow key={x.id} {...rowLink(deploymentPath(x.id))}>
                  <TableCell className="w-40">
                    <DeployState state={x.state} />
                  </TableCell>
                  <TableCell>
                    <Link href={deploymentPath(x.id)} className={link}>
                      {x.from ? `Version ${x.from} to ${x.to}` : `Version ${x.to}`}
                    </Link>
                  </TableCell>
                  <TableCell className="text-right text-muted-foreground">{timeAgo(x.started)}</TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </Section>
    </>
  )
}
