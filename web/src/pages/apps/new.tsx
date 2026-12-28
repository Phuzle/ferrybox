// MOCKUP (T-109): a new app (/apps/new). Three steps on one page: what to
// put online, then its details, then the plan (its own page). The step and
// the source are in the address, so Back works.

import * as React from "react"
import {
  BoxIcon,
  CheckIcon,
  FileCodeIcon,
  GitBranchIcon,
  LayoutTemplateIcon,
  LockIcon,
  RefreshCwIcon,
} from "lucide-react"
import { toast } from "sonner"

import { PageHeader, Section } from "@/components/page"
import { Button } from "@/components/ui/button"
import {
  Field as FormField,
  FieldDescription,
  FieldGroup,
  FieldLabel,
} from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { Segments } from "@/components/segments"
import { Link, navigate, setSearchParams, useSearchParam } from "@/lib/router"
import { cn } from "@/lib/utils"
import { appPath, Beta, MockupBar } from "@/pages/apps/bits"
import {
  store,
  useApps,
  type App,
  type Environment,
  type Service,
  type SourceKind,
} from "@/pages/apps/data"

const sources: {
  id: SourceKind
  name: string
  what: string
  icon: typeof BoxIcon
}[] = [
  {
    id: "template",
    name: "Template",
    what: "A ready app: a database, n8n, Uptime Kuma…",
    icon: LayoutTemplateIcon,
  },
  {
    id: "image",
    name: "Image",
    what: "One Docker image from a registry.",
    icon: BoxIcon,
  },
  {
    id: "compose",
    name: "Compose file",
    what: "Your own compose.yaml with several services.",
    icon: FileCodeIcon,
  },
  {
    id: "repo",
    name: "GitHub repo",
    what: "Built from a Dockerfile on each new commit.",
    icon: GitBranchIcon,
  },
]

export const templates: {
  id: string
  name: string
  what: string
  port: number
  image: string
  data?: string
  kinds: string
}[] = [
  {
    id: "n8n",
    name: "n8n",
    what: "Automate work between apps",
    port: 5678,
    image: "n8nio/n8n:1.112.3",
    data: "postgres:17-alpine",
    kinds: "Web, Data",
  },
  {
    id: "uptime-kuma",
    name: "Uptime Kuma",
    what: "A status page and checks",
    port: 3001,
    image: "louislam/uptime-kuma:2.0.2",
    kinds: "Web",
  },
  {
    id: "web-pg-redis",
    name: "Web app + PostgreSQL + Redis",
    what: "Your image with a database and a cache",
    port: 3000,
    image: "ghcr.io/you/app:latest",
    data: "postgres:17-alpine",
    kinds: "Web, Worker, Job, Data",
  },
  {
    id: "web",
    name: "Web app",
    what: "Your image, one web service",
    port: 3000,
    image: "ghcr.io/you/app:latest",
    kinds: "Web",
  },
  {
    id: "static",
    name: "Static site",
    what: "Files served by Caddy",
    port: 80,
    image: "caddy:2.10-alpine",
    kinds: "Web",
  },
  {
    id: "postgres",
    name: "PostgreSQL",
    what: "A database, no domain",
    port: 5432,
    image: "postgres:17-alpine",
    kinds: "Data",
  },
  {
    id: "mysql",
    name: "MySQL",
    what: "A database, no domain",
    port: 3306,
    image: "mysql:8.4",
    kinds: "Data",
  },
  {
    id: "redis",
    name: "Redis",
    what: "A cache, no domain",
    port: 6379,
    image: "redis:8-alpine",
    kinds: "Data",
  },
]

const steps = ["What", "Details", "Plan"]

function StepBar({ at }: { at: number }) {
  return (
    <ol
      className="flex flex-wrap items-center gap-x-6 gap-y-2"
      aria-label="Steps"
    >
      {steps.map((s, i) => (
        <li
          key={s}
          aria-current={i === at ? "step" : undefined}
          className={cn(
            "flex items-center gap-2",
            i === at ? "text-foreground" : "text-muted-foreground"
          )}
        >
          <span
            className={cn(
              "flex size-5 items-center justify-center rounded-full border text-[0.6875rem] tabular-nums",
              i < at && "border-primary bg-primary text-primary-foreground",
              i === at && "border-foreground"
            )}
          >
            {i < at ? <CheckIcon className="size-3" /> : i + 1}
          </span>
          {s}
        </li>
      ))}
    </ol>
  )
}

