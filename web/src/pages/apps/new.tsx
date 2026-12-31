// A new app (/apps/new): what to put online (a template, an image, a
// compose file or code), its services as the daemon reads them, their
// domains, then the plan. Nothing is made until Deploy. The step is in the
// address, so Back works; a reload starts over at the first step.

import * as React from "react"
import { BoxIcon, CircleAlertIcon, FileCodeIcon, GitBranchIcon, LayoutTemplateIcon, LockIcon, PlayIcon, PlusIcon, Trash2Icon } from "lucide-react"

import { Failed, Nothing, PageHeader, Reading, Section } from "@/components/page"
import { Segments } from "@/components/segments"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import { Dialog, DialogContent } from "@/components/ui/dialog"
import { Field as FormField, FieldDescription, FieldError, FieldGroup, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { Spinner } from "@/components/ui/spinner"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { errorMessage, runAction } from "@/lib/actions"
import { Link, navigate, setSearchParams, useSearchParam } from "@/lib/router"
import { useQuery } from "@/lib/use-query"
import { appsApi, appsKeys, deploymentPath, isLocked, needsLogin, type Kind, type NewApp, type Plan, type SourceKind, type SourceRef, type Template } from "@/pages/apps/api"
import { Beta, Choice, StepBar, useApps, useAppsHosts } from "@/pages/apps/bits"
import { CodePicker, codeName, codeReady, codeRef, noCode, type CodeDraft } from "@/pages/apps/code-source"
import { NeedsLogin } from "@/pages/apps/image-logins"
import { PlanView } from "@/pages/apps/plan-view"
import { UnlockRun } from "@/pages/docker/run-progress"
import { kindWord, nameProblem, newName } from "@/pages/apps/words"

const sources: { id: SourceKind; name: string; what: string; icon: typeof BoxIcon }[] = [
  { id: "template", name: "Template", what: "A ready app, such as a wiki or a status page, with its database.", icon: LayoutTemplateIcon },
  { id: "image", name: "Image", what: "One Docker image from a registry.", icon: BoxIcon },
  { id: "compose", name: "Compose file", what: "Your own compose.yaml with several services.", icon: FileCodeIcon },
  { id: "code", name: "Code", what: "A repo or a folder with a compose.yaml at its top.", icon: GitBranchIcon },
]

const stepNames = ["What", "Services", "Domains", "Plan"]
const steps = ["", "services", "domains", "plan"]

type Row = { on: boolean; name: string; kind: Kind; port?: number; image?: string }
type DomainDraft = { name: string; http: boolean }

const sampleCompose = `services:
  web:
    image: ghcr.io/example/app:1.0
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

export function NewAppPage() {
  const apps = useApps()
  const hostsQ = useAppsHosts()
  const from = useSearchParam("from") as SourceKind | undefined
  const step = Math.max(0, steps.indexOf(useSearchParam("step") ?? ""))
  const hosts = (hostsQ.data?.hosts ?? []).filter((h) => h.on && !h.unreachable)

  const [template, setTemplate] = React.useState(useSearchParam("template") ?? "")
  const [answers, setAnswers] = React.useState<Record<string, string>>({})
  const [image, setImage] = React.useState("")
  const [imagePort, setImagePort] = React.useState("")
  const [compose, setCompose] = React.useState(sampleCompose)
  const [code, setCode] = React.useState<CodeDraft>(noCode)
  const [name, setName] = React.useState("")
  const [host, setHost] = React.useState(useSearchParam("host") ?? "")
  const [rows, setRows] = React.useState<Row[]>([])
  const [domains, setDomains] = React.useState<Record<string, DomainDraft[]>>({})
  // The variables the file reads that no template question answers (T-116 should 13).
  const [vars, setVars] = React.useState<{ name: string; value: string; secret: boolean; needed: boolean }[]>([])
  const [plan, setPlan] = React.useState<Plan>()
  const [busy, setBusy] = React.useState(false)
  const [problem, setProblem] = React.useState<string>()
  // An image that needs a registry's login: what was refused, and what to do
  // again once there is one.
  const [login, setLogin] = React.useState<{ error: unknown; again: () => void }>()

  // broken: saved templates that can't be read, as Go names them (T-122 second c5).
  const templates = useQuery<{ templates: Template[]; broken?: string[] }>(from === "template" ? appsKeys.templates : null)
  const t = templates.data?.templates.find((x) => x.name === template)
  const onHost = host && hosts.some((h) => h.host === host) ? host : (hosts[0]?.host ?? "")
  const taken = (n: string) => !!nameProblem(n, apps.data?.apps ?? [])
  const base = from === "template" ? (t?.name ?? "app") : from === "image" ? (image.split("/").pop()?.split(/[:@]/)[0] ?? "app") : from === "code" ? codeName(code) : "app"
  const appName = name || newName(base, taken)
  const badName = nameProblem(appName, apps.data?.apps ?? [])
  const web = rows.filter((r) => r.on && r.kind === "web")

  // A reload on a later step has lost what was picked: back to the start.
  React.useEffect(() => {
    if (step > 0 && rows.length === 0) setSearchParams({ step: undefined }, { replace: true })
  }, [step, rows.length])

  // Planning and making a new app take an unlocked page (it may carry
  // secrets): on 423 the unlock dialog opens, then the step runs again.
  const [locked, setLocked] = React.useState<() => void>()
  // A question left as it was sends its default; made-up ones the daemon makes.
  const filled = () => Object.fromEntries((t?.questions ?? []).flatMap((q) => {
    const v = answers[q.name]?.trim() || q.default
    return v && !(q.made_up && !answers[q.name]?.trim()) ? [[q.name, v]] : []
  }))
  const source = (): SourceRef =>
    from === "template" ? { kind: "template", template, answers: filled() } : from === "image" ? { kind: "image", image: image.trim() } : from === "code" ? codeRef(code) : { kind: "compose", compose }
  const request = (withChoices: boolean): NewApp => ({
    name: appName,
    host: onHost,
    source: source(),
    ...(withChoices && {
      services: rows.filter((r) => r.on).map((r) => ({ name: r.name, kind: r.kind, port: r.kind === "web" ? r.port : undefined })),
      domains: Object.entries(domains).flatMap(([service, list]) => list.filter((d) => d.name.trim()).map((d) => ({ name: d.name.trim(), service, http: d.http || undefined }))),
      variables: vars.filter((v) => v.value !== "").map((v) => ({ name: v.name, value: v.value, secret: v.secret || undefined })),
    }),
  })

  // check asks the daemon for the plan: it changes nothing.
  const check = async (withChoices: boolean, again: () => void): Promise<Plan | undefined> => {
    setBusy(true)
    setProblem(undefined)
    setLogin(undefined)
    try {
      return await appsApi.checkNew(request(withChoices))
    } catch (e) {
      if (isLocked(e)) setLocked(() => again)
      else if (needsLogin(e)) setLogin({ error: e, again })
      else setProblem(errorMessage(e))
      return undefined
    } finally {
      setBusy(false)
    }
  }

  const toServices = async () => {
    const p = await check(false, () => void toServices())
    if (!p) return
    // Refused at the first look (a name in use, a file it can't take): say
    // why and stay. Variables it needs are asked for on the next step.
    if (p.refused && !p.missing?.length) return setProblem(p.refused)
    const asked = new Set((t?.questions ?? []).map((q) => q.name))
    setVars((p.reads ?? []).filter((n) => !asked.has(n)).map((n) => ({ name: n, value: "", secret: /PASSWORD|SECRET|TOKEN|KEY/i.test(n), needed: !!p.missing?.includes(n) })))
    const found = p.to?.services ?? []
    setRows(found.map((s) => ({ on: true, name: s.name, kind: s.kind, // A typed port wins over the one the image names (T-116, small).
        port: (from === "image" ? Number(imagePort) || undefined : undefined) ?? s.port ?? (from === "image" ? 3000 : undefined), image: p.to?.images.find((i) => i.service === s.name)?.ref })))
    setDomains(Object.fromEntries(found.filter((s) => s.kind === "web").map((s, i) => [s.name, i === 0 ? [{ name: "", http: false }] : []])))
    setSearchParams({ step: "services" })
  }
  const toPlan = async () => {
    const p = await check(true, () => void toPlan())
    if (!p) return
    setPlan(p)
    setSearchParams({ step: "plan" })
  }
  const deploy = async () => {
    if (!plan?.confirm) return
    setBusy(true)
    const r = await runAction(() => appsApi.create(request(true), plan.confirm!), { success: (x) => `Deploying ${x.app}`, error: `Could not make ${appName}`, invalidate: ["/v1/apps"], quiet: true })
    setBusy(false)
    if (r.ok) navigate(deploymentPath(r.value.id))
    else if (isLocked(r.error)) setLocked(() => () => void deploy())
    else setProblem(errorMessage(r.error))
  }

  const ready = from === "template" ? !!t && (t.questions ?? []).every((q) => q.made_up || answers[q.name]?.trim() || q.default) : from === "image" ? !!image.trim() : from === "compose" ? !!compose.trim() : from === "code" ? codeReady(code) : false

  if (hostsQ.loading) return <Shell step={step}><Reading what="the hosts" rows={2} /></Shell>
  if (hostsQ.error && !hostsQ.data) return <Shell step={step}><Failed title="Could not read the hosts" error={hostsQ.error} onRetry={() => void hostsQ.refresh()} /></Shell>
  if (hosts.length === 0)
    return (
      <Shell step={step}>
        <Nothing>No host is used for apps yet. Pick one first: ferrybox checks it and shows what it will change.</Nothing>
        <Button asChild className="self-start">
          <Link href="/apps/hosts">Pick a host</Link>
        </Button>
      </Shell>
    )

  const failed = login ? (
    <NeedsLogin error={login.error} onSaved={login.again} />
  ) : problem && (
    <Alert>
      <CircleAlertIcon />
      <AlertTitle>ferrybox could not read it</AlertTitle>
      <AlertDescription>{problem}</AlertDescription>
    </Alert>
  )

  return (
    <Shell step={step}>
      <Dialog open={!!locked} onOpenChange={(o) => !o && setLocked(undefined)}>
        <DialogContent className="sm:max-w-lg">
          {locked && (
            <UnlockRun
              why={{ title: "Unlock to make an app", body: "A new app can carry passwords and keys, so it is made only from an unlocked page. Type the dashboard password." }}
              action="Unlock"
              onBack={() => setLocked(undefined)}
              onUnlocked={() => {
                const again = locked
                setLocked(undefined)
                again()
              }}
            />
          )}
        </DialogContent>
      </Dialog>
      {step === 0 && (
        <>
          <Section title="What to put online" plain>
            <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
              {sources.map((s) => (
                <Choice key={s.id} on={from === s.id} onPick={() => setSearchParams({ from: s.id }, { replace: true })}>
                  <s.icon className="mt-0.5 size-5 shrink-0 text-muted-foreground" aria-hidden />
                  <span className="min-w-0">
                    <span className="block font-medium">{s.name}</span>
                    <span className="block text-muted-foreground">{s.what}</span>
                  </span>
                </Choice>
              ))}
            </div>
          </Section>
          {from === "template" && (
            <Section title="Template" note="Pinned images, made-up passwords" plain>
              {templates.error && !templates.data ? (
                <Failed title="Could not read the templates" error={templates.error} onRetry={() => void templates.refresh()} />
              ) : templates.loading ? (
                <Reading what="the templates" rows={3} />
              ) : (
                <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
                  {templates.data!.templates.map((x) => (
                    <Choice key={x.name} on={template === x.name} onPick={() => setTemplate(x.name)}>
                      <LayoutTemplateIcon className="mt-0.5 size-5 shrink-0 text-muted-foreground" aria-hidden />
                      <span className="min-w-0">
                        <span className="block font-medium">{x.title}</span>
                        <span className="block text-muted-foreground">{x.what}</span>
                        <span className="mt-1 block text-xs text-muted-foreground">{x.kinds.map((k) => kindWord[k]).join(", ")}</span>
                      </span>
                    </Choice>
                  ))}
                </div>
              )}
              {(templates.data?.broken ?? []).length > 0 && (
                <Alert>
                  <CircleAlertIcon />
                  <AlertTitle>Saved templates that can't be read</AlertTitle>
                  <AlertDescription>
                    {templates.data!.broken!.join("; ")}. Fix or remove their folders under templates in ferrybox's workspace; the others are listed above.
                  </AlertDescription>
                </Alert>
              )}
              {t && (t.questions ?? []).length > 0 && (
                <FieldGroup className="max-w-xl pt-2">
                  {t.questions!.map((q) =>
                    q.made_up ? (
                      <div key={q.name} className="flex items-start gap-3">
                        <LockIcon className="mt-0.5 size-4 shrink-0 text-muted-foreground" aria-hidden />
                        <div className="min-w-0">
                          <div>{q.label}: made up for you</div>
                          <div className="text-muted-foreground">Kept in this Mac's secret store, and on the host in a file only root can read.</div>
                        </div>
                      </div>
                    ) : (
                      <FormField key={q.name}>
                        <FieldLabel htmlFor={`q-${q.name}`}>{q.label}</FieldLabel>
                        <Input id={`q-${q.name}`} type={q.secret ? "password" : "text"} autoComplete="off" value={answers[q.name] ?? q.default ?? ""} onChange={(e) => setAnswers({ ...answers, [q.name]: e.target.value })} />
                      </FormField>
                    )
                  )}
                </FieldGroup>
              )}
            </Section>
          )}
          {from === "image" && (
            <FieldGroup className="max-w-xl">
              <FormField>
                <FieldLabel htmlFor="image">Image</FieldLabel>
                <Input id="image" value={image} onChange={(e) => setImage(e.target.value)} placeholder="ghcr.io/example/app:1.0" className="font-mono" autoComplete="off" spellCheck={false} />
                <FieldDescription>ferrybox pins its digest, so the version never changes by itself.</FieldDescription>
              </FormField>
              <FormField>
                <FieldLabel htmlFor="port">Port inside the container</FieldLabel>
                <Input id="port" value={imagePort} onChange={(e) => setImagePort(e.target.value.replace(/\D/g, ""))} inputMode="numeric" className="w-28" placeholder="3000" />
                <FieldDescription>Leave it empty for the port the image names; a port typed here wins.</FieldDescription>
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
                rows={14}
                spellCheck={false}
                className="w-full rounded-md border bg-transparent px-3 py-2 font-mono text-xs shadow-xs outline-none focus-visible:ring-2 focus-visible:ring-ring"
              />
              <FieldDescription>ferrybox leaves out container_name and host ports in its copy. The plan shows what it writes.</FieldDescription>
            </FormField>
          )}
          {from === "code" && <CodePicker d={code} onChange={setCode} />}
          {failed}
          <Buttons>
            <Button variant="outline" asChild>
              <Link href="/apps">Cancel</Link>
            </Button>
            <Button disabled={!ready || busy} onClick={() => void toServices()}>
              {busy && <Spinner data-icon="inline-start" />}
              Next
            </Button>
          </Buttons>
        </>
      )}
      {step === 1 && (
        <>
          <FieldGroup className="max-w-xl">
            <FormField data-invalid={!!name && !!badName}>
              <FieldLabel htmlFor="name">Name</FieldLabel>
              <Input id="name" value={name} placeholder={appName} onChange={(e) => setName(e.target.value.toLowerCase().replace(/[^a-z0-9-]/g, ""))} aria-invalid={!!name && !!badName} autoComplete="off" />
              {name && badName ? <FieldError>{badName}</FieldError> : <FieldDescription>Small letters, numbers and dashes. Used for containers and folders. It never changes.</FieldDescription>}
            </FormField>
            <FormField>
              <FieldLabel htmlFor="host">Host</FieldLabel>
              <Select value={onHost} onValueChange={setHost}>
                <SelectTrigger id="host" className="w-full">
                  <SelectValue placeholder="Pick a host" />
                </SelectTrigger>
                <SelectContent>
                  {hosts.map((h) => (
                    <SelectItem key={h.host} value={h.host}>
                      {h.host}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <FieldDescription>
                Only hosts used for apps.{" "}
                <Link href="/apps/hosts" className="underline underline-offset-4">
                  Use another host
                </Link>
              </FieldDescription>
            </FormField>
          </FieldGroup>
          <Section title="Services" plain>
            <Table aria-label="Services">
              <TableHeader>
                <TableRow>
                  <TableHead className="w-10">
                    <span className="sr-only">Use</span>
                  </TableHead>
                  <TableHead>Service</TableHead>
                  <TableHead>Kind</TableHead>
                  <TableHead>Port</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {rows.map((r, i) => {
                  const set = (x: Partial<Row>) => setRows(rows.map((y, j) => (j === i ? { ...y, ...x } : y)))
                  return (
                    <TableRow key={r.name} className={r.on ? undefined : "text-muted-foreground"}>
                      <TableCell className="align-top">
                        <Checkbox checked={r.on} onCheckedChange={(c) => set({ on: c === true })} aria-label={`Use ${r.name}`} />
                      </TableCell>
                      <TableCell className="align-top whitespace-normal">
                        <span className="font-medium">{r.name}</span>
                        {r.image && <span className="mt-0.5 block max-w-80 font-mono text-xs wrap-anywhere text-muted-foreground">{r.image}</span>}
                      </TableCell>
                      <TableCell className="align-top">
                        {r.kind === "data" ? (
                          kindWord.data
                        ) : (
                          <Select value={r.kind} onValueChange={(v) => set({ kind: v as Kind })}>
                            <SelectTrigger className="w-28" aria-label={`Kind of ${r.name}`}>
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
                      <TableCell className="align-top">
                        {r.kind === "web" ? (
                          <Input value={r.port ?? ""} onChange={(e) => set({ port: Number(e.target.value.replace(/\D/g, "")) || undefined })} inputMode="numeric" className="w-20" aria-label={`Port of ${r.name}`} />
                        ) : (
                          <span className="text-muted-foreground">None</span>
                        )}
                      </TableCell>
                    </TableRow>
                  )
                })}
              </TableBody>
            </Table>
          </Section>
          {vars.length > 0 && (
            <Section title="Variables" note="Saved with the app. Secrets never show again." plain>
              <div className="flex flex-col gap-3">
                {vars.map((v, i) => {
                  const set = (x: Partial<(typeof vars)[number]>) => setVars(vars.map((y, j) => (j === i ? { ...y, ...x } : y)))
                  return (
                    <div key={v.name} className="flex flex-wrap items-center gap-3">
                      <code className="w-48 font-mono text-sm wrap-anywhere">{v.name}</code>
                      <Input value={v.value} type={v.secret ? "password" : "text"} onChange={(e) => set({ value: e.target.value })} className="w-64" aria-label={`Value of ${v.name}`} autoComplete="off" />
                      <span className="flex items-center gap-2 text-sm">
                        <Checkbox id={`secret-${v.name}`} checked={v.secret} onCheckedChange={(c) => set({ secret: c === true })} />
                        <label htmlFor={`secret-${v.name}`}>Secret</label>
                      </span>
                      {!v.value && <span className={v.needed ? "text-sm text-destructive" : "text-sm text-muted-foreground"}>{v.needed ? "Needed: empty" : "Empty"}</span>}
                    </div>
                  )
                })}
              </div>
            </Section>
          )}
          {failed}
          <Buttons>
            <Button variant="outline" onClick={() => setSearchParams({ step: undefined })}>
              Back
            </Button>
            <Button disabled={!!badName || !onHost || !rows.some((r) => r.on) || web.some((r) => !r.port) || vars.some((v) => v.needed && !v.value) || busy} onClick={() => (web.length ? setSearchParams({ step: "domains" }) : void toPlan())}>
              {busy && <Spinner data-icon="inline-start" />}
              {web.length ? "Next" : "See the plan"}
            </Button>
          </Buttons>
        </>
      )}
      {step === 2 && (
        <>
          <p className="max-w-2xl text-muted-foreground">Each web service can have its own domains. HTTPS gets a certificate once the DNS is right. HTTP only is for a private network, or when a proxy in front does HTTPS.</p>
          {web.map((r) => {
            const list = domains[r.name] ?? []
            const set = (l: DomainDraft[]) => setDomains({ ...domains, [r.name]: l })
            return (
              <Section key={r.name} title={r.name} note={`Port ${r.port}`} plain>
                <div className="flex flex-col gap-2">
                  {list.length === 0 && <p className="text-muted-foreground">No domain: only the app's other services reach it.</p>}
                  {list.map((x, i) => (
                    <div key={i} className="flex flex-wrap items-center gap-2">
                      <Input value={x.name} onChange={(e) => set(list.map((y, j) => (j === i ? { ...y, name: e.target.value.toLowerCase().trim() } : y)))} placeholder={`${appName}.example.com`} aria-label={`Domain ${i + 1} of ${r.name}`} className="w-full sm:w-72" autoComplete="off" />
                      <Segments
                        label={`Protocol of ${x.name || "this domain"}`}
                        value={x.http ? "http" : "https"}
                        options={[
                          { id: "https", name: "HTTPS" },
                          { id: "http", name: "HTTP only" },
                        ]}
                        onPick={(v) => set(list.map((y, j) => (j === i ? { ...y, http: v === "http" } : y)))}
                      />
                      <Button variant="ghost" size="icon" aria-label={`Remove ${x.name || "this domain"}`} onClick={() => set(list.filter((_, j) => j !== i))}>
                        <Trash2Icon />
                      </Button>
                    </div>
                  ))}
                  <Button variant="ghost" size="sm" className="self-start" onClick={() => set([...list, { name: "", http: false }])}>
                    <PlusIcon data-icon="inline-start" />
                    Add a domain
                  </Button>
                </div>
              </Section>
            )
          })}
          {failed}
          <Buttons>
            <Button variant="outline" onClick={() => setSearchParams({ step: "services" })}>
              Back
            </Button>
            <Button disabled={busy} onClick={() => void toPlan()}>
              {busy && <Spinner data-icon="inline-start" />}
              See the plan
            </Button>
          </Buttons>
        </>
      )}
      {step === 3 && plan && (
        <>
          <p className="text-muted-foreground">Nothing has changed yet. This is what ferrybox will do on {plan.host}, in this order.</p>
          <PlanView p={plan} />
          <Buttons>
            <Button variant="outline" onClick={() => setSearchParams({ step: web.length ? "domains" : "services" })}>
              Back
            </Button>
            <Button disabled={busy || !!plan.refused || !plan.confirm} onClick={() => void deploy()}>
              {busy ? <Spinner data-icon="inline-start" /> : <PlayIcon data-icon="inline-start" />}
              Deploy {appName}
            </Button>
          </Buttons>
        </>
      )}
    </Shell>
  )
}

function Shell({ step, children }: { step: number; children: React.ReactNode }) {
  return (
    <>
      <PageHeader title="New app" badges={<Beta />} />
      <StepBar steps={stepNames} at={step} />
      {children}
    </>
  )
}

const Buttons = ({ children }: { children: React.ReactNode }) => <div className="flex flex-wrap gap-2">{children}</div>
