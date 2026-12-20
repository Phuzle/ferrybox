import * as React from "react"
import {
  AlertTriangleIcon,
  ArrowLeftIcon,
  CableIcon,
  RefreshCwIcon,
  ShipWheelIcon,
} from "lucide-react"
import { toast } from "sonner"

import { AWSSignInDialog } from "@/components/aws-sign-in"
import { Field, HistorySection, LogSection, Section } from "@/components/forward-sections"
import { HealthDot } from "@/components/health-dot"
import { ProfileLink, TunnelActions, TunnelFacts, TunnelNeedsTool } from "@/components/tunnel-panels"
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
import { Label } from "@/components/ui/label"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { Skeleton } from "@/components/ui/skeleton"
import { Spinner } from "@/components/ui/spinner"
import { Switch } from "@/components/ui/switch"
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
  awsClusters,
  checkPortForward,
  clusterForwards,
  clusterHealth,
  clusterKeys,
  clusterPath,
  clustersPath,
  contextFor,
  contextShortName,
  forwardTarget,
  parsePortSpec,
  type AWSCluster,
  type KubeContext,
  type ResourceKind,
} from "@/lib/aws-clusters"
import { awsDBKeys, tunnelLocal, type Forward } from "@/lib/aws-databases"
import { sentence, timeAgo } from "@/lib/format"
import { queryCache } from "@/lib/query"
import { Link, rowLink, useSearchParam, withSearch } from "@/lib/router"
import {
  AddToKubeconfigButton,
  askAgain,
  ContextHealth,
  useAddToKubeconfig,
  useClusters,
  useContextAction,
  useKubeContexts,
  UseContextButton,
} from "@/pages/aws-clusters"
import {
  CopyButton,
  errorText,
  expectTunnel,
  SignedOut,
  TunnelBadge,
  tunnelReason,
  useAWSProfile,
  useTunnelControls,
} from "@/pages/aws-databases"

