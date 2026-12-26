// "Run a container". The address opens it (/docker/containers?new=run, with
// &like= for another like one; ?new=compose is a whole project). The daemon
// runs it; this asks how far it is.

import * as React from "react"
import { toast } from "sonner"

import { Nothing, Reading } from "@/components/page"
import { Segments } from "@/components/segments"
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { ApiError } from "@/lib/api"
import { runAction } from "@/lib/actions"
import { dockerChanged, homeOf, nameList, published, type DockerView } from "@/lib/docker"
import { containerPath, dockerApi, dockerKeys, type Container, type ContainerDetail, type ContainerList, type DockerImage, type Run } from "@/lib/docker-api"
import { emptyDraft, mainFile, withFile, type Draft } from "@/lib/docker-compose"
import { failureOf, isOver, refusal, runFailure, type Failure } from "@/lib/docker-run"
import { hereOf, requestOf, type Filled, type Here } from "@/lib/docker-run-draft"
import { sentence } from "@/lib/format"
import { placeName } from "@/lib/docker-place"
import { queryCache } from "@/lib/query"
import { navigate, setSearchParams, useSearchParam } from "@/lib/router"
import { useSetups } from "@/lib/use-docker"
import { usePlace } from "@/lib/use-place"
import { useQuery } from "@/lib/use-query"
import { ComposeSteps, type Hold } from "@/pages/docker/compose-dialog"
import { showJob } from "@/pages/docker/compose-project"
import { RunFormView } from "@/pages/docker/run-form"
import { FailedRun, Running, UnlockRun } from "@/pages/docker/run-progress"
import { useRunForm } from "@/pages/docker/use-run-form"

const kinds = [
  { id: "run", name: "One container" },
  { id: "compose", name: "Compose file" },
] as const
type Kind = (typeof kinds)[number]["id"]
const isKind = (s: string | undefined): s is Kind => kinds.some((k) => k.id === s)

// draft is the project while it is written: it outlives this dialog, for
// when it could not be started.
export function RunDialog({ v, draft, onDraft }: { v: DockerView; draft: Draft; onDraft: (d: Draft) => void }) {
  const { at } = usePlace()
  const asked = useSearchParam("new")
  const open = isKind(asked)
  const like = useSearchParam("like")
  // While it closes it still shows what it had; the next time is a new one.
  const [last, setLast] = React.useState({ open, asked, like, n: 0 })
  if (open !== last.open || (open && (asked !== last.asked || like !== last.like))) setLast(open ? { open, asked, like, n: last.n + (last.open ? 0 : 1) } : { ...last, open })
  const kind = last.asked === "compose" && !last.like ? "compose" : "run"
  // What a click beside the dialog would lose, in each of the two forms.
  const [holds, setHolds] = React.useState<Partial<Record<Kind, Hold>>>({})
  const hold = Object.values(holds).includes("busy") ? "busy" : Object.values(holds).find(Boolean)
  const holdRun = React.useCallback((h: Hold) => setHolds((o) => ({ ...o, run: h })), [])
  const holdCompose = React.useCallback((h: Hold) => setHolds((o) => ({ ...o, compose: h })), [])
  const close = () => {
    setHolds({})
    onDraft(emptyDraft)
    setSearchParams({ new: undefined, like: undefined })
  }
  const pick = (k: Kind) => setSearchParams({ new: k }, { replace: true })
  const choice = <Segments label="What to run" value={kind} options={[...kinds]} onPick={pick} />
  const keep = (e: Event) => {
    if (hold) e.preventDefault()
  }
  return (
    <Dialog open={open} onOpenChange={(o) => !o && hold !== "busy" && close()}>
      {/* On a phone it is the whole screen, with its buttons at the end of it. */}
      <DialogContent showCloseButton={hold !== "busy"} onInteractOutside={keep} onEscapeKeyDown={keep} className="flex max-h-[calc(100svh-2rem)] flex-col max-sm:h-svh max-sm:max-h-none max-sm:max-w-none max-sm:rounded-none sm:max-w-2xl">
        {/* Each keeps what was typed while the other is shown. */}
        <RunWith
          key={`run ${last.n}`}
          v={v}
          like={last.like}
          shown={kind === "run"}
          choice={!last.like && choice}
          onCompose={(text) => {
            onDraft({ ...draft, files: withFile(draft.files, { name: mainFile, text }) })
            pick("compose")
          }}
          onHold={holdRun}
          onClose={close}
        />
        {!last.like && (
          <ComposeSteps
            key={`compose ${last.n}`}
            v={v}
            shown={kind === "compose"}
            draft={draft}
            onDraft={onDraft}
            choice={choice}
            onHold={holdCompose}
            onClose={close}
            onStarted={(j) => {
              setHolds({})
              showJob(at, j)
            }}
          />
        )}
      </DialogContent>
    </Dialog>
  )
}

