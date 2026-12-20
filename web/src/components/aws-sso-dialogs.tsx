import * as React from "react"
import { CircleXIcon, ExternalLinkIcon, LogInIcon, LogOutIcon } from "lucide-react"
import { toast } from "sonner"

import { SelectAllCheckbox } from "@/components/select-all-checkbox"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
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
import { runAction } from "@/lib/actions"
import {
  api,
  ApiError,
  awsSignedOut,
  type AWSAccounts,
  type AWSEdit,
  type AWSLogin,
  type AWSProfile,
  type AWSRoleProfile,
} from "@/lib/api"
import { awsApi, awsKeys } from "@/lib/aws"
import { plural, sentence } from "@/lib/format"
import { queryCache } from "@/lib/query"
import { useQuery } from "@/lib/use-query"

// The AWS SSO dialogs (convention 4): add an SSO session (form, the change
// to confirm, the browser sign-in, then the roles to turn into profiles),
// pick accounts and roles for an existing session, and sign out. Used by
// the SSO list and an SSO session's page.

function errorText(e: unknown) {
  return e instanceof Error ? e.message : String(e)
}

// changed: ~/.aws/config or a sign-in changed; every AWS answer may differ.
function changed() {
  queryCache.invalidate(awsKeys.all)
}

const backupNote =
  "ferrybox saves a backup of ~/.aws/config in ~/.aws/ferrybox/backups before it writes, and keeps your own profiles and comments as they are."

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
export function SignInView({ session, onDone, onCancel }: { session: string; onDone: () => void; onCancel: () => void }) {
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

const sessionNameRE = /^[A-Za-z0-9][A-Za-z0-9_-]*$/
const regionRE = /^[a-z]{2}(-[a-z]+)+-[0-9]+$/

type AddStep =
  | { step: "form" }
  | { step: "confirm"; edit: AWSEdit }
  | { step: "sign-in" }
  | { step: "roles" }

// AddSessionDialog: the form, the change to confirm, the browser sign-in,
// then the accounts and roles to turn into profiles.
export function AddSessionDialog({ onClose }: { onClose: () => void }) {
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
              changed()
              setStep({ step: "sign-in" })
            }}
          />
        )}
        {step.step === "sign-in" && (
          <SignInView
            session={session.name}
            onCancel={onClose}
            onDone={() => {
              toast.success(`Signed in to ${session.name}`)
              changed()
              setStep({ step: "roles" })
            }}
          />
        )}
        {step.step === "roles" && <PickRoles session={session.name} onDone={onClose} />}
      </DialogContent>
    </Dialog>
  )
}

export function PickRolesDialog({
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
  const accounts = useQuery<AWSAccounts>(awsKeys.accounts(session))
  const data = accounts.data
  const error = accounts.error
  const [picked, setPicked] = React.useState<Set<string>>(new Set())
  const [names, setNames] = React.useState<Record<string, string>>({})
  const [region, setRegion] = React.useState("")
  const [edit, setEdit] = React.useState<AWSEdit>()
  const [busy, setBusy] = React.useState(false)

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
          changed()
          onDone()
        }}
      />
    )
  }

  const review = async () => {
    setBusy(true)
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

// SignOutDialog asks before signing out of an SSO session: its profiles
// (and tunnels and tools using them) stop until the next sign-in. Then
// it asks aws about the profiles again, so their state shows at once.
export function SignOutDialog({
  session,
  profiles,
  onClose,
}: {
  session: string
  profiles: AWSProfile[]
  onClose: () => void
}) {
  const [busy, setBusy] = React.useState(false)
  const signOut = async () => {
    setBusy(true)
    const r = await runAction(
      async () => {
        const res = await awsApi.logout(session)
        await awsApi.refresh("").catch(() => undefined)
        return res
      },
      {
        success: { title: `Signed out of ${session}`, description: "Its token and cached role credentials are gone from this Mac." },
        error: `Could not sign out of ${session}`,
        invalidate: [awsKeys.all, "/v1/forwards"],
      }
    )
    setBusy(false)
    if (r.ok) onClose()
  }
  return (
    <Dialog open onOpenChange={(o) => !o && !busy && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>Sign out of {session}?</DialogTitle>
          <DialogDescription>
            ferrybox removes this session's token from the AWS CLI's cache, and the cached role credentials of its
            profiles. The token is not revoked at AWS.
          </DialogDescription>
        </DialogHeader>
        <p className="text-sm">
          {profiles.length === 0
            ? "No profile uses this session."
            : `${plural(profiles.length, "profile")} (${profiles.map((p) => p.profile).join(", ")}) and the tunnels and tools using ${profiles.length === 1 ? "it" : "them"} stop until you sign in again.`}
        </p>
        <DialogFooter>
          <Button variant="outline" onClick={onClose} disabled={busy}>
            Cancel
          </Button>
          <Button variant="destructive" onClick={signOut} disabled={busy}>
            {busy ? <Spinner data-icon="inline-start" /> : <LogOutIcon data-icon="inline-start" />}
            Sign out
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
