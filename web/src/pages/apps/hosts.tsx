// MOCKUP (T-109): the hosts apps may use (/apps/hosts), and "Use this host
// for apps" on one (/apps/hosts/:name): check first, show the plan, then
// switch on. Refused while something not ours holds 80 or 443.

import * as React from "react"
import { CheckIcon, CircleAlertIcon, XIcon } from "lucide-react"
import { toast } from "sonner"

import { BrandIcon } from "@/components/brand-icon"
import { Facts, Nothing, PageHeader, Reading, Section } from "@/components/page"
import { State, Why } from "@/components/state"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table"
import { Link, navigate, rowLink } from "@/lib/router"
import { byTone, type Tone } from "@/lib/tone"
import {
  appPath,
  Beta,
  hostForAppsPath,
  MockupBar,
  sshHostPath,
  useReading,
} from "@/pages/apps/bits"
import { store, useApps, type HostForApps } from "@/pages/apps/data"

const word: Record<HostForApps["state"], [string, Tone]> = {
  on: ["Used for apps", "ok"],
  off: ["Not used", "idle"],
  unreachable: ["Does not answer", "bad"],
  refused: ["Cannot be used", "warn"],
}

export function HostsForAppsPage() {
  const d = useApps()
  const reading = useReading()
  const rows = [...d.hosts].sort(
    (a, b) =>
      byTone(word[a.state][1], word[b.state][1]) || a.name.localeCompare(b.name)
  )
  return (
    <>
      <PageHeader
        title="Hosts"
        badges={<Beta />}
        summary="Which of your hosts may run apps. ferrybox touches none until you switch it on."
      />
      {reading ? (
        <Reading what="the hosts" />
      ) : rows.length === 0 ? (
        <Nothing>No hosts yet. Add one in SSH first.</Nothing>
      ) : (
        <Table aria-label="Hosts">
          <TableHeader>
            <TableRow>
              <TableHead>State</TableHead>
              <TableHead>Host</TableHead>
              <TableHead className="hidden text-right sm:table-cell">
                Apps
              </TableHead>
              <TableHead className="hidden md:table-cell">Processor</TableHead>
              <TableHead className="hidden text-right md:table-cell">
                Free
              </TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {rows.map((h) => {
              const [w, t] = word[h.state]
              const apps = d.apps.filter((a) =>
                a.envs.some((e) => e.hosts.includes(h.name))
              ).length
              return (
                <TableRow key={h.name} {...rowLink(hostForAppsPath(h.name))}>
                  <TableCell className="align-top">
                    <State tone={t}>{w}</State>
                  </TableCell>
                  <TableCell className="align-top">
                    <Link
                      href={hostForAppsPath(h.name)}
                      className="font-medium underline-offset-4 hover:underline"
                    >
                      {h.name}
                    </Link>
                    <Why text={h.why} />
                  </TableCell>
                  <TableCell className="hidden text-right align-top tabular-nums sm:table-cell">
                    {apps || ""}
                  </TableCell>
                  <TableCell className="hidden align-top text-muted-foreground md:table-cell">
                    {h.arch}
                  </TableCell>
                  <TableCell className="hidden text-right align-top text-muted-foreground tabular-nums md:table-cell">
                    {h.diskFreeGB
                      ? `${h.diskFreeGB} GB, ${h.memFreeMB} MB`
                      : ""}
                  </TableCell>
                </TableRow>
              )
            })}
          </TableBody>
        </Table>
      )}
      <MockupBar />
    </>
  )
}

type Check = { name: string; ok: boolean | "fix"; detail: string }

function checksOf(h: HostForApps): Check[] {
  const noDocker = h.name === "no-docker"
  return [
    { name: "ssh login as a user who may use sudo", ok: true, detail: "yes" },
    {
      name: "Docker",
      ok: noDocker ? "fix" : true,
      detail: noDocker
        ? "not installed: ferrybox installs it with Server setup's Docker step"
        : `Docker ${h.docker ?? "28.4"}, compose 2.39`,
    },
    {
      name: "Ports 80 and 443 free",
      ok: h.state !== "refused",
      detail:
        h.state === "refused"
          ? "443 is held by nginx, which ferrybox did not start. Stop it yourself, or use another host."
          : "free",
    },
    { name: "Disk", ok: true, detail: "38 GB free" },
    { name: "Memory", ok: true, detail: "1.6 GB free" },
    { name: "Processor", ok: true, detail: h.arch },
  ]
}

