import * as React from "react"
import { AlertTriangleIcon, CableIcon, RefreshCwIcon } from "lucide-react"
import { toast } from "sonner"

import { AWSSignInDialog } from "@/components/aws-sign-in"
import { HistorySection, LogSection } from "@/components/forward-sections"
import { Details, Facts, Failed, Field, Nothing, PageHeader, Reading, Section } from "@/components/page"
import { State, Why, healthTone } from "@/components/state"
import { ProfileLink, TunnelActions, TunnelFacts, TunnelNeedsTool } from "@/components/tunnel-panels"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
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
import { runAction } from "@/lib/actions"
import { awsSignedOut } from "@/lib/api"
import { awsClusters, checkPortForward, clusterForwards, clusterHealth, clusterKeys, clusterPath, contextFor, contextShortName, forwardTarget, parsePortSpec, type AWSCluster, type KubeContext, type ResourceKind } from "@/lib/aws-clusters"
import { awsDBKeys, tunnelLocal, type Forward } from "@/lib/aws-databases"
import { dayText, sentence, timeAgo } from "@/lib/format"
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
import { CopyButton, NoProfiles, SignedOut, TunnelBadge, errorText, expectTunnel, statusWord, tunnelReason, useAWSProfile, useTunnelControls } from "@/pages/aws-databases"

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

  if (!profileName || (!load.data && !load.error)) {
    return (
      <>
        <PageHeader title={name} />
        {status.error && !status.data ? (
          <Failed title="Could not read the AWS profiles" error={status.error} onRetry={() => void status.refresh()} />
        ) : status.loading || profileName ? (
          <Reading what="the cluster" />
        ) : (
          <NoProfiles />
        )}
      </>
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
      onSignIn={signInFor}
    />
  )

  if (!c) {
    // AWS cannot list it now (signed out, or gone): its port-forwards, if
    // any are kept, still have their state, history and log to show.
    const signedOut = !!profile?.needs_sign_in || awsSignedOut(load.error)
    return (
      <>
        <PageHeader title={name} actions={context && <OpenTunnelButton canOpen onOpen={() => setOpening(true)} />} />
        {signedOut ? (
          <SignedOut profile={profileName} session={profile?.sso_session} what="clusters" onSignIn={setSignIn} />
        ) : load.error ? (
          <Failed title={`Could not list the clusters of ${profileName}`} error={load.error} onRetry={() => void askAgain(profileName, region)} />
        ) : (
          <Nothing>AWS lists no such cluster for {profileName}. It may be in another account or region, or gone.</Nothing>
        )}
        {(fwds.length > 0 || context) && forwardsPart}
        {openDialog}
        {signInDialog}
      </>
    )
  }

  return (
    <>
      <PageHeader
        title={c.name}
        summary={<State tone={healthTone[clusterHealth(c.status)]}>{statusWord(c.status)}</State>}
        actions={
          <>
            <Button variant="ghost" size="icon" aria-label="Ask AWS again" title="Ask AWS again" disabled={load.loading} onClick={() => askAgain(profileName, region)}>
              {load.loading ? <Spinner /> : <RefreshCwIcon />}
            </Button>
            <OpenTunnelButton canOpen={!!context} onOpen={() => setOpening(true)} />
          </>
        }
      />

      <Facts
        items={[
          ["Kubernetes", c.version],
          ["Region", c.region],
          ["AWS profile", <ProfileLink key="p" profile={profileName} />],
          ...(c.created ? ([["Made", timeAgo(c.created)]] as [string, React.ReactNode][]) : []),
        ]}
      />

      <Section
        title="kubectl"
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

      <Details>
        <Section title="Cluster">
          <Field label="Endpoint">
            {c.endpoint ? (
              <span className="flex min-w-0 items-center gap-1">
                <span className="truncate font-mono text-xs">{c.endpoint}</span>
                <CopyButton text={c.endpoint} label="Copy the endpoint" what="the endpoint" />
              </span>
            ) : (
              <span className="text-muted-foreground">None yet</span>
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
              <span title={c.created}>{dayText(c.created)}</span>
              <span className="text-muted-foreground"> · {timeAgo(c.created)}</span>
            </Field>
          )}
        </Section>
      </Details>

      {openDialog}
      {add.dialog}
      {signInDialog}
    </>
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
          Not in the kubeconfig yet; tunnels need it. Adding it backs up {file ?? "the file"} first.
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
        <Field label="State">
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
      {file && (
        <Field label="Kubeconfig">
          <span className="font-mono text-xs">{file}</span>
        </Field>
      )}
    </>
  )
}

