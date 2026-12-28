// MOCKUP (T-109): one app (/apps/:app and /apps/:app/:tab). An app has
// environments (?env=staging); the switch shows only once there is a second.

import * as React from "react"
import {
  ArrowUpRightIcon,
  CircleAlertIcon,
  ExternalLinkIcon,
  EyeIcon,
  EyeOffIcon,
  GitCommitHorizontalIcon,
  PlayIcon,
  PlusIcon,
  RotateCwIcon,
  SquareIcon,
  Trash2Icon,
  Undo2Icon,
} from "lucide-react"
import { toast } from "sonner"

import {
  Facts,
  Field,
  Nothing,
  PageHeader,
  Reading,
  Section,
} from "@/components/page"
import { NavTabs } from "@/components/nav-tabs"
import { Segments } from "@/components/segments"
import { State, Why } from "@/components/state"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import {
  Field as FormField,
  FieldDescription,
  FieldGroup,
  FieldLabel,
} from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { Switch } from "@/components/ui/switch"
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table"
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip"
import { clockText } from "@/lib/format"
import {
  Link,
  navigate,
  rowLink,
  setSearchParams,
  usePath,
  useSearchParam,
  withSearch,
} from "@/lib/router"
import {
  ago,
  appPath,
  Beta,
  containerLink,
  days,
  deploymentPath,
  domainUrl,
  EnvState,
  kindWhat,
  kindWord,
  MockupBar,
  running,
  serviceWord,
  sshHostPath,
  stateTone,
  useReading,
} from "@/pages/apps/bits"
import {
  changeEnv,
  envOf,
  newVersion,
  gapped,
  runtimeOf,
  runtimes,
  store,
  useApps,
  type App,
  type CodeVia,
  type Domain,
  type Environment,
} from "@/pages/apps/data"
import { RuntimeMark, SourceMark } from "@/pages/apps/new"

export const appTabs = [
  { id: "", name: "Overview" },
  { id: "versions", name: "Versions" },
  { id: "logs", name: "Logs" },
  { id: "variables", name: "Variables" },
  { id: "domains", name: "Domains" },
  { id: "backups", name: "Backups" },
  { id: "settings", name: "Settings" },
]

export function AppPage({ app, tab = "" }: { app: string; tab?: string }) {
  const d = useApps()
  const path = usePath()
  const reading = useReading()
  const a = d.apps.find((x) => x.name === app)
  const envName = useSearchParam("env")
  if (reading)
    return (
      <>
        <PageHeader title={app} />
        <Reading what="the app" />
        <MockupBar />
      </>
    )
  if (!a)
    return (
      <>
        <PageHeader
          title="No such app"
          summary={
            <Link href="/apps" className="underline underline-offset-4">
              All apps
            </Link>
          }
        />
        <MockupBar />
      </>
    )
  const e = envOf(a, envName)
  const waiting = e.versions.find((v) => v.state === "new")
  const url = e.domains[0] && domainUrl(e.domains[0])

  return (
    <>
      <PageHeader
        title={a.name}
        badges={
          <>
            <EnvState e={e} />
            <Beta />
          </>
        }
        summary={
          <span className="inline-flex flex-wrap items-center gap-x-1.5">
            {sourceWords(a)}
            <span aria-hidden>·</span>
            <span>
              on{" "}
              <Link
                href={sshHostPath(e.hosts[0])}
                className="underline-offset-4 hover:underline"
              >
                {e.hosts[0]}
              </Link>
            </span>
          </span>
        }
        actions={
          <>
            {url && (
              <Button variant="outline" asChild>
                <a href={url} target="_blank" rel="noreferrer">
                  <ExternalLinkIcon data-icon="inline-start" />
                  Open
                </a>
              </Button>
            )}
            {e.name !== "production" &&
              a.envs.some((x) => x.name === "production") &&
              e.current !== undefined && (
                <Button variant={waiting ? "outline" : "default"} asChild>
                  <Link
                    href={withSearch(appPath(a.name, "plan"), { from: e.name })}
                  >
                    Put on production
                  </Link>
                </Button>
              )}
            {/* One main action, and none when there is nothing to do. */}
            {waiting && (
              <Button asChild>
                <Link
                  href={withSearch(appPath(a.name, "plan", e.name), {
                    version: String(waiting.n),
                  })}
                >
                  <PlayIcon data-icon="inline-start" />
                  Deploy version {waiting.n}
                </Link>
              </Button>
            )}
          </>
        }
      />
      {a.envs.length > 1 && (
        <Segments
          label="Environment"
          value={e.name}
          options={a.envs.map((x) => ({
            id: x.name,
            name: x.name[0].toUpperCase() + x.name.slice(1),
          }))}
          onPick={(v) =>
            setSearchParams({ env: v === "production" ? undefined : v })
          }
        />
      )}
      <NavTabs
        label={a.name}
        path={path}
        tabs={appTabs.map((t) => ({
          label: t.name,
          href: appPath(a.name, t.id || undefined, e.name),
          end: t.id === "",
        }))}
      />
      {tab === "" && <Overview a={a} e={e} />}
      {tab === "versions" && <Versions a={a} e={e} />}
      {tab === "logs" && <Logs e={e} />}
      {tab === "variables" && <Variables a={a} e={e} />}
      {tab === "domains" && <Domains a={a} e={e} />}
      {tab === "backups" && <Backups a={a} e={e} />}
      {tab === "settings" && <Settings a={a} e={e} />}
      <MockupBar />
    </>
  )
}

