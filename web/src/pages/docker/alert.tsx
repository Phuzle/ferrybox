// Docker > Alerts > one: told as a short story. What is certain and what is
// a guess never stand in the same list.

import * as React from "react"

import { useNow } from "@/components/aws-bits"
import { LineChart } from "@/components/line-chart"
import { Failed, Field, Nothing, PageHeader, Reading, Section } from "@/components/page"
import { State } from "@/components/state"
import { Button } from "@/components/ui/button"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { ApiError } from "@/lib/api"
import { clock } from "@/lib/chart"
import { size } from "@/lib/docker"
import { alertsPath, chartOf, growthText, possiblyText, snoozeText, stateOf, wakeWord, whenText, type AlertChart, type AlertDetail, type AlertStep, type AlertTodo } from "@/lib/docker-alerts"
import { containerPath } from "@/lib/docker-api"
import { atPlace } from "@/lib/docker-place"
import { sentence } from "@/lib/format"
import { Link } from "@/lib/router"
import { visibleText } from "@/lib/untrusted"
import { useDocker, type Docker } from "@/lib/use-docker"
import { useAlert } from "@/lib/use-docker-alerts"
import { CopyButton } from "@/pages/aws-databases"
import { Fix, SnoozeMenu, wake } from "@/pages/docker/alert-actions"
import { DockerPage, quietLink } from "@/pages/docker/bits"
import { useContainerActions, type ContainerActions } from "@/pages/docker/container-actions"

export function DockerAlertPage({ id }: { id: string }) {
  const v = useDocker()
  const q = useAlert(id)
  const now = useNow()
  const { act, dialogs } = useContainerActions(v.containers)
  const a = q.data
  if (!a) {
    const none = q.error instanceof ApiError && q.error.status === 404
    return (
      <DockerPage v={v} what="the alert" header={<PageHeader title="What happened" />}>
        {none ? (
          <Nothing>
            This alert is not here any more.{" "}
            <Link href={atPlace(v.place, alertsPath)} className={quietLink}>
              See all alerts
            </Link>
          </Nothing>
        ) : q.error ? (
          <Failed title="Could not read the alert" error={q.error} onRetry={() => void q.refresh()} />
        ) : (
          <Reading what="the alert" />
        )}
      </DockerPage>
    )
  }
  const s = stateOf(a)
  const snoozed = snoozeText(a, now)
  // The line at the top of the page says it while Docker does not answer.
  const said = a.kind === "connection" && !a.ended ? "" : a.waiting ? "It is about a container, so it is paused until Docker answers again." : a.body
  return (
    <DockerPage
      v={v}
      what="the alert"
      header={
        <PageHeader
          title={a.title}
          badges={<State tone={s.tone}>{s.word}</State>}
          summary={
            <>
              {whenText(a, now)}. {said}
              {snoozed && ` ${a.snoozed?.until ? `Snoozed ${snoozed.toLowerCase()}` : snoozed}.`}
            </>
          }
          actions={
            <>
              {a.snoozed ? (
                <Button variant="outline" onClick={() => wake(v.place, a)}>
                  {wakeWord(a)}
                </Button>
              ) : (
                <SnoozeMenu a={a} />
              )}
              <Fix v={v} act={act} fix={a.fix} main />
            </>
          }
        />
      }
    >
      <Story v={v} act={act} a={a} now={now} />
      {dialogs}
    </DockerPage>
  )
}