type Steps = { shown: boolean; choice: React.ReactNode; onCompose: (text: string) => void; onHold: (h: Hold) => void; onClose: () => void }

// RunWith reads what the form goes by: the images that are here, and how the
// other containers were made. One like another waits for that.
function RunWith({ v, like, ...rest }: { v: DockerView; like?: string } & Steps) {
  const images = useQuery<{ images: DockerImage[] }>(dockerKeys.images)
  const { setups, done } = useSetups(v.containers.map((c) => c.name))
  const model = useQuery<ContainerDetail>(like && dockerKeys.container(like))
  const folders = [...setups.values()].flatMap((s) => s.mounts.filter((m) => m.type === "bind").map((m) => m.source))
  const here = hereOf(v, images.data?.images ?? [], setups, homeOf([v.status?.socket, ...folders]))
  // Once it is open, it stays: a container that comes or goes changes the
  // list, and nothing that was typed.
  const [ready, setReady] = React.useState(false)
  if (!ready && !v.loading && (!like || (done && model.data))) setReady(true)
  if (ready) return <RunSteps here={here} model={model.data} {...rest} />
  if (!rest.shown) return null
  return (
    <>
      <DialogHeader>
        <DialogTitle className="pr-8 leading-snug wrap-anywhere">{like ? `Run another like ${like}` : "Run a container"}</DialogTitle>
        <DialogDescription>First ferrybox looks at what is there.</DialogDescription>
      </DialogHeader>
      {like && model.error ? <Nothing>{like} could not be read: {sentence(model.error.message)}</Nothing> : <Reading what="what is here" />}
    </>
  )
}

type Step = { at: "form" } | { at: "sending" } | { at: "run"; id: string } | { at: "failed"; why: Failure }

// lost is a run nobody knows any more.
const lost: Failure = { fix: "again", title: "What became of it is not known", body: "ferrybox started again meanwhile. Look in the list of containers before you try again.", log: [] }

// removeEnded makes room for the next try.
async function removeEnded(name: string) {
  const { confirm } = await dockerApi.askRemove(name)
  await dockerApi.remove(name, confirm)
  if (queryCache.state<ContainerList>(dockerKeys.containers).data) queryCache.set<ContainerList>(dockerKeys.containers, (l) => ({ ...l!, containers: l!.containers.filter((c) => c.name !== name) }))
}