export function HostForAppsPage({ name }: { name: string }) {
  const d = useApps()
  const h = d.hosts.find((x) => x.name === name)
  const [stage, setStage] = React.useState<
    "idle" | "checking" | "checked" | "doing"
  >("idle")
  React.useEffect(() => {
    if (stage === "checking") {
      const t = setTimeout(() => setStage("checked"), 1_500)
      return () => clearTimeout(t)
    }
    if (stage === "doing") {
      const t = setTimeout(() => {
        store.set((x) => ({
          ...x,
          hosts: x.hosts.map((y) =>
            y.name === name
              ? {
                  ...y,
                  state: "on",
                  docker: y.docker ?? "28.4",
                  caddy: "2.10",
                  diskFreeGB: 38,
                  memFreeMB: 1600,
                }
              : y
          ),
        }))
        toast.success(`${name} is used for apps`, {
          action: {
            label: "New app here",
            onClick: () =>
              navigate(`/apps/new?host=${encodeURIComponent(name)}`),
          },
        })
        setStage("idle")
      }, 3_000)
      return () => clearTimeout(t)
    }
  }, [stage, name])
  if (!h) return <PageHeader title="No such host" />
  const apps = d.apps.filter((a) =>
    a.envs.some((e) => e.hosts.includes(h.name))
  )
  const checks = checksOf(h)
  const blocked = checks.some((c) => c.ok === false)
  const [w, t] = word[h.state]

  return (
    <>
      <PageHeader
        title={h.name}
        badges={
          <>
            <State tone={t}>{w}</State>
            <Beta />
          </>
        }
        summary={
          <Link
            href={sshHostPath(h.name)}
            className="underline-offset-4 hover:underline"
          >
            Its page in SSH
          </Link>
        }
        actions={
          h.state === "on" ? (
            <Button asChild>
              <Link href={`/apps/new?host=${encodeURIComponent(h.name)}`}>
                New app here
              </Link>
            </Button>
          ) : h.state === "off" || h.state === "refused" ? (
            <Button
              disabled={stage !== "idle"}
              onClick={() => setStage("checking")}
            >
              Use this host for apps
            </Button>
          ) : null
        }
      />
      {h.state === "unreachable" && (
        <Alert>
          <CircleAlertIcon />
          <AlertTitle>{h.name} does not answer</AlertTitle>
          <AlertDescription>
            {h.why} Its apps go on running; ferrybox reads their state when it
            answers again.
          </AlertDescription>
        </Alert>
      )}
      {h.state === "on" && (
        <>
          <Facts
            items={[
              [
                "Docker",
                <span key="d" className="inline-flex items-center gap-2">
                  <BrandIcon brand="docker" />
                  {h.docker}
                </span>,
              ],
              [
                "Caddy",
                <span key="c" className="inline-flex items-center gap-2">
                  <BrandIcon brand="caddy" />
                  {h.caddy}, in a container
                </span>,
              ],
              ["Processor", h.arch],
              ["Free", `${h.diskFreeGB} GB disk, ${h.memFreeMB} MB memory`],
            ]}
          />
          <Section title="Apps here" plain>
            {apps.length === 0 ? (
              <Nothing>No apps yet.</Nothing>
            ) : (
              <ul className="flex flex-col border-t">
                {apps.map((a) => (
                  <li key={a.name} className="border-b py-2.5">
                    <Link
                      href={appPath(
                        a.name,
                        undefined,
                        a.envs.find((e) => e.hosts.includes(h.name))?.name
                      )}
                      className="underline-offset-4 hover:underline"
                    >
                      {a.name}
                    </Link>
                  </li>
                ))}
              </ul>
            )}
          </Section>
          <Section title="On the host" plain>
            <ul className="flex flex-col gap-1 border-t pt-3 font-mono text-xs text-muted-foreground">
              <li>/opt/ferrybox/apps/&lt;app&gt;/&lt;environment&gt;/</li>
              <li>
                /opt/ferrybox/caddy/ (Caddy's config, admin on a unix socket)
              </li>
              <li>one Docker network per app, labels com.phuzle.ferrybox.*</li>
            </ul>
          </Section>
        </>
      )}
      {stage !== "idle" && (
        <>
          <Section title="Checks" plain>
            <ul className="flex flex-col border-t">
              {checks.map((c) => (
                <li key={c.name} className="flex gap-3 border-b py-2.5">
                  <span className="mt-0.5 flex size-4 shrink-0 items-center justify-center">
                    {stage === "checking" ? (
                      <Spinner className="size-3.5" />
                    ) : c.ok === true ? (
                      <CheckIcon
                        className="size-4 text-ok-text"
                        aria-label="Fine"
                      />
                    ) : c.ok === "fix" ? (
                      <CircleAlertIcon
                        className="size-4 text-warn-text"
                        aria-label="ferrybox will fix it"
                      />
                    ) : (
                      <XIcon
                        className="size-4 text-bad-text"
                        aria-label="Blocks"
                      />
                    )}
                  </span>
                  <span className="min-w-0">
                    <span className="block">{c.name}</span>
                    {stage !== "checking" && (
                      <span className="block text-muted-foreground">
                        {c.detail}
                      </span>
                    )}
                  </span>
                </li>
              ))}
            </ul>
          </Section>
          {stage !== "checking" &&
            (blocked ? (
              <Alert>
                <XIcon />
                <AlertTitle>{h.name} cannot be used for apps now</AlertTitle>
                <AlertDescription>
                  ferrybox never stops or changes what it did not start. Free
                  ports 80 and 443, then check again.
                </AlertDescription>
              </Alert>
            ) : (
              <>
                <Section title="What ferrybox will do" plain>
                  <ol className="flex list-decimal flex-col gap-1.5 border-t pt-3 pl-5">
                    {checks[1].ok === "fix" && (
                      <li>Install Docker from Docker's own packages</li>
                    )}
                    <li>Make /opt/ferrybox, only root may write it</li>
                    <li>
                      Start Caddy 2.10 in a container on ports 80 and 443, admin
                      on a unix socket
                    </li>
                    <li>
                      Add a small helper as a systemd unit, so deployments
                      finish when the connection is lost
                    </li>
                  </ol>
                  <p className="text-muted-foreground">
                    Nothing else on {h.name} changes. To undo: “Stop using this
                    host” removes all of it, apps first.
                  </p>
                </Section>
                <div className="flex gap-2">
                  <Button variant="outline" onClick={() => setStage("idle")}>
                    Cancel
                  </Button>
                  <Button
                    disabled={stage === "doing"}
                    onClick={() => setStage("doing")}
                  >
                    {stage === "doing" && <Spinner data-icon="inline-start" />}
                    {stage === "doing" ? "Setting up…" : "Use it for apps"}
                  </Button>
                </div>
              </>
            ))}
        </>
      )}
      <MockupBar />
    </>
  )
}