function Story({ v, act, a, now }: { v: Docker; act: ContainerActions; a: AlertDetail; now: number }) {
  const killed = a.killed.length > 0
  const growing = a.growing.length > 0
  return (
    <>
      {a.chart && <Chart chart={a.chart} />}
      <Section title="What happened" plain>
        <Steps steps={a.steps} now={now} />
      </Section>
      {(growing || killed) && (
        <div className={growing && killed ? "grid gap-x-12 gap-y-6 lg:grid-cols-2" : "contents"}>
          {growing && <Growing v={v} list={a.growing} />}
          {killed && <Killed v={v} a={a} />}
        </div>
      )}
      {a.kernel === "unread" && <p className="max-w-3xl text-muted-foreground">ferrybox could not read the kernel's own log, so it does not know what else was ended, or why.</p>}
      {a.output && (
        <Section title={a.output.title} plain>
          <pre tabIndex={0} aria-label={a.output.title} className="max-h-96 min-w-0 overflow-auto rounded-md bg-muted p-3 font-mono text-xs leading-relaxed outline-none focus-visible:ring-2 focus-visible:ring-ring">
            {a.output.text}
          </pre>
        </Section>
      )}
      {a.facts.length > 0 && (
        <Section title="In short">
          {a.facts.map((f) => (
            <Field key={f.label} label={f.label}>
              <span className="block max-w-2xl wrap-anywhere">{f.text}</span>
            </Field>
          ))}
        </Section>
      )}
      <WhatToDo v={v} act={act} todo={a.todo} />
    </>
  )
}

function Chart({ chart }: { chart: AlertChart }) {
  const { title, ...c } = React.useMemo(() => chartOf(chart), [chart])
  return (
    <Section title={title} plain>
      <LineChart {...c} label={title} bottom={0} points={240} gap="Not measured" />
    </Section>
  )
}

// A container's name, with a link while there is one.
function ContainerName({ v, name }: { v: Docker; name: string }) {
  if (!v.containers.some((c) => c.name === name)) return <span className="font-medium wrap-anywhere text-foreground">{name}</span>
  return (
    <Link href={containerPath(name, v.place)} className="font-medium wrap-anywhere text-foreground underline-offset-4 hover:underline">
      {name}
    </Link>
  )
}

function Growing({ v, list }: { v: Docker; list: AlertDetail["growing"] }) {
  return (
    <Section title="What was growing" plain>
      <p className="max-w-3xl text-muted-foreground">Measured before it happened. That makes it a likely reason, not a certain one.</p>
      <Table aria-label="What was growing">
        <TableHeader>
          <TableRow>
            <TableHead>Container</TableHead>
            <TableHead className="text-right">Memory</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {list.map((g) => {
            const t = growthText(g)
            return (
              <TableRow key={g.container}>
                <TableCell className="align-top whitespace-normal">
                  <ContainerName v={v} name={g.container} />
                  <span className="block text-xs text-muted-foreground">{t.limit}</span>
                </TableCell>
                <TableCell className="text-right align-top whitespace-normal tabular-nums">
                  {t.amount}
                  <span className="block text-xs text-muted-foreground">{t.time}</span>
                </TableCell>
              </TableRow>
            )
          })}
        </TableBody>
      </Table>
    </Section>
  )
}

const fewKilled = 8

function Killed({ v, a }: { v: Docker; a: AlertDetail }) {
  const [all, setAll] = React.useState(false)
  const shown = all ? a.killed : a.killed.slice(0, fewKilled)
  return (
    <Section title="Ended by the kernel" plain>
      <p className="max-w-3xl text-muted-foreground">This is certain: it is in the kernel's own log.</p>
      <Table aria-label="Ended by the kernel">
        <TableHeader>
          <TableRow>
            <TableHead>Container</TableHead>
            <TableHead>Process</TableHead>
            <TableHead className="text-right">Used</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {shown.map((k) => (
            <TableRow key={`${k.pid} ${k.at}`}>
              <TableCell className="align-top whitespace-normal">
                {k.container ? <ContainerName v={v} name={k.container} /> : "None"}
                {k.gone && <span className="block text-xs text-muted-foreground">Removed since</span>}
              </TableCell>
              <TableCell className="align-top whitespace-normal text-muted-foreground">
                <span className="wrap-anywhere">{visibleText(k.process)}</span>
              </TableCell>
              <TableCell className="text-right align-top tabular-nums">{size(k.memory)}</TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
      {a.killed.length > shown.length && <More rest={a.killed.length - shown.length} onShow={() => setAll(true)} />}
      {a.possibly.length > 0 && (
        <div className="max-w-3xl text-muted-foreground">
          <p className="text-foreground">Possibly also because of this</p>
          <ul>
            {a.possibly.map((p) => (
              <li key={p.container}>
                <ContainerName v={v} name={p.container} /> {possiblyText(p)}
              </li>
            ))}
          </ul>
        </div>
      )}
    </Section>
  )
}

const More = ({ rest, onShow }: { rest: number; onShow: () => void }) => (
  <Button variant="ghost" size="sm" className="self-start text-muted-foreground" onClick={onShow}>
    Show {rest} more
  </Button>
)

// Steps is a story in order: when, and what. A guess says that it is one.
function Steps({ steps, now }: { steps: AlertStep[]; now: number }) {
  return (
    <ol className="flex flex-col border-t">
      {steps.map((e, i) => (
        <li key={i} className="flex flex-col gap-x-6 border-b py-2.5 sm:flex-row">
          <time dateTime={e.at} className="w-36 shrink-0 text-muted-foreground tabular-nums">
            {sentence(clock(Date.parse(e.at), now))}
          </time>
          <span className={e.guess ? "min-w-0 wrap-anywhere text-muted-foreground" : "min-w-0 wrap-anywhere"}>{e.text}</span>
        </li>
      ))}
    </ol>
  )
}

const fewTodo = 4

function WhatToDo({ v, act, todo }: { v: Docker; act: ContainerActions; todo: AlertTodo[] }) {
  const [all, setAll] = React.useState(false)
  // The line at the top of the page has the repair already.
  const list = v.health !== "healthy" ? todo.filter((t) => t.fix?.do !== "repair") : todo
  if (list.length === 0) return null
  const shown = all || list.length <= fewTodo + 1 ? list : list.slice(0, fewTodo)
  return (
    <Section title="What to do" plain>
      <ul className="flex flex-col border-t">
        {shown.map((t) => (
          <li key={t.text} className="flex flex-wrap items-center justify-between gap-x-6 gap-y-2 border-b py-2.5">
            <div className="min-w-0 flex-1 basis-56">
              <div className="wrap-anywhere">{t.text}</div>
              {t.why && <div className="text-xs text-muted-foreground">{t.why}</div>}
              {t.command && (
                <div className="mt-1 flex items-center gap-1">
                  <code className="min-w-0 font-mono text-xs wrap-anywhere">{t.command}</code>
                  <CopyButton text={t.command} label={`Copy the command: ${t.text}`} what="the command" />
                </div>
              )}
            </div>
            <Fix v={v} act={act} fix={t.fix} />
          </li>
        ))}
      </ul>
      {list.length > shown.length && <More rest={list.length - shown.length} onShow={() => setAll(true)} />}
    </Section>
  )
}