// AWSClusterPage is one EKS cluster's own page (/aws/clusters/:name
// ?profile=[&region=], convention 2): its fields, its kubeconfig context
// with its health, and its kubectl port-forwards, each with its actions,
// history and live log.
export function AWSClusterPage({ name }: { name: string }) {
  const { status, forwards, profiles, profileName, profile } = useAWSProfile()
  const region = useSearchParam("region")
  const picked = Number(useSearchParam("forward") ?? 0)
  const load = useClusters(profileName, region)
  const contexts = useKubeContexts()
  const add = useAddToKubeconfig()
  const ctxUse = useContextAction()
  const [signIn, setSignIn] = React.useState<string>()
  const [opening, setOpening] = React.useState(false)

  const c = load.data?.clusters.find((x) => x.name === name)
  const ctx = contextFor(contexts.data?.contexts, c ?? { name, region }, profileName)
  const allForwards = forwards.data?.forwards ?? []
  const fwds = clusterForwards(allForwards, { name, context: c?.context ?? ctx?.name }, profileName)
  const selected = fwds.find((f) => f.id === picked) ?? fwds[0]
  const page = profileName ? clusterPath(profileName, name, region) : ""

  // signInFor opens the sign-in of an AWS profile's SSO session (a
  // forward's, else the listing profile's).
  const signInFor = (awsProfile?: string) => {
    const p = profiles.find((x) => x.profile === (awsProfile || profileName))
    if (p?.sso_session) setSignIn(p.sso_session)
  }
  const signInDialog = signIn && (
    <AWSSignInDialog
      session={signIn}
      onClose={() => setSignIn(undefined)}
      onDone={() => {
        setSignIn(undefined)
        queryCache.invalidate([awsDBKeys.status, clusterKeys.lists, clusterKeys.contexts, clusterKeys.forwards])
      }}
    />
  )

  if (status.loading || (!load.data && !load.error && profileName)) {
    return (
      <div className="flex flex-col gap-4">
        <Skeleton className="h-10 w-64" />
        <Skeleton className="h-48 w-full" />
      </div>
    )
  }
  if (!profileName) {
    return (
      <Alert variant="destructive">
        <AlertTriangleIcon />
        <AlertTitle>No AWS profile to list clusters with</AlertTitle>
        <AlertDescription>
          {status.error ? errorText(status.error) : "Add one on the AWS Sessions page."}
        </AlertDescription>
      </Alert>
    )
  }

  // The context port-forwards run in: the cluster's (also when AWS cannot
  // list it now, from the kubeconfig).
  const context = c?.context ?? ctx?.name
  const openDialog = opening && context && (
    <OpenPortForwardDialog
      clusterName={name}
      context={context}
      namespace={ctx?.namespace}
      taken={allForwards.map((f) => f.bindPort)}
      onClose={() => setOpening(false)}
    />
  )
  const forwardsPart = (
    <ForwardsPart
      forwards={fwds}
      selected={selected}
      page={page}
      canOpen={!!context}
      onOpen={() => setOpening(true)}
      onSignIn={signInFor}
    />
  )

  if (!c) {
    // AWS cannot list it now (signed out, or gone): its port-forwards, if
    // any are kept, still have their state, history and log to show.
    const signedOut = !!profile?.needs_sign_in || awsSignedOut(load.error)
    return (
      <div className="flex max-w-4xl flex-col gap-8">
        {signedOut ? (
          <SignedOut profile={profileName} session={profile?.sso_session} what="clusters" onSignIn={setSignIn} />
        ) : (
          <Empty className={fwds.length ? undefined : "flex-1"}>
            <EmptyHeader>
              <EmptyMedia variant="icon">
                <ShipWheelIcon />
              </EmptyMedia>
              <EmptyTitle>
                No cluster {name} in {profileName}
              </EmptyTitle>
              <EmptyDescription>
                {load.error
                  ? errorText(load.error)
                  : "AWS does not list it for this profile: it may be in another account or region, or gone."}
              </EmptyDescription>
            </EmptyHeader>
            <EmptyContent>
              <Button variant="outline" asChild>
                <Link href={clustersPath(profileName)}>
                  <ArrowLeftIcon data-icon="inline-start" />
                  Clusters of {profileName}
                </Link>
              </Button>
            </EmptyContent>
          </Empty>
        )}
        {(fwds.length > 0 || context) && forwardsPart}
        {openDialog}
        {signInDialog}
      </div>
    )
  }

  return (
    <div className="flex max-w-4xl flex-col gap-8">
      <header className="flex flex-wrap items-start justify-between gap-4">
        <div className="flex min-w-0 flex-col gap-1">
          <div className="flex flex-wrap items-center gap-2">
            <h1 className="truncate text-3xl font-semibold tracking-tight">{c.name}</h1>
            <Badge variant="outline">EKS {c.version}</Badge>
            {ctx?.current && <Badge variant="secondary">current context</Badge>}
          </div>
          <p className="flex items-center gap-2 text-muted-foreground">
            <HealthDot state={clusterHealth(c.status)} />
            {c.status} · {profileName} ({c.region})
          </p>
        </div>
        <Button variant="outline" disabled={load.loading} onClick={() => askAgain(profileName, region)}>
          {load.loading ? <Spinner data-icon="inline-start" /> : <RefreshCwIcon data-icon="inline-start" />}
          Ask AWS again
        </Button>
      </header>

      <Section title="Cluster">
        <Field label="Status">
          <span className="flex items-center gap-2">
            <HealthDot state={clusterHealth(c.status)} />
            {c.status}
          </span>
        </Field>
        <Field label="Kubernetes">
          {c.version}
          {c.platform_version && <span className="text-muted-foreground"> · platform {c.platform_version}</span>}
        </Field>
        <Field label="Region">{c.region}</Field>
        <Field label="Endpoint">
          {c.endpoint ? (
            <span className="flex min-w-0 items-center gap-1">
              <span className="truncate font-mono text-xs">{c.endpoint}</span>
              <CopyButton text={c.endpoint} label="Copy the endpoint" what="the endpoint" />
            </span>
          ) : (
            <span className="text-muted-foreground">none yet (status {c.status})</span>
          )}
        </Field>
        <Field label="ARN">
          <span className="flex min-w-0 items-center gap-1">
            <span className="truncate font-mono text-xs">{c.arn}</span>
            <CopyButton text={c.arn} label="Copy the ARN" what="the ARN" />
          </span>
        </Field>
        {c.created && (
          <Field label="Created">
            <span title={c.created}>{new Date(c.created).toLocaleDateString()}</span>
            <span className="text-muted-foreground"> · {timeAgo(c.created)}</span>
          </Field>
        )}
        <Field label="AWS profile">
          <ProfileLink profile={profileName} />
          {profile?.sso_session && <span className="text-muted-foreground"> · SSO {profile.sso_session}</span>}
          {profile?.role && <span className="text-muted-foreground"> · {profile.role}</span>}
        </Field>
        <Field label="Listed with">
          <Link href={clustersPath(profileName)} className="underline underline-offset-4">
            Clusters of {profileName}
          </Link>
          {profile?.account && <span className="text-muted-foreground"> · account {profile.account}</span>}
        </Field>
      </Section>

      <Section
        title="Kubeconfig context"
        actions={
          ctx ? (
            <UseContextButton c={ctx} busy={ctxUse.busy === ctx.name} onUse={() => ctxUse.use(ctx)} />
          ) : c.context ? null : (
            <AddToKubeconfigButton
              cluster={c}
              busy={add.busy === c.name}
              onAdd={() => add.ask(c, profileName, load.data?.region)}
            />
          )
        }
      >
        <ContextFields
          cluster={c}
          ctx={ctx}
          file={contexts.data?.file ?? load.data?.kubeconfig}
          kubectlMissing={contexts.data?.kubectl === false ? (contexts.data.install ?? "brew install kubectl") : undefined}
        />
      </Section>

      {forwardsPart}

      {openDialog}
      {add.dialog}
      {signInDialog}
    </div>
  )
}

