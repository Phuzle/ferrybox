// What happened (/docker/alerts/:id): one alert told as a short story. What
// is certain and what is a guess never stand in the same list.

import * as React from "react"

import { LineChart } from "@/components/line-chart"
import { Field, Nothing, PageHeader, Section } from "@/components/page"
import { State } from "@/components/state"
import { Button } from "@/components/ui/button"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { containerHref, Fix, SnoozeMenu, snoozeText } from "@/docker/alert-actions"
import { AskClaude } from "@/docker/alert-ask"
import { alertsNow, connectionID, snoozed } from "@/docker/alert-store"
import { stories, type Step, type Story, type Todo } from "@/docker/alert-stories"
import { DockerPage, size } from "@/docker/bits"
import { suggest } from "@/docker/container-limits"
import { GB, now, type DockerAlert } from "@/docker/data"
import { live, useDocker } from "@/docker/store"
import { clock } from "@/lib/chart"
import { formatUptime, sentence, timeAgo } from "@/lib/format"
import { Link } from "@/lib/router"

export function IncidentPage({ id }: { id: string }) {
  const s = useDocker()
  const naps = snoozed.use()
  if (s.demo === "loading") return <DockerPage what="the alert" header={<PageHeader title="What happened" />}>{null}</DockerPage>
  const { open, ended } = alertsNow(s)
  const a = [...open, ...ended].find((x) => x.id === id)
  const waits = !a && !live(s) && s.demo !== "stopped" && s.alerts.some((x) => x.id === id)
  if (!a) {
    return (
      <DockerPage what="the alert" header={<PageHeader title="What happened" />}>
        <Nothing>
          {waits ? "This alert is about a container, so it is paused until Docker answers again." : "This alert is not here any more."}{" "}
          <Link href="/docker/alerts" className="text-foreground underline underline-offset-4">
            See all alerts
          </Link>
        </Nothing>
      </DockerPage>
    )
  }
  const story = a.id === connectionID ? connectionStory(a, s.demo === "fault") : stories[a.id]
  const when = a.ended ? `${clock(a.at, now)}, for ${formatUptime((a.ended - a.at) / 1000)}` : `started ${timeAgo(new Date(a.at).toISOString())}`
  const nap = naps[a.id]
  return (
    <DockerPage
      what="the alert"
      header={
        <PageHeader
          title={a.title}
          badges={a.ended ? <State tone="idle">Over</State> : <State tone={a.tone}>{a.tone === "bad" ? "Urgent" : "Needs a look"}</State>}
          summary={
            <>
              {sentence(when)}. {story?.lead ?? a.body}
              {nap && ` Snoozed: ${snoozeText(nap, a).toLowerCase()}.`}
            </>
          }
          actions={
            <>
              {story && <AskClaude title={a.title} when={when} evidence={story.evidence} />}
              {!nap && <SnoozeMenu a={a} />}
              <Fix a={a} main />
            </>
          }
        />
      }
    >
      {story ? <StoryParts story={story} /> : <Nothing>No more is known about this one</Nothing>}
    </DockerPage>
  )
}

function connectionStory(a: DockerAlert, fault: boolean): Story {
  return {
    steps: [
      { at: a.at - 30_000, text: "Docker stops answering. ferrybox asks again every 5 seconds" },
      { at: a.at, text: fault ? "Its virtual machine answers, but Docker inside it does not. ferrybox sends this alert" : "Still no answer, but Docker runs. ferrybox sends this alert" },
    ],
    facts: fault
      ? [
          ["What broke", "Docker itself. Connecting again will not help."],
          ["What still runs", "Nobody can tell until Docker answers."],
        ]
      : [
          ["What broke", "Only the connection from this Mac to Docker."],
          ["What still runs", "All containers. Apps on this Mac can't reach them for now."],
        ],
    todo: [],
    evidence: fault
      ? `ping /var/run/docker.sock: no answer in 2 s (6 times in 30 s)
docker ps inside the virtual machine: no answer`
      : `ping /var/run/docker.sock: no answer in 2 s (6 times in 30 s)
docker ps inside the virtual machine: answers
colima status: running`,
  }
}

