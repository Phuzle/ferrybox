import * as React from "react"
import { ArchiveRestoreIcon, ChevronRightIcon, ChevronsLeftIcon, PlayIcon, SquareIcon } from "lucide-react"

import { EmptyPage, Learn, LearnMore } from "@/components/learn"
import { Details, Facts, Failed, Nothing, PageHeader, Reading, Section, ShowRest } from "@/components/page"
import { State } from "@/components/state"
import { NotHere, When } from "@/components/sync-bits"
import { Button } from "@/components/ui/button"
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdown-menu"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { UntrustedText } from "@/components/untrusted-text"
import { runAction } from "@/lib/actions"
import { elapsed } from "@/lib/activity"
import { routeMissing } from "@/lib/aws-databases"
import { plural } from "@/lib/format"
import { queryCache } from "@/lib/query"
import { type Often, type RestoreTest, type TestApp, type TestDatabase, type TestSchedules, beforeText, firstTest, lastTest, oddTable, oftens, resultState, rowsText, stepState, testData, testKeys, testName, testPath, testState, testsApi, testsPath, testsSummary } from "@/lib/restore-tests"
import { Link, rowLink, setSearchParams, useSearchParam } from "@/lib/router"
import { startTest } from "@/lib/start-test"
import { appPath, appsPath, errorCode, formatBytes, restorePath, snapshotPath } from "@/lib/sync"
import { byTone } from "@/lib/tone"
import { useQuery } from "@/lib/use-query"

const listed = 25

const about = (
  <>
    ferrybox restores a backup to a private folder on this Mac, opens it, and deletes the copy. <LearnMore slug="sync/checks" anchor="test-restores" what="test restores" />
  </>
)

const TestState = ({ t, className }: { t: RestoreTest; className?: string }) => {
  const s = testState(t)
  return (
    <State tone={s.tone} spin={t.state === "running"} className={className}>
      {s.words}
    </State>
  )
}

