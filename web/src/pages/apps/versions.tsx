// An app's Versions tab: every version of this environment, newest first.
// A version never changes. This round lists them; going back to one comes
// with safe updates.

import { Failed, Nothing, Reading } from "@/components/page"
import { State } from "@/components/state"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { timeAgo } from "@/lib/format"
import { useQuery } from "@/lib/use-query"
import { appsKeys, type App, type Environment, type Version } from "@/pages/apps/api"
import { sourceText } from "@/pages/apps/bits"

// versionFrom says where a version came from.
export function versionFrom(v: Version): string {
  if (v.from.back) return `Back to version ${v.from.back.number}`
  if (v.from.copy_of) return `From ${v.from.copy_of.environment}, version ${v.from.copy_of.number}`
  const what = v.changed?.length ? v.changed.join(", ") : sourceText(v.from.source)
  return what
}

export function Versions({ e }: { a: App; e: Environment }) {
  const q = useQuery<{ versions: Version[] }>(appsKeys.versions(e.app, e.name))
  if (q.error && !q.data) return <Failed title="Could not read the versions" error={q.error} onRetry={() => void q.refresh()} />
  if (q.loading) return <Reading what="the versions" />
  const list = q.data!.versions
  if (list.length === 0) return <Nothing>No version yet. The first deployment makes one.</Nothing>
  return (
    <>
      <p className="-mt-2 text-muted-foreground">A version never changes. The last 5 stay on {e.hosts[0]?.host}.</p>
      <Table aria-label="Versions">
        <TableHeader>
          <TableRow>
            <TableHead className="w-20">Version</TableHead>
            <TableHead>What changed</TableHead>
            <TableHead className="hidden md:table-cell">Made</TableHead>
            <TableHead className="hidden sm:table-cell">State</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {list.map((v, i) => (
            <TableRow key={v.number}>
              <TableCell className="align-top font-medium tabular-nums">{v.number}</TableCell>
              <TableCell className="align-top whitespace-normal">
                <span className="wrap-anywhere">{versionFrom(v)}</span>
                <span className="block text-xs text-muted-foreground">
                  {v.images.length} {v.images.length === 1 ? "image" : "images"}, variables revision {v.variables_revision}
                </span>
              </TableCell>
              <TableCell className="hidden align-top text-muted-foreground md:table-cell">{timeAgo(v.made)}</TableCell>
              <TableCell className="hidden align-top sm:table-cell">
                {v.number === e.current ? <State tone="ok">Live</State> : v.number > e.current ? <span className="text-muted-foreground">Not live</span> : <span className="text-muted-foreground">{i < 5 ? "On the host" : "Only here"}</span>}
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
    </>
  )
}
