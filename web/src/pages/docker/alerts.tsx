// Docker > Alerts: what is wrong now, and what was.

import * as React from "react"
import { SlidersHorizontalIcon } from "lucide-react"

import { useNow } from "@/components/aws-bits"
import { Failed, Nothing, PageHeader, Reading, Section, ShowRest } from "@/components/page"
import { State, Why } from "@/components/state"
import { Button } from "@/components/ui/button"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { clock } from "@/lib/chart"
import { live } from "@/lib/docker"
import { alertPath, lasted, quietText, snoozeText, stateOf, wakeWord, type AlertList, type DockerAlert } from "@/lib/docker-alerts"
import { sentence, timeAgo } from "@/lib/format"
import { Link, rowLink } from "@/lib/router"
import { useDocker, type Docker } from "@/lib/use-docker"
import { useAlerts, useAlertSettings } from "@/lib/use-docker-alerts"
import { Fix, SnoozeMenu, wake } from "@/pages/docker/alert-actions"
import { TellingDialog } from "@/pages/docker/alert-telling"
import { DockerPage } from "@/pages/docker/bits"
import { useContainerActions, type ContainerActions } from "@/pages/docker/container-actions"

// How many that are over show at first, and at most: the terminal has all.
const few = 15
const most = 200

export function DockerAlertsPage() {
  const v = useDocker()
  const [all, setAll] = React.useState(false)
  const first = useAlerts()
  const more = useAlerts(all ? most : undefined)
  const list = more.data ? more : first
  const settings = useAlertSettings()
  const { act, dialogs } = useContainerActions(v.containers)
  const [asking, setAsking] = React.useState(false)
  return (
    <DockerPage
      v={v}
      what="the alerts"
      header={
        <PageHeader
          title="Alerts"
          summary={quietText(settings.data)}
          actions={
            <Button variant="outline" onClick={() => setAsking(true)}>
              <SlidersHorizontalIcon data-icon="inline-start" />
              What to tell me
            </Button>
          }
        />
      }
    >
      {list.data ? (
        <Lists v={v} act={act} list={list.data} all={all && !!more.data} onAll={() => setAll(true)} />
      ) : list.error ? (
        <Failed title="Could not read the alerts" error={list.error} onRetry={() => void list.refresh()} />
      ) : (
        <Reading what="the alerts" />
      )}
      {dialogs}
      <TellingDialog settings={settings} open={asking} onOpenChange={setAsking} />
    </DockerPage>
  )
}

function Lists({ v, act, list, all, onAll }: { v: Docker; act: ContainerActions; list: AlertList; all: boolean; onAll: () => void }) {
  const at = v.place
  const now = useNow()
  const loud = list.open.filter((a) => !a.snoozed)
  const quiet = list.open.filter((a) => a.snoozed)
  const ended = all ? list.ended : list.ended.slice(0, few)
  const older = Math.min(list.ended_total, most) - ended.length
  return (
    <>
      <Section title="Now" plain>
        {loud.length > 0 ? (
          <Table aria-label="Alerts now">
            <TableHeader className="max-sm:sr-only">
              <TableRow>
                <TableHead className="hidden w-32 sm:table-cell">State</TableHead>
                <TableHead>What</TableHead>
                <TableHead className="hidden md:table-cell">Since</TableHead>
                <TableHead className="hidden w-0 sm:table-cell">
                  <span className="sr-only">Actions</span>
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {loud.map((a) => (
                <OpenRow key={a.id} v={v} act={act} a={a} now={now} />
              ))}
            </TableBody>
          </Table>
        ) : (
          <Nothing>{v.health === "stopped" ? "No alerts while Docker is turned off" : quiet.length > 0 ? "Nothing else needs a look" : live(v) ? "Nothing needs a look" : "Nothing yet"}</Nothing>
        )}
        {!live(v) && (v.health !== "stopped" || list.waiting > 0) && (
          <p className="text-muted-foreground">
            Alerts about {v.place ? `the containers of ${v.place}` : "containers"} are paused until Docker {v.health === "stopped" ? "runs" : "answers"} again.{list.waiting > 0 && ` ${list.waiting} from before ${list.waiting === 1 ? "is" : "are"} waiting.`}
          </p>
        )}
      </Section>

      {quiet.length > 0 && (
        <Section title="Snoozed" plain>
          <Table aria-label="Snoozed alerts" className="border-t">
            <TableBody>
              {quiet.map((a) => (
                <TableRow key={a.id} {...rowLink(alertPath(a.id, at))}>
                  <TableCell className="whitespace-normal">
                    <AlertLink at={at} a={a} />
                    <span className="block text-xs text-muted-foreground">{snoozeText(a, now)}</span>
                  </TableCell>
                  <TableCell className="w-0">
                    <Button variant="outline" size="sm" aria-label={`${wakeWord(a)}: ${a.title}`} onClick={() => wake(at, a)}>
                      {wakeWord(a)}
                    </Button>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </Section>
      )}

      <Section title="Earlier" plain>
        {ended.length > 0 ? (
          <Table aria-label="Earlier alerts">
            <TableHeader>
              <TableRow>
                <TableHead>What</TableHead>
                <TableHead className="hidden sm:table-cell">When</TableHead>
                <TableHead className="text-right">Lasted</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {ended.map((a) => (
                <TableRow key={a.id} {...rowLink(alertPath(a.id, at))}>
                  <TableCell className="align-top whitespace-normal">
                    <AlertLink at={at} a={a} />
                    <Why text={a.body} />
                    <span className="mt-0.5 block text-xs text-muted-foreground sm:hidden">{sentence(clock(Date.parse(a.at), now))}</span>
                  </TableCell>
                  <TableCell className="hidden align-top text-muted-foreground sm:table-cell">{sentence(clock(Date.parse(a.at), now))}</TableCell>
                  <TableCell className="text-right align-top text-muted-foreground">{lasted(a)}</TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        ) : (
          <Nothing>Alerts that are over stay here for a year</Nothing>
        )}
      </Section>
      {!all && <ShowRest rest={older} what="from earlier" onShow={onAll} />}
    </>
  )
}

const AlertLink = ({ at, a }: { at: string; a: DockerAlert }) => (
  <Link href={alertPath(a.id, at)} className="font-medium underline-offset-4 wrap-anywhere hover:underline">
    {a.title}
  </Link>
)

function OpenRow({ v, act, a, now }: { v: Docker; act: ContainerActions; a: DockerAlert; now: number }) {
  const at = v.place
  const s = stateOf(a)
  const state = <State tone={s.tone}>{s.word}</State>
  const since = timeAgo(a.at, now)
  const actions = (
    <>
      <Fix v={v} act={act} fix={a.fix} />
      <SnoozeMenu a={a} small />
    </>
  )
  return (
    <TableRow {...rowLink(alertPath(a.id, at))}>
      <TableCell className="hidden align-top sm:table-cell">{state}</TableCell>
      <TableCell className="align-top whitespace-normal">
        <span className="mb-0.5 block sm:hidden">{state}</span>
        <AlertLink at={at} a={a} />
        <Why text={a.body} />
        <span className="mt-0.5 block text-xs text-muted-foreground md:hidden">{since}</span>
        <div className="mt-2 flex flex-wrap items-center gap-2 empty:hidden sm:hidden">{actions}</div>
      </TableCell>
      <TableCell className="hidden align-top text-muted-foreground md:table-cell">{since}</TableCell>
      <TableCell className="hidden py-1.5 align-top sm:table-cell">
        <div className="flex items-center justify-end gap-1">{actions}</div>
      </TableCell>
    </TableRow>
  )
}
