import * as React from "react"
import { CheckIcon, ContainerIcon, EllipsisIcon, FilePlus2Icon, SearchIcon, ShipWheelIcon, TerminalIcon, Trash2Icon } from "lucide-react"

import { AWSSignInDialog } from "@/components/aws-sign-in"
import { CheckAgain } from "@/components/check-again"
import { NavTabs, type NavTab } from "@/components/nav-tabs"
import { EmptyPage, Learn, LearnMore } from "@/components/learn"
import { Failed, Nothing, PageHeader, Reading } from "@/components/page"
import { State, Why, healthTone } from "@/components/state"
import { useConfirm } from "@/components/sync-bits"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdown-menu"
import { Input } from "@/components/ui/input"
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
import { useAsked } from "@/hooks/use-asked"
import { runAction } from "@/lib/actions"
import { ApiError, awsSignedOut } from "@/lib/api"
import {
  addedContext,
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
  type RemoveContextAsk,
} from "@/lib/aws-clusters"
import { awsDBKeys, sessionPath, type Forward } from "@/lib/aws-databases"
import { plural, sentence, timeAgo, oldest } from "@/lib/format"
import { queryCache } from "@/lib/query"
import { Link, navigate, rowLink, setSearchParams, useSearchParam } from "@/lib/router"
import { byTone } from "@/lib/tone"
import { removeContextPath, undoIf } from "@/lib/undo"
import { useQuery } from "@/lib/use-query"
import { CopyButton, NoProfiles, ProfilePicker, SignedOut, errorText, statusWord, useAWSProfile } from "@/pages/aws-databases"

// ---- data

// at is when the answer came.
export type ClustersLoad = { data?: AWSClusters; error?: unknown; loading: boolean; at?: number }

// useClusters is a profile's EKS clusters from the query cache; the daemon
// keeps the list for a minute, so it is asked again at that pace.
export function useClusters(profile?: string, region?: string): ClustersLoad {
  const q = useQuery<AWSClusters>(profile ? clusterKeys.list(profile, region) : null, {
    pollMs: 60_000,
    fetcher: () => awsClusters.list(profile!, region),
    // Check again asks AWS, not the daemon's one-minute cache.
    refresher: () => awsClusters.list(profile!, region, true),
  })
  return { data: q.data, error: q.error, loading: q.loading || q.fetching, at: q.data && q.updatedAt }
}

