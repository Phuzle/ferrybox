import * as React from "react"
import {
  AlertTriangleIcon,
  CircleXIcon,
  CloudIcon,
  ExternalLinkIcon,
  LogInIcon,
  PlusIcon,
  RefreshCwIcon,
  StarIcon,
} from "lucide-react"
import { toast } from "sonner"

import { HealthDot } from "@/components/health-dot"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import {
  Card,
  CardAction,
  CardContent,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
} from "@/components/ui/card"
import { SelectAllCheckbox } from "@/components/select-all-checkbox"
import { Checkbox } from "@/components/ui/checkbox"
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
import {
  api,
  ApiError,
  awsSignedOut,
  type AWSAccounts,
  type AWSEdit,
  type AWSLogin,
  type AWSProfile,
  type AWSRoleProfile,
  type AWSSSOSession,
  type AWSStatus,
  type HealthState,
} from "@/lib/api"
import { countdown, plural, sentence } from "@/lib/format"
import { useNotifications } from "@/lib/notifications"
import { usePoll } from "@/lib/use-poll"

// useNow ticks every second, for countdowns.
function useNow() {
  const [now, setNow] = React.useState(() => Date.now())
  React.useEffect(() => {
    const id = window.setInterval(() => setNow(Date.now()), 1000)
    return () => window.clearInterval(id)
  }, [])
  return now
}

function errorText(e: unknown) {
  return e instanceof Error ? e.message : String(e)
}

const backupNote =
  "ferrybox saves a backup of ~/.aws/config in ~/.aws/ferrybox/backups before it writes, and keeps your own profiles and comments as they are."

// A session's state, from its token and the clock.
type SessionState = "signed-in" | "expiring" | "expired" | "signed-out"

function sessionState(s: AWSSSOSession, now: number, warnMs: number): SessionState {
  const at = s.token.expires_at ? new Date(s.token.expires_at).getTime() : 0
  if (!at) return "signed-out"
  if (at <= now) return "expired"
  if (at - now < warnMs) return "expiring"
  return "signed-in"
}

const stateDot: Record<SessionState, HealthState> = {
  "signed-in": "up",
  expiring: "slow",
  expired: "down",
  "signed-out": "unknown",
}

