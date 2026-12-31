import { LineChart } from "@/components/line-chart"
import { EmptyPage, Learn, LearnMore } from "@/components/learn"
import { Facts, Failed, Nothing, PageHeader, Reading, Section } from "@/components/page"
import { State } from "@/components/state"
import { Button } from "@/components/ui/button"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { routeMissing } from "@/lib/aws-databases"
import { forecastText, historyKeys, signedBytes, storageDays, type StorageHistory } from "@/lib/history"
import { Link, rowLink } from "@/lib/router"
import { appPath, appsPath, formatBytes } from "@/lib/sync"
import { useQuery } from "@/lib/use-query"

const GB = 1e9
const shownDays = 90

const about = (
  <>
    What your backups use on this Mac, and how long there is room for more. <LearnMore slug="sync/storage" what="storage" />
  </>
)

// SyncStoragePage (/sync/storage) is what the backups use, how fast that
// grows, and when this Mac's disk is full.
export function SyncStoragePage() {
  const q = useQuery<StorageHistory>(historyKeys.storage(shownDays), { pollMs: 5 * 60_000 })
  const s = q.data
  if (!s)
    return (
      <>
        <PageHeader title="Storage" summary={about} />
        {routeMissing(q.error) ? (
          <Nothing>This ferrybox does not keep sizes yet: upgrade it first</Nothing>
        ) : q.error ? (
          <Failed title="Could not read the sizes" error={q.error} onRetry={() => void q.refresh()} />
        ) : (
          <Reading what="the sizes" />
        )}
      </>
    )
  if (s.apps.length === 0)
    return (
      <>
        <PageHeader title="Storage" summary={about} />
        {q.error && <Failed title="This may be out of date" error={q.error} />}
        <EmptyPage
          illustration="storage"
          title="No backup takes space yet"
          text={`This Mac has ${s.now.freeBytes === null ? "room" : `${formatBytes(s.now.freeBytes)} free`}. With the first backup you see here what each app uses and how fast it grows.`}
          steps={["The same data is stored once, however many backups have it.", "Each job says how many snapshots to keep.", `Backups stop at ${formatBytes(s.now.floorBytes)} free, so that this disk never fills up.`]}
          action={
            <Button asChild>
              <Link href={appsPath}>Open Backups</Link>
            </Button>
          }
          guide="sync/storage"
        />
      </>
    )
  const f = forecastText(s.forecast)
  const chart = storageDays(s.points)
  return (
    <>
      <PageHeader title="Storage" badges={s.apps.length > 0 && <State tone={f.tone}>{f.words}</State>} summary={about} />
      {q.error && <Failed title="This may be out of date" error={q.error} />}
      <Facts
        items={[
          ["Backups", formatBytes(s.now.bytes)],
          ["Free on this Mac", s.now.freeBytes === null ? "Not known" : formatBytes(s.now.freeBytes)],
          ["Growing by", s.forecast.perDay === null ? "Not enough data yet" : s.forecast.state === "steady" ? "Almost nothing" : `${formatBytes(s.forecast.perDay * 30)} a month`],
          ["Backups stop at", `${formatBytes(s.now.floorBytes)} free${f.date ? `, around ${f.date}` : ""}`],
        ]}
      />
      <Section title="Size on disk" note={`Last ${shownDays} days`} plain>
        <LineChart
          values={chart.values.map((v) => (v === null ? null : v / GB))}
          from={chart.from}
          to={chart.to}
          format={(v) => formatBytes(v * GB)}
          label="Size of all backups, in GB"
          empty="Not enough data yet. The size is kept once a day."
        />
      </Section>
      <Section title="Apps" plain>
          <Table aria-label="Apps by size">
            <TableHeader>
              <TableRow>
                <TableHead>Name</TableHead>
                <TableHead className="text-right">On disk</TableHead>
                <TableHead className="hidden text-right sm:table-cell">Of all</TableHead>
                <TableHead className="text-right">In 30 days</TableHead>
                <TableHead className="hidden text-right sm:table-cell">A day</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {s.apps.map((a) => (
                <TableRow key={a.app} {...rowLink(appPath(a.app))}>
                  <TableCell>
                    <Link href={appPath(a.app)} className="font-medium underline-offset-4 hover:underline">
                      {a.app}
                    </Link>
                  </TableCell>
                  <TableCell className="text-right">{formatBytes(a.bytes)}</TableCell>
                  <TableCell className="hidden text-right text-muted-foreground sm:table-cell">{share(a.bytes, s.now.bytes)}</TableCell>
                  <TableCell className="text-right">{a.change30 === null ? <NotYet /> : signedBytes(a.change30)}</TableCell>
                  <TableCell className="hidden text-right text-muted-foreground sm:table-cell">{a.perDay === null ? <NotYet /> : signedBytes(a.perDay)}</TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
      </Section>
      <Learn page="storage" count={s.apps.length} />
    </>
  )
}

const NotYet = () => <span className="text-muted-foreground">Not known yet</span>

function share(part: number, all: number): string {
  if (all <= 0) return ""
  const p = (100 * part) / all
  return p > 0 && p < 1 ? "under 1%" : `${Math.min(100, Math.round(p))}%`
}