// SyncTestsPage (/sync/tests): does each app's backup open? Which apps are
// tested, how often, and what the tests found.
export function SyncTestsPage() {
  const before = useSearchParam("before")
  const running = !!queryCache.state<TestSchedules>(testKeys.schedules).data?.running
  const q = useQuery<TestSchedules>(testKeys.schedules, { pollMs: running ? 3_000 : 60_000 })
  const past = useQuery<{ tests: RestoreTest[]; next: number }>(testKeys.list({ limit: listed, before }), { pollMs: before ? undefined : running ? 3_000 : 60_000 })
  if (routeMissing(q.error))
    return (
      <>
        <PageHeader title="Test restores" summary={about} />
        <Nothing>This ferrybox cannot test backups yet: upgrade it first</Nothing>
      </>
    )
  const apps = q.data?.apps
  const lasts = (apps ?? []).flatMap((a) => lastTest(a) ?? [])
  const said = testsSummary(lasts)
  const now = q.data?.running
  const tests = past.data?.tests
  return (
    <>
      <PageHeader
        title="Test restores"
        summary={about}
        badges={
          now ? (
            <Link href={testPath(now.id)} className="underline-offset-4 hover:underline">
              <State tone="ok" spin>
                Testing {testName(now)}
              </State>
            </Link>
          ) : (
            !!apps?.length && <State tone={said.tone}>{said.words}</State>
          )
        }
      />
      {q.error && <Failed title={apps ? "This may be out of date" : "Could not read the tests"} error={q.error} onRetry={() => void q.refresh()} />}
      {!apps ? (
        !q.error && <Reading what="the apps" />
      ) : apps.length === 0 ? (
        <EmptyPage
          illustration="tests"
          title="Know that a backup works before you need it"
          steps={["Make a first backup of an app.", "Test it here: ferrybox checks its files and opens its SQLite databases.", "Let it repeat that every week. You hear from it only if a test fails."]}
          action={
            <Button asChild>
              <Link href={appsPath}>Open Backups</Link>
            </Button>
          }
          guide={{ slug: "sync/checks", anchor: "test-restores" }}
        />
      ) : (
        <Table aria-label="Apps">
          <TableHeader>
            <TableRow>
              <TableHead className="hidden sm:table-cell">State</TableHead>
              <TableHead>App</TableHead>
              <TableHead className="hidden lg:table-cell">What it found</TableHead>
              <TableHead className="hidden md:table-cell">Last test</TableHead>
              <TableHead>Test it</TableHead>
              <TableHead>
                <span className="sr-only">Test now</span>
              </TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {[...apps].sort(byResult).map((a) => (
              <AppRow key={a.tenant} a={a} busy={!!now} />
            ))}
          </TableBody>
        </Table>
      )}
      {past.error && !routeMissing(past.error) && <Failed title="Could not read the last tests" error={past.error} onRetry={() => void past.refresh()} />}
      {(!!tests?.length || before) && (
        <Section title={before ? "Older tests" : "Latest tests"} plain>
          <Table aria-label="Tests">
            <TableBody className="border-t">
              {tests?.map((t) => (
                <TableRow key={t.id} {...rowLink(testPath(t.id))}>
                  <TableCell className="hidden w-36 sm:table-cell">
                    <TestState t={t} />
                  </TableCell>
                  <TableCell className="whitespace-normal">
                    <TestState t={t} className="sm:hidden" />
                    <Link href={testPath(t.id)} className="block w-fit font-medium wrap-anywhere underline-offset-4 hover:underline">
                      {testName(t)}
                    </Link>
                  </TableCell>
                  <TableCell className="hidden whitespace-normal text-muted-foreground md:table-cell">
                    <UntrustedText text={t.summary || t.error} />
                  </TableCell>
                  <TableCell className="text-right text-muted-foreground">
                    <When at={t.started} />
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
          <div className="flex justify-between">
            {before ? (
              <Button variant="outline" size="sm" onClick={() => setSearchParams({ before: undefined })}>
                <ChevronsLeftIcon data-icon="inline-start" />
                Newest
              </Button>
            ) : (
              <span />
            )}
            {!!past.data?.next && (
              <Button variant="outline" size="sm" onClick={() => setSearchParams({ before: String(past.data?.next) })}>
                Older
                <ChevronRightIcon data-icon="inline-end" />
              </Button>
            )}
          </div>
        </Section>
      )}
      {!before && <Learn page="tests" count={(apps?.length ?? 0) + Math.min(tests?.length ?? 0, 3)} />}
    </>
  )
}

const appTone = (a: TestApp) => {
  const t = lastTest(a)
  return t ? testState(t).tone : "idle"
}
const byResult = (a: TestApp, b: TestApp) => byTone(appTone(a), appTone(b)) || a.tenant.localeCompare(b.tenant)

function AppRow({ a, busy }: { a: TestApp; busy: boolean }) {
  const t = lastTest(a)
  const state = t ? <TestState t={t} /> : <State tone="idle">{a.jobs.length ? "Never tested" : "No backup yet"}</State>
  return (
    <TableRow {...(t ? rowLink(testPath(t.id)) : {})}>
      <TableCell className="hidden sm:table-cell">{state}</TableCell>
      <TableCell className="whitespace-normal">
        <span className="block sm:hidden">{state}</span>
        <Link href={t ? testPath(t.id) : appPath(a.tenant)} className="font-medium wrap-anywhere underline-offset-4 hover:underline">
          {a.tenant}
        </Link>
      </TableCell>
      <TableCell className="hidden whitespace-normal text-muted-foreground lg:table-cell">{t && <UntrustedText text={t.summary || t.error} />}</TableCell>
      <TableCell className="hidden text-muted-foreground md:table-cell">{t && <When at={t.started} />}</TableCell>
      <TableCell>
        <OftenSelect a={a} />
      </TableCell>
      <TableCell className="text-right">
        <TestNow a={a} busy={busy} />
      </TableCell>
    </TableRow>
  )
}

function OftenSelect({ a }: { a: TestApp }) {
  const [saving, setSaving] = React.useState<Often>()
  const save = async (often: Often) => {
    setSaving(often)
    await runAction(() => testsApi.setOften(a.tenant, often), {
      success: often === "off" ? `${a.tenant} is no longer tested by itself` : `${a.tenant} is tested ${oftens.find((o) => o.id === often)!.name.toLowerCase()}`,
      error: "Could not save it",
      invalidate: testData,
    })
    setSaving(undefined)
  }
  return (
    <Select value={saving ?? a.often} disabled={!!saving} onValueChange={(v) => void save(v as Often)}>
      <SelectTrigger size="sm" aria-label={`How often to test ${a.tenant}`}>
        <SelectValue />
      </SelectTrigger>
      <SelectContent position="popper">
        {oftens.map((o) => (
          <SelectItem key={o.id} value={o.id}>
            {o.name}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  )
}

// TestNow tests an app's newest backup; with several jobs it asks which.
function TestNow({ a, busy }: { a: TestApp; busy: boolean }) {
  const [starting, setStarting] = React.useState(false)
  const go = async (job: string) => {
    setStarting(true)
    await startTest(a.tenant, job)
    setStarting(false)
  }
  const button = (props: React.ComponentProps<typeof Button>) => (
    <Button variant="outline" size="sm" aria-label={`Test ${a.tenant} now`} disabled={busy || starting || a.jobs.length === 0} {...props}>
      <PlayIcon data-icon="inline-start" />
      <span className="hidden sm:inline">Test now</span>
    </Button>
  )
  if (a.jobs.length < 2) return button({ onClick: () => void go(a.jobs[0].job) })
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>{button({})}</DropdownMenuTrigger>
      <DropdownMenuContent align="end">
        {a.jobs.map((j) => (
          <DropdownMenuItem key={j.job} onSelect={() => void go(j.job)}>
            {j.job}
          </DropdownMenuItem>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  )
}

// SyncTestPage (/sync/tests/:id) is one test: what is wrong first, then the
// databases with their rows, then what it did.
export function SyncTestPage({ id }: { id: string }) {
  const key = testKeys.test(id)
  const live = queryCache.state<{ test: RestoreTest }>(key).data?.test.state === "running"
  const q = useQuery<{ test: RestoreTest }>(key, { pollMs: live ? 1_500 : undefined })
  const [busy, setBusy] = React.useState(false)
  const t = q.data?.test
  if (errorCode(q.error) === "not_found" || routeMissing(q.error))
    return (
      <NotHere title="No such test" back="All test restores" href={testsPath}>
        ferrybox keeps the newest 50 tests of each job.
      </NotHere>
    )
  if (!t) return q.error ? <Failed title="Could not read the test" error={q.error} onRetry={() => void q.refresh()} /> : <Reading what="the test" />

  const running = t.state === "running"
  const act = async (fn: () => Promise<unknown>) => {
    setBusy(true)
    await fn()
    setBusy(false)
  }
  const steps = <Steps t={t} />
  return (
    <>
      <PageHeader
        title={testName(t)}
        summary={<TestState t={t} />}
        actions={
          running ? (
            <Button variant="outline" disabled={busy} onClick={() => void act(() => runAction(() => testsApi.cancel(t.id), { success: "Cancelled the test, and deleted its copy", error: "Could not cancel the test", invalidate: testData }))}>
              <SquareIcon data-icon="inline-start" />
              Cancel
            </Button>
          ) : (
            <>
              <Button variant="outline" asChild>
                <Link href={restorePath(t.tenant, t.job)}>
                  <ArchiveRestoreIcon data-icon="inline-start" />
                  Restore
                </Link>
              </Button>
              <Button disabled={busy} onClick={() => void act(() => startTest(t.tenant, t.job))}>
                <PlayIcon data-icon="inline-start" />
                Test the newest
              </Button>
            </>
          )
        }
      />
      {q.error && <Failed title="This may be out of date" error={q.error} />}
      {t.state === "error" && <Failed title="The test could not be carried out. This says nothing about the backup." error={new Error(t.error)} />}
      <Facts
        items={[
          ["Backup", <Link key="b" href={snapshotPath({ app: t.tenant, job: t.job, tag: t.tag })} className="underline underline-offset-4">{t.tag}</Link>],
          ["Tested", <When key="w" at={t.started} />],
          ...(t.ended && t.ended !== t.started ? ([["Took", elapsed(Date.parse(t.ended) - Date.parse(t.started))]] as [string, React.ReactNode][]) : []),
          ...(running && t.progress
            ? ([["Restored", t.progress.waiting ? "Waiting for a backup to finish" : `${formatBytes(t.progress.doneBytes)} of ${formatBytes(t.progress.totalBytes)}`]] as [string, React.ReactNode][])
            : t.state !== "done" || !t.files
              ? []
              : ([["Restored", `${rowsText(t.files)} files, ${formatBytes(t.bytes)}`]] as [string, React.ReactNode][])),
        ]}
      />
      {t.result === "failed" && <p className="max-w-3xl">Do not count on this backup: pick an older one if you need it now.</p>}
      {t.result === "not_tested" && <p className="max-w-3xl text-muted-foreground">Not tested, only checked that the bytes are intact. All of it is database dumps, which ferrybox does not load.</p>}
      {(t.problems.length > 0 || t.odd.length > 0) && (
        <Section title={t.problems.length ? "What is wrong" : "Look at this"} plain>
          <ul className="border-t">
            {t.problems.map((p, i) => (
              <li key={`p${i}`} className="border-b py-2.5">
                <State tone="bad" className="whitespace-normal">
                  <UntrustedText text={p.text} />
                </State>
                {p.path && <UntrustedText text={p.path} className="mt-0.5 block font-mono text-xs wrap-anywhere text-muted-foreground" />}
              </li>
            ))}
            {t.odd.map((o, i) => (
              <li key={`o${i}`} className="border-b py-2.5">
                <State tone="warn" className="whitespace-normal">
                  <UntrustedText text={o.text} />
                </State>
                {o.database && <UntrustedText text={o.database} className="mt-0.5 block font-mono text-xs wrap-anywhere text-muted-foreground" />}
              </li>
            ))}
          </ul>
        </Section>
      )}
      {running && steps}
      {t.databases?.map((d) => (
        <Database key={d.path} t={t} d={d} />
      ))}
      {(t.parts.length > 1 || t.result === "partial") && !running && (
        <Section title="Parts" plain>
          <Table aria-label="Parts of the backup">
            <TableBody className="border-t">
              {t.parts.map((p) => {
                const s = resultState(p.result)
                return (
                  <TableRow key={p.source}>
                    <TableCell className="w-36 align-top">
                      <State tone={s.tone}>{s.words}</State>
                    </TableCell>
                    <TableCell className="align-top whitespace-normal">
                      <UntrustedText text={p.source} className="font-medium wrap-anywhere" />
                      <span className="block text-muted-foreground">{p.detail}</span>
                    </TableCell>
                  </TableRow>
                )
              })}
            </TableBody>
          </Table>
        </Section>
      )}
      {!running && t.steps.some((s) => s.result) && <Details title="What it did">{steps}</Details>}
    </>
  )
}

function Steps({ t }: { t: RestoreTest }) {
  return (
    <ol className="border-t" aria-label="Steps">
      {t.steps.map((s) => {
        const w = stepState(s.result, t.state === "running")
        return (
          <li key={s.id} className="flex flex-wrap gap-x-4 gap-y-1 border-b py-2.5">
            <State tone={w.tone} spin={w.spin} className="w-28">
              {w.words}
            </State>
            <span className="font-medium">{s.title}</span>
            {s.detail && <UntrustedText text={s.detail} className="wrap-anywhere text-muted-foreground" />}
          </li>
        )
      })}
    </ol>
  )
}

const shownTables = 12

function Database({ t, d }: { t: RestoreTest; d: TestDatabase }) {
  const [all, setAll] = React.useState(false)
  const odd = (name: string) => oddTable(t, d.path, name)
  const first = d.tables.length > 0 && firstTest(d, t.odd)
  const tables = [...d.tables].sort((a, b) => Number(odd(b.name)) - Number(odd(a.name)))
  const shown = all ? tables : tables.slice(0, shownTables)
  return (
    <Section title={d.path} note={`${plural(d.tableCount, "table")}, ${formatBytes(d.bytes)}${first ? ". First test: no counts to compare with yet" : ""}`} plain>
      {d.detail && (
        <p className="text-muted-foreground">
          <UntrustedText text={d.detail} />
        </p>
      )}
      {tables.length > 0 && (
        <Table aria-label={`Tables of ${d.path}`}>
          <TableHeader>
            <TableRow>
              <TableHead>Table</TableHead>
              <TableHead className="text-right">Rows</TableHead>
              {!first && <TableHead className="text-right">Test before</TableHead>}
            </TableRow>
          </TableHeader>
          <TableBody>
            {shown.map((x) => (
              <TableRow key={x.name}>
                <TableCell className="whitespace-normal">
                  <UntrustedText text={x.name} className="font-medium wrap-anywhere" />
                  {x.note && <span className="block text-xs text-muted-foreground">{x.note}</span>}
                </TableCell>
                <TableCell className="text-right">{odd(x.name) ? <State tone="warn">{rowsText(x.rows)}</State> : rowsText(x.rows)}</TableCell>
                {!first && <TableCell className="text-right text-muted-foreground">{beforeText(x)}</TableCell>}
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}
      <ShowRest rest={tables.length - shown.length} what="tables" onShow={() => setAll(true)} />
      {d.tableCount > d.tables.length && (
        <p className="text-muted-foreground">
          {d.tables.length ? `Showing ${d.tables.length} of ${d.tableCount} tables.` : `Its ${plural(d.tableCount, "table")} are not listed: the backup has too many.`}
        </p>
      )}
    </Section>
  )
}