const viaWord: Record<CodeVia, string> = {
  gh: "GitHub, through gh",
  local: "A folder on this Mac",
  app: "GitHub, through ferrybox's GitHub App",
  url: "Git over ssh",
}

function sourceWords(a: App, how = false) {
  const s = a.source
  return (
    <span className="inline-flex flex-wrap items-center gap-x-2">
      <SourceMark source={s} />
      <span>
        {s.kind === "template"
          ? `Template ${s.label}`
          : s.kind === "repo"
            ? `${s.label}, ${s.branch}`
            : s.kind === "compose"
              ? "Compose file"
              : s.label}
      </span>
      {how && s.kind === "repo" && s.via && (
        <span className="text-muted-foreground">{viaWord[s.via]}</span>
      )}
    </span>
  )
}

function Overview({ a, e }: { a: App; e: Environment }) {
  const dep = e.deployments[0]
  const prod = a.envs.find((x) => x.name === "production")
  return (
    <>
      {e.state === "unknown" && dep && (
        <Alert>
          <CircleAlertIcon />
          <AlertTitle>Not known how the last deployment ended</AlertTitle>
          <AlertDescription>
            {dep.why}{" "}
            <Link
              href={deploymentPath(a.name, dep.id)}
              className="underline underline-offset-4"
            >
              See the deployment
            </Link>
          </AlertDescription>
        </Alert>
      )}
      {a.news && e.auto === "tell" && (
        <div className="flex flex-wrap items-center justify-between gap-3 border-l-3 border-primary bg-accent/40 px-4 py-3">
          <div className="flex min-w-0 items-center gap-2">
            <GitCommitHorizontalIcon
              className="size-4 shrink-0 text-muted-foreground"
              aria-hidden
            />
            <span className="min-w-0">
              New on {a.source.branch}: {a.news}
            </span>
          </div>
          <Button
            size="sm"
            onClick={() => {
              const n = newVersion(a.name, e.name, a.news!)
              store.set((x) => ({
                ...x,
                apps: x.apps.map((y) =>
                  y.name === a.name ? { ...y, news: undefined } : y
                ),
              }))
              navigate(
                withSearch(appPath(a.name, "plan", e.name), {
                  version: String(n),
                })
              )
            }}
          >
            Build and see the plan
          </Button>
        </div>
      )}
      <Facts
        items={[
          [
            "Version",
            e.current ? (
              <Link
                key="v"
                href={appPath(a.name, "versions", e.name)}
                className="underline-offset-4 hover:underline"
              >
                {e.current}
              </Link>
            ) : (
              "None yet"
            ),
          ],
          [
            e.domains.length > 1 ? "Domains" : "Domain",
            e.domains[0] ? (
              <span
                key="d"
                className="inline-flex flex-wrap items-center gap-x-2"
              >
                <a
                  href={domainUrl(e.domains[0])}
                  target="_blank"
                  rel="noreferrer"
                  className="inline-flex items-center gap-1 underline-offset-4 hover:underline"
                >
                  {e.domains[0].name}
                  <ArrowUpRightIcon className="size-3.5" aria-hidden />
                </a>
                {e.domains.length > 1 && (
                  <Link
                    href={appPath(a.name, "domains", e.name)}
                    className="text-muted-foreground underline-offset-4 hover:underline"
                  >
                    and {e.domains.length - 1} more
                  </Link>
                )}
              </span>
            ) : (
              "None"
            ),
          ],
          [
            "Host",
            <Link
              key="h"
              href={sshHostPath(e.hosts[0])}
              className="underline-offset-4 hover:underline"
            >
              {e.hosts[0]}
            </Link>,
          ],
          [
            "Last deployment",
            dep ? (
              <Link
                key="l"
                href={deploymentPath(a.name, dep.id)}
                className="underline-offset-4 hover:underline"
              >
                {ago(dep.started)}
              </Link>
            ) : (
              "Never"
            ),
          ],
          ...(a.envs.length > 1 && prod && e !== prod
            ? [
                ["Production runs", `Version ${prod.current}`] as [
                  string,
                  React.ReactNode,
                ],
              ]
            : []),
        ]}
      />
      <Section title="Services" plain>
        {e.services.length === 0 ? (
          <Nothing>No services yet.</Nothing>
        ) : (
          <Table aria-label="Services">
            <TableHeader>
              <TableRow>
                <TableHead>State</TableHead>
                <TableHead>Name</TableHead>
                <TableHead className="hidden sm:table-cell">Kind</TableHead>
                <TableHead className="hidden md:table-cell">
                  Runs with
                </TableHead>
                <TableHead className="hidden text-right md:table-cell">
                  Memory
                </TableHead>
                <TableHead className="hidden lg:table-cell">
                  Container
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {e.services.map((s) => {
                const [word, tone] = serviceWord[s.state]
                return (
                  <TableRow key={s.name}>
                    <TableCell className="align-top">
                      <State tone={tone}>{word}</State>
                    </TableCell>
                    <TableCell className="align-top">
                      <span className="font-medium">{s.name}</span>
                      <Why text={s.why} />
                      {gapped(s) && s.kind === "web" && (
                        <span className="block text-xs text-muted-foreground">
                          Short gap on update: writes to {s.volume}
                        </span>
                      )}
                    </TableCell>
                    <TableCell className="hidden align-top sm:table-cell">
                      <Tooltip>
                        <TooltipTrigger className="underline decoration-dotted underline-offset-4">
                          {kindWord[s.kind]}
                        </TooltipTrigger>
                        <TooltipContent>{kindWhat[s.kind]}</TooltipContent>
                      </Tooltip>
                    </TableCell>
                    <TableCell className="hidden align-top md:table-cell">
                      <span className="inline-flex items-center gap-2">
                        <RuntimeMark runtime={runtimeOf(s)} />
                        {runtimes[runtimeOf(s)].name}
                      </span>
                      {s.path && (
                        <span className="block font-mono text-xs text-muted-foreground">
                          {s.path}
                        </span>
                      )}
                    </TableCell>
                    <TableCell className="hidden text-right align-top tabular-nums md:table-cell">
                      {s.memMB
                        ? `${s.memMB} MB${s.memLimitMB ? ` of ${s.memLimitMB}` : ""}`
                        : "None"}
                    </TableCell>
                    <TableCell className="hidden align-top lg:table-cell">
                      {s.state === "stopped" ? (
                        <span className="text-muted-foreground">
                          Not started
                        </span>
                      ) : (
                        <Link
                          href={containerLink(s.container, e.hosts[0])}
                          className="font-mono text-xs underline-offset-4 hover:underline"
                        >
                          {s.container}
                        </Link>
                      )}
                    </TableCell>
                  </TableRow>
                )
              })}
            </TableBody>
          </Table>
        )}
      </Section>
      <Section title="Deployments" plain>
        {e.deployments.length === 0 ? (
          <Nothing>Not deployed yet.</Nothing>
        ) : (
          <Table aria-label="Deployments">
            <TableBody>
              {e.deployments.slice(0, 5).map((x) => (
                <TableRow key={x.id} {...rowLink(deploymentPath(a.name, x.id))}>
                  <TableCell className="w-40">
                    <EnvState e={x.lost ? { state: "unknown" } : x} />
                  </TableCell>
                  <TableCell>
                    <Link
                      href={deploymentPath(a.name, x.id)}
                      className="underline-offset-4 hover:underline"
                    >
                      {x.from
                        ? `Version ${x.from} to ${x.to}`
                        : `Version ${x.to}`}
                    </Link>
                  </TableCell>
                  <TableCell className="hidden text-muted-foreground sm:table-cell">
                    by {x.by}
                  </TableCell>
                  <TableCell className="text-right text-muted-foreground">
                    {ago(x.started)}
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </Section>
    </>
  )
}

function Versions({ a, e }: { a: App; e: Environment }) {
  const others = a.envs.filter((x) => x.name !== e.name)
  return (
    <>
      <p className="-mt-2 text-muted-foreground">
        A version never changes. The last 5 stay on {e.hosts[0]}, so going back
        takes seconds.
      </p>
      <Table aria-label="Versions">
        <TableHeader>
          <TableRow>
            <TableHead className="w-16">Version</TableHead>
            <TableHead>From</TableHead>
            <TableHead className="hidden md:table-cell">Made</TableHead>
            <TableHead className="hidden sm:table-cell">State</TableHead>
            <TableHead className="text-right">
              <span className="sr-only">Actions</span>
            </TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {e.versions.map((v, i) => (
            <TableRow key={v.n}>
              <TableCell className="align-top font-medium tabular-nums">
                {v.n}
              </TableCell>
              <TableCell className="align-top">
                <span className="wrap-anywhere">{v.from}</span>
                <span className="block text-xs text-muted-foreground">
                  by {v.by} · variables revision {v.vars}
                </span>
                <Why text={v.note} />
              </TableCell>
              <TableCell className="hidden align-top text-muted-foreground md:table-cell">
                {ago(v.made)}
              </TableCell>
              <TableCell className="hidden align-top sm:table-cell">
                {v.state === "live" ? (
                  <State tone="ok">Live</State>
                ) : v.state === "failed" ? (
                  <State tone="warn">Failed, went back</State>
                ) : v.state === "new" ? (
                  <State tone="idle">Not deployed</State>
                ) : (
                  <span className="text-muted-foreground">
                    {i < 5 ? "On the host" : "Only here"}
                  </span>
                )}
              </TableCell>
              <TableCell className="text-right align-top">
                <div className="flex flex-wrap justify-end gap-1">
                  {v.state === "new" && (
                    <Button size="sm" asChild>
                      <Link
                        href={withSearch(appPath(a.name, "plan", e.name), {
                          version: String(v.n),
                        })}
                      >
                        Deploy
                      </Link>
                    </Button>
                  )}
                  {v.state === "old" && v.n < (e.current ?? 0) && (
                    <Button size="sm" variant="outline" asChild>
                      <Link
                        href={withSearch(appPath(a.name, "plan", e.name), {
                          version: String(v.n),
                        })}
                      >
                        <Undo2Icon data-icon="inline-start" />
                        Go back to this one
                      </Link>
                    </Button>
                  )}
                  {v.state === "live" &&
                    others.map((o) => (
                      <Button key={o.name} size="sm" variant="outline" asChild>
                        <Link
                          href={withSearch(appPath(a.name, "plan", o.name), {
                            from: e.name,
                          })}
                        >
                          Put on {o.name}
                        </Link>
                      </Button>
                    ))}
                </div>
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
    </>
  )
}

const logText = [
  "GET / 200 12ms",
  "GET /products/42 200 31ms",
  "POST /cart 201 44ms",
  "GET /health 200 1ms",
  "worker: sent 3 mails",
  "GET /checkout 200 58ms",
  "warn: slow query 812ms on orders",
  "GET /assets/app.css 304 2ms",
]

function Logs({ e }: { e: Environment }) {
  const svc = e.services.filter((s) => s.kind !== "job")
  const [service, setService] = React.useState(svc[0]?.name ?? "")
  const [follow, setFollow] = React.useState(true)
  const [lines, setLines] = React.useState(() =>
    Array.from({ length: 14 }, (_, i) => ({
      at: Date.now() - (14 - i) * 7_000,
      text: logText[i % logText.length],
    }))
  )
  React.useEffect(() => {
    if (!follow) return
    const t = setInterval(
      () =>
        setLines((l) => [
          ...l.slice(-200),
          {
            at: Date.now(),
            text: logText[Math.floor(Math.random() * logText.length)],
          },
        ]),
      1_800
    )
    return () => clearInterval(t)
  }, [follow])
  if (svc.length === 0) return <Nothing>Nothing runs yet.</Nothing>
  return (
    <>
      <div className="flex flex-wrap items-center gap-3">
        <Segments
          label="Service"
          value={service}
          options={svc.map((s) => ({ id: s.name, name: s.name }))}
          onPick={setService}
        />
        <div className="flex items-center gap-2">
          <Switch id="follow" checked={follow} onCheckedChange={setFollow} />
          <Label htmlFor="follow">Follow</Label>
        </div>
      </div>
      <div
        className="max-h-[28rem] overflow-y-auto rounded-md bg-muted p-3 font-mono text-xs leading-5"
        role="log"
      >
        {lines.map((l, i) => (
          <div
            key={i}
            className={
              l.text.startsWith("warn")
                ? "flex gap-3 text-warn-text"
                : "flex gap-3"
            }
          >
            <span className="shrink-0 text-muted-foreground tabular-nums">
              {clockText(new Date(l.at).toISOString(), true)}
            </span>
            <span className="wrap-anywhere">
              {service === "postgres" || service === "db"
                ? l.text.replace(
                    /^GET .*/,
                    "checkpoint complete: wrote 12 buffers"
                  )
                : l.text}
            </span>
          </div>
        ))}
      </div>
    </>
  )
}

function Variables({ a, e }: { a: App; e: Environment }) {
  const [shown, setShown] = React.useState<Set<string>>(new Set())
  const [editing, setEditing] = React.useState<{
    key: string
    value: string
    secret: boolean
    isNew: boolean
  }>()
  const save = () => {
    if (!editing) return
    const { key, value, secret, isNew } = editing
    changeEnv(a.name, e.name, (x) => ({
      ...x,
      variables: isNew
        ? [
            ...x.variables,
            { key, value, secret, service: "all", changed: Date.now() },
          ]
        : x.variables.map((v) =>
            v.key === key ? { ...v, value, secret, changed: Date.now() } : v
          ),
      varHistory: [
        {
          at: Date.now(),
          key,
          what: isNew ? "added" : "changed",
          by: "you",
          rev: (x.versions[0]?.vars ?? 0) + 1,
        },
        ...x.varHistory,
      ],
    }))
    const n = newVersion(
      a.name,
      e.name,
      `Variable ${key} ${isNew ? "added" : "changed"}`
    )
    setEditing(undefined)
    toast.success(`Saved ${key}. Version ${n} has it.`, {
      action: {
        label: "Deploy",
        onClick: () =>
          navigate(
            withSearch(appPath(a.name, "plan", e.name), { version: String(n) })
          ),
      },
    })
  }
  return (
    <>
      <Section
        title="Variables"
        note="A change makes a new version; it runs once deployed"
        plain
        actions={
          <Button
            variant="outline"
            onClick={() =>
              setEditing({ key: "", value: "", secret: false, isNew: true })
            }
          >
            <PlusIcon data-icon="inline-start" />
            Add
          </Button>
        }
      >
        <Table aria-label="Variables">
          <TableHeader>
            <TableRow>
              <TableHead>Name</TableHead>
              <TableHead>Value</TableHead>
              <TableHead className="hidden md:table-cell">For</TableHead>
              <TableHead className="hidden sm:table-cell">Changed</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {e.variables.map((v) => (
              <TableRow
                key={v.key}
                className="cursor-pointer"
                onClick={(ev) =>
                  !(ev.target as HTMLElement).closest("button") &&
                  setEditing({
                    key: v.key,
                    value: v.value,
                    secret: v.secret,
                    isNew: false,
                  })
                }
              >
                <TableCell className="font-mono text-xs">{v.key}</TableCell>
                <TableCell className="max-w-64">
                  <span className="flex items-center gap-1">
                    <span className="truncate font-mono text-xs">
                      {v.secret && !shown.has(v.key) ? "••••••••" : v.value}
                    </span>
                    {v.secret && (
                      <Button
                        variant="ghost"
                        size="icon-xs"
                        aria-label={
                          shown.has(v.key) ? `Hide ${v.key}` : `Show ${v.key}`
                        }
                        onClick={() =>
                          setShown((s) => {
                            const n = new Set(s)
                            if (n.has(v.key)) n.delete(v.key)
                            else n.add(v.key)
                            return n
                          })
                        }
                      >
                        {shown.has(v.key) ? <EyeOffIcon /> : <EyeIcon />}
                      </Button>
                    )}
                  </span>
                </TableCell>
                <TableCell className="hidden text-muted-foreground md:table-cell">
                  {v.service === "all" ? "All services" : v.service}
                </TableCell>
                <TableCell className="hidden text-muted-foreground sm:table-cell">
                  {ago(v.changed)}
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      </Section>
      <Section title="History" plain>
        {e.varHistory.length === 0 ? (
          <Nothing>No changes yet.</Nothing>
        ) : (
          <Table aria-label="History">
            <TableBody>
              {e.varHistory.map((h, i) => (
                <TableRow key={i}>
                  <TableCell className="font-mono text-xs">{h.key}</TableCell>
                  <TableCell>
                    {h.what} by {h.by}
                  </TableCell>
                  <TableCell className="hidden text-muted-foreground sm:table-cell">
                    revision {h.rev}
                  </TableCell>
                  <TableCell className="text-muted-foreground">
                    {ago(h.at)}
                  </TableCell>
                  <TableCell className="text-right">
                    <Button
                      variant="ghost"
                      size="sm"
                      onClick={() =>
                        toast.success(
                          `Undone: ${h.key} is as before revision ${h.rev}`,
                          {
                            description:
                              "A new version has it. Deploy to use it.",
                          }
                        )
                      }
                    >
                      <Undo2Icon data-icon="inline-start" />
                      Undo
                    </Button>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </Section>
      <Dialog
        open={!!editing}
        onOpenChange={(o) => !o && setEditing(undefined)}
      >
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle>
              {editing?.isNew ? "Add a variable" : `Change ${editing?.key}`}
            </DialogTitle>
            <DialogDescription>
              Saved in this Mac's secret store. On {e.hosts[0]} it is in a file
              only root can read.
            </DialogDescription>
          </DialogHeader>
          {editing && (
            <FieldGroup>
              {editing.isNew && (
                <FormField>
                  <FieldLabel htmlFor="vkey">Name</FieldLabel>
                  <Input
                    id="vkey"
                    value={editing.key}
                    onChange={(ev) =>
                      setEditing({
                        ...editing,
                        key: ev.target.value
                          .toUpperCase()
                          .replace(/[^A-Z0-9_]/g, ""),
                      })
                    }
                    className="font-mono"
                  />
                </FormField>
              )}
              <FormField>
                <FieldLabel htmlFor="vval">Value</FieldLabel>
                <Input
                  id="vval"
                  type={editing.secret ? "password" : "text"}
                  value={editing.value}
                  onChange={(ev) =>
                    setEditing({ ...editing, value: ev.target.value })
                  }
                  className="font-mono"
                />
                <FieldDescription>
                  Never shown in logs, the timeline or the image.
                </FieldDescription>
              </FormField>
              <div className="flex items-center gap-2">
                <Checkbox
                  id="vsecret"
                  checked={editing.secret}
                  onCheckedChange={(c) =>
                    setEditing({ ...editing, secret: c === true })
                  }
                />
                <Label htmlFor="vsecret">Secret: hide it here, too</Label>
              </div>
            </FieldGroup>
          )}
          <DialogFooter>
            <Button variant="outline" onClick={() => setEditing(undefined)}>
              Cancel
            </Button>
            <Button onClick={save} disabled={!editing?.key}>
              Save
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  )
}

function DomainRow({ x }: { x: Domain }) {
  return (
    <div className="flex flex-col gap-2 border-t py-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <a
          href={domainUrl(x)}
          target="_blank"
          rel="noreferrer"
          className="inline-flex items-center gap-1 font-medium underline-offset-4 hover:underline"
        >
          {x.name}
          <ArrowUpRightIcon className="size-3.5" aria-hidden />
        </a>
        <span className="text-muted-foreground">
          {x.http ? "HTTP" : "HTTPS"} to port {x.port}
        </span>
      </div>
      <div className="flex flex-wrap gap-x-8 gap-y-1">
        {x.dns === "ok" ? (
          <State tone="ok">DNS right</State>
        ) : x.dns === "checking" ? (
          <State tone="idle" spin>
            Checking DNS
          </State>
        ) : (
          <State tone="warn">DNS points elsewhere</State>
        )}
        {x.http ? (
          <State tone="idle">HTTP only, no certificate</State>
        ) : x.cert === "ok" ? (
          <State tone="ok">
            Certificate until{" "}
            {new Date(x.certUntil!).toLocaleDateString("en-US", {
              month: "short",
              day: "numeric",
            })}
          </State>
        ) : x.cert === "renew_failed" ? (
          <State tone="bad">
            Renewal failed, ends in {days(x.certUntil!)} days
          </State>
        ) : x.cert === "waiting" ? (
          <State tone="idle">No certificate until DNS is right</State>
        ) : (
          <State tone="idle">No certificate yet</State>
        )}
        {x.www && <span className="text-muted-foreground">www leads here</span>}
        {x.password && (
          <span className="text-muted-foreground">Password in front</span>
        )}
      </div>
      {x.dns === "wrong" && x.record && (
        <p className="text-muted-foreground">
          Add{" "}
          <code className="font-mono text-foreground">
            {x.record.type} {x.record.name} {x.record.value}
          </code>
          {x.record.now && (
            <>
              {" "}
              in {x.zone}. Now it points to {x.record.now}.
            </>
          )}
        </p>
      )}
      {x.cert === "renew_failed" && (
        <p className="text-muted-foreground">
          Let's Encrypt could not reach {x.name} on port 80. Caddy tries again
          every hour.
        </p>
      )}
    </div>
  )
}

function Domains({ a, e }: { a: App; e: Environment }) {
  const web = e.services.filter((s) => s.kind === "web")
  const [adding, setAdding] = React.useState<string | null>(null)
  const [name, setName] = React.useState("")
  const [proto, setProto] = React.useState<"https" | "http">("https")
  const [www, setWww] = React.useState(false)
  const [password, setPassword] = React.useState(false)
  const svc = web.find((s) => s.name === adding) ?? web[0]
  const taken = e.domains.some((x) => x.name === name)
  const open = (service: string) => {
    setAdding(service)
    setName("")
    setProto("https")
    setWww(false)
    setPassword(false)
  }
  const add = () => {
    const http = proto === "http"
    changeEnv(a.name, e.name, (x) => ({
      ...x,
      domains: [
        ...x.domains,
        {
          name,
          service: svc.name,
          port: svc.port ?? 80,
          dns: "checking",
          cert: "none",
          www: www && !http,
          password,
          http,
        },
      ],
    }))
    setAdding(null)
    toast.success(`Checking DNS for ${name}`)
    setTimeout(
      () =>
        changeEnv(a.name, e.name, (x) => ({
          ...x,
          domains: x.domains.map((y) =>
            y.name === name
              ? {
                  ...y,
                  dns: "ok",
                  cert: http ? "none" : "ok",
                  certUntil: http ? undefined : Date.now() + 90 * 86_400_000,
                }
              : y
          ),
        })),
      3_000
    )
  }

  return (
    <>
      {web.length === 0 ? (
        <Nothing>No web service, so no domain.</Nothing>
      ) : (
        web.map((s) => {
          const list = e.domains.filter((x) => x.service === s.name)
          return (
            <Section
              key={s.name}
              title={s.name}
              note={`Port ${s.port ?? 80}`}
              plain
              actions={
                <Button variant="outline" onClick={() => open(s.name)}>
                  <PlusIcon data-icon="inline-start" />
                  Add domain
                </Button>
              }
            >
              {list.length === 0 ? (
                <Nothing>
                  No domain: only the app's other services reach {s.name}.
                </Nothing>
              ) : (
                <div className="flex flex-col">
                  {list.map((x) => (
                    <DomainRow key={x.name} x={x} />
                  ))}
                </div>
              )}
            </Section>
          )
        })
      )}
      <p className="text-muted-foreground">
        All domains of all apps:{" "}
        <Link href="/apps/domains" className="underline underline-offset-4">
          Domains
        </Link>
      </p>
      <Dialog
        open={adding !== null}
        onOpenChange={(o) => !o && setAdding(null)}
      >
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle>Add a domain</DialogTitle>
            <DialogDescription>
              {proto === "https"
                ? "ferrybox checks DNS and port 443 first, and asks for a certificate only when both are right."
                : "Plain HTTP on port 80, no certificate. For a private network, or when another proxy in front does HTTPS."}
            </DialogDescription>
          </DialogHeader>
          <FieldGroup>
            <FormField>
              <FieldLabel htmlFor="dname">Domain</FieldLabel>
              <Input
                id="dname"
                value={name}
                onChange={(ev) => setName(ev.target.value.toLowerCase())}
                placeholder={`${svc?.name === "web" ? "www" : svc?.name}.${a.name}.example.com`}
                aria-invalid={taken}
              />
              {taken && (
                <FieldDescription>
                  This app has {name} already.
                </FieldDescription>
              )}
            </FormField>
            {web.length > 1 && (
              <FormField>
                <FieldLabel htmlFor="dservice">Service</FieldLabel>
                <Select value={svc?.name} onValueChange={setAdding}>
                  <SelectTrigger id="dservice" className="w-full">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {web.map((s) => (
                      <SelectItem key={s.name} value={s.name}>
                        {s.name}{" "}
                        <span className="text-muted-foreground">
                          port {s.port ?? 80}
                        </span>
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </FormField>
            )}
            <FormField>
              <FieldLabel>Protocol</FieldLabel>
              <Segments
                label="Protocol"
                value={proto}
                options={[
                  { id: "https", name: "HTTPS" },
                  { id: "http", name: "HTTP only" },
                ]}
                onPick={setProto}
              />
            </FormField>
            {proto === "https" && (
              <div className="flex items-center gap-2">
                <Checkbox
                  id="dwww"
                  checked={www}
                  onCheckedChange={(c) => setWww(c === true)}
                />
                <Label htmlFor="dwww">Also lead www here</Label>
              </div>
            )}
            <div className="flex items-center gap-2">
              <Checkbox
                id="dpass"
                checked={password}
                onCheckedChange={(c) => setPassword(c === true)}
              />
              <Label htmlFor="dpass">Ask for a password first</Label>
            </div>
          </FieldGroup>
          <DialogFooter>
            <Button variant="outline" onClick={() => setAdding(null)}>
              Cancel
            </Button>
            <Button disabled={!name || taken} onClick={add}>
              Add
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  )
}

function Backups({ a, e }: { a: App; e: Environment }) {
  const [fill, setFill] = React.useState(false)
  const prod = a.envs.find((x) => x.name === "production")
  if (e.backups.length === 0 && e.services.every((s) => s.kind !== "data"))
    return (
      <Nothing>No database in this app, so nothing to back up here.</Nothing>
    )
  return (
    <>
      <Table aria-label="Backups">
        <TableHeader>
          <TableRow>
            <TableHead>State</TableHead>
            <TableHead>Database</TableHead>
            <TableHead className="hidden md:table-cell">When</TableHead>
            <TableHead className="hidden sm:table-cell">Last</TableHead>
            <TableHead className="text-right">
              <span className="sr-only">Actions</span>
            </TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {e.backups.map((b) => (
            <TableRow key={b.service}>
              <TableCell className="align-top">
                {b.state === "ok" ? (
                  <State tone="ok">Up to date</State>
                ) : b.state === "late" ? (
                  <State tone="warn">Late</State>
                ) : b.state === "failed" ? (
                  <State tone="bad">Failed</State>
                ) : (
                  <State tone="idle">Off</State>
                )}
              </TableCell>
              <TableCell className="align-top">
                <span className="font-medium">{b.service}</span>{" "}
                <span className="text-muted-foreground">{b.engine}</span>
                <Why text={b.why} />
              </TableCell>
              <TableCell className="hidden align-top text-muted-foreground md:table-cell">
                {b.schedule}
              </TableCell>
              <TableCell className="hidden align-top text-muted-foreground sm:table-cell">
                {b.last ? `${ago(b.last)}, ${b.size}` : "Never"}
              </TableCell>
              <TableCell className="text-right align-top">
                <div className="flex flex-wrap justify-end gap-1">
                  <Button size="sm" variant="outline" asChild>
                    <Link href={`/sync/apps/${encodeURIComponent(a.name)}`}>
                      In Sync
                    </Link>
                  </Button>
                  {b.snapshots > 0 && (
                    <Button size="sm" asChild>
                      <Link
                        href={withSearch(
                          `/apps/${encodeURIComponent(a.name)}/backups/restore`,
                          {
                            env: e.name === "production" ? undefined : e.name,
                            db: b.service,
                          }
                        )}
                      >
                        Restore
                      </Link>
                    </Button>
                  )}
                </div>
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
      {e.name !== "production" && prod && (
        <Section title={`Fill ${e.name} from production`} plain>
          <div className="flex flex-wrap items-center justify-between gap-3 border-t pt-3">
            <p className="max-w-xl text-muted-foreground">
              Loads production's last backup into {e.name}'s database. {e.name}{" "}
              loses its own data.
            </p>
            <Button variant="outline" onClick={() => setFill(true)}>
              Fill from production
            </Button>
          </div>
        </Section>
      )}
      <Dialog open={fill} onOpenChange={setFill}>
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle>Fill {e.name} with production's data?</DialogTitle>
            <DialogDescription>
              Production's data has real people's names, mails and orders.
              Anyone who can open {e.name} will see them.
            </DialogDescription>
          </DialogHeader>
          <div className="flex items-center gap-2">
            <Checkbox id="real" />
            <Label htmlFor="real">I know this copies real people's data</Label>
          </div>
          <DialogFooter>
            <Button variant="outline" onClick={() => setFill(false)}>
              Cancel
            </Button>
            <Button
              onClick={() => {
                setFill(false)
                toast.success(
                  `${e.name} has production's data from ${ago(Date.now() - 9 * 3_600_000)}`
                )
              }}
            >
              Fill
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  )
}

function Settings({ a, e }: { a: App; e: Environment }) {
  const d = useApps()
  const [adding, setAdding] = React.useState(false)
  const [envName, setEnvName] = React.useState("staging")
  const [envHost, setEnvHost] = React.useState("")
  const [removing, setRemoving] = React.useState(false)
  const [typed, setTyped] = React.useState("")
  const hosts = d.hosts.filter((h) => h.state === "on")
  const volumes = e.services
    .filter((s) => s.kind === "data")
    .map((s) => `${a.name}_${s.name}`)
  return (
    <>
      <Section title="Source">
        <Field label="From">{sourceWords(a, true)}</Field>
        {a.source.kind === "repo" && (
          <Field label="On a new commit">
            <Select
              value={e.auto}
              onValueChange={(v) =>
                changeEnv(a.name, e.name, (x) => ({
                  ...x,
                  auto: v as Environment["auto"],
                }))
              }
            >
              <SelectTrigger className="w-48" aria-label="On a new commit">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="tell">Tell me</SelectItem>
                <SelectItem value="deploy">Deploy by itself</SelectItem>
                <SelectItem value="off">Nothing</SelectItem>
              </SelectContent>
            </Select>
          </Field>
        )}
        {a.source.kind === "repo" && (
          <Field label="Build on">
            This Mac, for{" "}
            {d.hosts.find((h) => h.name === e.hosts[0])?.arch ?? "amd64"}
          </Field>
        )}
      </Section>
      {e.services.some((s) => s.kind === "web" && s.volume) && (
        <Section title="Updates">
          {e.services
            .filter((s) => s.kind === "web" && s.volume)
            .map((s) => (
              <Field key={s.name} label={s.name}>
                <span className="flex flex-col gap-1">
                  <span className="flex items-center gap-2">
                    <Switch
                      id={`two-${s.name}`}
                      checked={!!s.parallel}
                      onCheckedChange={(c) =>
                        changeEnv(a.name, e.name, (x) => ({
                          ...x,
                          services: x.services.map((y) =>
                            y.name === s.name ? { ...y, parallel: c } : y
                          ),
                        }))
                      }
                    />
                    <Label htmlFor={`two-${s.name}`}>
                      Run two copies during an update
                    </Label>
                  </span>
                  <span className="text-muted-foreground">
                    {s.parallel
                      ? `No gap, but old and new both write to ${s.volume} for a moment. Only if the app allows it.`
                      : `Off: it writes to ${s.volume}, so the old one stops before the new one starts. Visitors see an "Updating" page for a few seconds.`}
                  </span>
                </span>
              </Field>
            ))}
        </Section>
      )}
      <Section
        title="Environments"
        actions={
          <Button variant="outline" onClick={() => setAdding(true)}>
            <PlusIcon data-icon="inline-start" />
            Add environment
          </Button>
        }
      >
        {a.envs.map((x) => (
          <Field key={x.name} label={x.name}>
            <span className="inline-flex flex-wrap items-center gap-x-3">
              <span
                className={
                  stateTone(x.state) === "ok" && !running(x.state)
                    ? ""
                    : undefined
                }
              >
                <EnvState e={x} />
              </span>
              <span className="text-muted-foreground">
                on {x.hosts.join(", ")}, version {x.current ?? "none"}
              </span>
            </span>
          </Field>
        ))}
      </Section>
      <Section title="Limits" note="For all services together">
        <Field label="Memory">{e.limits.memMB} MB</Field>
        <Field label="CPU">
          {e.limits.cpu} {e.limits.cpu === 1 ? "core" : "cores"}
        </Field>
        <Field label="Allowed">
          No Docker socket, no host network, no folders outside its own
        </Field>
      </Section>
      <Section title="Stop or delete" plain>
        <div className="flex flex-wrap gap-2 border-t pt-3">
          <Button
            variant="outline"
            onClick={() => toast.success(`Restarted ${a.name}`)}
          >
            <RotateCwIcon data-icon="inline-start" />
            Restart
          </Button>
          <Button
            variant="outline"
            onClick={() => {
              changeEnv(a.name, e.name, (x) => ({
                ...x,
                state: "stopped",
                services: x.services.map((s) => ({ ...s, state: "stopped" })),
              }))
              toast.success(`Stopped ${a.name}. Its data and domains stay.`, {
                action: {
                  label: "Start",
                  onClick: () =>
                    changeEnv(a.name, e.name, (x) => ({
                      ...x,
                      state: "live",
                      services: x.services.map((s) => ({
                        ...s,
                        state: s.kind === "job" ? "done" : "running",
                      })),
                    })),
                },
              })
            }}
          >
            <SquareIcon data-icon="inline-start" />
            Stop
          </Button>
          <Button variant="destructive" onClick={() => setRemoving(true)}>
            <Trash2Icon data-icon="inline-start" />
            Delete app
          </Button>
        </div>
      </Section>
      <Dialog open={adding} onOpenChange={setAdding}>
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle>Add an environment</DialogTitle>
            <DialogDescription>
              Another copy of {a.name}, with its own host, domains, variables
              and data. It starts with nothing; put a version on it next.
            </DialogDescription>
          </DialogHeader>
          <FieldGroup>
            <FormField>
              <FieldLabel htmlFor="ename">Name</FieldLabel>
              <Input
                id="ename"
                value={envName}
                onChange={(ev) =>
                  setEnvName(
                    ev.target.value.toLowerCase().replace(/[^a-z0-9-]/g, "")
                  )
                }
              />
            </FormField>
            <FormField>
              <FieldLabel htmlFor="ehost">Host</FieldLabel>
              <Select value={envHost} onValueChange={setEnvHost}>
                <SelectTrigger id="ehost" className="w-full">
                  <SelectValue placeholder="Pick a host" />
                </SelectTrigger>
                <SelectContent>
                  {hosts.map((h) => (
                    <SelectItem key={h.name} value={h.name}>
                      {h.name}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <FieldDescription>One host for now.</FieldDescription>
            </FormField>
          </FieldGroup>
          <DialogFooter>
            <Button variant="outline" onClick={() => setAdding(false)}>
              Cancel
            </Button>
            <Button
              disabled={
                !envName || !envHost || a.envs.some((x) => x.name === envName)
              }
              onClick={() => {
                const base = a.envs[0]
                store.set((x) => ({
                  ...x,
                  apps: x.apps.map((y) =>
                    y.name !== a.name
                      ? y
                      : {
                          ...y,
                          envs: [
                            ...y.envs,
                            {
                              ...base,
                              name: envName,
                              hosts: [envHost],
                              state: "stopped",
                              current: undefined,
                              deployments: [],
                              versions: [],
                              domains: [],
                              backups: [],
                              varHistory: [],
                              services: base.services.map((s) => ({
                                ...s,
                                state: "stopped",
                                container: s.container.replace(
                                  base.name,
                                  envName
                                ),
                              })),
                            },
                          ],
                        }
                  ),
                }))
                setAdding(false)
                toast.success(`Added ${envName}`, {
                  description: `Put a version of ${base.name} on it next.`,
                })
                navigate(appPath(a.name, undefined, envName))
              }}
            >
              Add
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
      <Dialog open={removing} onOpenChange={setRemoving}>
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle>Delete {a.name}?</DialogTitle>
            <DialogDescription>
              Its containers, network, Caddy config and folder on {e.hosts[0]}{" "}
              go. Its data stays unless you tick it below.
            </DialogDescription>
          </DialogHeader>
          <FieldGroup>
            {volumes.map((v) => (
              <div key={v} className="flex items-center gap-2">
                <Checkbox id={v} />
                <Label htmlFor={v}>
                  Also delete the volume <code className="font-mono">{v}</code>
                </Label>
              </div>
            ))}
            <FormField>
              <FieldLabel htmlFor="confirm">
                Type {a.name} to delete it
              </FieldLabel>
              <Input
                id="confirm"
                value={typed}
                onChange={(ev) => setTyped(ev.target.value)}
                autoComplete="off"
              />
            </FormField>
          </FieldGroup>
          <DialogFooter>
            <Button variant="outline" onClick={() => setRemoving(false)}>
              Cancel
            </Button>
            <Button
              variant="destructive"
              disabled={typed !== a.name}
              onClick={() => {
                store.set((x) => ({
                  ...x,
                  apps: x.apps.filter((y) => y.name !== a.name),
                }))
                toast.success(
                  `Deleted ${a.name}. Its volumes stay on ${e.hosts[0]}.`
                )
                navigate("/apps")
              }}
            >
              Delete
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  )
}