function ContextFields({
  cluster,
  ctx,
  file,
  kubectlMissing,
}: {
  cluster: AWSCluster
  ctx?: KubeContext
  file?: string
  kubectlMissing?: string
}) {
  const name = ctx?.name ?? cluster.context
  if (!name) {
    return (
      <Field label="Context">
        <span className="text-muted-foreground">
          Not in the kubeconfig yet. Add to kubeconfig runs aws eks update-kubeconfig for it, after a backup of{" "}
          {file ?? "the file"}; port-forwards need it.
        </span>
      </Field>
    )
  }
  return (
    <>
      <Field label="Context">
        <span className="font-medium">{contextShortName(name)}</span>
        {contextShortName(name) !== name && (
          <span className="block truncate font-mono text-xs text-muted-foreground" title={name}>
            {name}
          </span>
        )}
      </Field>
      {ctx && (
        <Field label="Health">
          <ContextHealth c={ctx} detail />
        </Field>
      )}
      {kubectlMissing && (
        <Field label="kubectl">
          <span className="text-destructive">not installed:</span>{" "}
          <code className="rounded bg-muted px-1.5 py-0.5 font-mono text-xs">{kubectlMissing}</code>
          <CopyButton text={kubectlMissing} label="Copy the install command" what="the install command" />
        </Field>
      )}
      {ctx && <Field label="Namespace">{ctx.namespace ?? <span className="text-muted-foreground">default</span>}</Field>}
      {ctx && <Field label="Current">{ctx.current ? "Yes: kubectl uses it" : "No"}</Field>}
      {file && (
        <Field label="Kubeconfig">
          <span className="font-mono text-xs">{file}</span>
        </Field>
      )}
    </>
  )
}

// ForwardsPart is the cluster's kubectl port-forwards: a table, then the
// chosen one's state, actions, history and log.
function ForwardsPart({
  forwards,
  selected,
  page,
  canOpen,
  onOpen,
  onSignIn,
}: {
  forwards: Forward[]
  selected?: Forward
  page: string
  canOpen: boolean
  onOpen: () => void
  onSignIn: (awsProfile?: string) => void
}) {
  return (
    <>
      <Section
        title="Port-forwards"
        plain
        actions={
          <Tooltip>
            <TooltipTrigger asChild>
              <span tabIndex={canOpen ? undefined : 0} className="inline-flex">
                <Button size="sm" disabled={!canOpen} onClick={onOpen}>
                  <CableIcon data-icon="inline-start" />
                  Open port-forward
                </Button>
              </span>
            </TooltipTrigger>
            <TooltipContent className="max-w-72">
              {canOpen
                ? "Forward a local port to a service or pod with kubectl; ferrybox keeps it running"
                : "Add the cluster to the kubeconfig first: kubectl port-forward needs its context"}
            </TooltipContent>
          </Tooltip>
        }
      >
        {forwards.length === 0 ? (
          <p className="text-sm text-muted-foreground">
            {canOpen
              ? "No port-forwards yet. Open one to reach a service or pod of the cluster from this Mac."
              : "No port-forwards yet. Add the cluster to the kubeconfig, then open one."}
          </p>
        ) : (
          <div className="rounded-lg border">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead className="w-12">On</TableHead>
                  <TableHead>Local</TableHead>
                  <TableHead>Goes to</TableHead>
                  <TableHead className="hidden sm:table-cell">State</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {forwards.map((f) => (
                  <ForwardRow
                    key={f.id}
                    f={f}
                    selected={f.id === selected?.id}
                    href={withSearch(page.split("?")[0], { forward: String(f.id) }, page.split("?")[1])}
                  />
                ))}
              </TableBody>
            </Table>
          </div>
        )}
      </Section>
      {selected && (
        <>
          <Section
            title={`${selected.resource ?? "Port-forward"} on ${tunnelLocal(selected)}`}
            actions={
              <TunnelActions key={selected.id} f={selected} onSignIn={() => onSignIn(selected.awsProfile)} />
            }
          >
            <TunnelFacts f={selected}>
              <Field label="Local address">
                <span className="flex items-center gap-1">
                  <span className="font-mono text-xs">{tunnelLocal(selected)}</span>
                  <CopyButton text={tunnelLocal(selected)} label="Copy the local address" what="the local address" />
                </span>
              </Field>
              <Field label="Goes to">{forwardTarget(selected)}</Field>
              <Field label="Context">
                <span title={selected.host}>{contextShortName(selected.host)}</span>
                {selected.awsProfile && (
                  <span className="text-muted-foreground">
                    {" "}
                    · as <ProfileLink profile={selected.awsProfile} />
                  </span>
                )}
              </Field>
            </TunnelFacts>
          </Section>
          {selected.state === "needs-tool" && <TunnelNeedsTool key={`t${selected.id}`} f={selected} />}
          <HistorySection
            key={`h${selected.id}`}
            f={selected}
            empty="Nothing yet: entries come as the port-forward starts, connects or drops."
          />
          <LogSection
            key={`l${selected.id}`}
            f={selected}
            noun="port-forward"
            title="Port-forward log"
            label={`Log of the port-forward on localhost:${selected.bindPort}`}
            empty="Nothing in the log yet: ferrybox writes here when the port-forward starts, with what kubectl says."
          />
        </>
      )}
    </>
  )
}

