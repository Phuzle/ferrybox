import * as React from "react"
import {
  AlertTriangleIcon,
  CheckIcon,
  ContainerIcon,
  FilePlus2Icon,
  LogInIcon,
  RefreshCwIcon,
  SearchIcon,
  ShipWheelIcon,
  TerminalIcon,
} from "lucide-react"

import { AWSSignInDialog } from "@/components/aws-sign-in"
import { HealthDot } from "@/components/health-dot"
import { NavTabs, type NavTab } from "@/components/nav-tabs"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import {
  Empty,
  EmptyContent,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "@/components/ui/empty"
import { Input } from "@/components/ui/input"
import { Skeleton } from "@/components/ui/skeleton"
import { Spinner } from "@/components/ui/spinner"
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table"
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip"
import { runAction } from "@/lib/actions"
import { awsSignedOut } from "@/lib/api"
import {
  anyChecking,
  awsClusters,
  clusterForwards,
  clusterHealth,
  clusterKeys,
  clusterPath,
  clustersPath,
  contextFor,
  contextHealth,
  contextShortName,
  contextsPath,
  type AWSCluster,
  type AWSClusters,
  type KubeconfigConfirm,
  type KubeContext,
  type KubeContexts,
} from "@/lib/aws-clusters"
import { awsDBKeys, sessionPath, type Forward } from "@/lib/aws-databases"
import { plural, sentence, timeAgo } from "@/lib/format"
import { queryCache } from "@/lib/query"
import { Link, rowLink, setSearchParams, useSearchParam } from "@/lib/router"
import { useQuery } from "@/lib/use-query"
import {
  CopyButton,
  errorText,
  ProfilePicker,
  SignedOut,
  useAWSProfile,
} from "@/pages/aws-databases"

// ---- data

export type ClustersLoad = { data?: AWSClusters; error?: unknown; loading: boolean }

// useClusters is a profile's EKS clusters from the query cache; the daemon
// keeps the list for a minute, so it is asked again at that pace.
export function useClusters(profile?: string, region?: string): ClustersLoad {
  const q = useQuery<AWSClusters>(profile ? clusterKeys.list(profile, region) : null, {
    pollMs: 60_000,
    fetcher: () => awsClusters.list(profile!, region),
    // Refresh asks AWS, not the daemon's one-minute cache.
    refresher: () => awsClusters.list(profile!, region, true),
  })
  return { data: q.data, error: q.error, loading: q.loading || q.fetching }
}

// useKubeContexts is the kubeconfig's contexts. The daemon checks their
// health in the background: while one is still "checking" the list is
// asked again every 2 s, else every 30 s.
export function useKubeContexts() {
  const checking = anyChecking(queryCache.state<KubeContexts>(clusterKeys.contexts).data)
  return useQuery<KubeContexts>(clusterKeys.contexts, {
    pollMs: checking ? 2_000 : 30_000,
    staleMs: checking ? 1_000 : 2_000,
    // Refresh checks every context again now.
    refresher: () => awsClusters.contexts(true),
  })
}

// askAgain refreshes a profile's clusters (skipping the daemon's cache),
// the contexts (checking them again) and the forwards, with a toast.
export function askAgain(profile: string, region?: string) {
  return runAction(
    () =>
      Promise.all([
        queryCache.refresh(clusterKeys.list(profile, region)),
        queryCache.refresh(clusterKeys.contexts),
        queryCache.refresh(clusterKeys.forwards),
      ]),
    {
      success: ([l]) => ({
        title: `Asked AWS about ${profile}`,
        description: `${plural((l as AWSClusters).clusters.length, "cluster")}; checking the contexts again`,
      }),
      error: `Could not list the clusters of ${profile}`,
    }
  )
}

// refreshContexts checks every context again, with a toast.
function refreshContexts() {
  return runAction(() => queryCache.refresh(clusterKeys.contexts), {
    success: "Checking every context again",
    error: "Could not read the kubeconfig",
  })
}

// useContextAction makes context kubectl's current one, with a toast.
export function useContextAction() {
  const [busy, setBusy] = React.useState<string>()
  const use = async (c: KubeContext) => {
    setBusy(c.name)
    await runAction(() => awsClusters.useContext(c.name), {
      success: {
        title: `kubectl now uses ${contextShortName(c.name)}`,
        description: "kubectl config use-context: new terminals and commands use it.",
      },
      error: `Could not switch kubectl to ${contextShortName(c.name)}`,
      invalidate: clusterKeys.contexts,
    })
    setBusy(undefined)
  }
  return { busy, use }
}

// ---- small parts the cluster screens share

// ContextHealth is a context's health: a dot (a spinner while it is
// checked) and what it means; with detail, the error below, and for a
// gone AWS sign-in a link to the profile's page.
export function ContextHealth({ c, detail }: { c: KubeContext; detail?: boolean }) {
  const look = contextHealth(c.health.state)
  return (
    <span className="flex min-w-0 flex-col gap-0.5">
      <span className="flex items-center gap-2 whitespace-nowrap">
        {look.spinning ? <Spinner className="size-3" /> : <HealthDot state={look.dot} />}
        {look.label}
        {c.health.checked && !look.spinning && c.health.state !== "unknown" && detail && (
          <span className="text-xs text-muted-foreground">· {timeAgo(c.health.checked)}</span>
        )}
      </span>
      {c.health.state === "aws-signed-out" && (
        <span className="text-xs text-muted-foreground">
          {c.profile ? (
            <>
              Sign in to{" "}
              <Link href={sessionPath(c.profile)} className="underline underline-offset-4">
                {c.profile}
              </Link>{" "}
              again
            </>
          ) : (
            "Sign in to its AWS profile again"
          )}
        </span>
      )}
      {detail && c.health.error && (
        <span
          className={`text-xs break-words ${c.health.state === "failing" ? "text-destructive" : "text-muted-foreground"}`}
        >
          {sentence(c.health.error)}
        </span>
      )}
    </span>
  )
}

// UseContextButton makes a context kubectl's current one (nothing to do
// for the current one).
export function UseContextButton({
  c,
  busy,
  onUse,
  size = "sm",
}: {
  c: KubeContext
  busy?: boolean
  onUse: () => void
  size?: "sm" | "xs"
}) {
  if (c.current) {
    return (
      <Button size={size} variant="outline" disabled>
        <CheckIcon data-icon="inline-start" />
        Current
      </Button>
    )
  }
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <Button size={size} variant="outline" disabled={busy} onClick={onUse}>
          {busy ? <Spinner data-icon="inline-start" /> : <TerminalIcon data-icon="inline-start" />}
          Use
        </Button>
      </TooltipTrigger>
      <TooltipContent>Make it kubectl's current context (kubectl config use-context)</TooltipContent>
    </Tooltip>
  )
}