export function AWSSessionsPage() {
  const status = usePoll(api.awsStatus, 15_000)
  const sso = usePoll(api.awsSSO, 15_000)
  const [refreshing, setRefreshing] = React.useState<string | null>(null)
  const [signIn, setSignIn] = React.useState<string | null>(null)
  const [adding, setAdding] = React.useState(false)
  const [pickFor, setPickFor] = React.useState<string | null>(null)
  const now = useNow()

  const { last } = useNotifications()
  React.useEffect(() => {
    if (last?.kind.startsWith("aws.")) {
      status.refresh()
      sso.refresh()
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [last])

  const reload = () => {
    status.refresh()
    sso.refresh()
  }

  const refresh = async (profile: string, label: string) => {
    setRefreshing(label)
    try {
      await api.awsRefresh(profile)
      reload()
    } catch (e) {
      toast.error("Refresh failed", { description: errorText(e) })
    } finally {
      setRefreshing(null)
    }
  }

  const warnMs = (status.data?.warn_minutes_effective ?? 15) * 60_000
  const sessions = sso.data?.sessions ?? []
  const profiles = status.data?.profiles ?? []

  return (
    <div className="flex flex-col gap-6">
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div>
          <h1 className="text-3xl font-semibold tracking-tight">AWS sessions</h1>
          <p className="text-muted-foreground">
            SSO sign-ins, the profiles they serve, and when they run out. Tokens stay in the AWS CLI's cache.
          </p>
        </div>
        <div className="flex gap-2">
          <Button
            variant="outline"
            disabled={refreshing !== null || profiles.length === 0}
            onClick={() => refresh("", "all")}
          >
            {refreshing === "all" ? <Spinner /> : <RefreshCwIcon />}
            Refresh all
          </Button>
          <Button onClick={() => setAdding(true)}>
            <PlusIcon />
            Add SSO session
          </Button>
        </div>
      </div>

      {(status.error || sso.error) && (
        <Alert variant="destructive">
          <CircleXIcon />
          <AlertTitle>Could not read the AWS state</AlertTitle>
          <AlertDescription>{sentence((status.error ?? sso.error)?.message ?? "")}</AlertDescription>
        </Alert>
      )}

      <ExpiryBanner sessions={sessions} now={now} warnMs={warnMs} onSignIn={setSignIn} />

      <section className="flex flex-col gap-3">
        <h2 className="text-sm font-medium text-muted-foreground">SSO sessions</h2>
        {!sso.data ? (
          sso.error ? (
            <p className="text-sm text-muted-foreground">Not known until the AWS config is read.</p>
          ) : (
            <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-3">
              <Skeleton className="h-40" />
              <Skeleton className="h-40" />
            </div>
          )
        ) : sessions.length === 0 ? (
          <Empty className="border border-dashed">
            <EmptyHeader>
              <EmptyMedia variant="icon">
                <CloudIcon />
              </EmptyMedia>
              <EmptyTitle>No SSO sessions yet</EmptyTitle>
              <EmptyDescription>
                Add your organization's AWS access portal; ferrybox signs you in and turns accounts and roles into
                profiles.
              </EmptyDescription>
            </EmptyHeader>
            <EmptyContent>
              <Button onClick={() => setAdding(true)}>
                <PlusIcon />
                Add SSO session
              </Button>
            </EmptyContent>
          </Empty>
        ) : (
          <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-3">
            {sessions.map((s) => (
              <SessionCard
                key={s.name}
                session={s}
                profiles={profiles.filter((p) => p.sso_session === s.name)}
                now={now}
                warnMs={warnMs}
                refreshing={refreshing === s.name}
                busy={refreshing !== null}
                onRefresh={() => {
                  const p = profiles.find((p) => p.sso_session === s.name)
                  if (p) refresh(p.profile, s.name)
                  else reload()
                }}
                onSignIn={() => setSignIn(s.name)}
                onAddProfiles={() => setPickFor(s.name)}
              />
            ))}
          </div>
        )}
      </section>

      <ProfilesTable
        status={status.data}
        failed={!!status.error}
        now={now}
        warnMs={warnMs}
        refreshing={refreshing}
        onRefresh={(p) => refresh(p, "profile:" + p)}
        onChanged={reload}
      />

      {signIn && (
        <SignInDialog
          session={signIn}
          onClose={() => setSignIn(null)}
          onDone={() => {
            setSignIn(null)
            // Ask aws again now: the screen shows the new sign-in at once.
            api.awsRefresh("").catch(() => {}).finally(reload)
          }}
        />
      )}
      {adding && (
        <AddSessionDialog
          onClose={() => {
            setAdding(false)
            reload()
          }}
        />
      )}
      {pickFor && (
        <PickRolesDialog
          session={pickFor}
          onClose={() => {
            setPickFor(null)
            reload()
          }}
          onSignIn={() => {
            setPickFor(null)
            setSignIn(pickFor)
          }}
        />
      )}
    </div>
  )
}

function ExpiryBanner({
  sessions,
  now,
  warnMs,
  onSignIn,
}: {
  sessions: AWSSSOSession[]
  now: number
  warnMs: number
  onSignIn: (name: string) => void
}) {
  const expired = sessions.filter((s) => sessionState(s, now, warnMs) === "expired")
  const expiring = sessions.filter((s) => sessionState(s, now, warnMs) === "expiring")
  if (expired.length > 0) {
    const first = expired[0]
    return (
      <Alert variant="destructive">
        <CircleXIcon />
        <AlertTitle>
          {expired.length === 1
            ? `The sign-in for ${first.name} has expired`
            : `${expired.length} sign-ins have expired`}
        </AlertTitle>
        <AlertDescription>
          <p>Tunnels and tools using these profiles stop until you sign in again; ferrybox resumes them after.</p>
          <Button size="sm" variant="outline" className="mt-2" onClick={() => onSignIn(first.name)}>
            <LogInIcon />
            Sign in to {first.name}
          </Button>
        </AlertDescription>
      </Alert>
    )
  }
  if (expiring.length > 0) {
    const first = expiring[0]
    const left = (new Date(first.token.expires_at!).getTime() - now) / 1000
    return (
      <Alert className="border-amber-500/40 text-amber-900 dark:text-amber-200">
        <AlertTriangleIcon />
        <AlertTitle>
          {first.name} signs out in {countdown(left)}
        </AlertTitle>
        <AlertDescription>
          <p>Sign in again now to keep your tunnels and tools running.</p>
          <Button size="sm" variant="outline" className="mt-2" onClick={() => onSignIn(first.name)}>
            <LogInIcon />
            Sign in again
          </Button>
        </AlertDescription>
      </Alert>
    )
  }
  return null
}

function OwnerBadge({ owner }: { owner: string }) {
  return owner === "ferrybox" ? (
    <Badge variant="secondary">ferrybox</Badge>
  ) : (
    <Badge variant="outline">yours</Badge>
  )
}

function SessionCard({
  session: s,
  profiles,
  now,
  warnMs,
  refreshing,
  busy,
  onRefresh,
  onSignIn,
  onAddProfiles,
}: {
  session: AWSSSOSession
  profiles: AWSProfile[]
  now: number
  warnMs: number
  refreshing: boolean
  busy: boolean
  onRefresh: () => void
  onSignIn: () => void
  onAddProfiles: () => void
}) {
  const state = sessionState(s, now, warnMs)
  const at = s.token.expires_at ? new Date(s.token.expires_at).getTime() : 0
  const left = (at - now) / 1000
  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <HealthDot state={stateDot[state]} />
          {s.name}
        </CardTitle>
        <CardDescription className="truncate" title={s.start_url}>
          {s.start_url} · {s.region}
        </CardDescription>
        <CardAction>
          <OwnerBadge owner={s.owner} />
        </CardAction>
      </CardHeader>
      <CardContent className="flex flex-col gap-1">
        <div
          className={
            "text-2xl font-semibold tracking-tight tabular-nums " +
            (state === "expiring" ? "text-amber-600 dark:text-amber-400" : state === "expired" ? "text-destructive" : "")
          }
        >
          {s.login_running
            ? "Signing in…"
            : state === "signed-out"
              ? "Not signed in"
              : state === "expired"
                ? "Expired"
                : countdown(left)}
        </div>
        <p className="text-sm text-muted-foreground">
          {state === "signed-in" || state === "expiring"
            ? `left on this sign-in · ${plural(profiles.length, "profile")}`
            : `${plural(profiles.length, "profile")} ${profiles.length === 1 ? "waits" : "wait"} for a sign-in`}
        </p>
      </CardContent>
      <CardFooter className="flex flex-wrap gap-2">
        {state === "signed-in" ? (
          <Button size="sm" variant="outline" disabled={busy} onClick={onRefresh}>
            {refreshing ? <Spinner /> : <RefreshCwIcon />}
            Refresh
          </Button>
        ) : (
          <Button size="sm" disabled={s.login_running} onClick={onSignIn}>
            <LogInIcon />
            {state === "signed-out" ? "Sign in" : "Sign in again"}
          </Button>
        )}
        {state === "expiring" && (
          <Button size="sm" variant="outline" disabled={busy} onClick={onRefresh}>
            {refreshing ? <Spinner /> : <RefreshCwIcon />}
            Refresh
          </Button>
        )}
        <Button size="sm" variant="ghost" onClick={onAddProfiles}>
          <PlusIcon />
          Profiles
        </Button>
      </CardFooter>
    </Card>
  )
}

function ProfileState({ p }: { p: AWSProfile }) {
  if (!p.checked_at && !p.error) {
    return (
      <span className="flex items-center gap-2 text-muted-foreground">
        <HealthDot state="unknown" /> not checked
      </span>
    )
  }
  if (p.healthy) {
    return (
      <span className="flex items-center gap-2">
        <HealthDot state="up" /> signed in
      </span>
    )
  }
  const label = p.needs_sign_in ? "sign in" : p.kind === "other" ? "no credentials" : "error"
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <span className="flex items-center gap-2">
          <HealthDot state={p.needs_sign_in || p.kind !== "other" ? "down" : "unknown"} /> {label}
        </span>
      </TooltipTrigger>
      {p.error && <TooltipContent className="max-w-sm">{p.error}</TooltipContent>}
    </Tooltip>
  )
}

