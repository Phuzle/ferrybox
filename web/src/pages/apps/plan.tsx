// MOCKUP (T-109): the plan before a deployment (/apps/:app/plan). What will
// change on the host, in order, and the way back. ?version= picks the
// version (Go back to this one); ?from=<env> puts another environment's
// version here (Put this version on production).

import * as React from "react"
import {
  HammerIcon,
  ArrowRightIcon,
  CircleAlertIcon,
  DatabaseIcon,
  FileTextIcon,
  GlobeIcon,
  LockIcon,
  NetworkIcon,
  PackageIcon,
  PlayIcon,
  RotateCcwIcon,
  ShieldCheckIcon,
  Undo2Icon,
} from "lucide-react"

import { Details, Facts, PageHeader, Section } from "@/components/page"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import { Label } from "@/components/ui/label"
import { Link, navigate, useSearchParam } from "@/lib/router"
import {
  appPath,
  Beta,
  deploymentPath,
  kindWord,
  MockupBar,
} from "@/pages/apps/bits"
import {
  runtimes,
  envOf,
  type Runtime,
  startDeployment,
  store,
  useApps,
  type Version,
} from "@/pages/apps/data"

type Step = {
  icon: typeof PlayIcon
  text: React.ReactNode
  note?: React.ReactNode
  warn?: boolean
}