function StoryParts({ story }: { story: Story }) {
  const { chart, growing, ended, possibly } = story
  return (
    <>
      {chart && (
        <Section title={chart.title} note={chart.note} plain>
          <LineChart
            values={chart.values}
            from={chart.from}
            to={chart.to}
            now={now}
            label={chart.label}
            format={(v) => (chart.unit === "GB" ? `${v.toFixed(1)} GB` : `${Math.round(v)} MB`)}
            tick={(v) => `${v} ${chart.unit}`}
            level={chart.level ? { value: chart.level, label: `${chart.level} ${chart.unit}` } : undefined}
            bottom={0}
          />
        </Section>
      )}
      <Section title="What happened" plain>
        <Steps steps={story.steps} />
      </Section>
      {(growing || ended) && (
        <div className={growing && ended ? "grid gap-x-12 gap-y-6 lg:grid-cols-2" : "contents"}>
          {growing && (
            <Section title="What was growing" plain>
              <p className="max-w-3xl text-muted-foreground">{growing.sure}</p>
              <Table aria-label="What was growing">
                <TableHeader>
                  <TableRow>
                    <TableHead>Container</TableHead>
                    <TableHead className="text-right">Memory</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {growing.list.map((g) => (
                    <TableRow key={g.container}>
                      <TableCell className="align-top whitespace-normal">
                        <ContainerLink name={g.container} />
                        <span className="block text-xs text-muted-foreground">{g.note}</span>
                      </TableCell>
                      <TableCell className="text-right align-top whitespace-normal">
                        {g.from} to {g.to}
                        <span className="block text-xs text-muted-foreground">in {g.over}</span>
                      </TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            </Section>
          )}
          {ended && (
            <Section title="Ended by the kernel" plain>
              <p className="max-w-3xl text-muted-foreground">{ended.proof}</p>
              <Table aria-label="Ended by the kernel">
                <TableHeader>
                  <TableRow>
                    <TableHead>Container</TableHead>
                    <TableHead>Process</TableHead>
                    <TableHead className="text-right">Used</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {ended.list.map((e) => (
                    <TableRow key={e.container}>
                      <TableCell className="whitespace-normal">
                        {e.gone ? e.container : <ContainerLink name={e.container} />}
                        {e.gone && <span className="block text-xs text-muted-foreground">Removed since</span>}
                      </TableCell>
                      <TableCell className="text-muted-foreground">{e.process}</TableCell>
                      <TableCell className="text-right">{e.freed}</TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
              {possibly && (
                <p className="max-w-3xl text-muted-foreground">
                  <span className="text-foreground">Possibly also:</span> <ContainerLink name={possibly.container} /> {possibly.text}
                </p>
              )}
            </Section>
          )}
        </div>
      )}
      {story.output && (
        <Section title={story.output.title} plain>
          <pre tabIndex={0} aria-label={story.output.title} className="min-w-0 overflow-x-auto rounded-md bg-muted p-3 font-mono text-xs leading-relaxed outline-none focus-visible:ring-2 focus-visible:ring-ring">
            {story.output.text}
          </pre>
        </Section>
      )}
      {story.facts && (
        <Section title="In short">
          {story.facts.map(([label, text]) => (
            <Field key={label} label={label}>
              <span className="block max-w-2xl">{text}</span>
            </Field>
          ))}
        </Section>
      )}
      {(story.limits || story.todo.length > 0) && <WhatToDo story={story} />}
    </>
  )
}

const ContainerLink = ({ name }: { name: string }) => (
  <Link href={containerHref(name)} className="font-medium text-foreground underline-offset-4 wrap-anywhere hover:underline">
    {name}
  </Link>
)

// Steps is a story in order: when, and what. A guess says that it is one.
export function Steps({ steps }: { steps: Step[] }) {
  return (
    <ol className="flex flex-col border-t">
      {steps.map((e) => (
        <li key={`${e.at}${e.text}`} className="flex flex-col gap-x-6 border-b py-2.5 sm:flex-row">
          <span className="w-36 shrink-0 text-muted-foreground tabular-nums">{sentence(clock(e.at, now))}</span>
          <span className={e.guess ? "text-muted-foreground" : undefined}>{e.text}</span>
        </li>
      ))}
    </ol>
  )
}

function WhatToDo({ story }: { story: Story }) {
  const s = useDocker()
  const [all, setAll] = React.useState(false)
  const without = s.containers.filter((c) => !c.memLimit && c.memPeak > 0.5 * GB).sort((a, b) => b.memPeak - a.memPeak)
  const shown = all ? without : without.slice(0, 3)
  const limits: Todo[] = story.limits ? shown.map((c) => ({ text: `Limit ${c.name} to ${size(suggest(c).mem)}`, why: `It has no limit. The most it used in 30 days is ${size(c.memPeak)}.`, go: { label: "Set a limit", href: `${containerHref(c.name)}?limits=1` } })) : []
  const todo = [...limits, ...story.todo]
  return (
    <Section title="What to do" plain>
      <ul className="flex flex-col border-t">
        {story.limits && !without.length && <li className="border-b py-3 text-muted-foreground">Every large container has a limit now</li>}
        {todo.map((t) => (
          <li key={t.text} className="flex flex-wrap items-center justify-between gap-x-6 gap-y-2 border-b py-2.5">
            <div className="min-w-0 flex-1 basis-56">
              <div className="wrap-anywhere">{t.text}</div>
              {t.why && <div className="text-xs text-muted-foreground">{t.why}</div>}
            </div>
            {t.go && (
              <Button variant="outline" size="sm" asChild>
                <Link href={t.go.href} aria-label={`${t.go.label}: ${t.text}`}>
                  {t.go.label}
                </Link>
              </Button>
            )}
          </li>
        ))}
      </ul>
      {story.limits && without.length > shown.length && (
        <Button variant="ghost" size="sm" className="self-start text-muted-foreground" onClick={() => setAll(true)}>
          Show {without.length - shown.length} more without a limit
        </Button>
      )}
    </Section>
  )
}
