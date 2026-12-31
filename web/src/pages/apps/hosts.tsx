// The hosts apps may use (/apps/hosts), and "Use this host for apps" on one
// (/apps/hosts/:name): check first, show what will change, then switch on.
// Refused while something ferrybox did not start holds port 80 or 443.

import * as React from "react"
import { CheckIcon, CircleAlertIcon, PlusIcon, UnplugIcon, XIcon } from "lucide-react"

import { Facts, Failed, Nothing, PageHeader, Reading, Section } from "@/components/page"
import { State, Why } from "@/components/state"
import { Alert, AlertAction, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Spinner } from "@/components/ui/spinner"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { errorMessage, runAction } from "@/lib/actions"
import { timeAgo } from "@/lib/format"
import { buildPath, Link, rowLink } from "@/lib/router"
import { byTone } from "@/lib/tone"
import type { Tone } from "@/lib/tone"
import { appPath, appsApi, hostForAppsPath, newAppPath, type HostCheck, type HostJob, type HostJobStep } from "@/pages/apps/api"
import { Beta, DeployState, link, TryAgain, useApps, useAppsHosts } from "@/pages/apps/bits"
import { appsOn, envState, hostWord } from "@/pages/apps/words"

export function HostsForAppsPage() {
  const q = useAppsHosts()
  const apps = useApps()
  const rows = (q.data?.hosts ?? []).map((h) => ({ h, w: hostWord(h) })).sort((x, y) => byTone(x.w[1], y.w[1]) || x.h.host.localeCompare(y.h.host))
  return (
    <>
      <PageHeader title="Hosts" badges={<Beta />} summary="Which of your hosts may run apps. ferrybox touches none until you switch it on." />
      {q.error && !q.data ? (
        <Failed title="Could not read the hosts" error={q.error} onRetry={() => void q.refresh()} />
      ) : q.loading ? (
        <Reading what="the hosts" />
      ) : rows.length === 0 ? (
        <Nothing>
          No hosts yet.{" "}
          <Link href="/ssh/hosts" className="underline underline-offset-4">
            Add one in SSH
          </Link>{" "}
          first.
        </Nothing>
      ) : (
        <Table aria-label="Hosts">
          <TableHeader>
            <TableRow>
              <TableHead>State</TableHead>
              <TableHead>Host</TableHead>
              <TableHead className="hidden text-right sm:table-cell">Apps</TableHead>
              <TableHead className="hidden md:table-cell">Processor</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {rows.map(({ h, w: [word, tone] }) => (
              <TableRow key={h.host} {...rowLink(hostForAppsPath(h.host))}>
                <TableCell className="align-top">
                  <State tone={tone}>{word}</State>
                </TableCell>
                <TableCell className="align-top">
                  <Link href={hostForAppsPath(h.host)} className={`font-medium ${link}`}>
                    {h.host}
                  </Link>
                  <Why text={h.unreachable ?? h.blocked} />
                  {h.unreachable && (
                    <div className="mt-1.5">
                      <TryAgain host={h.host} />
                    </div>
                  )}
                </TableCell>
                <TableCell className="hidden text-right align-top tabular-nums sm:table-cell">{apps.data ? appsOn(apps.data.apps, h.host).length || "" : h.apps || ""}</TableCell>
                <TableCell className="hidden align-top text-muted-foreground md:table-cell">{h.platform?.replace("linux/", "") ?? ""}</TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}
    </>
  )
}

const stepWord: Record<HostJobStep["state"], [string, Tone]> = {
  waiting: ["Waiting", "idle"],
  running: ["Running", "ok"],
  done: ["Done", "ok"],
  skipped: ["Not needed", "idle"],
  failed: ["Failed", "bad"],
}

// JobSteps are the steps of switching a host on or off, as they go.
function JobSteps({ job }: { job: HostJob }) {
  const title = job.state === "running" ? (job.action === "off" ? "Switching off" : "Setting up") : job.state === "failed" ? "Setting up failed" : "Set up"
  return (
    <Section title={title} plain>
      {job.error && <p className="text-sm text-destructive">{job.error}</p>}
      <Table aria-label="Steps">
        <TableBody>
          {job.steps.map((st) => {
            const [word, tone] = stepWord[st.state]
            return (
              <TableRow key={st.id}>
                <TableCell className="w-32 align-top">
                  <State tone={tone}>{word}</State>
                </TableCell>
                <TableCell className="align-top">
                  {st.text}
                  <Why text={st.detail} />
                </TableCell>
              </TableRow>
            )
          })}
        </TableBody>
      </Table>
    </Section>
  )
}

export function HostForAppsPage({ name }: { name: string }) {
  const q = useAppsHosts()
  const apps = useApps()
  const h = q.data?.hosts.find((x) => x.host === name)
  const [check, setCheck] = React.useState<HostCheck>()
  const [stage, setStage] = React.useState<"idle" | "checking" | "checked" | "doing">("idle")
  const [problem, setProblem] = React.useState<string>()
  const [started, setStarted] = React.useState<HostJob>()
  // The list's job is newer once it has one; until then, the one the route answered.
  const job = h?.job ?? started

  const look = async () => {
    setStage("checking")
    setProblem(undefined)
    try {
      setCheck(await appsApi.checkHost(name))
      setStage("checked")
    } catch (e) {
      setProblem(errorMessage(e))
      setStage("idle")
    }
  }
  const use = async () => {
    if (!check?.confirm) return
    setStage("doing")
    const r = await runAction(() => appsApi.useHost(name, check.confirm!), { success: { title: `Setting up ${name} for apps`, description: "Docker, Caddy and the helper. It takes a minute or two." }, error: `Could not set up ${name}`, invalidate: ["/v1/apps", "/v1/apps/hosts", "/v1/hosts"] })
    setStage("idle")
    if (r.ok) {
      setCheck(undefined)
      setStarted(r.value)
    }
  }

  const header = (badge?: React.ReactNode, actions?: React.ReactNode) => (
    <PageHeader
      title={name}
      badges={
        <>
          {badge}
          <Beta />
        </>
      }
      summary={
        <Link href={buildPath("/ssh/hosts/:name", { name })} className={link}>
          Its page in SSH
        </Link>
      }
      actions={actions}
    />
  )
  if (q.error && !q.data)
    return (
      <>
        {header()}
        <Failed title="Could not read the hosts" error={q.error} onRetry={() => void q.refresh()} />
      </>
    )
  if (!q.data)
    return (
      <>
        {header()}
        <Reading what="the host" rows={3} />
      </>
    )
  if (!h)
    return (
      <>
        {header()}
        <p className="text-muted-foreground">ferrybox has no host called {name}.</p>
      </>
    )

  const [word, tone] = hostWord(h)
  const here = appsOn(apps.data?.apps ?? [], h.host)
  const blocked = check?.refused || check?.checks.some((c) => c.ok === false)

  return (
    <>
      {header(
        <State tone={tone}>{word}</State>,
        h.on ? (
          <Button asChild>
            <Link href={newAppPath(h.host)}>
              <PlusIcon data-icon="inline-start" />
              New app here
            </Link>
          </Button>
        ) : (
          !h.unreachable && (
            <Button disabled={stage !== "idle"} onClick={() => void look()}>
              {stage === "checking" && <Spinner data-icon="inline-start" />}
              Use this host for apps
            </Button>
          )
        )
      )}
      {h.unreachable && (
        <Alert>
          <UnplugIcon />
          <AlertTitle>{h.host} does not answer</AlertTitle>
          <AlertDescription>{h.unreachable} Its apps go on running; ferrybox reads their state when it answers again.</AlertDescription>
          <AlertAction>
            <TryAgain host={h.host} />
          </AlertAction>
        </Alert>
      )}
      {problem && <Failed title={`Could not look at ${h.host}`} error={new Error(problem)} onRetry={() => void look()} />}
      {job && (job.state !== "done" || !h.on) && <JobSteps job={job} />}
      {h.on && (
        <>
          <Facts
            items={[
              ["Used since", h.since ? timeAgo(h.since) : "Not known"],
              ["Proxy", h.proxy ? `Caddy ${h.proxy.replace(/^caddy\s+/i, "")}, in a container` : "Caddy, in a container"],
              ["Processor", h.platform?.replace("linux/", "") ?? "Not known"],
            ]}
          />
          <Section title="Apps here" plain>
            {here.length === 0 ? (
              <Nothing>No apps yet.</Nothing>
            ) : (
              <Table aria-label="Apps here">
                <TableBody>
                  {here.map((a) =>
                    a.environments
                      .filter((e) => e.hosts.some((x) => x.host === h.host))
                      .map((e) => (
                        <TableRow key={`${a.name}/${e.name}`} {...rowLink(appPath(a.name, undefined, e.name))}>
                          <TableCell className="w-40">
                            <DeployState state={envState(e)} />
                          </TableCell>
                          <TableCell>
                            <Link href={appPath(a.name, undefined, e.name)} className={`font-medium ${link}`}>
                              {a.name}
                            </Link>
                            {a.environments.length > 1 && <span className="ml-2 text-muted-foreground">{e.name}</span>}
                          </TableCell>
                        </TableRow>
                      ))
                  )}
                </TableBody>
              </Table>
            )}
          </Section>
          <PublicAddress host={h.host} />
          <Section title="On the host" plain>
            <ul className="flex flex-col gap-1 border-t pt-3 font-mono text-xs text-muted-foreground">
              <li>/opt/ferrybox/apps/&lt;app&gt;/&lt;environment&gt;/</li>
              <li>/opt/ferrybox/caddy/ (Caddy's sites; its admin on a unix socket)</li>
              <li>one Docker network per environment, labels com.phuzle.ferrybox.*</li>
            </ul>
          </Section>
        </>
      )}
      {!h.on && !h.blocked && !h.unreachable && stage === "idle" && !check && (
        <div className="flex max-w-prose flex-col gap-2 text-muted-foreground">
          <p>
            "Use this host for apps" installs Docker if it is missing, starts Caddy in a container on ports 80 and 443, and writes a small owner file. It changes nothing else on {h.host}.
          </p>
          <p>It looks first and shows you what it will do. Nothing happens until you say yes.</p>
        </div>
      )}
      {!h.on && h.blocked && stage === "idle" && !check && (
        <Alert>
          <CircleAlertIcon />
          <AlertTitle>{h.host} cannot be used for apps now</AlertTitle>
          <AlertDescription>{h.blocked} ferrybox never stops or changes what it did not start.</AlertDescription>
        </Alert>
      )}
      {check && stage !== "checking" && (
        <>
          <Section title="Checks" plain>
            <ul className="flex flex-col border-t">
              {check.checks.map((c) => (
                <li key={c.name} className="flex gap-3 border-b py-2.5">
                  <span className="mt-0.5 flex size-4 shrink-0 items-center justify-center">
                    {c.ok === true ? <CheckIcon className="size-4 text-ok-text" aria-label="Fine" /> : c.ok === "fix" ? <CircleAlertIcon className="size-4 text-warn-text" aria-label="ferrybox sets it up" /> : <XIcon className="size-4 text-bad-text" aria-label="Stops it" />}
                  </span>
                  <span className="min-w-0">
                    <span className="block">{c.name}</span>
                    <span className="block wrap-anywhere text-muted-foreground">{c.detail}</span>
                  </span>
                </li>
              ))}
            </ul>
          </Section>
          {blocked ? (
            <Alert>
              <XIcon />
              <AlertTitle>{h.host} cannot be used for apps now</AlertTitle>
              <AlertDescription>{check.refused ?? "Fix what is marked, then check again."} ferrybox never stops or changes what it did not start.</AlertDescription>
            </Alert>
          ) : (
            <>
              <Section title="What ferrybox will do" plain>
                <ol className="flex list-decimal flex-col gap-1.5 border-t pt-3 pl-5">
                  {check.will.map((w) => (
                    <li key={w}>{w}</li>
                  ))}
                </ol>
                <p className="text-muted-foreground">Nothing else on {h.host} changes.</p>
              </Section>
              <div className="flex flex-wrap gap-2">
                <Button variant="outline" onClick={() => (setCheck(undefined), setStage("idle"))}>
                  Cancel
                </Button>
                <Button disabled={stage === "doing" || !check.confirm} onClick={() => void use()}>
                  {stage === "doing" && <Spinner data-icon="inline-start" />}
                  Use it for apps
                </Button>
              </div>
            </>
          )}
        </>
      )}
    </>
  )
}

// PublicAddress (T-116 should 16): the address DNS records point at, typed
// when ferrybox can't see it (the host is behind NAT, a jump host or a
// tunnel). Kept on the host; the domain checks use it.
function PublicAddress({ host }: { host: string }) {
  const [value, setValue] = React.useState("")
  const [busy, setBusy] = React.useState(false)
  const save = async (address: string) => {
    setBusy(true)
    const r = await runAction(() => appsApi.setAddress(host, address), { success: address ? `${host}'s address is ${address}` : `${host}'s typed address is forgotten`, error: "Could not keep the address", invalidate: ["/v1/apps"] })
    setBusy(false)
    if (r.ok) setValue("")
  }
  return (
    <Section title="Public address" note="Only when ferrybox can't see it: behind NAT or a tunnel" plain>
      <form
        className="flex flex-wrap items-center gap-2"
        onSubmit={(e) => {
          e.preventDefault()
          void save(value.trim())
        }}
      >
        <Input value={value} onChange={(e) => setValue(e.target.value)} placeholder="203.0.113.10" className="w-56 font-mono" aria-label={`Public address of ${host}`} autoComplete="off" spellCheck={false} />
        <Button type="submit" variant="outline" disabled={busy || !value.trim()}>
          Keep
        </Button>
        <Button type="button" variant="ghost" disabled={busy} onClick={() => void save("")}>
          Forget the typed one
        </Button>
      </form>
    </Section>
  )
}