export function PlanPage({ app }: { app: string }) {
  const d = useApps()
  const a = d.apps.find((x) => x.name === app)
  const envName = useSearchParam("env")
  const fromEnv = useSearchParam("from")
  const asked = Number(useSearchParam("version")) || undefined
  const [rehearse, setRehearse] = React.useState(false)
  const [fail, setFail] = React.useState(false)
  if (!a) return <PageHeader title="No such app" />
  const e = envOf(a, envName)
  const source = fromEnv ? envOf(a, fromEnv) : undefined
  const from: Version | undefined = source
    ? source.versions.find((v) => v.n === source.current)
    : undefined
  const v: Version | undefined =
    from ??
    (asked
      ? e.versions.find((x) => x.n === asked)
      : (e.versions.find((x) => x.state === "new") ?? e.versions[0]))
  if (!v) return <PageHeader title="Nothing to deploy" />
  const first = e.current === undefined
  const back = !!asked && asked < (e.current ?? 0)
  const host = e.hosts[0]
  const data = e.services.filter((s) => s.kind === "data")
  // builds: one per folder and runtime; services sharing one use one image.
  const builds =
    a.source.kind === "repo"
      ? Object.values(
          e.services
            .filter(
              (s) =>
                s.runtime && s.runtime !== "compose" && s.runtime !== "image"
            )
            .reduce<
              Record<
                string,
                { path?: string; runtime: Runtime; names: string[] }
              >
            >((m, s) => {
              const k = `${s.path}|${s.runtime}`
              ;(m[k] ??= {
                path: s.path,
                runtime: s.runtime!,
                names: [],
              }).names.push(s.name)
              return m
            }, {})
        )
      : []
  const builtCount = builds.reduce((n, g) => n + g.names.length, 0)
  const web = e.services.filter((s) => s.kind === "web")
  const wrong = e.domains.filter((x) => x.dns === "wrong")
  const dir = `/opt/ferrybox/apps/${a.name}/${e.name}`

  const plan: Step[] = [
    {
      icon: LockIcon,
      text: (
        <>
          Take the lock for {a.name} on {host}
        </>
      ),
      note: "One deployment at a time per app.",
    },
    {
      icon: PackageIcon,
      text: (
        <>
          Check room: one more copy needs about 380 MB of memory and 600 MB of
          disk
        </>
      ),
      note: `${host} has enough.`,
    },
    ...(first
      ? [
          {
            icon: FileTextIcon,
            text: (
              <>
                Make <code className="font-mono text-xs">{dir}</code>
              </>
            ),
            note: "compose.yaml, env (only root can read it), state.json, log/",
          } satisfies Step,
          {
            icon: NetworkIcon,
            text: (
              <>
                Make the network{" "}
                <code className="font-mono text-xs">fbx-{a.name}</code>
              </>
            ),
            note: "Caddy joins it only for web services.",
          } satisfies Step,
        ]
      : []),
    ...builds.map(
      (g) =>
        ({
          icon: HammerIcon,
          text: (
            <>
              Build {g.names.join(" and ")}
              {g.path && (
                <>
                  {" "}
                  from <code className="font-mono text-xs">{g.path}</code>
                </>
              )}{" "}
              with {runtimes[g.runtime].name}
            </>
          ),
          note:
            g.runtime === "docker"
              ? "Its own Dockerfile, on this Mac."
              : `${runtimes[g.runtime].how}. On this Mac.`,
        }) satisfies Step
    ),
    {
      icon: PackageIcon,
      text: (
        <>
          Check room: one more copy needs about 380 MB of memory and 600 MB of
          disk
        </>
      ),
      note: `${host} has enough.`,
    },
    ...(first
      ? [
          {
            icon: FileTextIcon,
            text: (
              <>
                Make <code className="font-mono text-xs">{dir}</code>
              </>
            ),
            note: "compose.yaml, env (only root can read it), state.json, log/",
          } satisfies Step,
          {
            icon: NetworkIcon,
            text: (
              <>
                Make the network{" "}
                <code className="font-mono text-xs">fbx-{a.name}</code>
              </>
            ),
            note: "Caddy joins it only for web services.",
          } satisfies Step,
        ]
      : []),
    ...(a.source.kind === "repo"
      ? e.services
          .filter(
            (s) => s.runtime && s.runtime !== "compose" && s.runtime !== "image"
          )
          .map(
            (s) =>
              ({
                icon: HammerIcon,
                text: (
                  <>
                    Build {s.name}
                    {s.path && (
                      <>
                        {" "}
                        from <code className="font-mono text-xs">{s.path}</code>
                      </>
                    )}{" "}
                    with {runtimes[s.runtime!].name}
                  </>
                ),
                note:
                  s.runtime === "docker"
                    ? "Its own Dockerfile, on this Mac."
                    : `${runtimes[s.runtime!].how}. On this Mac.`,
              }) satisfies Step
          )
      : []),
    {
      icon: PackageIcon,
      text: (
        <>
          {builds.length
            ? `Send ${builds.length} built ${builds.length === 1 ? "image" : "images"} (only missing layers) and fetch ${v.images.length - builtCount}`
            : `Fetch ${v.images.length} ${v.images.length === 1 ? "image" : "images"}`}
          , digests pinned, for{" "}
          {d.hosts.find((h) => h.name === host)?.arch ?? "amd64"}
        </>
      ),
      note: v.images.map((i) => i.ref).join(", "),
    },
    ...(!first && data.length
      ? [
          {
            icon: DatabaseIcon,
            text: (
              <>
                Dump {data.map((s) => s.name).join(", ")} before anything
                changes
              </>
            ),
            note: "Kept with Sync. The database is never turned back by itself.",
          } satisfies Step,
        ]
      : []),
    ...(rehearse
      ? [
          {
            icon: ShieldCheckIcon,
            text: <>Rehearse on its own network with a copy of the dump</>,
            note: "Visitors see nothing of it.",
          } satisfies Step,
        ]
      : []),
    ...(first
      ? data.map(
          (s) =>
            ({
              icon: DatabaseIcon,
              text: <>Start {s.name}, with its own volume</>,
              note: "A deployment never touches it again.",
            }) satisfies Step
        )
      : []),
    ...e.services
      .filter((s) => s.kind === "job")
      .map(
        (s) =>
          ({
            icon: PlayIcon,
            text: <>Run the job {s.name} once</>,
            note: "If it fails, nothing else changes.",
          }) satisfies Step
      ),
    ...e.services
      .filter((s) => s.kind === "web" || s.kind === "worker")
      .map(
        (s) =>
          ({
            icon: ArrowRightIcon,
            text: first ? (
              <>Start {s.name}</>
            ) : s.kind === "web" ? (
              <>
                {s.name}: start the new one beside the old one, wait until
                healthy, switch Caddy, let the old one finish, stop it
              </>
            ) : (
              <>{s.name}: stop the old one, start the new one</>
            ),
            note: first
              ? kindWord[s.kind]
              : s.kind === "web"
                ? "No gap for visitors."
                : "A short pause in background work.",
          }) satisfies Step
      ),
    ...e.domains.map((x) =>
      x.http
        ? ({
            icon: GlobeIcon,
            text: (
              <>
                {x.name}: plain HTTP on port 80, to {x.service}
              </>
            ),
            note: "No certificate. Only for a private network or a proxy that does HTTPS.",
          } satisfies Step)
        : x.dns === "wrong"
          ? ({
              icon: CircleAlertIcon,
              warn: true,
              text: <>{x.name}: no certificate yet</>,
              note: (
                <>
                  The DNS points elsewhere. Add the record below; ferrybox asks
                  for a certificate only once it is right.
                </>
              ),
            } satisfies Step)
          : ({
              icon: GlobeIcon,
              text: (
                <>
                  {x.name} to {x.service}:{" "}
                  {first || x.cert === "none"
                    ? "check DNS and port 443, then ask for a certificate"
                    : "ask through the domain"}
                </>
              ),
              note: first
                ? "Let's Encrypt. ferrybox never asks before the DNS is right."
                : "Must answer like before, else everything goes back.",
            } satisfies Step)
    ),
  ]

  const go = () => {
    if (source && from) {
      // The same version moves on: same images, this environment's variables.
      const n = Math.max(...e.versions.map((x) => x.n)) + 1
      store.set((x) => ({
        ...x,
        apps: x.apps.map((y) =>
          y.name !== a.name
            ? y
            : {
                ...y,
                envs: y.envs.map((z) =>
                  z.name !== e.name
                    ? z
                    : {
                        ...z,
                        versions: [
                          {
                            ...from,
                            n,
                            made: Date.now(),
                            from: `From ${source.name}, version ${from.n}`,
                            state: "new",
                            vars: z.versions[0]?.vars ?? 1,
                          },
                          ...z.versions,
                        ],
                      }
                ),
              }
        ),
      }))
      const id = startDeployment(a.name, e.name, n, { fail })
      return navigate(deploymentPath(a.name, id))
    }
    const id = startDeployment(a.name, e.name, v.n, { fail })
    navigate(deploymentPath(a.name, id))
  }

  return (
    <>
      <PageHeader
        title={
          source
            ? `Put version ${from?.n} on ${e.name}`
            : back
              ? `Go back to version ${v.n}`
              : first
                ? `Deploy ${a.name}`
                : `Deploy version ${v.n}`
        }
        badges={<Beta />}
        summary={
          <>
            Nothing has changed yet. This is what ferrybox will do on {host}, in
            this order.
          </>
        }
      />
      <Facts
        items={[
          [
            "App",
            <Link
              key="a"
              href={appPath(a.name, undefined, e.name)}
              className="underline-offset-4 hover:underline"
            >
              {a.name}
            </Link>,
          ],
          ["Environment", e.name],
          ["Host", host],
          ["Now", e.current ? `Version ${e.current}` : "Nothing yet"],
          [
            "After",
            source ? `Version ${from?.n} of ${source.name}` : `Version ${v.n}`,
          ],
        ]}
      />
      {source && (
        <Alert>
          <CircleAlertIcon />
          <AlertTitle>
            Same images, {e.name}'s own variables and domains
          </AlertTitle>
          <AlertDescription>
            The images are exactly the ones {source.name} runs. Variables,
            domains and data stay {e.name}'s.
          </AlertDescription>
        </Alert>
      )}
      {back && (
        <Alert>
          <Undo2Icon />
          <AlertTitle>The database stays as it is</AlertTitle>
          <AlertDescription>
            Version {v.n}'s code comes back; data written since then stays. A
            dump from before version {e.current ?? 0} is in Backups if you need
            it.
          </AlertDescription>
        </Alert>
      )}
      <Section title="Steps" plain>
        <ol className="flex flex-col border-t">
          {plan.map((s, i) => (
            <li key={i} className="flex gap-3 border-b py-3">
              <s.icon
                className={
                  s.warn
                    ? "mt-0.5 size-4 shrink-0 text-warn-text"
                    : "mt-0.5 size-4 shrink-0 text-muted-foreground"
                }
                aria-hidden
              />
              <div className="min-w-0">
                <div className={s.warn ? "text-warn-text" : undefined}>
                  {s.text}
                </div>
                {s.note && (
                  <div className="wrap-anywhere text-muted-foreground">
                    {s.note}
                  </div>
                )}
              </div>
            </li>
          ))}
        </ol>
      </Section>
      {wrong.length > 0 && (
        <Section title="Add this DNS record" plain>
          {wrong.map((x) => (
            <div
              key={x.name}
              className="grid gap-x-8 gap-y-1 border-t pt-3 sm:grid-cols-[6rem_minmax(0,1fr)]"
            >
              <span className="text-muted-foreground">Type</span>
              <code className="font-mono">{x.record?.type ?? "A"}</code>
              <span className="text-muted-foreground">Name</span>
              <code className="font-mono">{x.record?.name ?? x.name}</code>
              <span className="text-muted-foreground">Value</span>
              <code className="font-mono">{x.record?.value}</code>
            </div>
          ))}
        </Section>
      )}
      <Section title="If something goes wrong" plain>
        <p className="flex gap-3 border-t pt-3">
          <RotateCcwIcon
            className="mt-0.5 size-4 shrink-0 text-muted-foreground"
            aria-hidden
          />
          <span>
            {first
              ? "Nothing to go back to: ferrybox removes what it started and leaves the folder for you to look at."
              : `Everything goes back to version ${e.current} by itself. Visitors keep the old one until the new one is healthy.`}
          </span>
        </p>
      </Section>
      {!first && web.length > 0 && (
        <div className="flex flex-col gap-3">
          <div className="flex items-center gap-2">
            <Checkbox
              id="rehearse"
              checked={rehearse}
              onCheckedChange={(c) => setRehearse(c === true)}
            />
            <Label htmlFor="rehearse">
              Rehearse first on a copy of the database
            </Label>
          </div>
          <div className="flex items-center gap-2">
            <Checkbox
              id="fail"
              checked={fail}
              onCheckedChange={(c) => setFail(c === true)}
            />
            <Label htmlFor="fail" className="text-muted-foreground">
              Mockup only: let the new version fail its health check
            </Label>
          </div>
        </div>
      )}
      <Details title="What ferrybox writes">
        <pre className="overflow-x-auto rounded-md bg-muted p-3 font-mono text-xs leading-5">
          {composeOf(a.name, e.name, v)}
        </pre>
        {builds
          .filter((g) => g.runtime !== "docker")
          .map((g) => (
            <div key={g.names.join()} className="flex flex-col gap-2">
              <p className="text-muted-foreground">
                Dockerfile for {g.names.join(" and ")}, written by ferrybox
                because {g.path ?? "the repo"} has none. Commit your own to
                replace it.
              </p>
              <pre className="overflow-x-auto rounded-md bg-muted p-3 font-mono text-xs leading-5">
                {dockerfileOf(g.runtime)}
              </pre>
            </div>
          ))}
        <p className="text-muted-foreground">
          Works by hand too:{" "}
          <code className="font-mono text-xs">
            docker compose -f {dir}/current/compose.yaml up -d
          </code>
        </p>
      </Details>
      <div className="flex gap-2">
        <Button variant="outline" asChild>
          <Link href={appPath(a.name, undefined, e.name)}>Cancel</Link>
        </Button>
        <Button onClick={go}>
          <PlayIcon data-icon="inline-start" />
          {source ? `Put on ${e.name}` : back ? "Go back" : "Deploy"}
        </Button>
      </div>
      <MockupBar />
    </>
  )
}