// useKubeContexts is the kubeconfig's contexts. The daemon checks their
// health in the background: while one is still "checking" the list is
// asked again every 2 s, else every 30 s.
export function useKubeContexts() {
  const checking = anyChecking(queryCache.state<KubeContexts>(clusterKeys.contexts).data)
  return useQuery<KubeContexts>(clusterKeys.contexts, {
    pollMs: checking ? 2_000 : 30_000,
    staleMs: checking ? 1_000 : 2_000,
    // Check again checks every context again now.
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
    const before = queryCache.state<KubeContexts>(clusterKeys.contexts).data?.contexts.find((x) => x.current && x.name !== c.name)?.name
    setBusy(c.name)
    await runAction(() => awsClusters.useContext(c.name), {
      success: {
        title: `kubectl now uses ${contextShortName(c.name)}`,
        description: "kubectl config use-context: new terminals and commands use it.",
        undo: before
          ? {
              undo: () =>
                void undoIf({
                  unchanged: async () => (await awsClusters.contexts()).current === c.name,
                  undo: () => awsClusters.useContext(before),
                  success: `kubectl uses ${contextShortName(before)} again`,
                  error: "kubectl's context was not put back",
                  invalidate: clusterKeys.contexts,
                }),
            }
          : undefined,
      },
      error: `Could not switch kubectl to ${contextShortName(c.name)}`,
      invalidate: clusterKeys.contexts,
    })
    setBusy(undefined)
  }
  return { busy, use }
}

// ---- small parts the cluster screens share

const contextTone = (c: KubeContext) => healthTone[contextHealth(c.health.state).dot]

function ContextState({ c }: { c: KubeContext }) {
  const look = contextHealth(c.health.state)
  return (
    <State tone={look.spinning ? "idle" : healthTone[look.dot]} spin={look.spinning}>
      {look.label}
    </State>
  )
}

// ContextHealth is a context's health: a dot (a spinner while it is
// checked) and what it means; with detail, the error below, and for a
// gone AWS sign-in a link to the profile's page.
export function ContextHealth({ c, detail }: { c: KubeContext; detail?: boolean }) {
  return (
    <span className="flex min-w-0 flex-col gap-0.5">
      <span>
        <ContextState c={c} />
        {detail && c.health.checked && c.health.state !== "unknown" && <span className="ml-3 text-muted-foreground">{timeAgo(c.health.checked)}</span>}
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
          undo: addedContext(r) ? { undo: () => navigate(removeContextPath(r.context)) } : undefined,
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
    <>
      <PageHeader title="Clusters" summary={contexts ? <>The clusters that kubectl on this Mac knows, and which one it talks to. <LearnMore slug="aws/clusters" what="contexts" /></> : <>The Kubernetes clusters in AWS that a profile can see. <LearnMore slug="aws/clusters" what="clusters" /></>} actions={contexts ? <CheckContexts /> : <PickCluster />} />
      <NavTabs tabs={tabs} path={path} label="Clusters" />
      {contexts ? <ContextsTab /> : <ClustersTab />}
    </>
  )
}

// PickCluster picks the AWS profile and asks AWS again.
function PickCluster() {
  const { profiles, profileName } = useAWSProfile()
  const load = useClusters(profileName)
  if (!profileName) return null
  return (
    <>
      <ProfilePicker profiles={profiles} value={profileName} onChange={(p) => setSearchParams({ profile: p })} />
      <CheckAgain at={load.at} busy={load.loading} onCheck={() => void askAgain(profileName)} />
    </>
  )
}

function CheckContexts() {
  const q = useKubeContexts()
  return <CheckAgain at={oldest((q.data?.contexts ?? []).map((c) => c.health.checked))} busy={q.fetching || anyChecking(q.data)} onCheck={() => void refreshContexts()} />
}

function ClustersTab() {
  const { status, forwards, profileName, profile } = useAWSProfile()
  const load = useClusters(profileName)
  const contexts = useKubeContexts()
  const add = useAddToKubeconfig()
  const [signIn, setSignIn] = React.useState<string>()
  const signedOut = !!profile?.needs_sign_in || awsSignedOut(load.error)

  if (status.error && !status.data) return <Failed title="Could not read the AWS profiles" error={status.error} onRetry={() => void status.refresh()} />
  if (status.loading) return <Reading what="the clusters" />
  if (!profileName) return <NoProfiles what="clusters" />

  return (
    <>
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
        <Failed title={`Could not list the clusters of ${profileName}`} error={load.error} onRetry={() => void askAgain(profileName)} />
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
    </>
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

  if (!load.data) return <Reading what="the clusters" />
  if (all.length === 0)
    return <EmptyPage illustration="clusters" title={`${profile} sees no cluster`} text="AWS lists no EKS cluster for this account, role and region. Pick another profile at the top, or ask AWS again if one was just made." guide="aws/clusters" />
  return (
    <section className="flex flex-col gap-4" aria-label="Clusters">
      {(all.length > 8 || !!search) && (
        <div className="relative max-w-sm">
          <SearchIcon className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" />
          <Input className="pl-8" placeholder="Search" aria-label="Search clusters" value={search} onChange={(e) => setSearch(e.target.value)} />
        </div>
      )}
      {shown.length === 0 && <Nothing>No cluster matches</Nothing>}
      <Table aria-label="Clusters" className={shown.length === 0 ? "hidden" : undefined}>
        <TableHeader>
          <TableRow>
            <TableHead>State</TableHead>
            <TableHead>Name</TableHead>
            <TableHead className="hidden md:table-cell">Version</TableHead>
            <TableHead className="hidden lg:table-cell">Region</TableHead>
            <TableHead className="hidden md:table-cell">Tunnels</TableHead>
            <TableHead>kubectl context</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {shown.map((c) => {
            const href = clusterPath(profile, c.name, load.data?.region)
            const ctx = contextFor(contexts, c, profile)
            const on = clusterForwards(forwards, { name: c.name, context: c.context ?? ctx?.name }, profile).filter(
              (f) => f.enabled
            ).length
            return (
              <TableRow key={`${c.region}/${c.name}`} {...rowLink(href)}>
                <TableCell>
                  <State tone={healthTone[clusterHealth(c.status)]}>{statusWord(c.status)}</State>
                </TableCell>
                <TableCell>
                  <Link href={href} className="font-medium underline-offset-4 hover:underline">
                    {c.name}
                  </Link>
                </TableCell>
                <TableCell className="hidden md:table-cell">{c.version}</TableCell>
                <TableCell className="hidden text-muted-foreground lg:table-cell">{c.region}</TableCell>
                <TableCell className="hidden md:table-cell">{on > 0 && `${on} on`}</TableCell>
                <TableCell>
                  {c.context || ctx ? (
                    <span className="flex items-center gap-2">
                      <ContextLink name={c.context ?? ctx!.name} />
                      {ctx?.current && <span className="text-xs text-muted-foreground">Current</span>}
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
      <Learn page="clusters" count={all.length} />
    </section>
  )
}

// ---- Contexts tab

function ContextsTab() {
  const q = useKubeContexts()
  const { busy, use } = useContextAction()
  const remove = useRemoveContext()
  // The Undo of adding a cluster comes with ?remove=<context>.
  useAsked("remove", !!q.data?.kubectl, remove.open)

  if (q.error && !q.data) return <Failed title="Could not read the kubeconfig" error={q.error} onRetry={refreshContexts} />
  if (!q.data) return <Reading what="the contexts" />
  const data = q.data
  if (!data.kubectl) {
    const cmd = data.install || "brew install kubectl"
    return (
      <Nothing>
        <span className="text-foreground">kubectl is not installed.</span> ferrybox checks contexts and runs their tunnels with it. Install it, then check again:{" "}
        <code className="font-mono text-xs text-foreground">{cmd}</code> <CopyButton text={cmd} label="Copy the install command" what="the install command" />
      </Nothing>
    )
  }
  return (
    <section className="flex flex-col gap-3" aria-label="kubectl contexts">
      {data.contexts.length === 0 ? (
        <EmptyPage
          illustration="clusters"
          title="kubectl knows no cluster yet"
          text="A context is a cluster and how to sign in to it, under one name. Add a cluster from the Clusters tab, and kubectl can talk to it."
          action={
            <Button asChild>
              <Link href={clustersPath()}>Open Clusters</Link>
            </Button>
          }
          guide="aws/clusters"
        />
      ) : (
        <Table aria-label="Contexts">
          <TableHeader>
            <TableRow>
              <TableHead>State</TableHead>
              <TableHead>Context</TableHead>
              <TableHead className="hidden lg:table-cell">Cluster</TableHead>
              <TableHead className="hidden xl:table-cell">Namespace</TableHead>
              <TableHead className="hidden md:table-cell">AWS profile</TableHead>
              <TableHead className="w-0">
                <span className="sr-only">Use it</span>
              </TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {[...data.contexts].sort((a, b) => byTone(contextTone(a), contextTone(b))).map((c) => (
              <ContextRow key={c.name} c={c} busy={busy === c.name} onUse={() => use(c)} onRemove={() => remove.open(c.name)} />
            ))}
          </TableBody>
        </Table>
      )}
      {remove.dialog}
      <Learn page="contexts" count={data.contexts.length} />
    </section>
  )
}

// useRemoveContext takes a context out of the kubeconfig, after its dialog
// said what goes. ferrybox backs the file up first.
function useRemoveContext() {
  const [name, setName] = React.useState("")
  const asking = React.useRef("")
  const short = contextShortName(name)
  const confirm = useConfirm<RemoveContextAsk>({
    ask: () => awsClusters.askRemoveContext(asking.current),
    run: (token) => awsClusters.removeContext(asking.current, token),
    title: `Remove ${short} from the kubeconfig?`,
    body: (a) => (
      <>
        <dl className="grid grid-cols-[5rem_minmax(0,1fr)] gap-x-4 gap-y-2 text-foreground">
          <dt className="text-muted-foreground">Removes</dt>
          <dd className="wrap-anywhere">
            The context{a.cluster && a.user ? ", its cluster and its user" : a.cluster ? " and its cluster" : a.user ? " and its user" : ""}
          </dd>
          <dt className="text-muted-foreground">From</dt>
          <dd className="font-mono text-xs break-all">{a.file}</dd>
          <dt className="text-muted-foreground">Backup in</dt>
          <dd className="font-mono text-xs break-all">{a.backup_dir}</dd>
        </dl>
        {(!a.cluster || !a.user) && <p>What another context uses too stays.</p>}
        {a.current && <p>It is the current context: kubectl has none after this, until you pick one with Use.</p>}
        <p>Nothing changes in the cluster itself.</p>
      </>
    ),
    action: "Remove from kubeconfig",
    success: `Removed ${short} from the kubeconfig`,
    error: `${short} was not removed`,
    invalidate: [clusterKeys.lists, clusterKeys.contexts],
    stale: (e) => e instanceof ApiError && e.status === 409,
  })
  const open = (context: string) => {
    asking.current = context
    setName(context)
    confirm.open()
  }
  return { open, dialog: confirm.dialog }
}

function ContextRow({ c, busy, onUse, onRemove }: { c: KubeContext; busy: boolean; onUse: () => void; onRemove: () => void }) {
  const short = contextShortName(c.name)
  const page = c.eks_cluster && c.profile ? clusterPath(c.profile, c.eks_cluster) : undefined
  return (
    <TableRow>
      <TableCell>
        <ContextState c={c} />
      </TableCell>
      <TableCell title={c.name}>
        {page ? (
          <Link href={page} className="font-medium underline-offset-4 hover:underline">
            {short}
          </Link>
        ) : (
          <span className="font-medium">{short}</span>
        )}
        {c.current && <span className="ml-2 text-xs text-muted-foreground">Current</span>}
        <Why text={c.health.error && sentence(c.health.error)} />
      </TableCell>
      <TableCell className="hidden text-muted-foreground lg:table-cell" title={c.cluster}>
        {c.eks_cluster ?? contextShortName(c.cluster)}
      </TableCell>
      <TableCell className="hidden text-muted-foreground xl:table-cell">{c.namespace ?? "default"}</TableCell>
      <TableCell className="hidden md:table-cell">
        {c.profile && (
          <Link href={sessionPath(c.profile)} className="text-muted-foreground underline-offset-4 hover:text-foreground hover:underline">
            {c.profile}
          </Link>
        )}
      </TableCell>
      <TableCell className="py-1.5 text-right">
        <span className="inline-flex items-center gap-2">
          {c.health.state === "aws-signed-out" && c.profile && (
            <Button size="sm" variant="outline" className="max-sm:hidden" asChild>
              <Link href={sessionPath(c.profile)}>Sign in</Link>
            </Button>
          )}
          {!c.current && <UseContextButton c={c} busy={busy} onUse={onUse} />}
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button variant="ghost" size="icon-sm" aria-label={`More for ${short}`}>
                <EllipsisIcon />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end" className="w-auto min-w-44">
              <DropdownMenuItem variant="destructive" onSelect={onRemove}>
                <Trash2Icon />
                Remove from kubeconfig…
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        </span>
      </TableCell>
    </TableRow>
  )
}