function Choice({
  on,
  onPick,
  children,
  className,
}: {
  on: boolean
  onPick: () => void
  children: React.ReactNode
  className?: string
}) {
  return (
    <button
      type="button"
      aria-pressed={on}
      onClick={onPick}
      className={cn(
        "flex min-w-0 items-start gap-3 rounded-lg border p-4 text-left shadow-xs transition-colors outline-none hover:bg-accent/50 focus-visible:ring-2 focus-visible:ring-ring",
        on && "border-primary ring-1 ring-primary",
        className
      )}
    >
      {children}
    </button>
  )
}

export function NewAppPage() {
  const d = useApps()
  const from = (useSearchParam("from") as SourceKind | undefined) ?? undefined
  const step = useSearchParam("step") === "details" && from ? 1 : 0
  const [template, setTemplate] = React.useState(
    useSearchParam("template") ?? "n8n"
  )
  const hosts = d.hosts.filter((h) => h.state === "on")
  const t = templates.find((x) => x.id === template) ?? templates[0]

  const [name, setName] = React.useState("")
  const [host, setHost] = React.useState(
    useSearchParam("host") ?? hosts[0]?.name ?? ""
  )
  const [domain, setDomain] = React.useState("")
  const [image, setImage] = React.useState("ghcr.io/example/app:1.0")
  const [port, setPort] = React.useState("3000")
  const [github, setGithub] = React.useState(false)
  const [repo, setRepo] = React.useState("example/shop-admin")
  const [build, setBuild] = React.useState<"mac" | "host">("mac")
  const [auto, setAuto] = React.useState<"tell" | "deploy">("tell")
  const [compose, setCompose] = React.useState(sampleCompose)

  const appName =
    name ||
    (from === "template"
      ? t.id.split("-")[0]
      : from === "repo"
        ? repo.split("/")[1]
        : "my-app")
  const taken =
    d.apps.some((a) => a.name === appName) ||
    ["new", "domains", "hosts"].includes(appName)

  const create = () => {
    if (taken) return toast.error(`There is an app called ${appName} already`)
    if (from === "repo" && !github) return toast.error("Connect GitHub first")
    const img =
      from === "template"
        ? t.image
        : from === "repo"
          ? `ghcr.io/${repo}`
          : from === "compose"
            ? "ghcr.io/example/app:1.0"
            : image
    const p = from === "template" ? t.port : Number(port) || 3000
    const services: Service[] = [
      {
        name: "web",
        kind: "web",
        image: img,
        state: "stopped",
        container: `${appName}-production-web-1`,
        memMB: 0,
        memLimitMB: 256,
        cpu: 0,
        port: p,
      },
      ...((from === "template" && t.data) || from === "compose"
        ? [
            {
              name: "db",
              kind: "data" as const,
              image: t.data ?? "postgres:17-alpine",
              state: "stopped" as const,
              container: `${appName}-production-db`,
              memMB: 0,
              memLimitMB: 256,
              cpu: 0,
            },
          ]
        : []),
    ]
    const env: Environment = {
      name: "production",
      hosts: [host],
      state: "stopped",
      services,
      versions: [
        {
          n: 1,
          made: Date.now(),
          from:
            from === "template"
              ? `Template ${t.name}`
              : from === "repo"
                ? `Commit 1a2b3c4 on ${repo}`
                : from === "compose"
                  ? "compose.yaml"
                  : img,
          by: "you",
          images: services.map((s) => ({
            service: s.name,
            ref: s.image,
            digest: "sha256:pending",
          })),
          vars: 1,
          state: "new",
        },
      ],
      deployments: [],
      domains: domain
        ? [
            {
              name: domain,
              service: "web",
              port: p,
              dns: domain.endsWith(".net") ? "wrong" : "ok",
              record: domain.endsWith(".net")
                ? {
                    type: "A",
                    name: domain.split(".")[0],
                    value: "203.0.113.60",
                  }
                : undefined,
              cert: "none",
              www: false,
              password: false,
            },
          ]
        : [],
      variables: services.some((s) => s.kind === "data")
        ? [
            {
              key: "DB_PASSWORD",
              value: "made-up-7f3k9q2m",
              secret: true,
              service: "all",
              changed: Date.now(),
            },
          ]
        : [],
      varHistory: [],
      backups: [],
      auto: from === "repo" ? auto : "off",
      limits: { memMB: 512, cpu: 1 },
    }
    const app: App = {
      name: appName,
      source: {
        kind: from!,
        label:
          from === "template"
            ? t.name
            : from === "repo"
              ? repo
              : from === "compose"
                ? "compose.yaml"
                : img,
        branch: from === "repo" ? "main" : undefined,
      },
      made: Date.now(),
      envs: [env],
    }
    store.set((x) => ({ ...x, apps: [...x.apps, app] }))
    navigate(appPath(appName, "plan"))
  }

  return (
    <>
      <PageHeader title="New app" badges={<Beta />} />
      <StepBar at={step} />
      {step === 0 ? (
        <>
          <Section title="What to put online" plain>
            <div className="grid gap-3 sm:grid-cols-2">
              {sources.map((s) => (
                <Choice
                  key={s.id}
                  on={from === s.id}
                  onPick={() => setSearchParams({ from: s.id })}
                >
                  <s.icon
                    className="mt-0.5 size-5 shrink-0 text-muted-foreground"
                    aria-hidden
                  />
                  <span className="min-w-0">
                    <span className="block font-medium">{s.name}</span>
                    <span className="block text-muted-foreground">
                      {s.what}
                    </span>
                  </span>
                </Choice>
              ))}
            </div>
          </Section>
          {from === "template" && (
            <Section
              title="Template"
              note="Pinned images, made-up passwords"
              plain
            >
              <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
                {templates.map((x) => (
                  <Choice
                    key={x.id}
                    on={template === x.id}
                    onPick={() => setTemplate(x.id)}
                    className="flex-col gap-1"
                  >
                    <span className="font-medium">{x.name}</span>
                    <span className="text-muted-foreground">{x.what}</span>
                    <span className="mt-1 text-xs text-muted-foreground">
                      {x.kinds}
                    </span>
                  </Choice>
                ))}
              </div>
            </Section>
          )}
          <div className="flex gap-2">
            <Button variant="outline" asChild>
              <Link href="/apps">Cancel</Link>
            </Button>
            <Button
              disabled={!from}
              onClick={() =>
                setSearchParams({
                  step: "details",
                  template: from === "template" ? template : undefined,
                })
              }
            >
              Next
            </Button>
          </div>
        </>
      ) : (
        <form
          className="flex max-w-xl flex-col gap-8"
          onSubmit={(e) => {
            e.preventDefault()
            create()
          }}
        >
          <FieldGroup>
            {from === "template" && (
              <p className="text-muted-foreground">
                Template: <span className="text-foreground">{t.name}</span>
              </p>
            )}
            <FormField>
              <FieldLabel htmlFor="name">Name</FieldLabel>
              <Input
                id="name"
                value={name}
                placeholder={appName}
                onChange={(e) =>
                  setName(
                    e.target.value.toLowerCase().replace(/[^a-z0-9-]/g, "")
                  )
                }
                aria-invalid={taken}
              />
              <FieldDescription>
                {taken
                  ? `There is an app called ${appName} already.`
                  : "Small letters, numbers and dashes. Used for containers and folders."}
              </FieldDescription>
            </FormField>
            <FormField>
              <FieldLabel htmlFor="host">Host</FieldLabel>
              <Select value={host} onValueChange={setHost}>
                <SelectTrigger id="host" className="w-full">
                  <SelectValue placeholder="Pick a host" />
                </SelectTrigger>
                <SelectContent>
                  {hosts.map((h) => (
                    <SelectItem key={h.name} value={h.name}>
                      {h.name}{" "}
                      <span className="text-muted-foreground">
                        ({h.arch}, {h.memFreeMB} MB free)
                      </span>
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <FieldDescription>
                Only hosts used for apps.{" "}
                <Link
                  href="/apps/hosts"
                  className="underline underline-offset-4"
                >
                  Use another host
                </Link>
              </FieldDescription>
            </FormField>

            {from === "image" && (
              <>
                <FormField>
                  <FieldLabel htmlFor="image">Image</FieldLabel>
                  <Input
                    id="image"
                    value={image}
                    onChange={(e) => setImage(e.target.value)}
                    className="font-mono"
                  />
                  <FieldDescription>
                    ferrybox pins its digest, so the version never changes by
                    itself.
                  </FieldDescription>
                </FormField>
                <FormField>
                  <FieldLabel htmlFor="port">
                    Port inside the container
                  </FieldLabel>
                  <Input
                    id="port"
                    value={port}
                    onChange={(e) => setPort(e.target.value)}
                    inputMode="numeric"
                    className="w-28"
                  />
                </FormField>
              </>
            )}

            {from === "compose" && (
              <FormField>
                <FieldLabel htmlFor="compose">compose.yaml</FieldLabel>
                <textarea
                  id="compose"
                  value={compose}
                  onChange={(e) => setCompose(e.target.value)}
                  rows={12}
                  spellCheck={false}
                  className="w-full rounded-md border bg-transparent px-3 py-2 font-mono text-xs shadow-xs outline-none focus-visible:ring-2 focus-visible:ring-ring"
                />
                <FieldDescription>
                  ferrybox leaves out container_name and host ports in its copy.
                  The plan shows each change.
                </FieldDescription>
              </FormField>
            )}

            {from === "repo" && (
              <>
                {!github ? (
                  <div className="flex flex-wrap items-center justify-between gap-3 border-t pt-4">
                    <div className="min-w-0">
                      <div className="font-medium">Connect GitHub</div>
                      <div className="text-muted-foreground">
                        ferrybox makes its own GitHub App. It may read code and
                        set commit statuses, only in the repos you pick.
                      </div>
                    </div>
                    <Button
                      type="button"
                      variant="outline"
                      onClick={() => {
                        setGithub(true)
                        toast.success("GitHub connected: 3 repos picked")
                      }}
                    >
                      <GitBranchIcon data-icon="inline-start" />
                      Connect
                    </Button>
                  </div>
                ) : (
                  <FormField>
                    <FieldLabel htmlFor="repo">Repo</FieldLabel>
                    <Select value={repo} onValueChange={setRepo}>
                      <SelectTrigger id="repo" className="w-full">
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        {[
                          "example/shop-admin",
                          "example/landing",
                          "example/api",
                        ].map((r) => (
                          <SelectItem key={r} value={r}>
                            {r}
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                    <FieldDescription>
                      Branch main, ./Dockerfile. Forks never deploy.
                    </FieldDescription>
                  </FormField>
                )}
                <FormField>
                  <FieldLabel>Build on</FieldLabel>
                  <Segments
                    label="Build on"
                    value={build}
                    options={[
                      { id: "mac", name: "This Mac" },
                      { id: "host", name: host || "The host" },
                    ]}
                    onPick={setBuild}
                  />
                  <FieldDescription>
                    {build === "mac"
                      ? "Built for the host's processor, then only the missing layers go over ssh."
                      : "Uses the host's memory and processor while it builds."}
                  </FieldDescription>
                </FormField>
                <FormField>
                  <FieldLabel>On a new commit</FieldLabel>
                  <Segments
                    label="On a new commit"
                    value={auto}
                    options={[
                      { id: "tell", name: "Tell me" },
                      { id: "deploy", name: "Deploy by itself" },
                    ]}
                    onPick={setAuto}
                  />
                </FormField>
              </>
            )}

            {(from !== "template" ||
              !["postgres", "mysql", "redis"].includes(t.id)) && (
              <FormField>
                <FieldLabel htmlFor="domain">Domain</FieldLabel>
                <Input
                  id="domain"
                  value={domain}
                  onChange={(e) => setDomain(e.target.value.toLowerCase())}
                  placeholder={`${appName}.example.com`}
                />
                <FieldDescription>
                  Optional. ferrybox checks the DNS before it asks for a
                  certificate. Try a name ending in .net to see wrong DNS.
                </FieldDescription>
              </FormField>
            )}

            {from === "template" && t.data && (
              <div className="flex items-start gap-3 border-t pt-4">
                <LockIcon
                  className="mt-0.5 size-4 shrink-0 text-muted-foreground"
                  aria-hidden
                />
                <div className="min-w-0">
                  <div>Database password: made up for you</div>
                  <div className="text-muted-foreground">
                    Kept in this Mac's secret store, and on the host in a file
                    only root can read.
                  </div>
                </div>
                <Button
                  type="button"
                  variant="ghost"
                  size="icon"
                  aria-label="Make up another"
                  onClick={() => toast.success("Made up a new password")}
                >
                  <RefreshCwIcon />
                </Button>
              </div>
            )}
          </FieldGroup>
          <div className="flex gap-2">
            <Button
              type="button"
              variant="outline"
              onClick={() => setSearchParams({ step: undefined })}
            >
              Back
            </Button>
            <Button type="submit" disabled={!host}>
              See the plan
            </Button>
          </div>
        </form>
      )}
      <MockupBar />
    </>
  )
}

const sampleCompose = `services:
  web:
    image: ghcr.io/example/app:1.0
    container_name: app-web
    ports:
      - "8080:3000"
    environment:
      DATABASE_URL: postgres://app:\${DB_PASSWORD}@db/app
    depends_on: [db]
  db:
    image: postgres:17-alpine
    volumes:
      - db:/var/lib/postgresql/data
volumes:
  db:
`
