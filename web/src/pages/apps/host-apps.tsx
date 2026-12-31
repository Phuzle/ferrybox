// A host's apps on its SSH page, and the app a Docker container belongs to
// (by the com.phuzle.ferrybox.* labels the daemon reads into the list).

import { PlusIcon } from "lucide-react"

import { Nothing, Section } from "@/components/page"
import { Button } from "@/components/ui/button"
import { Table, TableBody, TableCell, TableRow } from "@/components/ui/table"
import { Link, rowLink } from "@/lib/router"
import { appPath, hostForAppsPath, newAppPath } from "@/pages/apps/api"
import { DeployState, link, useApps, useAppsHosts } from "@/pages/apps/bits"
import { envState } from "@/pages/apps/words"

export function HostApps({ host }: { host: string }) {
  const apps = useApps()
  const hosts = useAppsHosts()
  // An older daemon has no Apps: no section.
  if (!hosts.data) return null
  const h = hosts.data.hosts.find((x) => x.host === host)
  const rows = (apps.data?.apps ?? []).flatMap((a) => a.environments.filter((e) => e.hosts.some((x) => x.host === host)).map((e) => ({ a, e })))
  return (
    <Section
      title="Apps"
      plain
      actions={
        h?.on ? (
          <Button variant="outline" asChild>
            <Link href={newAppPath(host)}>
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
        <Nothing>{h?.on ? "No apps here yet." : "Not used for apps. ferrybox checks it first and shows what it will change."}</Nothing>
      ) : (
        <Table aria-label="Apps">
          <TableBody>
            {rows.map(({ a, e }) => (
              <TableRow key={`${a.name}/${e.name}`} {...rowLink(appPath(a.name, undefined, e.name))}>
                <TableCell className="w-40">
                  <DeployState state={envState(e)} />
                </TableCell>
                <TableCell>
                  <Link href={appPath(a.name, undefined, e.name)} className={`font-medium ${link}`}>
                    {a.name}
                  </Link>
                  {a.environments.length > 1 && <span className="ml-2 text-muted-foreground">{e.name}</span>}
                </TableCell>
                <TableCell className="hidden text-muted-foreground sm:table-cell">{e.domains[0]?.name}</TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}
    </Section>
  )
}

// useAppOf is the app a container belongs to, from the Apps list.
export function useAppOf(container: string): { app: string; env: string; service: string; version: number } | undefined {
  const apps = useApps()
  for (const a of apps.data?.apps ?? [])
    for (const s of a.services)
      for (const c of s.containers ?? []) if (c.name === container) return { app: a.name, env: c.environment, service: s.name, version: c.version }
  return undefined
}
