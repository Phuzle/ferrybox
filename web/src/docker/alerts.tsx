// Alerts (/docker/alerts): what is wrong now, and what was.

import * as React from "react"
import { SlidersHorizontalIcon } from "lucide-react"
import { toast } from "sonner"

import { Nothing, PageHeader, Section } from "@/components/page"
import { State, Why } from "@/components/state"
import { Button } from "@/components/ui/button"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { alertHref, Fix, SnoozeMenu, snoozeText } from "@/docker/alert-actions"
import { alertsNow, snoozed, telling, wake } from "@/docker/alert-store"
import { TellingDialog } from "@/docker/alert-telling"
import { DockerPage } from "@/docker/bits"
import { now, type DockerAlert } from "@/docker/data"
import { useDocker } from "@/docker/store"
import { clock } from "@/lib/chart"
import { formatUptime, plural, sentence, timeAgo } from "@/lib/format"
import { Link, rowLink } from "@/lib/router"

export function AlertsPage() {
  const s = useDocker()
  const naps = snoozed.use()
  const tell = telling.use()
  const [asking, setAsking] = React.useState(false)
  const { open, ended, waiting } = alertsNow(s)
  const loud = open.filter((a) => !naps[a.id])
  const quiet = open.filter((a) => naps[a.id])
  return (
    <DockerPage
      what="the alerts"
      header={
        <PageHeader
          title="Alerts"
          summary={tell.quiet ? `Quiet from ${tell.from} to ${tell.to}${tell.urgent ? ", except for urgent ones" : ""}.` : undefined}
          actions={
            <Button variant="outline" onClick={() => setAsking(true)}>
              <SlidersHorizontalIcon data-icon="inline-start" />
              What to tell me
            </Button>
          }
        />
      }
    >
      <Section title="Now" plain>
        {loud.length ? (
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
                <OpenRow key={a.id} a={a} />
              ))}
            </TableBody>
          </Table>
        ) : (
          <Nothing>{s.demo === "stopped" ? "No alerts while Docker is turned off" : quiet.length ? "Nothing else needs a look" : "Nothing needs a look"}</Nothing>
        )}
        {waiting > 0 && <p className="text-muted-foreground">Alerts about containers are paused until Docker answers again. {waiting} from before are waiting.</p>}
        {waiting === 0 && (s.demo === "unreachable" || s.demo === "fault") && <p className="text-muted-foreground">Alerts about containers are paused until Docker answers again.</p>}
      </Section>

      {quiet.length > 0 && (
        <Section title="Snoozed" plain>
          <Table aria-label="Snoozed alerts" className="border-t">
            <TableBody>
              {quiet.map((a) => (
                <TableRow key={a.id} {...rowLink(alertHref(a.id))}>
                  <TableCell className="whitespace-normal">
                    <AlertLink a={a} />
                    <span className="block text-xs text-muted-foreground">{snoozeText(naps[a.id], a)}</span>
                  </TableCell>
                  <TableCell className="w-0">
                    <Button
                      variant="outline"
                      size="sm"
                      aria-label={`Show again: ${a.title}`}
                      onClick={() => {
                        wake(a.id)
                        toast.success("No longer snoozed", { description: a.title })
                      }}
                    >
                      Show again
                    </Button>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </Section>
      )}

      <Section title="Earlier" plain>
        {ended.length ? (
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
                <TableRow key={a.id} {...rowLink(alertHref(a.id))}>
                  <TableCell className="align-top whitespace-normal">
                    <AlertLink a={a} />
                    <Why text={a.body} />
                    <span className="mt-0.5 block text-xs text-muted-foreground sm:hidden">{sentence(clock(a.at, now))}</span>
                  </TableCell>
                  <TableCell className="hidden align-top text-muted-foreground sm:table-cell">{sentence(clock(a.at, now))}</TableCell>
                  <TableCell className="text-right align-top text-muted-foreground">{formatUptime((a.ended! - a.at) / 1000)}</TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        ) : (
          <Nothing>Alerts that are over stay here for {plural(90, "day")}</Nothing>
        )}
      </Section>
      <TellingDialog open={asking} onOpenChange={setAsking} />
    </DockerPage>
  )
}

const AlertLink = ({ a }: { a: DockerAlert }) => (
  <Link href={alertHref(a.id)} className="font-medium underline-offset-4 wrap-anywhere hover:underline">
    {a.title}
  </Link>
)

function OpenRow({ a }: { a: DockerAlert }) {
  const state = <State tone={a.tone}>{a.tone === "bad" ? "Urgent" : "Needs a look"}</State>
  const since = timeAgo(new Date(a.at).toISOString())
  return (
    <TableRow {...rowLink(alertHref(a.id))}>
      <TableCell className="hidden align-top sm:table-cell">{state}</TableCell>
      <TableCell className="align-top whitespace-normal">
        <span className="mb-0.5 block sm:hidden">{state}</span>
        <AlertLink a={a} />
        <Why text={a.body} />
        <span className="mt-0.5 block text-xs text-muted-foreground md:hidden">{since}</span>
        <div className="mt-2 flex flex-wrap items-center gap-2 empty:hidden sm:hidden">
          <Fix a={a} />
          <SnoozeMenu a={a} size="sm" />
        </div>
      </TableCell>
      <TableCell className="hidden align-top text-muted-foreground md:table-cell">{since}</TableCell>
      <TableCell className="hidden py-1.5 align-top sm:table-cell">
        <div className="flex items-center justify-end gap-1">
          <Fix a={a} />
          <SnoozeMenu a={a} size="sm" />
        </div>
      </TableCell>
    </TableRow>
  )
}
