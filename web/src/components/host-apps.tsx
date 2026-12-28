// MOCKUP (T-109): a host's apps on its SSH page, and the app a Docker
// container belongs to. Both read the Apps mockup's made-up data.

import { PlusIcon } from "lucide-react"

import { Nothing, Section } from "@/components/page"
import { Button } from "@/components/ui/button"
import { Table, TableBody, TableCell, TableRow } from "@/components/ui/table"
import { Link, rowLink } from "@/lib/router"
import { appPath, EnvState, hostForAppsPath } from "@/pages/apps/bits"
import { useApps } from "@/pages/apps/data"

export function HostApps({ host }: { host: string }) {
  const d = useApps()
  const h = d.hosts.find((x) => x.name === host)
  const rows = d.apps.flatMap((a) =>
    a.envs.filter((e) => e.hosts.includes(host)).map((e) => ({ a, e }))
  )
  const on = h?.state === "on" || h?.state === "unreachable"
  return (
    <Section
      title="Apps"
      plain
      actions={
        on ? (
          <Button variant="outline" asChild>
            <Link href={`/apps/new?host=${encodeURIComponent(host)}`}>
              <PlusIcon data-icon="inline-start" />
              New app here
            </Link>
          </Button>
        ) : (
          <Button variant="outline" asChild>
            <Link href={hostForAppsPath(host)}>Use this host for apps</Link>
          </Button>
        )
      }
    >
      {rows.length === 0 ? (
        <Nothing>
          {on
            ? "No apps here yet."
            : "Not used for apps. ferrybox checks it first and shows what it will change."}
        </Nothing>
      ) : (
        <Table aria-label="Apps">
          <TableBody>
            {rows.map(({ a, e }) => (
              <TableRow
                key={a.name + e.name}
                {...rowLink(appPath(a.name, undefined, e.name))}
              >
                <TableCell className="w-40">
                  <EnvState e={e} />
                </TableCell>
                <TableCell>
                  <Link
                    href={appPath(a.name, undefined, e.name)}
                    className="font-medium underline-offset-4 hover:underline"
                  >
                    {a.name}
                  </Link>
                  {a.envs.length > 1 && (
                    <span className="ml-2 text-muted-foreground">{e.name}</span>
                  )}
                </TableCell>
                <TableCell className="hidden text-muted-foreground sm:table-cell">
                  {e.domains[0]?.name}
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}
    </Section>
  )
}

// useAppOf finds the app a container belongs to, as the label
// com.phuzle.ferrybox.app would say.
export function useAppOf(container: string) {
  const d = useApps()
  for (const a of d.apps)
    for (const e of a.envs)
      for (const s of e.services)
        if (s.container === container)
          return {
            app: a.name,
            env: e.name,
            service: s.name,
            version: e.current,
          }
  return undefined
}