function ForwardRow({ f, selected, href }: { f: Forward; selected: boolean; href: string }) {
  const { busy, local, flip, dialog } = useTunnelControls(f)
  const reason = tunnelReason(f)
  return (
    <TableRow data-state={selected ? "selected" : undefined} aria-selected={selected} {...rowLink(href)}>
      <TableCell className="align-top">
        <Switch
          checked={f.enabled}
          disabled={busy}
          onCheckedChange={flip}
          aria-label={`Port-forward on ${local} ${f.enabled ? "on" : "off"}`}
        />
        {dialog}
      </TableCell>
      <TableCell className="align-top">
        <Link href={href} className="font-mono text-xs underline-offset-4 hover:underline">
          {local}
        </Link>
        <div className="mt-1 sm:hidden">
          <TunnelBadge f={f} />
        </div>
      </TableCell>
      <TableCell className="min-w-40 align-top text-sm break-words whitespace-normal">{forwardTarget(f)}</TableCell>
      <TableCell className="hidden align-top sm:table-cell">
        <div className="flex flex-col gap-1">
          <TunnelBadge f={f} />
          {reason && (
            <span className={`block max-w-48 truncate text-xs ${f.lastError ? "text-destructive" : "text-muted-foreground"}`} title={reason}>
              {reason}
            </span>
          )}
        </div>
      </TableCell>
    </TableRow>
  )
}

// freeLocalPort suggests a local port: want, unless a saved forward uses it.
function freeLocalPort(want: number, taken: number[]) {
  let p = want
  while (taken.includes(p) && p < 65535) p++
  return p
}

