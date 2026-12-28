// MOCKUP (T-109): a new app (/apps/new). Steps: what to put online, its
// services (found in the repo or compose file), their domains, then the plan
// (its own page). The step is in the address, so Back works.

import * as React from "react"
import {
  CheckIcon,
  FolderGit2Icon,
  LayoutTemplateIcon,
  LinkIcon,
  LockIcon,
  PlusIcon,
  RefreshCwIcon,
  ServerIcon,
  Trash2Icon,
} from "lucide-react"
import { toast } from "sonner"

import { BrandIcon, type Brand } from "@/components/brand-icon"
import { PageHeader, Section } from "@/components/page"
import { Segments } from "@/components/segments"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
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
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table"
import { Link, navigate, setSearchParams, useSearchParam } from "@/lib/router"
import { cn } from "@/lib/utils"
import { appPath, Beta, kindWord, MockupBar } from "@/pages/apps/bits"
import {
  runtimes,
  store,
  useApps,
  type App,
  type CodeVia,
  type Domain,
  type Environment,
  type Kind,
  type Runtime,
  type Service,
  type SourceKind,
} from "@/pages/apps/data"

const sources: { id: SourceKind; name: string; what: string; brand?: Brand }[] =
  [
    {
      id: "template",
      name: "Template",
      what: "A ready app: a database, n8n, Uptime Kuma…",
    },
    {
      id: "repo",
      name: "Code",
      what: "A repo with one app or many services: Dockerfile, Node.js, Bun, PM2, Go, Python, static files.",
      brand: "git",
    },
    {
      id: "compose",
      name: "Compose file",
      what: "Your own compose.yaml with several services.",
      brand: "docker",
    },
    {
      id: "image",
      name: "Image",
      what: "One Docker image from a registry.",
      brand: "docker",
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
  brand: Brand
}[] = [
  {
    id: "n8n",
    name: "n8n",
    what: "Automate work between apps",
    port: 5678,
    image: "n8nio/n8n:1.112.3",
    data: "postgres:17-alpine",
    kinds: "Web, Data",
    brand: "n8n",
  },
  {
    id: "uptime-kuma",
    name: "Uptime Kuma",
    what: "A status page and checks",
    port: 3001,
    image: "louislam/uptime-kuma:2.0.2",
    kinds: "Web",
    brand: "uptimekuma",
  },
  {
    id: "web-pg-redis",
    name: "Web app + PostgreSQL + Redis",
    what: "Your image with a database and a cache",
    port: 3000,
    image: "ghcr.io/you/app:latest",
    data: "postgres:17-alpine",
    kinds: "Web, Worker, Job, Data",
    brand: "postgresql",
  },
  {
    id: "web",
    name: "Web app",
    what: "Your image, one web service",
    port: 3000,
    image: "ghcr.io/you/app:latest",
    kinds: "Web",
    brand: "docker",
  },
  {
    id: "static",
    name: "Static site",
    what: "Files served by Caddy",
    port: 80,
    image: "caddy:2.10-alpine",
    kinds: "Web",
    brand: "caddy",
  },
  {
    id: "postgres",
    name: "PostgreSQL",
    what: "A database, no domain",
    port: 5432,
    image: "postgres:17-alpine",
    kinds: "Data",
    brand: "postgresql",
  },
  {
    id: "mysql",
    name: "MySQL",
    what: "A database, no domain",
    port: 3306,
    image: "mysql:8.4",
    kinds: "Data",
    brand: "mysql",
  },
  {
    id: "redis",
    name: "Redis",
    what: "A cache, no domain",
    port: 6379,
    image: "redis:8-alpine",
    kinds: "Data",
    brand: "redis",
  },
]

const vias: {
  id: CodeVia
  name: string
  what: string
  brand?: Brand
  icon?: typeof LinkIcon
  found?: string
}[] = [
  {
    id: "gh",
    name: "GitHub, with gh",
    what: "Uses the GitHub CLI's sign-in on this Mac. Nothing new to set up.",
    brand: "github",
    found: "gh signed in to github.com",
  },
  {
    id: "local",
    name: "A folder on this Mac",
    what: "Any folder with git. Builds what is committed, never unsaved changes.",
    icon: FolderGit2Icon,
    found: "git 2.52 found",
  },
  {
    id: "app",
    name: "GitHub App",
    what: "ferrybox's own app: repos you pick, commit statuses, works without gh.",
    brand: "github",
  },
  {
    id: "url",
    name: "Git URL",
    what: "Any host over ssh: GitLab, Gitea, your own. Uses your ssh keys.",
    icon: LinkIcon,
  },
]

// A repo as ferrybox reads it: what it found, per folder.
type Row = {
  on: boolean
  name: string
  path: string
  runtime: Runtime
  kind: Kind
  port?: number
  why: string
}

const repos: Record<string, { shape: string; rows: Row[] }> = {
  "example/shop": {
    shape: "Monorepo: 5 services and a database",
    rows: [
      {
        on: true,
        name: "web",
        path: "apps/web",
        runtime: "node",
        kind: "web",
        port: 3000,
        why: "package.json: next build, next start",
      },
      {
        on: true,
        name: "api",
        path: "apps/api",
        runtime: "bun",
        kind: "web",
        port: 8080,
        why: "bun.lock, start: bun run src/server.ts",
      },
      {
        on: true,
        name: "worker",
        path: "apps/worker",
        runtime: "pm2",
        kind: "worker",
        why: "ecosystem.config.js, no port",
      },
      {
        on: true,
        name: "migrate",
        path: "apps/api",
        runtime: "bun",
        kind: "job",
        why: "migrate script: runs once before the switch",
      },
      {
        on: false,
        name: "payments",
        path: "services/payments",
        runtime: "go",
        kind: "web",
        port: 9000,
        why: "go.mod; not in compose.yaml, so not ticked",
      },
      {
        on: true,
        name: "postgres",
        path: "compose.yaml",
        runtime: "compose",
        kind: "data",
        why: "postgres:17-alpine: a database, never touched by a deployment",
      },
    ],
  },
  "example/landing": {
    shape: "One app",
    rows: [
      {
        on: true,
        name: "web",
        path: ".",
        runtime: "static",
        kind: "web",
        port: 80,
        why: "vite build writes dist/",
      },
    ],
  },
  "example/api": {
    shape: "One app with a Dockerfile",
    rows: [
      {
        on: true,
        name: "api",
        path: ".",
        runtime: "docker",
        kind: "web",
        port: 8000,
        why: "Dockerfile, EXPOSE 8000",
      },
      {
        on: true,
        name: "jobs",
        path: ".",
        runtime: "python",
        kind: "worker",
        why: "Procfile: worker: python -m jobs",
      },
    ],
  },
}

const composeRows: Row[] = [
  {
    on: true,
    name: "web",
    path: "compose.yaml",
    runtime: "compose",
    kind: "web",
    port: 3000,
    why: "ports 8080:3000 (ferrybox leaves host ports out)",
  },
  {
    on: true,
    name: "db",
    path: "compose.yaml",
    runtime: "compose",
    kind: "data",
    why: "postgres:17-alpine with a volume",
  },
]

type DomainDraft = { name: string; http: boolean }

const stepNames = ["What", "Services", "Domains", "Plan"]

function StepBar({ at }: { at: number }) {
  return (
    <ol
      className="flex flex-wrap items-center gap-x-6 gap-y-2"
      aria-label="Steps"
    >
      {stepNames.map((s, i) => (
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

// SourceMark: where an app's code or image comes from.
export function SourceMark({
  source,
  className,
}: {
  source: App["source"]
  className?: string
}) {
  const t = templates.find((x) => x.name === source.label)
  if (source.kind === "template" && t)
    return <BrandIcon brand={t.brand} className={className} />
  if (source.kind === "repo")
    return source.via === "local" ? (
      <FolderGit2Icon
        className={cn("size-4 shrink-0 text-muted-foreground", className)}
        aria-label="A folder on this Mac"
      />
    ) : source.via === "url" ? (
      <BrandIcon brand="git" className={className} />
    ) : (
      <BrandIcon brand="github" className={className} />
    )
  return <BrandIcon brand="docker" className={className} />
}

export function RuntimeMark({
  runtime,
  className,
}: {
  runtime: Runtime
  className?: string
}) {
  const b = runtimes[runtime].brand
  return b ? (
    <BrandIcon brand={b} className={className} label={runtimes[runtime].name} />
  ) : (
    <ServerIcon className={cn("size-4", className)} aria-hidden />
  )
}

const buildable: Runtime[] = [
  "docker",
  "node",
  "bun",
  "pm2",
  "go",
  "python",
  "static",
]
const writesDockerfile = (r: Runtime) =>
  !["docker", "compose", "image"].includes(r)

export function NewAppPage() {
  const d = useApps()
  const from = (useSearchParam("from") as SourceKind | undefined) ?? undefined
  const stepParam = useSearchParam("step")
  const step = !from
    ? 0
    : stepParam === "services"
      ? 1
      : stepParam === "domains"
        ? 2
        : 0
  const hosts = d.hosts.filter((h) => h.state === "on")

  const [template, setTemplate] = React.useState(
    useSearchParam("template") ?? "n8n"
  )
  const [via, setVia] = React.useState<CodeVia>("gh")
  const [repo, setRepo] = React.useState("example/shop")
  const [folder, setFolder] = React.useState("~/code/shop")
  const [gitUrl, setGitUrl] = React.useState(
    "git@gitlab.example.com:team/api.git"
  )
  const [appMade, setAppMade] = React.useState(false)
  const [image, setImage] = React.useState("ghcr.io/example/app:1.0")
  const [imagePort, setImagePort] = React.useState("3000")
  const [compose, setCompose] = React.useState(sampleCompose)
  const [name, setName] = React.useState("")
  const [host, setHost] = React.useState(
    useSearchParam("host") ?? hosts[0]?.name ?? ""
  )
  const [build, setBuild] = React.useState<"mac" | "host">("mac")
  const [auto, setAuto] = React.useState<"tell" | "deploy">("tell")
  const [rows, setRows] = React.useState<Row[]>([])
  const [domains, setDomains] = React.useState<Record<string, DomainDraft[]>>(
    {}
  )
  const t = templates.find((x) => x.id === template) ?? templates[0]

  // A folder on this Mac reads as the shop monorepo; a git URL as the api repo.
  const repoKey =
    via === "local" ? "example/shop" : via === "url" ? "example/api" : repo
  const web = rows.filter((r) => r.on && r.kind === "web")

  const baseName =
    from === "template"
      ? t.id.split("-")[0]
      : from === "repo"
        ? via === "local"
          ? folder.split("/").pop()
          : via === "url"
            ? gitUrl
                .split("/")
                .pop()
                ?.replace(/\.git$/, "")
            : repo.split("/")[1]
        : "my-app"
  const used = (n: string) =>
    d.apps.some((a) => a.name === n) || ["new", "domains", "hosts"].includes(n)
  // The suggestion never clashes: shop, then shop-2, shop-3…
  const suggested = (() => {
    const b = baseName || "my-app"
    let n = b
    for (let i = 2; used(n); i++) n = `${b}-${i}`
    return n
  })()
  const appName = name || suggested
  const taken = used(appName)

  const found = (): Row[] => {
    if (from === "repo") return repos[repoKey].rows
    if (from === "compose") return composeRows
    if (from === "image")
      return [
        {
          on: true,
          name: "web",
          path: "",
          runtime: "image",
          kind: "web",
          port: Number(imagePort) || 3000,
          why: image,
        },
      ]
    const main: Row = {
      on: true,
      name: t.kinds === "Data" ? "db" : "web",
      path: "",
      runtime: "image",
      kind: t.kinds === "Data" ? "data" : "web",
      port: t.kinds === "Data" ? undefined : t.port,
      why: t.image,
    }
    return t.data && t.kinds !== "Data"
      ? [
          main,
          {
            on: true,
            name: "db",
            path: "",
            runtime: "image",
            kind: "data",
            why: t.data,
          },
        ]
      : [main]
  }

  const readServices = () => {
    const r = found()
    setRows(r)
    setDomains(
      Object.fromEntries(
        r
          .filter((x) => x.kind === "web")
          .map((x, i) => [
            x.name,
            i === 0 ? [{ name: `${appName}.example.com`, http: false }] : [],
          ])
      )
    )
  }
  // A reload on a later step reads the services again.
  if (step > 0 && rows.length === 0) readServices()

  const toServices = () => {
    if (from === "repo" && via === "app" && !appMade)
      return toast.error("Make the GitHub App first, or pick gh")
    readServices()
    setSearchParams({
      step: "services",
      template: from === "template" ? template : undefined,
    })
  }

  const create = () => {
    if (taken) return toast.error(`There is an app called ${appName} already`)
    const services: Service[] = rows
      .filter((r) => r.on)
      .map((r) => ({
        name: r.name,
        kind: r.kind,
        image:
          r.runtime === "image" || r.kind === "data"
            ? r.why.split(" ")[0].replace(/:$/, "")
            : `ghcr.io/${appName}/${rows.find((y) => y.on && y.path === r.path && y.runtime === r.runtime)!.name}:1`,
        state: "stopped",
        container: `${appName}-production-${r.name}${r.kind === "data" ? "" : "-1"}`,
        memMB: 0,
        memLimitMB: 256,
        cpu: 0,
        port: r.kind === "web" ? r.port : undefined,
        runtime: r.runtime,
        path: r.path || undefined,
      }))
    const doms: Domain[] = Object.entries(domains).flatMap(([svc, list]) => {
      const s = services.find((x) => x.name === svc)
      if (!s || s.kind !== "web") return []
      return list
        .filter((x) => x.name)
        .map((x) => {
          const wrong = x.name.endsWith(".net")
          return {
            name: x.name,
            service: svc,
            port: s.port ?? 80,
            dns: wrong ? "wrong" : "ok",
            record: wrong
              ? { type: "A", name: x.name.split(".")[0], value: "203.0.113.60" }
              : undefined,
            cert: "none",
            www: false,
            password: false,
            http: x.http,
          } satisfies Domain
        })
    })
    const label =
      from === "template"
        ? t.name
        : from === "repo"
          ? via === "local"
            ? folder
            : via === "url"
              ? gitUrl
              : repo
          : from === "compose"
            ? "compose.yaml"
            : image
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
                ? "Commit 1a2b3c4: first version"
                : label,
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
      domains: doms,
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
      limits: { memMB: 512 * Math.max(1, services.length), cpu: 1 },
    }
    const app: App = {
      name: appName,
      source: {
        kind: from!,
        label,
        branch: from === "repo" ? "main" : undefined,
        via: from === "repo" ? via : undefined,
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

      {step === 0 && (
        <>
          <Section title="What to put online" plain>
            <div className="grid gap-3 sm:grid-cols-2">
              {sources.map((s) => (
                <Choice
                  key={s.id}
                  on={from === s.id}
                  onPick={() => setSearchParams({ from: s.id })}
                >
                  {s.brand ? (
                    <BrandIcon
                      brand={s.brand}
                      color
                      className="mt-0.5 size-5"
                    />
                  ) : (
                    <LayoutTemplateIcon
                      className="mt-0.5 size-5 shrink-0 text-muted-foreground"
                      aria-hidden
                    />
                  )}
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
                  >
                    <BrandIcon
                      brand={x.brand}
                      color
                      className="mt-0.5 size-5"
                    />
                    <span className="min-w-0">
                      <span className="block font-medium">{x.name}</span>
                      <span className="block text-muted-foreground">
                        {x.what}
                      </span>
                      <span className="mt-1 block text-xs text-muted-foreground">
                        {x.kinds}
                      </span>
                    </span>
                  </Choice>
                ))}
              </div>
            </Section>
          )}

          {from === "repo" && (
            <>
              <Section title="Where the code is" plain>
                <div className="grid gap-3 sm:grid-cols-2">
                  {vias.map((v) => (
                    <Choice
                      key={v.id}
                      on={via === v.id}
                      onPick={() => setVia(v.id)}
                    >
                      {v.brand ? (
                        <BrandIcon
                          brand={v.brand}
                          color
                          className="mt-0.5 size-5"
                        />
                      ) : (
                        v.icon && (
                          <v.icon
                            className="mt-0.5 size-5 shrink-0 text-muted-foreground"
                            aria-hidden
                          />
                        )
                      )}
                      <span className="min-w-0">
                        <span className="block font-medium">{v.name}</span>
                        <span className="block text-muted-foreground">
                          {v.what}
                        </span>
                        {v.found && (
                          <span className="mt-1 flex items-center gap-1 text-xs text-muted-foreground">
                            <CheckIcon
                              className="size-3 text-ok-text"
                              aria-hidden
                            />
                            {v.found}
                          </span>
                        )}
                      </span>
                    </Choice>
                  ))}
                </div>
              </Section>
              <FieldGroup className="max-w-xl">
                {(via === "gh" || (via === "app" && appMade)) && (
                  <FormField>
                    <FieldLabel htmlFor="repo">Repo</FieldLabel>
                    <Select value={repo} onValueChange={setRepo}>
                      <SelectTrigger id="repo" className="w-full">
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        {Object.entries(repos).map(([r, x]) => (
                          <SelectItem key={r} value={r}>
                            {r}{" "}
                            <span className="text-muted-foreground">
                              {x.shape}
                            </span>
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                    <FieldDescription>
                      {via === "gh"
                        ? "Your repos and your organisations', as gh sees them. Branch main."
                        : "Only the repos you gave the app. Forks never deploy."}
                    </FieldDescription>
                  </FormField>
                )}
                {via === "app" && !appMade && (
                  <div className="flex flex-wrap items-center justify-between gap-3">
                    <div className="min-w-0 text-muted-foreground">
                      ferrybox makes its own GitHub App. It may read code and
                      set commit statuses, only in the repos you pick.
                    </div>
                    <Button
                      type="button"
                      variant="outline"
                      onClick={() => {
                        setAppMade(true)
                        toast.success("GitHub App made: 3 repos picked")
                      }}
                    >
                      <BrandIcon brand="github" />
                      Make the app
                    </Button>
                  </div>
                )}
                {via === "local" && (
                  <FormField>
                    <FieldLabel htmlFor="folder">Folder</FieldLabel>
                    <Input
                      id="folder"
                      value={folder}
                      onChange={(e) => setFolder(e.target.value)}
                      className="font-mono"
                    />
                    <FieldDescription>
                      Branch main, 2 commits not pushed: fine, ferrybox builds
                      from this folder. A new commit here can deploy too.
                    </FieldDescription>
                  </FormField>
                )}
                {via === "url" && (
                  <FormField>
                    <FieldLabel htmlFor="giturl">Git URL</FieldLabel>
                    <Input
                      id="giturl"
                      value={gitUrl}
                      onChange={(e) => setGitUrl(e.target.value)}
                      className="font-mono"
                    />
                    <FieldDescription>
                      Read with your ssh keys. ferrybox looks for new commits
                      every minute.
                    </FieldDescription>
                  </FormField>
                )}
              </FieldGroup>
            </>
          )}

          {from === "image" && (
            <FieldGroup className="max-w-xl">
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
                  value={imagePort}
                  onChange={(e) => setImagePort(e.target.value)}
                  inputMode="numeric"
                  className="w-28"
                />
              </FormField>
            </FieldGroup>
          )}

          {from === "compose" && (
            <FormField className="max-w-xl">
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

          <div className="flex gap-2">
            <Button variant="outline" asChild>
              <Link href="/apps">Cancel</Link>
            </Button>
            <Button disabled={!from} onClick={toServices}>
              Next
            </Button>
          </div>
        </>
      )}

      {step === 1 && (
        <>
          <FieldGroup className="max-w-xl">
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
          </FieldGroup>

          <Section
            title="Services"
            note={
              from === "repo"
                ? repos[repoKey].shape
                : from === "compose"
                  ? "From compose.yaml"
                  : undefined
            }
            plain
          >
            <Table aria-label="Services">
              <TableHeader>
                <TableRow>
                  <TableHead className="w-10">
                    <span className="sr-only">Use</span>
                  </TableHead>
                  <TableHead>Service</TableHead>
                  <TableHead>Runs with</TableHead>
                  <TableHead className="hidden sm:table-cell">Kind</TableHead>
                  <TableHead className="hidden md:table-cell">Port</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {rows.map((r, i) => {
                  const set = (x: Partial<Row>) =>
                    setRows(rows.map((y, j) => (j === i ? { ...y, ...x } : y)))
                  const fixed = !buildable.includes(r.runtime)
                  return (
                    <TableRow
                      key={r.name + i}
                      className={r.on ? undefined : "text-muted-foreground"}
                    >
                      <TableCell className="align-top">
                        <Checkbox
                          checked={r.on}
                          onCheckedChange={(c) => set({ on: c === true })}
                          aria-label={`Use ${r.name}`}
                        />
                      </TableCell>
                      <TableCell className="align-top whitespace-normal">
                        <span className="font-medium">{r.name}</span>
                        {r.path && (
                          <span className="ml-2 font-mono text-xs text-muted-foreground">
                            {r.path}
                          </span>
                        )}
                        <span className="mt-0.5 block max-w-80 text-xs text-muted-foreground">
                          {r.why}
                        </span>
                      </TableCell>
                      <TableCell className="align-top">
                        {fixed ? (
                          <span className="inline-flex items-center gap-2">
                            <RuntimeMark runtime={r.runtime} />
                            {runtimes[r.runtime].name}
                          </span>
                        ) : (
                          <Select
                            value={r.runtime}
                            onValueChange={(v) =>
                              set({ runtime: v as Runtime })
                            }
                          >
                            <SelectTrigger
                              className="w-28 sm:w-36"
                              aria-label={`${r.name} runs with`}
                            >
                              <SelectValue />
                            </SelectTrigger>
                            <SelectContent>
                              {buildable.map((x) => (
                                <SelectItem key={x} value={x}>
                                  <RuntimeMark runtime={x} />
                                  {runtimes[x].name}
                                </SelectItem>
                              ))}
                            </SelectContent>
                          </Select>
                        )}
                      </TableCell>
                      <TableCell className="hidden align-top sm:table-cell">
                        {r.kind === "data" ? (
                          kindWord.data
                        ) : (
                          <Select
                            value={r.kind}
                            onValueChange={(v) => set({ kind: v as Kind })}
                          >
                            <SelectTrigger
                              className="w-28"
                              aria-label={`${r.name} kind`}
                            >
                              <SelectValue />
                            </SelectTrigger>
                            <SelectContent>
                              {(["web", "worker", "job"] as Kind[]).map((k) => (
                                <SelectItem key={k} value={k}>
                                  {kindWord[k]}
                                </SelectItem>
                              ))}
                            </SelectContent>
                          </Select>
                        )}
                      </TableCell>
                      <TableCell className="hidden align-top md:table-cell">
                        {r.kind === "web" ? (
                          <Input
                            value={r.port ?? ""}
                            onChange={(e) =>
                              set({ port: Number(e.target.value) || undefined })
                            }
                            inputMode="numeric"
                            className="w-20"
                            aria-label={`${r.name} port`}
                          />
                        ) : (
                          <span className="text-muted-foreground">None</span>
                        )}
                      </TableCell>
                    </TableRow>
                  )
                })}
              </TableBody>
            </Table>
            {rows.some((r) => r.on && writesDockerfile(r.runtime)) && (
              <p className="text-muted-foreground">
                No Dockerfile for{" "}
                {rows
                  .filter((r) => r.on && writesDockerfile(r.runtime))
                  .map((r) => r.name)
                  .join(", ")}
                : ferrybox writes one per service and shows it in the plan. The
                host still runs plain Docker.
              </p>
            )}
          </Section>

          {from === "repo" && (
            <FieldGroup className="max-w-xl">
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
            </FieldGroup>
          )}

          {from === "template" && t.data && (
            <div className="flex max-w-xl items-start gap-3 border-t pt-4">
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

          <div className="flex gap-2">
            <Button
              variant="outline"
              onClick={() => setSearchParams({ step: undefined })}
            >
              Back
            </Button>
            <Button
              disabled={!host || !rows.some((r) => r.on)}
              onClick={() =>
                web.length ? setSearchParams({ step: "domains" }) : create()
              }
            >
              {web.length ? "Next" : "See the plan"}
            </Button>
          </div>
        </>
      )}

      {step === 2 && (
        <>
          <p className="max-w-2xl text-muted-foreground">
            Each web service can have its own domains, as many as you like.
            HTTPS gets a certificate once the DNS is right. HTTP only is for a
            private network, or when another proxy in front does HTTPS.
          </p>
          {web.map((r) => {
            const list = domains[r.name] ?? []
            const set = (l: DomainDraft[]) =>
              setDomains({ ...domains, [r.name]: l })
            return (
              <Section
                key={r.name}
                title={r.name}
                note={`Port ${r.port ?? 80}`}
                plain
              >
                <div className="flex flex-col gap-2">
                  {list.length === 0 && (
                    <p className="text-muted-foreground">
                      No domain: only the app's other services reach it.
                    </p>
                  )}
                  {list.map((x, i) => (
                    <div key={i} className="flex flex-wrap items-center gap-2">
                      <Input
                        value={x.name}
                        onChange={(e) =>
                          set(
                            list.map((y, j) =>
                              j === i
                                ? { ...y, name: e.target.value.toLowerCase() }
                                : y
                            )
                          )
                        }
                        placeholder={`${r.name}.example.com`}
                        aria-label={`Domain ${i + 1} of ${r.name}`}
                        autoFocus={x.name === "" && i === list.length - 1}
                        className="w-full sm:w-72"
                      />
                      <Segments
                        label={`Protocol of ${x.name || "this domain"}`}
                        value={x.http ? "http" : "https"}
                        options={[
                          { id: "https", name: "HTTPS" },
                          { id: "http", name: "HTTP only" },
                        ]}
                        onPick={(v) =>
                          set(
                            list.map((y, j) =>
                              j === i ? { ...y, http: v === "http" } : y
                            )
                          )
                        }
                      />
                      <Button
                        variant="ghost"
                        size="icon"
                        aria-label={`Remove ${x.name || "this domain"}`}
                        onClick={() => set(list.filter((_, j) => j !== i))}
                      >
                        <Trash2Icon />
                      </Button>
                    </div>
                  ))}
                  <Button
                    variant="ghost"
                    size="sm"
                    className="self-start"
                    onClick={() => set([...list, { name: "", http: false }])}
                  >
                    <PlusIcon data-icon="inline-start" />
                    Add a domain
                  </Button>
                </div>
              </Section>
            )
          })}
          <p className="text-muted-foreground">
            Try a name ending in .net to see wrong DNS in the plan.
          </p>
          <div className="flex gap-2">
            <Button
              variant="outline"
              onClick={() => setSearchParams({ step: "services" })}
            >
              Back
            </Button>
            <Button onClick={create}>See the plan</Button>
          </div>
        </>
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