// useAddToKubeconfig asks the daemon what Add to kubeconfig will do (it
// changes nothing yet), shows it in a dialog, and runs it on Confirm.
export function useAddToKubeconfig() {
  const [busy, setBusy] = React.useState<string>()
  const [asked, setAsked] = React.useState<{
    cluster: AWSCluster
    profile: string
    region?: string
    confirm: KubeconfigConfirm
  }>()
  const ask = async (cluster: AWSCluster, profile: string, region?: string) => {
    setBusy(cluster.name)
    const r = await runAction(() => awsClusters.addToKubeconfig(cluster.name, profile, region), {
      // An answer without a confirm step has already added it.
      success: (r) => ("done" in r ? `Added ${cluster.name} to the kubeconfig` : undefined),
      error: `Could not add ${cluster.name} to the kubeconfig`,
    })
    setBusy(undefined)
    if (!r.ok) return
    if ("confirm" in r.value) setAsked({ cluster, profile, region, confirm: r.value.confirm })
    else queryCache.invalidate([clusterKeys.lists, clusterKeys.contexts])
  }
  const dialog = asked && (
    <AddToKubeconfigDialog
      {...asked}
      onClose={() => setAsked(undefined)}
    />
  )
  return { busy, ask, dialog }
}

function AddToKubeconfigDialog({
  cluster,
  profile,
  region,
  confirm,
  onClose,
}: {
  cluster: AWSCluster
  profile: string
  region?: string
  confirm: KubeconfigConfirm
  onClose: () => void
}) {
  const [busy, setBusy] = React.useState(false)
  const run = async () => {
    setBusy(true)
    await runAction(
      () => awsClusters.confirmAddToKubeconfig(cluster.name, profile, region, confirm.confirm),
      {
        success: (r) => ({
          title: `Added ${cluster.name} to the kubeconfig`,
          description: r.backup ? `Context ${contextShortName(r.context)}; the old file is in ${r.backup}.` : `Context ${contextShortName(r.context)} in ${r.file}.`,
        }),
        error: `Could not add ${cluster.name} to the kubeconfig`,
        invalidate: [clusterKeys.lists, clusterKeys.contexts],
      }
    )
    setBusy(false)
    // Done, or failed (a token gone stale: the toast says so, and Add to
    // kubeconfig asks for a new one): either way the dialog closes.
    onClose()
  }
  return (
    <Dialog open onOpenChange={(o) => !o && !busy && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>Add {cluster.name} to your kubeconfig?</DialogTitle>
          <DialogDescription>
            ferrybox backs the file up, then runs aws eks update-kubeconfig as {profile}: it adds a context for the
            cluster and makes it kubectl's current one.
          </DialogDescription>
        </DialogHeader>
        <dl className="grid grid-cols-1 gap-x-4 gap-y-2 text-sm sm:grid-cols-[7rem_minmax(0,1fr)]">
          <dt className="text-muted-foreground">Runs</dt>
          <dd className="flex min-w-0 items-start gap-1">
            <code className="min-w-0 rounded bg-muted px-1.5 py-1 font-mono text-xs break-all">{confirm.command}</code>
            <CopyButton text={confirm.command} label="Copy the command" what="the command" />
          </dd>
          <dt className="text-muted-foreground">Changes</dt>
          <dd className="min-w-0 font-mono text-xs break-all">{confirm.file}</dd>
          <dt className="text-muted-foreground">Backup in</dt>
          <dd className="min-w-0 font-mono text-xs break-all">{confirm.backup_dir}</dd>
        </dl>
        <p className="text-xs text-muted-foreground">
          This confirmation is good for 2 minutes and for this cluster only.
        </p>
        <DialogFooter>
          <Button variant="outline" disabled={busy} onClick={onClose}>
            Cancel
          </Button>
          <Button autoFocus disabled={busy} onClick={run}>
            {busy ? <Spinner data-icon="inline-start" /> : <FilePlus2Icon data-icon="inline-start" />}
            Add to kubeconfig
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

// AddToKubeconfigButton is a cluster's Add to kubeconfig: off while AWS
// gives it no endpoint (it is being created).
export function AddToKubeconfigButton({
  cluster,
  busy,
  onAdd,
  size = "sm",
}: {
  cluster: AWSCluster
  busy?: boolean
  onAdd: () => void
  size?: "sm" | "xs"
}) {
  const ready = !!cluster.endpoint
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <span tabIndex={ready ? undefined : 0} className="inline-flex">
          <Button size={size} variant="outline" disabled={!ready || busy} onClick={onAdd}>
            {busy ? <Spinner data-icon="inline-start" /> : <FilePlus2Icon data-icon="inline-start" />}
            Add to kubeconfig
          </Button>
        </span>
      </TooltipTrigger>
      <TooltipContent className="max-w-72">
        {ready
          ? "Run aws eks update-kubeconfig for it (ferrybox backs the file up first)"
          : `No endpoint yet (status ${cluster.status}): it can be added once AWS gives it one`}
      </TooltipContent>
    </Tooltip>
  )
}

// ContextLink is a cluster's context, linked to the Contexts tab.
export function ContextLink({ name }: { name: string }) {
  return (
    <Link href={contextsPath()} className="underline-offset-4 hover:underline" title={name}>
      {contextShortName(name)}
    </Link>
  )
}

// ---- the page

// ClustersPage is AWS > Clusters with its two tabs: the EKS clusters of a
// profile (/aws/clusters) and the kubeconfig's contexts (/aws/contexts).
export function ClustersPage({ path }: { path: string }) {
  const chosen = useSearchParam("profile")
  const tabs: NavTab[] = [
    { label: "Clusters", href: clustersPath(chosen), icon: ShipWheelIcon },
    { label: "Contexts", href: chosen ? `${contextsPath()}?profile=${encodeURIComponent(chosen)}` : contextsPath(), icon: ContainerIcon },
  ]
  const contexts = path === contextsPath()
  return (
    <div className="flex min-w-0 flex-col gap-6">
      <header className="flex flex-col gap-4">
        <div className="flex flex-col gap-1">
          <h1 className="text-3xl font-semibold tracking-tight">Clusters</h1>
          <p className="text-muted-foreground">
            EKS clusters of your AWS profiles, the kubeconfig contexts kubectl uses, and kubectl port-forwards ferrybox
            keeps running.
          </p>
        </div>
        <NavTabs tabs={tabs} path={path} label="Clusters" />
      </header>
      {contexts ? <ContextsTab /> : <ClustersTab />}
    </div>
  )
}

function ClustersTab() {
  const { status, forwards, profiles, profileName, profile } = useAWSProfile()
  const load = useClusters(profileName)
  const contexts = useKubeContexts()
  const add = useAddToKubeconfig()
  const [signIn, setSignIn] = React.useState<string>()
  const signedOut = !!profile?.needs_sign_in || awsSignedOut(load.error)

  if (status.loading) return <Skeleton className="h-64 w-full" />
  if (status.error && !status.data) {
    return (
      <Alert variant="destructive">
        <AlertTriangleIcon />
        <AlertTitle>Could not read the AWS profiles</AlertTitle>
        <AlertDescription>{errorText(status.error)}</AlertDescription>
      </Alert>
    )
  }
  if (profiles.length === 0 || !profileName) {
    return (
      <Empty className="flex-1">
        <EmptyHeader>
          <EmptyMedia variant="icon">
            <ShipWheelIcon />
          </EmptyMedia>
          <EmptyTitle>No AWS profiles yet</EmptyTitle>
          <EmptyDescription>
            Add an SSO session and pick accounts and roles on the Sessions page; their EKS clusters show here. The
            Contexts tab lists your kubeconfig either way.
          </EmptyDescription>
        </EmptyHeader>
        <EmptyContent>
          <Button variant="outline" asChild>
            <Link href="/aws/sessions">Open AWS Sessions</Link>
          </Button>
        </EmptyContent>
      </Empty>
    )
  }

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center justify-end gap-2">
        <p className="mr-auto text-sm text-muted-foreground">
          {load.data
            ? `${plural(load.data.clusters.length, "cluster")} in ${profileName}${load.data.region ? ` (${load.data.region})` : ""}`
            : signedOut
              ? ""
              : `Asking AWS about ${profileName}…`}
        </p>
        <ProfilePicker profiles={profiles} value={profileName} onChange={(p) => setSearchParams({ profile: p })} />
        <Tooltip>
          <TooltipTrigger asChild>
            <Button
              variant="outline"
              size="icon"
              aria-label="Ask AWS again"
              disabled={load.loading}
              onClick={() => askAgain(profileName)}
            >
              {load.loading ? <Spinner /> : <RefreshCwIcon />}
            </Button>
          </TooltipTrigger>
          <TooltipContent>Ask AWS again (answers are kept for a minute)</TooltipContent>
        </Tooltip>
      </div>

      {signedOut ? (
        <SignedOut
          profile={profileName}
          session={profile?.sso_session}
          what="clusters"
          detail={
            load.error && !awsSignedOut(load.error)
              ? errorText(load.error)
              : profile?.error && sentence(profile.error)
          }
          onSignIn={setSignIn}
        />
      ) : load.error && !load.data ? (
        <Alert variant="destructive">
          <AlertTriangleIcon />
          <AlertTitle>Could not list the clusters of {profileName}</AlertTitle>
          <AlertDescription>{errorText(load.error)}</AlertDescription>
        </Alert>
      ) : (
        <ClustersTable
          profile={profileName}
          load={load}
          contexts={contexts.data?.contexts}
          forwards={forwards.data?.forwards}
          adding={add.busy}
          onAdd={(c) => add.ask(c, profileName, load.data?.region)}
        />
      )}
      {add.dialog}
      {signIn && (
        <AWSSignInDialog
          session={signIn}
          onClose={() => setSignIn(undefined)}
          onDone={() => {
            setSignIn(undefined)
            queryCache.invalidate([awsDBKeys.status, clusterKeys.lists, clusterKeys.contexts, clusterKeys.forwards])
          }}
        />
      )}
    </div>
  )
}

function ClustersTable({
  profile,
  load,
  contexts,
  forwards,
  adding,
  onAdd,
}: {
  profile: string
  load: ClustersLoad
  contexts?: KubeContext[]
  forwards?: Forward[]
  adding?: string
  onAdd: (c: AWSCluster) => void
}) {
  const [search, setSearch] = React.useState("")
  const all = React.useMemo(() => load.data?.clusters ?? [], [load.data])
  const shown = React.useMemo(() => {
    const s = search.trim().toLowerCase()
    return all
      .filter((c) => !s || [c.name, c.region, c.status, c.version, c.context].some((v) => v?.toLowerCase().includes(s)))
      .sort((a, b) => a.name.localeCompare(b.name))
  }, [all, search])

  if (!load.data) {
    return (
      <div className="flex flex-col gap-2">
        <Skeleton className="h-8 w-full" />
        <Skeleton className="h-8 w-full" />
        <Skeleton className="h-8 w-full" />
      </div>
    )
  }
  if (all.length === 0) {
    return (
      <Empty>
        <EmptyHeader>
          <EmptyMedia variant="icon">
            <ShipWheelIcon />
          </EmptyMedia>
          <EmptyTitle>No EKS clusters in {profile}</EmptyTitle>
          <EmptyDescription>AWS lists no EKS clusters for this profile in its region.</EmptyDescription>
        </EmptyHeader>
      </Empty>
    )
  }
  // A table, no card around it (convention 7).
  return (
    <section className="flex flex-col gap-3" aria-label="EKS clusters">
      <div className="relative max-w-sm">
        <SearchIcon className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" />
        <Input
          className="pl-8"
          placeholder="Search"
          aria-label="Search clusters"
          value={search}
          onChange={(e) => setSearch(e.target.value)}
        />
      </div>
      <div className="rounded-lg border">
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>Cluster</TableHead>
              <TableHead className="hidden md:table-cell">Version</TableHead>
              <TableHead className="hidden md:table-cell">Status</TableHead>
              <TableHead className="hidden lg:table-cell">Region</TableHead>
              <TableHead>In kubeconfig</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {shown.length === 0 && (
              <TableRow>
                <TableCell colSpan={5} className="text-center text-muted-foreground">
                  Nothing matches.
                </TableCell>
              </TableRow>
            )}
            {shown.map((c) => {
              const href = clusterPath(profile, c.name, load.data?.region)
              const ctx = contextFor(contexts, c, profile)
              const on = clusterForwards(forwards, { name: c.name, context: c.context ?? ctx?.name }, profile).filter(
                (f) => f.enabled
              ).length
              return (
                <TableRow key={`${c.region}/${c.name}`} {...rowLink(href)}>
                  <TableCell>
                    <Link href={href} className="font-medium underline-offset-4 hover:underline">
                      {c.name}
                    </Link>
                    <div className="flex items-center gap-1.5 text-xs text-muted-foreground md:hidden">
                      <HealthDot state={clusterHealth(c.status)} />
                      {c.status} · {c.version}
                    </div>
                    {on > 0 && (
                      <div className="text-xs text-muted-foreground">{plural(on, "port-forward")} on</div>
                    )}
                  </TableCell>
                  <TableCell className="hidden md:table-cell">{c.version}</TableCell>
                  <TableCell className="hidden md:table-cell">
                    <span className="flex items-center gap-2">
                      <HealthDot state={clusterHealth(c.status)} />
                      {c.status}
                    </span>
                  </TableCell>
                  <TableCell className="hidden lg:table-cell">{c.region}</TableCell>
                  <TableCell>
                    {c.context || ctx ? (
                      <span className="flex items-center gap-2">
                        {ctx ? (
                          contextHealth(ctx.health.state).spinning ? (
                            <Spinner className="size-3" />
                          ) : (
                            <HealthDot state={contextHealth(ctx.health.state).dot} />
                          )
                        ) : null}
                        <ContextLink name={c.context ?? ctx!.name} />
                        {ctx?.current && <Badge variant="secondary">current</Badge>}
                      </span>
                    ) : (
                      <AddToKubeconfigButton
                        cluster={c}
                        size="xs"
                        busy={adding === c.name}
                        onAdd={() => onAdd(c)}
                      />
                    )}
                  </TableCell>
                </TableRow>
              )
            })}
          </TableBody>
        </Table>
      </div>
      <p className="text-xs text-muted-foreground">
        Add to kubeconfig writes {load.data.kubeconfig}, after a backup.
      </p>
    </section>
  )
}

// ---- Contexts tab

function ContextsTab() {
  const q = useKubeContexts()
  const { busy, use } = useContextAction()
  const checking = anyChecking(q.data)

  const refresh = (
    <Tooltip>
      <TooltipTrigger asChild>
        <Button variant="outline" size="icon" aria-label="Check the contexts again" disabled={q.fetching} onClick={refreshContexts}>
          {q.fetching ? <Spinner /> : <RefreshCwIcon />}
        </Button>
      </TooltipTrigger>
      <TooltipContent>Read the kubeconfig and check every context again</TooltipContent>
    </Tooltip>
  )

  if (q.loading) return <Skeleton className="h-64 w-full" />
  if (q.error && !q.data) {
    return (
      <Alert variant="destructive">
        <AlertTriangleIcon />
        <AlertTitle>Could not read the kubeconfig</AlertTitle>
        <AlertDescription>{errorText(q.error)}</AlertDescription>
      </Alert>
    )
  }
  const data = q.data!
  if (!data.kubectl) {
    const cmd = data.install || "brew install kubectl"
    return (
      <Empty className="border">
        <EmptyHeader>
          <EmptyMedia variant="icon">
            <TerminalIcon />
          </EmptyMedia>
          <EmptyTitle>kubectl is not installed</EmptyTitle>
          <EmptyDescription>
            ferrybox reads the kubeconfig, checks its contexts and runs port-forwards with kubectl. Install it, then
            check again:
          </EmptyDescription>
        </EmptyHeader>
        <EmptyContent>
          <div className="flex items-center gap-1">
            <code className="rounded bg-muted px-1.5 py-0.5 font-mono text-xs">{cmd}</code>
            <CopyButton text={cmd} label="Copy the install command" what="the install command" />
          </div>
          {refresh}
        </EmptyContent>
      </Empty>
    )
  }
  return (
    <section className="flex flex-col gap-3" aria-label="Kubeconfig contexts">
      <div className="flex flex-wrap items-center justify-end gap-2">
        <p className="mr-auto text-sm text-muted-foreground">
          {plural(data.contexts.length, "context")} in <span className="font-mono text-xs">{data.file}</span>
          {checking && (
            <span className="ml-2 inline-flex items-center gap-1">
              <Spinner className="size-3" /> checking
            </span>
          )}
        </p>
        {refresh}
      </div>
      {data.contexts.length === 0 ? (
        <Empty>
          <EmptyHeader>
            <EmptyMedia variant="icon">
              <ContainerIcon />
            </EmptyMedia>
            <EmptyTitle>No contexts in the kubeconfig</EmptyTitle>
            <EmptyDescription>Add an EKS cluster from the Clusters tab: Add to kubeconfig.</EmptyDescription>
          </EmptyHeader>
          <EmptyContent>
            <Button variant="outline" asChild>
              <Link href={clustersPath()}>Open Clusters</Link>
            </Button>
          </EmptyContent>
        </Empty>
      ) : (
        <div className="rounded-lg border">
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>Health</TableHead>
                <TableHead>Context</TableHead>
                <TableHead className="hidden 2xl:table-cell">Cluster</TableHead>
                <TableHead className="hidden xl:table-cell">Namespace</TableHead>
                <TableHead className="hidden xl:table-cell">AWS profile</TableHead>
                <TableHead className="text-right">kubectl</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {data.contexts.map((c) => (
                <ContextRow key={c.name} c={c} busy={busy === c.name} onUse={() => use(c)} />
              ))}
            </TableBody>
          </Table>
        </div>
      )}
    </section>
  )
}

function ContextRow({ c, busy, onUse }: { c: KubeContext; busy: boolean; onUse: () => void }) {
  const short = contextShortName(c.name)
  const page = c.eks_cluster && c.profile ? clusterPath(c.profile, c.eks_cluster) : undefined
  return (
    <TableRow>
      <TableCell className="w-60 max-w-72 align-top whitespace-normal">
        <ContextHealth c={c} detail />
      </TableCell>
      <TableCell className="align-top">
        <div className="flex flex-wrap items-center gap-2">
          {page ? (
            <Link href={page} className="font-medium underline-offset-4 hover:underline" title={c.name}>
              {short}
            </Link>
          ) : (
            <span className="font-medium" title={c.name}>
              {short}
            </span>
          )}
          {c.current && <Badge variant="secondary">current</Badge>}
        </div>
        {short !== c.name && (
          <div className="max-w-56 truncate font-mono text-xs text-muted-foreground 2xl:max-w-72" title={c.name}>
            {c.name}
          </div>
        )}
        <div className="text-xs text-muted-foreground xl:hidden">
          {[`namespace ${c.namespace ?? "default"}`, c.profile && `as ${c.profile}`, c.region].filter(Boolean).join(" · ")}
        </div>
      </TableCell>
      <TableCell className="hidden align-top 2xl:table-cell">
        {page ? (
          <Link href={page} className="underline-offset-4 hover:underline">
            {c.eks_cluster}
          </Link>
        ) : (
          <span title={c.cluster}>{contextShortName(c.cluster)}</span>
        )}
        {c.region && <div className="text-xs text-muted-foreground">{c.region}</div>}
      </TableCell>
      <TableCell className="hidden align-top xl:table-cell">
        {c.namespace ?? <span className="text-muted-foreground">default</span>}
      </TableCell>
      <TableCell className="hidden align-top xl:table-cell">
        {c.profile ? (
          <Link href={sessionPath(c.profile)} className="underline-offset-4 hover:underline">
            {c.profile}
          </Link>
        ) : (
          <span className="text-muted-foreground">-</span>
        )}
      </TableCell>
      <TableCell className="text-right align-top">
        <span className="inline-flex flex-wrap items-center justify-end gap-2">
          {c.health.state === "aws-signed-out" && c.profile && (
            <Button size="xs" variant="ghost" asChild>
              <Link href={sessionPath(c.profile)}>
                <LogInIcon data-icon="inline-start" />
                Sign in
              </Link>
            </Button>
          )}
          <UseContextButton c={c} busy={busy} onUse={onUse} size="xs" />
        </span>
      </TableCell>
    </TableRow>
  )
}