function dockerfileOf(r: Runtime) {
  switch (r) {
    case "node":
      return 'FROM node:24-alpine\nWORKDIR /app\nCOPY package*.json ./\nRUN npm ci\nCOPY . .\nRUN npm run build\nUSER node\nCMD ["npm", "start"]'
    case "bun":
      return 'FROM oven/bun:1-alpine\nWORKDIR /app\nCOPY package.json bun.lock ./\nRUN bun install --frozen-lockfile --production\nCOPY . .\nUSER bun\nCMD ["bun", "run", "start"]'
    case "pm2":
      return 'FROM node:24-alpine\nWORKDIR /app\nRUN npm install -g pm2@6\nCOPY package*.json ./\nRUN npm ci --omit=dev\nCOPY . .\nUSER node\nCMD ["pm2-runtime", "ecosystem.config.js"]'
    case "go":
      return 'FROM golang:1.27-alpine AS build\nWORKDIR /src\nCOPY . .\nRUN CGO_ENABLED=0 go build -o /app .\n\nFROM alpine:3\nCOPY --from=build /app /app\nUSER nobody\nCMD ["/app"]'
    case "python":
      return 'FROM python:3.13-slim\nWORKDIR /app\nCOPY requirements.txt .\nRUN pip install --no-cache-dir -r requirements.txt\nCOPY . .\nUSER nobody\nCMD ["python", "-m", "app"]'
    case "static":
      return 'FROM node:24-alpine AS build\nWORKDIR /app\nCOPY . .\nRUN npm ci && npm run build\n\nFROM caddy:2.10-alpine\nCOPY --from=build /app/dist /srv\nCMD ["caddy", "file-server", "--root", "/srv"]'
    default:
      return ""
  }
}

function composeOf(app: string, env: string, v: Version) {
  const lines = [
    "# Written by ferrybox. Version " +
      v.n +
      ". Never changed after it is made.",
    "services:",
  ]
  for (const i of v.images) {
    lines.push(
      `  ${i.service}:`,
      `    image: ${i.ref.split(":")[0]}@${i.digest}`,
      `    env_file: ../../env`,
      `    labels:`,
      `      com.phuzle.ferrybox.app: ${app}`,
      `      com.phuzle.ferrybox.version: "${v.n}"`,
      `      com.phuzle.ferrybox.service: ${i.service}`,
      `    networks: [fbx-${app}]`,
      `    restart: unless-stopped`
    )
  }
  lines.push(
    "networks:",
    `  fbx-${app}:`,
    `    external: true`,
    `# ${env}: container_name and host ports are left out on purpose.`
  )
  return lines.join("\n")
}