// OpenTunnelButton opens a tunnel to a service or pod.
function OpenTunnelButton({ canOpen, onOpen }: { canOpen: boolean; onOpen: () => void }) {
  return (
    <Button disabled={!canOpen} title={canOpen ? undefined : "Add the cluster to the kubeconfig first"} onClick={onOpen}>
      <CableIcon data-icon="inline-start" />
      Open tunnel
    </Button>
  )
}

// ForwardsPart is the cluster's kubectl port-forwards: a table, then the
// chosen one's state, actions, history and log.
function ForwardsPart({
  forwards,
  selected,
  page,
  canOpen,
  onSignIn,
}: {
  forwards: Forward[]
  selected?: Forward
  page: string
  canOpen: boolean
  onSignIn: (awsProfile?: string) => void
}) {
  return (
    <>
      <Section
        title="Tunnels"
        plain
      >
        {forwards.length === 0 ? (
          <Nothing>{canOpen ? "None yet. Open one to reach a service of this cluster from this Mac." : "None yet. Add the cluster to the kubeconfig first."}</Nothing>
        ) : (
          <Table aria-label="Tunnels">
            <TableHeader>
              <TableRow>
                <TableHead>State</TableHead>
                <TableHead>Leads to</TableHead>
                <TableHead className="hidden sm:table-cell">Port</TableHead>
                <TableHead className="w-0">
                  <span className="sr-only">On or off</span>
                </TableHead>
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
        )}
      </Section>
      {selected && (
        <>
          <Section
            title={selected.resource ?? "Tunnel"}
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
          />
          <LogSection
            key={`l${selected.id}`}
            f={selected}
            label={`Log of the tunnel on localhost:${selected.bindPort}`}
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
      <TableCell>
        <TunnelBadge f={f} />
      </TableCell>
      <TableCell className="whitespace-normal">
        <Link href={href} className="font-medium underline-offset-4 hover:underline">
          {forwardTarget(f)}
        </Link>
        <span className="block text-xs text-muted-foreground sm:hidden">{local}</span>
        <Why text={reason} />
      </TableCell>
      <TableCell className="hidden sm:table-cell">{local}</TableCell>
      <TableCell className="text-right">
        <Switch checked={f.enabled} disabled={busy} onCheckedChange={flip} aria-label={`Tunnel on ${local}`} />
        {dialog}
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
          title: `Tunnel to ${check.resource} saved: starting`,
          description: `localhost:${local} to ${check.resource}:${remote} in ${ns.trim() || "the default namespace"}. It says here when it is connected.`,
        },
        error: `Could not open the tunnel to ${check.resource}`,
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
          <DialogTitle>Open a tunnel to {clusterName}</DialogTitle>
          <DialogDescription>
            A port on this Mac leads to a service or pod, with kubectl port-forward in {contextShortName(context)}.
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
              <AlertTitle>Could not save the tunnel</AlertTitle>
              <AlertDescription>{error}</AlertDescription>
            </Alert>
          )}
          <DialogFooter>
            <Button type="button" variant="outline" disabled={saving} onClick={onClose}>
              Cancel
            </Button>
            <Button type="submit" disabled={saving || (touched && !check.ok) || !!check.taken || !!check.local || !!check.remote || !!check.namespace}>
              {saving ? <Spinner data-icon="inline-start" /> : <CableIcon data-icon="inline-start" />}
              Open tunnel
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