function RunSteps({ here, model, shown, choice, onCompose, onHold, onClose }: { here: Here; model?: Container & Pick<ContainerDetail, "setup" | "health" | "at"> } & Steps) {
  // The one it is made like, as it was when this opened.
  const [like] = React.useState(model)
  const form = useRunForm(here, like)
  const [step, setStep] = React.useState<Step>({ at: "form" })
  const [sent, setSent] = React.useState<Filled>()
  const [busy, setBusy] = React.useState(false)
  const key = step.at === "run" ? dockerKeys.run(step.id) : null
  const last = key ? queryCache.state<Run>(key).data : undefined
  const query = useQuery<Run>(key, { pollMs: last && isOver(last) ? undefined : 500 })
  const run = step.at === "run" ? query.data : undefined
  const gone = step.at === "run" && query.error instanceof ApiError && query.error.status === 404
  const why = step.at === "failed" ? step.why : gone ? lost : run && runFailure(run)
  const works = run?.state === "running"
  const goes = step.at === "sending" || (step.at === "run" && !why && run?.state !== "cancelled")

  // A run goes on without this dialog, but a click beside it must not hide it.
  const hold: Hold = step.at === "sending" ? "busy" : goes || form.touched || why ? "typed" : undefined
  React.useEffect(() => onHold(hold), [hold, onHold])

  const over = !!run && isOver(run)
  React.useEffect(() => {
    if (over) queryCache.invalidate(dockerChanged)
  }, [over])
  const finish = React.useEffectEvent(() => {
    const r = run!
    const ports = published({ ports: r.ports } as Container)
    toast.success(`Started ${r.name}`, { id: r.id, description: [ports.length ? `On port ${nameList(ports)} of ${placeName()}` : "", ...r.notes.map(sentence)].filter(Boolean).join(". ") || undefined })
    onHold(undefined)
    navigate(containerPath(r.name), { replace: true })
  })
  React.useEffect(() => {
    if (works) finish()
  }, [works])

  const send = async (d: Filled) => {
    setSent(d)
    setStep({ at: "sending" })
    const body = requestOf(d, here)
    try {
      const r = await dockerApi.run(body)
      queryCache.set<Run>(dockerKeys.run(r.id), () => r)
      setStep({ at: "run", id: r.id })
    } catch (e) {
      setStep({ at: "failed", why: failureOf(refusal(e), body.name, body.image) })
    }
  }
  const again = () => sent && void send(sent)
  const cancel = async () => {
    if (step.at !== "run") return
    setBusy(true)
    const r = await runAction(() => dockerApi.cancelRun(step.id), { error: "Could not cancel it", invalidate: dockerKeys.run(step.id) })
    setBusy(false)
    if (r.ok) setStep({ at: "form" })
  }
  // back is the form again, where the trouble is.
  const back = async () => {
    if (why?.fix === "ended" && run) {
      setBusy(true)
      const r = await runAction(() => removeEnded(run.name), { error: `Could not remove ${run.name}`, invalidate: dockerChanged })
      setBusy(false)
      if (!r.ok) return
    }
    setStep({ at: "form" })
    if (!why) return
    if (["ended", "storage", "network", "command"].includes(why.fix)) form.setMore(true)
    const port = form.d.ports.find((p) => Number(p.host) === why.port) ?? form.d.ports[0]
    const mount = form.d.mounts[0]
    form.focus(why.fix === "ports" && port ? `${port.id}-host` : why.fix === "storage" && mount ? `${mount.id}-from` : ["name", "network", "command"].includes(why.fix) ? why.fix : "image")
  }
  const onPort = () => {
    if (!sent || !why?.free) return
    const ports = sent.ports.map((p) => (Number(p.host) === why.port ? { ...p, host: String(why.free) } : p))
    form.set({ ports })
    void send({ ...sent, ports })
  }

  if (!shown) return null
  if (goes) return <Running name={run?.name ?? form.name} image={form.d.image.trim()} run={run} busy={busy} onStop={() => void cancel()} />
  if (why?.fix === "locked") return <UnlockRun why={why} onBack={() => setStep({ at: "form" })} onUnlocked={again} />
  if (why) return <FailedRun why={why} busy={busy} onBack={() => void back()} onPort={onPort} onAgain={again} onOpen={() => navigate(containerPath(run?.name ?? form.name), { replace: true })} />
  return <RunFormView form={form} like={like?.name} choice={choice} onCompose={onCompose} onRun={(d) => void send(d)} onClose={onClose} />
}