function OpenPortForwardDialog({
  clusterName,
  context,
  namespace,
  taken,
  onClose,
}: {
  clusterName: string
  context: string
  namespace?: string
  taken: number[]
  onClose: () => void
}) {
  const [ns, setNs] = React.useState(namespace || "default")
  const [kind, setKind] = React.useState<ResourceKind>("svc")
  const [name, setName] = React.useState("")
  const [local, setLocal] = React.useState(() => String(freeLocalPort(8080, taken)))
  const [remote, setRemote] = React.useState("80")
  const [touched, setTouched] = React.useState(false)
  const [saving, setSaving] = React.useState(false)
  const [error, setError] = React.useState<string>()
  const check = checkPortForward({ namespace: ns, kind, name, local, remote }, taken)

  // A pasted "8080:80" fills both ports.
  const onLocal = (v: string) => {
    const both = v.includes(":") ? parsePortSpec(v) : undefined
    if (both) {
      setLocal(String(both.local))
      setRemote(String(both.remote))
    } else setLocal(v.replace(/\D/g, ""))
  }

  const open = async () => {
    setTouched(true)
    if (!check.ok || !check.resource || !check.spec) return
    setSaving(true)
    setError(undefined)
    const r = await runAction(
      () => awsClusters.openPortForward({ host: context, namespace: ns.trim(), resource: check.resource!, spec: check.spec! }),
      {
        success: {
          title: `Port-forward to ${check.resource} saved: starting`,
          description: `localhost:${local} to ${check.resource}:${remote} in ${ns.trim() || "the default namespace"}. It says here when it is connected.`,
        },
        error: `Could not open the port-forward to ${check.resource}`,
        invalidate: clusterKeys.forwards,
      }
    )
    setSaving(false)
    if (r.ok) {
      if (r.value.forward.enabled) expectTunnel(r.value.forward)
      if (r.value.warning) toast.warning(sentence(r.value.warning))
      onClose()
      return
    }
    setError(errorText(r.error))
  }

  return (
    <Dialog open onOpenChange={(o) => !o && !saving && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>Open a port-forward to {clusterName}</DialogTitle>
          <DialogDescription>
            kubectl port-forward on context {contextShortName(context)} forwards a port on this Mac to a service or pod.
            ferrybox keeps it running and starts it again when it drops.
          </DialogDescription>
        </DialogHeader>
        <form
          className="flex flex-col gap-4"
          onSubmit={(e) => {
            e.preventDefault()
            void open()
          }}
        >
          <div className="flex flex-col gap-2">
            <Label htmlFor="pf-namespace">Namespace</Label>
            <Input
              id="pf-namespace"
              value={ns}
              aria-invalid={!!check.namespace}
              onChange={(e) => setNs(e.target.value)}
              autoComplete="off"
            />
            {check.namespace ? (
              <p className="text-xs text-destructive">{check.namespace}</p>
            ) : (
              <p className="text-xs text-muted-foreground">
                {ns.trim() ? "The service or pod's namespace." : "Empty: the context's default namespace."}
              </p>
            )}
          </div>
          <div className="flex flex-col gap-2">
            <Label htmlFor="pf-name">Service or pod</Label>
            <div className="flex gap-2">
              <Select value={kind} onValueChange={(v) => setKind(v as ResourceKind)}>
                <SelectTrigger className="w-28" aria-label="Kind">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="svc">svc</SelectItem>
                  <SelectItem value="pod">pod</SelectItem>
                </SelectContent>
              </Select>
              <Input
                id="pf-name"
                className="flex-1"
                placeholder={kind === "svc" ? "web" : "web-6d4cf56db6-abcde"}
                value={name}
                aria-invalid={touched && !!check.name}
                onChange={(e) => setName(e.target.value)}
                autoComplete="off"
                autoFocus
              />
            </div>
            {touched && check.name ? (
              <p className="text-xs text-destructive">{check.name}</p>
            ) : (
              <p className="text-xs text-muted-foreground">
                {kind === "svc" ? "A service: kubectl picks one of its pods." : "One pod, by its full name."}
              </p>
            )}
          </div>
          <div className="grid grid-cols-2 gap-4">
            <div className="flex flex-col gap-2">
              <Label htmlFor="pf-local">Local port</Label>
              <Input
                id="pf-local"
                inputMode="numeric"
                value={local}
                aria-invalid={!!check.local || !!check.taken}
                onChange={(e) => onLocal(e.target.value)}
              />
              {check.local ? (
                <p className="text-xs text-destructive">{check.local}</p>
              ) : check.taken ? (
                <p className="text-xs text-destructive">Another saved forward uses {local}.</p>
              ) : (
                <p className="text-xs text-muted-foreground">Clients connect to localhost:{local}.</p>
              )}
            </div>
            <div className="flex flex-col gap-2">
              <Label htmlFor="pf-remote">Remote port</Label>
              <Input
                id="pf-remote"
                inputMode="numeric"
                value={remote}
                aria-invalid={!!check.remote}
                onChange={(e) => setRemote(e.target.value.replace(/\D/g, ""))}
              />
              {check.remote ? (
                <p className="text-xs text-destructive">{check.remote}</p>
              ) : (
                <p className="text-xs text-muted-foreground">The {kind === "svc" ? "service's" : "pod's"} port.</p>
              )}
            </div>
          </div>
          {error && (
            <Alert variant="destructive">
              <AlertTriangleIcon />
              <AlertTitle>Could not save the port-forward</AlertTitle>
              <AlertDescription>{error}</AlertDescription>
            </Alert>
          )}
          <DialogFooter>
            <Button type="button" variant="outline" disabled={saving} onClick={onClose}>
              Cancel
            </Button>
            <Button type="submit" disabled={saving || (touched && !check.ok) || !!check.taken || !!check.local || !!check.remote || !!check.namespace}>
              {saving ? <Spinner data-icon="inline-start" /> : <CableIcon data-icon="inline-start" />}
              Open port-forward
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

