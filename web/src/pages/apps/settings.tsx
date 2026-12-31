// An app's Settings tab: where it comes from, its environments, and stop,
// start, restart and delete. Delete keeps the data unless a volume is named.

import * as React from "react"
import { PlayIcon, PlusIcon, RotateCwIcon, SquareIcon, Trash2Icon } from "lucide-react"

import { Field, Section } from "@/components/page"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import { Field as FormField, FieldDescription, FieldGroup, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { runAction } from "@/lib/actions"
import { navigate } from "@/lib/router"
import { appPath, appsApi, askThenGo, type App, type Environment, type FirstAnswer, type Kind, type Service } from "@/pages/apps/api"
import { ChangeSource } from "@/pages/apps/code-source"
import { NewCommits } from "@/pages/apps/new-commits"
import { SaveAsTemplate } from "@/pages/apps/save-template"
import { Ask, AskAgain, DeployState, SourceMark, sourceText, useAppsHosts } from "@/pages/apps/bits"
import { envState, isRunning, kindWord, namePattern } from "@/pages/apps/words"

type ServiceDraft = Pick<Service, "name" | "kind" | "port" | "parallel">

const servicesOf = (a: App) => ({ title: a.title, services: a.services.map((s): ServiceDraft => ({ name: s.name, kind: s.kind, port: s.port, parallel: s.parallel })) })

// ServicesForm sets the title and, per service, its kind, port and whether
// the old and new copies may run at once (PATCH A). The next version uses it.
function ServicesForm({ a }: { a: App }) {
  const saved = servicesOf(a)
  const [draft, setDraft] = React.useState<{ title: string; services: ServiceDraft[] }>(saved)
  const [busy, setBusy] = React.useState(false)
  const changed = JSON.stringify(draft) !== JSON.stringify(saved)
  const badPort = draft.services.some((s) => s.kind === "web" && s.port !== undefined && (!Number.isInteger(s.port) || s.port < 1 || s.port > 65535))
  // After the first deployment no service turns into data or out of it
  // (T-116 must 2): the data project keeps its copy on the volume.
  const deployed = a.environments.some((x) => x.current > 0 || !!x.deployment)
  const fixed = (name: string, k: Kind) => {
    const was = a.services.find((x) => x.name === name)?.kind
    return deployed && !!was && (was === "data") !== (k === "data")
  }
  const set = (i: number, x: Partial<ServiceDraft>) => setDraft({ ...draft, services: draft.services.map((s, j) => (j === i ? { ...s, ...x } : s)) })
  const save = async () => {
    setBusy(true)
    await runAction(() => appsApi.patchApp(a.name, { title: draft.title, services: draft.services }), { success: "Saved. It takes effect with the next deployment.", error: `Could not save ${a.name}`, invalidate: ["/v1/apps"] })
    setBusy(false)
  }
  return (
    <Section title="Services" plain>
      <FieldGroup className="max-w-md">
        <FormField>
          <FieldLabel htmlFor="atitle">Title</FieldLabel>
          <Input id="atitle" value={draft.title} placeholder={a.name} maxLength={100} onChange={(ev) => setDraft({ ...draft, title: ev.target.value })} autoComplete="off" />
        </FormField>
      </FieldGroup>
      {draft.services.length > 0 && (
        <Table aria-label="Services">
          <TableHeader>
            <TableRow>
              <TableHead>Service</TableHead>
              <TableHead>Kind</TableHead>
              <TableHead>Port</TableHead>
              <TableHead>Old and new at once</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {draft.services.map((s, i) => (
              <TableRow key={s.name}>
                <TableCell className="font-medium">{s.name}</TableCell>
                <TableCell>
                  <Select value={s.kind} onValueChange={(v) => set(i, { kind: v as Kind, parallel: v === "web" || v === "worker" ? s.parallel : false })}>
                    <SelectTrigger aria-label={`Kind of ${s.name}`} className="w-28">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      {(Object.keys(kindWord) as Kind[]).map((k) => (
                        <SelectItem key={k} value={k} disabled={fixed(s.name, k)}>
                          {kindWord[k]}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </TableCell>
                <TableCell>
                  {s.kind === "web" ? (
                    <Input aria-label={`Port of ${s.name}`} className="w-24" inputMode="numeric" value={s.port ?? ""} onChange={(ev) => set(i, { port: ev.target.value === "" ? undefined : Number(ev.target.value) })} />
                  ) : (
                    <span className="text-muted-foreground">None</span>
                  )}
                </TableCell>
                <TableCell>
                  <Checkbox aria-label={`${s.name}: old and new copies at once`} disabled={s.kind === "data" || s.kind === "job" || !!a.services.find((x) => x.name === s.name)?.volumes?.length} checked={s.parallel} onCheckedChange={(c) => set(i, { parallel: c === true })} />
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}
      <div className="flex flex-wrap items-center gap-3">
        <Button variant="outline" disabled={!changed || badPort || busy} onClick={() => void save()}>
          Save
        </Button>
        <span className="text-sm text-muted-foreground">A web service's port is where Caddy sends visitors; it does not change what the app listens on. A service that writes to a volume can't run twice at once. After the first deployment a service does not turn into data or out of it. Changes take effect with the next deployment.</span>
      </div>
    </Section>
  )
}

export function AppSettings({ a, e }: { a: App; e: Environment }) {
  const hosts = (useAppsHosts().data?.hosts ?? []).filter((h) => h.on)
  const host = e.hosts[0]?.host ?? ""
  const [adding, setAdding] = React.useState<{ name: string; host: string }>()
  const [moving, setMoving] = React.useState(false)
  const [stopping, setStopping] = React.useState(false)
  const [removing, setRemoving] = React.useState<{ typed: string; volumes: string[] }>()
  const [busy, setBusy] = React.useState(false)
  // Every volume of the app, of web services too (n8n, Uptime Kuma): the API
  // takes the short name, the dialog shows the full ones (T-116 must 4).
  const volumes = [...new Set(a.services.flatMap((s) => s.volumes ?? []))].map((v) => ({ short: v, full: a.environments.map((x) => `${a.name}_${x.name}_${v}`) }))
  const [again, setAgain] = React.useState<{ what: "stop" | "remove"; asked: FirstAnswer }>()
  const stopped = !e.current || envState(e) === "stopped"
  const running = a.services.filter((s) => s.kind === "web" || s.kind === "worker")

  const add = async () => {
    if (!adding) return
    setBusy(true)
    const r = await runAction(() => appsApi.addEnvironment(a.name, adding.name, adding.host), { success: { title: `Added ${adding.name}`, description: "It starts with nothing: deploy it next." }, error: "Could not add the environment", invalidate: ["/v1/apps"] })
    setBusy(false)
    if (r.ok) {
      setAdding(undefined)
      navigate(appPath(a.name, undefined, adding.name))
    }
  }
  // The dialog is the yes: the first call gets the token for exactly this,
  // the second sends it.
  const stop = async (token?: string) => {
    setBusy(true)
    const r = await runAction(() => askThenGo(() => appsApi.stop(a.name, e.name), (t) => appsApi.stop(a.name, e.name, t) as Promise<unknown>, token), {
      success: (x) => (x.asked ? undefined : `Stopped ${a.name}. Its data and domains stay.`),
      error: `Could not stop ${a.name}`,
      invalidate: ["/v1/apps"],
    })
    setBusy(false)
    setStopping(false)
    setAgain(r.ok && r.value.asked ? { what: "stop", asked: r.value.asked } : undefined)
  }
  const start = () => runAction(() => appsApi.start(a.name, e.name), { success: `Starting version ${e.current} of ${a.name}`, error: `Could not start ${a.name}`, invalidate: ["/v1/apps"] })
  const restart = () =>
    runAction(
      async () => {
        for (const s of running) await appsApi.restart(a.name, e.name, s.name)
      },
      { success: `Restarted ${running.map((s) => s.name).join(", ")}`, error: `Could not restart ${a.name}`, invalidate: ["/v1/apps"] }
    )
  const remove = async (token?: string) => {
    const vs = removing?.volumes ?? []
    setBusy(true)
    const r = await runAction(() => askThenGo(() => appsApi.remove(a.name, vs), (t) => appsApi.remove(a.name, vs, t), token), {
      success: (x) =>
        x.asked ? undefined : token && again?.asked.forget ? `Forgot ${a.name}. What stays on the host is still there.` : vs.length ? `Deleted ${a.name} and ${vs.length === 1 ? "its volume" : "its volumes"}` : `Deleted ${a.name}. Its volumes stay on ${host}.`,
      error: `Could not delete ${a.name}`,
      invalidate: ["/v1/apps"],
    })
    setBusy(false)
    if (r.ok && r.value.asked) {
      setAgain({ what: "remove", asked: r.value.asked })
      return
    }
    setAgain(undefined)
    if (r.ok) navigate("/apps")
  }

  const newEnvTaken = !!adding && a.environments.some((x) => x.name === adding.name)
  return (
    <>
      <Section title="Source">
        <Field label="From">
          <span className="inline-flex flex-wrap items-center gap-2">
            <SourceMark source={a.source} />
            <span className="wrap-anywhere">{sourceText(a.source)}</span>
            {(a.source.kind === "code" || a.source.kind === "compose") && (
              <Button variant="outline" size="sm" onClick={() => setMoving(true)}>
                {a.source.kind === "code" ? "Change" : "Take it from code"}
              </Button>
            )}
          </span>
          {moving && <ChangeSource a={a} onClose={() => setMoving(false)} />}
        </Field>
        <Field label="Services">{a.services.map((s) => s.name).join(", ") || "None"}</Field>
      </Section>
      <NewCommits a={a} />
      {/* A saved change (here or elsewhere) starts the form again. */}
      <ServicesForm key={JSON.stringify(servicesOf(a))} a={a} />
      <SaveAsTemplate a={a} e={e} />
      <Section
        title="Environments"
        actions={
          <Button variant="outline" onClick={() => setAdding({ name: "staging", host: hosts[0]?.host ?? "" })}>
            <PlusIcon data-icon="inline-start" />
            Add environment
          </Button>
        }
      >
        {a.environments.map((x) => (
          <Field key={x.name} label={x.name}>
            <span className="inline-flex flex-wrap items-center gap-x-3">
              <DeployState state={envState(x)} />
              <span className="text-muted-foreground">
                on {x.hosts.map((h) => h.host).join(", ")}, version {x.current || "none"}
              </span>
            </span>
          </Field>
        ))}
      </Section>
      <Section title={`Stop or delete${a.environments.length > 1 ? ` ${e.name}` : ""}`} plain>
        <div className="flex flex-wrap gap-2 border-t pt-3">
          {stopped ? (
            <Button variant="outline" disabled={!e.current} onClick={() => void start()}>
              <PlayIcon data-icon="inline-start" />
              Start
            </Button>
          ) : (
            <>
              <Button variant="outline" disabled={running.length === 0 || (!!e.deployment && isRunning(e.deployment.state))} onClick={() => void restart()}>
                <RotateCwIcon data-icon="inline-start" />
                Restart
              </Button>
              <Button variant="outline" onClick={() => setStopping(true)}>
                <SquareIcon data-icon="inline-start" />
                Stop
              </Button>
            </>
          )}
          <Button variant="destructive" onClick={() => setRemoving({ typed: "", volumes: [] })}>
            <Trash2Icon data-icon="inline-start" />
            Delete app
          </Button>
        </div>
      </Section>
      <Ask
        open={!!adding}
        title="Add an environment"
        body={`Another copy of ${a.name}, with its own host, domains, variables and data. It starts with nothing.`}
        action="Add"
        busy={busy}
        disabled={!adding || !namePattern.test(adding.name) || !adding.host || newEnvTaken}
        onYes={() => void add()}
        onClose={() => setAdding(undefined)}
      >
        {adding && (
          <FieldGroup>
            <FormField data-invalid={newEnvTaken}>
              <FieldLabel htmlFor="ename">Name</FieldLabel>
              <Input id="ename" value={adding.name} onChange={(ev) => setAdding({ ...adding, name: ev.target.value.toLowerCase().replace(/[^a-z0-9-]/g, "") })} autoComplete="off" />
              {newEnvTaken && <FieldDescription>{a.name} has {adding.name} already.</FieldDescription>}
            </FormField>
            <FormField>
              <FieldLabel htmlFor="ehost">Host</FieldLabel>
              <Select value={adding.host} onValueChange={(v) => setAdding({ ...adding, host: v })}>
                <SelectTrigger id="ehost" className="w-full">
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
              <FieldDescription>One host for now.</FieldDescription>
            </FormField>
          </FieldGroup>
        )}
      </Ask>
      <Ask open={stopping} title={`Stop ${a.name}?`} body="Its containers stop. Data, domains and versions stay; Start brings it back." action="Stop" busy={busy} onYes={() => void stop()} onClose={() => setStopping(false)} />
      <AskAgain
        asked={again?.asked}
        title={again?.asked.forget ? `Forget ${a.name}?` : again?.what === "stop" ? `Stop ${a.name}?` : `Delete ${a.name}?`}
        action={again?.what === "stop" ? "Stop" : "Delete"}
        busy={busy}
        onYes={() => void (again?.what === "stop" ? stop(again.asked.confirm) : remove(again?.asked.confirm))}
        onClose={() => {
          setAgain(undefined)
          setRemoving(undefined)
        }}
      />
      <Ask
        open={!!removing && !again}
        title={`Delete ${a.name}?`}
        body={`Its containers, network, Caddy site and folder on ${host} go, in every environment. Its data stays unless you tick a volume.`}
        action="Delete"
        destructive
        busy={busy}
        disabled={removing?.typed !== a.name}
        onYes={() => void remove()}
        onClose={() => setRemoving(undefined)}
      >
        {removing && (
          <FieldGroup>
            {volumes.map((v) => (
              <div key={v.short} className="flex items-center gap-2">
                <Checkbox
                  id={`vol-${v.short}`}
                  checked={removing.volumes.includes(v.short)}
                  onCheckedChange={(c) => setRemoving({ ...removing, volumes: c === true ? [...removing.volumes, v.short] : removing.volumes.filter((x) => x !== v.short) })}
                />
                <Label htmlFor={`vol-${v.short}`} className="flex-wrap">
                  Also delete the volume <code className="font-mono wrap-anywhere">{v.full.join(", ")}</code>
                </Label>
              </div>
            ))}
            <FormField>
              <FieldLabel htmlFor="typed">Type {a.name} to delete it</FieldLabel>
              <Input id="typed" value={removing.typed} onChange={(ev) => setRemoving({ ...removing, typed: ev.target.value })} autoComplete="off" />
            </FormField>
          </FieldGroup>
        )}
      </Ask>
    </>
  )
}