function Countdown({ iso, now, warnMs }: { iso?: string; now: number; warnMs: number }) {
  if (!iso) return <span className="text-muted-foreground">-</span>
  const left = (new Date(iso).getTime() - now) / 1000
  if (left <= 0) return <span className="text-destructive">expired</span>
  return (
    <span className={"tabular-nums " + (left * 1000 < warnMs ? "text-amber-600 dark:text-amber-400" : "")}>
      {countdown(left)}
    </span>
  )
}

function ProfilesTable({
  status,
  failed,
  now,
  warnMs,
  refreshing,
  onRefresh,
  onChanged,
}: {
  status?: AWSStatus
  failed: boolean
  now: number
  warnMs: number
  refreshing: string | null
  onRefresh: (profile: string) => void
  onChanged: () => void
}) {
  const [saving, setSaving] = React.useState<string | null>(null)
  const setDefault = async (profile: string) => {
    setSaving(profile)
    try {
      await api.awsSetDefault(profile)
      toast.success(profile ? `New shells use ${profile}` : "No default profile", {
        description: profile ? 'Through eval "$(ferrybox aws env)" in your shell profile.' : undefined,
      })
      onChanged()
    } catch (e) {
      toast.error("Could not set the default profile", { description: errorText(e) })
    } finally {
      setSaving(null)
    }
  }
  return (
    <section className="flex flex-col gap-3">
      <div className="flex items-baseline justify-between gap-2">
        <h2 className="text-sm font-medium text-muted-foreground">Profiles</h2>
        {status?.settings.default_profile && (
          <Button size="xs" variant="ghost" disabled={saving !== null} onClick={() => setDefault("")}>
            Clear default
          </Button>
        )}
      </div>
      {!status ? (
        failed ? (
          <p className="text-sm text-muted-foreground">Not known until the AWS config is read.</p>
        ) : (
          <Skeleton className="h-32" />
        )
      ) : status.profiles.length === 0 ? (
        <p className="text-sm text-muted-foreground">
          No profiles in ~/.aws/config. Add an SSO session, then pick its accounts and roles.
        </p>
      ) : (
        <div className="rounded-lg border">
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>Profile</TableHead>
                <TableHead className="hidden lg:table-cell">Status</TableHead>
                <TableHead className="hidden xl:table-cell">Account</TableHead>
                <TableHead className="hidden xl:table-cell">Role</TableHead>
                <TableHead className="hidden lg:table-cell">Sign-in</TableHead>
                <TableHead className="hidden lg:table-cell">Role session</TableHead>
                <TableHead className="text-right">
                  <span className="sr-only">Actions</span>
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {status.profiles.map((p) => (
                <TableRow key={p.profile}>
                  <TableCell className="font-medium">
                    <span className="flex items-center gap-2">
                      {p.profile}
                      {p.default && <Badge>default</Badge>}
                    </span>
                    <span className="text-xs text-muted-foreground">
                      {p.kind}
                      {p.sso_session ? ` · ${p.sso_session}` : ""}
                    </span>
                    {(p.account || p.role) && (
                      <span className="block text-xs text-muted-foreground xl:hidden">
                        {[p.account, p.role].filter(Boolean).join(" · ")}
                      </span>
                    )}
                    <span className="block text-xs lg:hidden">
                      <ProfileState p={p} />
                    </span>
                    {p.sign_in_expires && (
                      <span className="block text-xs text-muted-foreground lg:hidden">
                        sign-in <Countdown iso={p.sign_in_expires} now={now} warnMs={warnMs} />
                      </span>
                    )}
                  </TableCell>
                  <TableCell className="hidden lg:table-cell">
                    <ProfileState p={p} />
                  </TableCell>
                  <TableCell className="hidden tabular-nums xl:table-cell">{p.account ?? "-"}</TableCell>
                  <TableCell className="hidden xl:table-cell">{p.role ?? "-"}</TableCell>
                  <TableCell className="hidden lg:table-cell">
                    <Countdown iso={p.sign_in_expires} now={now} warnMs={warnMs} />
                  </TableCell>
                  <TableCell className="hidden lg:table-cell">
                    <Countdown iso={p.role_expires} now={now} warnMs={warnMs} />
                  </TableCell>
                  <TableCell>
                    <div className="flex justify-end gap-1">
                      {!p.default && p.kind !== "other" && (
                        <Tooltip>
                          <TooltipTrigger asChild>
                            <Button
                              size="icon-sm"
                              variant="ghost"
                              disabled={saving !== null}
                              onClick={() => setDefault(p.profile)}
                              aria-label={`Make ${p.profile} the default`}
                            >
                              {saving === p.profile ? <Spinner /> : <StarIcon />}
                            </Button>
                          </TooltipTrigger>
                          <TooltipContent>Default for new shells</TooltipContent>
                        </Tooltip>
                      )}
                      {p.kind !== "other" && (
                        <Tooltip>
                          <TooltipTrigger asChild>
                            <Button
                              size="icon-sm"
                              variant="ghost"
                              disabled={refreshing !== null}
                              onClick={() => onRefresh(p.profile)}
                              aria-label={`Check ${p.profile} now`}
                            >
                              {refreshing === "profile:" + p.profile ? <Spinner /> : <RefreshCwIcon />}
                            </Button>
                          </TooltipTrigger>
                          <TooltipContent>Check now (aws sts get-caller-identity)</TooltipContent>
                        </Tooltip>
                      )}
                    </div>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </div>
      )}
    </section>
  )
}

// DiffView shows a unified diff of ~/.aws/config.
function DiffView({ diff }: { diff: string }) {
  return (
    <pre className="max-h-72 overflow-auto rounded-md bg-muted p-3 font-mono text-xs leading-relaxed">
      {diff.split("\n").map((l, i) => (
        <div
          key={i}
          className={
            l.startsWith("+")
              ? "text-emerald-700 dark:text-emerald-400"
              : l.startsWith("-")
                ? "text-red-700 dark:text-red-400"
                : "text-muted-foreground"
          }
        >
          {l || " "}
        </div>
      ))}
    </pre>
  )
}

// ConfirmEdit shows the change ferrybox will make and writes it only with
// the diff that was shown (the daemon refuses another).
function ConfirmEdit({
  title,
  edit,
  preview,
  apply,
  onApplied,
  onCancel,
}: {
  title: string
  edit: AWSEdit
  preview: () => Promise<AWSEdit>
  apply: (diff: string) => Promise<AWSEdit>
  onApplied: (res: AWSEdit) => void
  onCancel: () => void
}) {
  const [shown, setShown] = React.useState(edit)
  const [busy, setBusy] = React.useState(false)
  const [error, setError] = React.useState<string>()
  // Nothing to write (the file already says it, maybe after a re-preview):
  // writing would report a change that was not made.
  const empty = !shown.diff.trim()
  const write = async () => {
    if (empty) return
    setBusy(true)
    setError(undefined)
    try {
      onApplied(await apply(shown.diff))
    } catch (e) {
      if (e instanceof ApiError && e.status === 409) {
        // The file changed since: show the new change before writing.
        try {
          setShown(await preview())
          setError("~/.aws/config changed meanwhile; this is the change now. Look again, then write.")
        } catch (e2) {
          setError(errorText(e2))
        }
      } else {
        setError(errorText(e))
      }
    } finally {
      setBusy(false)
    }
  }
  return (
    <>
      <DialogHeader>
        <DialogTitle>{title}</DialogTitle>
        <DialogDescription>Changes to {shown.file}</DialogDescription>
      </DialogHeader>
      {empty ? (
        <p className="text-sm">~/.aws/config already has this: there is nothing to write.</p>
      ) : (
        <DiffView diff={shown.diff} />
      )}
      <p className="text-sm text-muted-foreground">{backupNote}</p>
      {error && (
        <Alert variant="destructive">
          <CircleXIcon />
          <AlertDescription>{error}</AlertDescription>
        </Alert>
      )}
      <DialogFooter>
        <Button variant="outline" onClick={onCancel} disabled={busy}>
          Back
        </Button>
        <Button onClick={write} disabled={busy || empty}>
          {busy && <Spinner />}
          Write ~/.aws/config
        </Button>
      </DialogFooter>
    </>
  )
}

// SignInView runs `aws sso login` in the daemon (it opens the browser) and
// follows it until it ends.
function SignInView({ session, onDone, onCancel }: { session: string; onDone: () => void; onCancel: () => void }) {
  const [state, setState] = React.useState<AWSLogin>()
  const [error, setError] = React.useState<string>()
  const started = React.useRef(false)
  React.useEffect(() => {
    let stop = false
    let timer = 0
    const poll = async () => {
      try {
        const st = await api.awsLoginState(session)
        if (stop) return
        setState(st)
        if (!st.running) {
          if (st.error) setError(st.error)
          else onDone()
          return
        }
      } catch (e) {
        if (stop) return
        setError(errorText(e))
        return
      }
      timer = window.setTimeout(poll, 1500)
    }
    const start = async () => {
      if (!started.current) {
        started.current = true
        try {
          await api.awsLogin(session)
        } catch (e) {
          // 409: one is already running; follow it.
          if (!(e instanceof ApiError && e.status === 409)) {
            setError(errorText(e))
            return
          }
        }
      }
      poll()
    }
    start()
    return () => {
      stop = true
      window.clearTimeout(timer)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [session])
  const url = state?.output.match(/https:\/\/\S+/)?.[0]
  const code = state?.output.match(/\b[A-Z0-9]{4}-[A-Z0-9]{4}\b/)?.[0]
  return (
    <>
      <DialogHeader>
        <DialogTitle>Sign in to {session}</DialogTitle>
        <DialogDescription>
          Your browser opens the AWS access portal. Approve the request there; ferrybox continues on its own.
        </DialogDescription>
      </DialogHeader>
      {error ? (
        <Alert variant="destructive">
          <CircleXIcon />
          <AlertTitle>Sign-in did not finish</AlertTitle>
          <AlertDescription>{error}</AlertDescription>
        </Alert>
      ) : (
        <div className="flex flex-col gap-3">
          <div className="flex items-center gap-2 text-sm">
            <Spinner /> Waiting for you to approve in the browser…
          </div>
          {code && (
            <div className="rounded-md border p-3 text-sm">
              <div className="text-muted-foreground">Check that the portal shows this code:</div>
              <div className="font-mono text-lg tracking-widest">{code}</div>
            </div>
          )}
          {url && (
            <a
              className="inline-flex items-center gap-1 text-sm underline underline-offset-4"
              href={url}
              target="_blank"
              rel="noreferrer noopener"
            >
              Browser did not open? Open the portal <ExternalLinkIcon className="size-3.5" />
            </a>
          )}
        </div>
      )}
      <DialogFooter>
        <Button variant="outline" onClick={onCancel}>
          {error ? "Close" : "Hide"}
        </Button>
      </DialogFooter>
    </>
  )
}

function SignInDialog({ session, onClose, onDone }: { session: string; onClose: () => void; onDone: () => void }) {
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-md">
        <SignInView
          session={session}
          onCancel={onClose}
          onDone={() => {
            toast.success(`Signed in to ${session}`)
            onDone()
          }}
        />
      </DialogContent>
    </Dialog>
  )
}

const sessionNameRE = /^[A-Za-z0-9][A-Za-z0-9_-]*$/
const regionRE = /^[a-z]{2}(-[a-z]+)+-[0-9]+$/

type AddStep =
  | { step: "form" }
  | { step: "confirm"; edit: AWSEdit }
  | { step: "sign-in" }
  | { step: "roles" }

// AddSessionDialog: the form, the change to confirm, the browser sign-in,
// then the accounts and roles to turn into profiles.
function AddSessionDialog({ onClose }: { onClose: () => void }) {
  const [step, setStep] = React.useState<AddStep>({ step: "form" })
  const [name, setName] = React.useState("")
  const [startURL, setStartURL] = React.useState("")
  const [region, setRegion] = React.useState("")
  const [busy, setBusy] = React.useState(false)
  const [error, setError] = React.useState<string>()
  const session = { name: name.trim(), start_url: startURL.trim(), region: region.trim() }
  const problems = [
    session.name && !sessionNameRE.test(session.name) && "The name starts with a letter or digit, then letters, digits, - and _.",
    session.start_url && !/^https:\/\/\S+$/.test(session.start_url) && "The start URL is an https:// address.",
    session.region && !regionRE.test(session.region) && "The region looks like eu-west-1.",
  ].filter(Boolean) as string[]
  const ready = session.name && session.start_url && session.region && problems.length === 0

  const preview = () => api.awsAddSSO(session)
  const next = async (e: React.FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError(undefined)
    try {
      const edit = await preview()
      if (edit.diff === "") setStep({ step: "sign-in" }) // already there, as given
      else setStep({ step: "confirm", edit })
    } catch (e) {
      setError(errorText(e))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className={step.step === "roles" || step.step === "confirm" ? "sm:max-w-2xl" : "sm:max-w-md"}>
        {step.step === "form" && (
          <form onSubmit={next} className="flex flex-col gap-4">
            <DialogHeader>
              <DialogTitle>Add an SSO session</DialogTitle>
              <DialogDescription>
                Your organization's AWS access portal. ferrybox adds an [sso-session] block to ~/.aws/config.
              </DialogDescription>
            </DialogHeader>
            <div className="grid gap-2">
              <Label htmlFor="sso-url">Start URL</Label>
              <Input
                id="sso-url"
                placeholder="https://my-org.awsapps.com/start"
                value={startURL}
                onChange={(e) => setStartURL(e.target.value)}
                autoFocus
              />
            </div>
            <div className="grid gap-4 sm:grid-cols-2">
              <div className="grid gap-2">
                <Label htmlFor="sso-region">SSO region</Label>
                <Input id="sso-region" placeholder="eu-west-1" value={region} onChange={(e) => setRegion(e.target.value)} />
              </div>
              <div className="grid gap-2">
                <Label htmlFor="sso-name">Session name</Label>
                <Input id="sso-name" placeholder="my-org" value={name} onChange={(e) => setName(e.target.value)} />
              </div>
            </div>
            {problems.length > 0 && (
              <ul className="list-disc pl-5 text-sm text-destructive">
                {problems.map((p) => (
                  <li key={p}>{p}</li>
                ))}
              </ul>
            )}
            {error && (
              <Alert variant="destructive">
                <CircleXIcon />
                <AlertDescription>{error}</AlertDescription>
              </Alert>
            )}
            <DialogFooter>
              <Button type="button" variant="outline" onClick={onClose}>
                Cancel
              </Button>
              <Button type="submit" disabled={!ready || busy}>
                {busy && <Spinner />}
                Next
              </Button>
            </DialogFooter>
          </form>
        )}
        {step.step === "confirm" && (
          <ConfirmEdit
            title={`Add the ${session.name} session`}
            edit={step.edit}
            preview={preview}
            apply={(diff) => api.awsAddSSO(session, true, diff)}
            onCancel={() => setStep({ step: "form" })}
            onApplied={(res) => {
              toast.success(`Added ${session.name}`, { description: res.backup ? `Backup: ${res.backup}` : undefined })
              setStep({ step: "sign-in" })
            }}
          />
        )}
        {step.step === "sign-in" && (
          <SignInView session={session.name} onCancel={onClose} onDone={() => setStep({ step: "roles" })} />
        )}
        {step.step === "roles" && <PickRoles session={session.name} onDone={onClose} />}
      </DialogContent>
    </Dialog>
  )
}

function PickRolesDialog({
  session,
  onClose,
  onSignIn,
}: {
  session: string
  onClose: () => void
  onSignIn: () => void
}) {
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-2xl">
        <PickRoles session={session} onDone={onClose} onSignIn={onSignIn} />
      </DialogContent>
    </Dialog>
  )
}

// defaultName mirrors aws.DefaultProfileName: <account name>-<role>.
function defaultName(acct: { id: string; name: string }, role: string) {
  const a = acct.name
    .toLowerCase()
    .replace(/[^A-Za-z0-9_.@+-]+/g, "-")
    .replace(/^[-.]+|[-.]+$/g, "")
  return (a || acct.id) + "-" + role
}

// PickRoles lists the accounts and roles a session reaches; the ticked
// ones become profiles (after the change is shown and confirmed).
function PickRoles({ session, onDone, onSignIn }: { session: string; onDone: () => void; onSignIn?: () => void }) {
  const [data, setData] = React.useState<AWSAccounts>()
  const [error, setError] = React.useState<ApiError | Error>()
  const [picked, setPicked] = React.useState<Set<string>>(new Set())
  const [names, setNames] = React.useState<Record<string, string>>({})
  const [region, setRegion] = React.useState("")
  const [edit, setEdit] = React.useState<AWSEdit>()
  const [busy, setBusy] = React.useState(false)

  React.useEffect(() => {
    api.awsAccounts(session).then(setData, (e: Error) => setError(e))
  }, [session])

  if (error) {
    const signedOut = awsSignedOut(error)
    return (
      <>
        <DialogHeader>
          <DialogTitle>Accounts and roles in {session}</DialogTitle>
        </DialogHeader>
        <Alert variant="destructive">
          <CircleXIcon />
          <AlertTitle>{signedOut ? "Sign in to AWS" : "Could not list the accounts"}</AlertTitle>
          <AlertDescription>{sentence(error.message)}</AlertDescription>
        </Alert>
        <DialogFooter>
          <Button variant="outline" onClick={onDone}>
            Close
          </Button>
          {signedOut && onSignIn && (
            <Button onClick={onSignIn}>
              <LogInIcon />
              Sign in
            </Button>
          )}
        </DialogFooter>
      </>
    )
  }
  if (!data) {
    return (
      <>
        <DialogHeader>
          <DialogTitle>Accounts and roles in {session}</DialogTitle>
          <DialogDescription>Asking AWS which accounts and roles you can reach…</DialogDescription>
        </DialogHeader>
        <Skeleton className="h-40" />
      </>
    )
  }

  const rows = data.accounts.flatMap((a) =>
    a.roles.map((r) => ({ key: a.id + "/" + r, acct: a, role: r, existing: data.profiles[a.id + "/" + r] }))
  )
  const free = rows.filter((r) => !r.existing)
  const nameOf = (r: (typeof rows)[number]) => names[r.key] ?? defaultName(r.acct, r.role)
  const chosen: AWSRoleProfile[] = free
    .filter((r) => picked.has(r.key))
    .map((r) => ({
      name: nameOf(r),
      session,
      account_id: r.acct.id,
      role_name: r.role,
      region: region.trim() || undefined,
    }))
  const toggle = (key: string, on: boolean) => {
    const n = new Set(picked)
    if (on) n.add(key)
    else n.delete(key)
    setPicked(n)
  }
  const allOn = free.length > 0 && free.every((r) => picked.has(r.key))

  if (edit) {
    return (
      <ConfirmEdit
        title={`Add ${plural(chosen.length, "profile")}`}
        edit={edit}
        preview={() => api.awsAddProfiles(chosen)}
        apply={(diff) => api.awsAddProfiles(chosen, true, diff)}
        onCancel={() => setEdit(undefined)}
        onApplied={(res) => {
          toast.success(`Added ${plural(chosen.length, "profile")}`, {
            description: res.backup ? `Backup: ${res.backup}` : undefined,
          })
          onDone()
        }}
      />
    )
  }

  const review = async () => {
    setBusy(true)
    setError(undefined)
    try {
      setEdit(await api.awsAddProfiles(chosen))
    } catch (e) {
      toast.error("Those profiles cannot be added", { description: errorText(e) })
    } finally {
      setBusy(false)
    }
  }

  return (
    <>
      <DialogHeader>
        <DialogTitle>Accounts and roles in {session}</DialogTitle>
        <DialogDescription>
          Tick the roles that become profiles. Names are &lt;account&gt;-&lt;role&gt;; change any before you add them.
        </DialogDescription>
      </DialogHeader>
      {rows.length === 0 ? (
        <p className="text-sm text-muted-foreground">This session reaches no accounts.</p>
      ) : (
        <div className="max-h-80 overflow-auto rounded-lg border">
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead className="w-8">
                  <SelectAllCheckbox
                    all={allOn}
                    some={free.some((r) => picked.has(r.key))}
                    disabled={free.length === 0}
                    onCheckedChange={(v) => setPicked(v ? new Set(free.map((r) => r.key)) : new Set())}
                    aria-label="All of them"
                  />
                </TableHead>
                <TableHead>Account</TableHead>
                <TableHead>Role</TableHead>
                <TableHead>Profile name</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {rows.map((r) => (
                <TableRow key={r.key}>
                  <TableCell>
                    <Checkbox
                      checked={!!r.existing || picked.has(r.key)}
                      disabled={!!r.existing}
                      onCheckedChange={(v) => toggle(r.key, v === true)}
                      aria-label={`${r.acct.name} ${r.role}`}
                    />
                  </TableCell>
                  <TableCell>
                    <div>{r.acct.name || r.acct.id}</div>
                    <div className="text-xs text-muted-foreground tabular-nums">{r.acct.id}</div>
                  </TableCell>
                  <TableCell>{r.role}</TableCell>
                  <TableCell>
                    {r.existing ? (
                      <span className="text-muted-foreground">{r.existing} (exists)</span>
                    ) : (
                      <Input
                        className="h-8"
                        value={nameOf(r)}
                        disabled={!picked.has(r.key)}
                        onChange={(e) => setNames({ ...names, [r.key]: e.target.value })}
                        aria-label={`Profile name for ${r.acct.name} ${r.role}`}
                      />
                    )}
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </div>
      )}
      {data.accounts.some((a) => a.error) && (
        <p className="text-sm text-amber-700 dark:text-amber-400">
          Roles of {data.accounts.filter((a) => a.error).map((a) => a.name || a.id).join(", ")} could not be listed.
        </p>
      )}
      {data.stale.length > 0 && (
        <p className="text-sm text-amber-700 dark:text-amber-400">
          {data.stale.join(", ")} point at roles that are gone. ferrybox leaves them as they are.
        </p>
      )}
      <div className="grid gap-2 sm:max-w-56">
        <Label htmlFor="roles-region">Region for these profiles (optional)</Label>
        <Input id="roles-region" placeholder="eu-west-1" value={region} onChange={(e) => setRegion(e.target.value)} />
      </div>
      <DialogFooter>
        <Button variant="outline" onClick={onDone}>
          {chosen.length === 0 ? "Done" : "Skip"}
        </Button>
        <Button disabled={chosen.length === 0 || busy} onClick={review}>
          {busy && <Spinner />}
          Add {chosen.length > 0 ? plural(chosen.length, "profile") : "profiles"}
        </Button>
      </DialogFooter>
    </>
  )
}
