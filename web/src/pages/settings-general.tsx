// Settings > General: how the dashboard looks (kept in this browser), and the
// daemon's own settings, saved at once (lib/settings.ts).

import * as React from "react"
import { KeyRoundIcon, LockIcon, LogOutIcon } from "lucide-react"
import { toast } from "sonner"

import { Cli, Failed, Reading, Section } from "@/components/page"
import { useTheme } from "@/components/theme-provider"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Field, FieldError, FieldGroup, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { Spinner } from "@/components/ui/spinner"
import { Switch } from "@/components/ui/switch"
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group"
import { useSSHFolder } from "@/hooks/use-ssh-folder"
import { runAction } from "@/lib/actions"
import { changePassword } from "@/lib/api"
import { plural } from "@/lib/format"
import { queryCache } from "@/lib/query"
import {
  holdChoices,
  holdText,
  keepAliveText,
  keepAliveValue,
  newPasswordProblem,
  passwordAnswer,
  settingsApi,
  settingsKeys,
  signedOutText,
  terminalName,
  type KeepAlive,
  type PasswordProblem,
  type Settings,
} from "@/lib/settings"
import { keysText, useSingleKeys } from "@/lib/shortcuts"
import { showHiddenTips, useHiddenTips, useTips } from "@/lib/tips"
import { useQuery } from "@/lib/use-query"
import { CopyButton } from "@/pages/aws-databases"

// Setting is one row: what it is, one line about it, and its control.
export function Setting({ title, note, children }: { title: string; note: React.ReactNode; children?: React.ReactNode }) {
  return (
    <div className="flex flex-wrap items-center gap-x-8 gap-y-2.5 border-t py-3.5">
      <div className="min-w-0 flex-1 basis-64">
        <h3 className="font-medium">{title}</h3>
        <div className="max-w-prose wrap-anywhere text-muted-foreground">{note}</div>
      </div>
      {children && <div className="flex flex-wrap items-center gap-2">{children}</div>}
    </div>
  )
}

const themes = [
  ["system", "System"],
  ["light", "Light"],
  ["dark", "Dark"],
] as const

const segment = "px-3 text-muted-foreground data-[state=on]:bg-secondary data-[state=on]:text-foreground"

function Appearance() {
  const { theme, setTheme } = useTheme()
  const [tips, setTips] = useTips()
  const [singleKeys] = useSingleKeys()
  const hidden = useHiddenTips()
  return (
    <Section title="Appearance" plain>
      <div>
        <Setting title="Theme" note={`System follows your computer.${singleKeys ? ` The ${keysText("theme")} key switches too.` : ""}`}>
          <ToggleGroup
            type="single"
            variant="outline"
            size="sm"
            spacing={0}
            value={theme}
            aria-label="Theme"
            onValueChange={(v) => {
              const pick = themes.find(([id]) => id === v)
              if (!pick || v === theme) return
              setTheme(pick[0])
              toast.success(`Theme: ${pick[1].toLowerCase()}`)
            }}
          >
            {themes.map(([id, label]) => (
              <ToggleGroupItem key={id} value={id} className={segment}>
                {label}
              </ToggleGroupItem>
            ))}
          </ToggleGroup>
        </Setting>
        <Setting title="Show tips" note="Short hints on pages with little in them. For this browser only.">
          {tips && hidden > 0 && (
            <Button
              variant="outline"
              size="sm"
              onClick={() => {
                showHiddenTips()
                toast.success("Every page shows its tips again")
              }}
            >
              Show hidden tips again
            </Button>
          )}
          <Switch
            checked={tips}
            aria-label="Show tips"
            onCheckedChange={(on) => {
              setTips(on)
              toast.success(on ? "Tips are on" : "Tips are off")
            }}
          />
        </Setting>
      </div>
    </Section>
  )
}

// save changes one of the daemon's settings, shows it at once, and puts it
// back if the daemon says no.
async function save(change: { terminal?: string; hold_for?: string }, success: string, error: string) {
  const before = queryCache.state<Settings>(settingsKeys.settings).data
  queryCache.set<Settings>(settingsKeys.settings, (old) => ({ ...(old as Settings), ...change }))
  const r = await runAction(() => settingsApi.save(change), { success, error })
  if (r.ok) queryCache.set(settingsKeys.settings, r.value)
  else if (before) queryCache.set(settingsKeys.settings, before)
  queryCache.invalidate("/v1/status")
}

function Terminal({ settings }: { settings: Settings }) {
  return (
    <Section title="Terminal" plain>
      <Setting
        title="Open sessions in"
        note={
          <>
            The app that <strong className="font-medium">Open in terminal</strong> on a host opens, and <Cli args="ssh -open <host>" />.
          </>
        }
      >
        <Select value={settings.terminal} disabled={!!settings.problem} onValueChange={(terminal) => void save({ terminal }, `Sessions open in: ${terminalName(terminal)}`, "Could not change the terminal")}>
          <SelectTrigger aria-label="Open sessions in" className="min-w-52">
            {/* Not the note about an app that was not found. */}
            <SelectValue>{terminalName(settings.terminal)}</SelectValue>
          </SelectTrigger>
          <SelectContent position="popper" align="end">
            {settings.terminals.map((t) => (
              <SelectItem key={t.id} value={t.id}>
                {terminalName(t.id)}
                {!t.found && <span className="text-muted-foreground">Not found</span>}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </Setting>
    </Section>
  )
}

// setKeepAlive switches it for hosts (all without them); the toast's Undo
// switches back just the ones that changed.
async function setKeepAlive(on: boolean, hosts?: string[]) {
  const r = await runAction(() => settingsApi.keepAlive(on, hosts), { error: "Could not change keep-alive" })
  if (!r.ok) {
    queryCache.invalidate(settingsKeys.keepAlive)
    return
  }
  queryCache.set(settingsKeys.keepAlive, r.value)
  const changed = r.value.changed ?? []
  toast.success(`Keep-alive switched ${on ? "on" : "off"} for ${plural(changed.length, "host")}`, {
    description: r.value.backup ? `Backup: ${r.value.backup}` : undefined,
    action: changed.length > 0 && !hosts ? { label: "Undo", onClick: () => void setKeepAlive(!on, changed) } : undefined,
    duration: 10_000,
  })
}

function SSH({ settings }: { settings: Settings }) {
  const q = useQuery<KeepAlive>(settingsKeys.keepAlive, { pollMs: 30_000 })
  const folder = useSSHFolder()
  const [busy, setBusy] = React.useState(false)
  const k = q.data
  const { value, choices } = holdChoices(settings.hold_for)
  return (
    <Section title="SSH" plain>
      <div>
        {q.error && !k ? (
          <Failed title="Could not read keep-alive" error={q.error} onRetry={() => void q.refresh()} />
        ) : (
          <Setting
            title="Keep-alive"
            note={
              <>
                Keeps quiet sessions open. On writes <code className="font-mono text-xs text-foreground">{k?.lines.join(", ") ?? "two lines"}</code> to each of
                ferrybox&apos;s hosts in <code className="font-mono text-xs text-foreground">{folder}/config</code>, off removes them.
              </>
            }
          >
            {k && (
              <>
                <span className="text-muted-foreground">{keepAliveText(k)}</span>
                <ToggleGroup
                  type="single"
                  variant="outline"
                  size="sm"
                  spacing={0}
                  value={keepAliveValue(k)}
                  disabled={busy || k.on.length + k.off.length === 0}
                  aria-label="Keep-alive for all of ferrybox's hosts"
                  onValueChange={(v) => {
                    if (!v) return
                    setBusy(true)
                    void setKeepAlive(v === "on").finally(() => setBusy(false))
                  }}
                >
                  <ToggleGroupItem value="off" className={segment}>
                    Off
                  </ToggleGroupItem>
                  <ToggleGroupItem value="on" className={segment}>
                    On
                  </ToggleGroupItem>
                </ToggleGroup>
              </>
            )}
          </Setting>
        )}
        <Setting title="Wait for an answer" note="How long a tunnel or a backup waits when ssh asks for a password and you are away.">
          <Select value={value} disabled={!!settings.problem} onValueChange={(hold_for) => void save({ hold_for }, `Questions wait ${holdText(hold_for)}`, "Could not change how long questions wait")}>
            <SelectTrigger aria-label="Wait for an answer" className="min-w-52">
              <SelectValue />
            </SelectTrigger>
            <SelectContent position="popper" align="end">
              {choices.map((c) => (
                <SelectItem key={c} value={c}>
                  {holdText(c)}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </Setting>
      </div>
    </Section>
  )
}

function Security({ onLock }: { onLock: () => void }) {
  const [changing, setChanging] = React.useState(false)
  const [busy, setBusy] = React.useState(false)
  const others = useQuery<{ others: number }>(settingsKeys.sessions, { pollMs: 30_000 }).data?.others
  const signOutOthers = async () => {
    setBusy(true)
    await runAction(settingsApi.signOutOthers, {
      success: (r) => signedOutText(r.signed_out),
      error: "Could not sign the other browsers out",
      invalidate: settingsKeys.sessions,
    })
    setBusy(false)
  }
  return (
    <Section title="Security" plain>
      <div>
        <Setting title="Dashboard password" note="Changing it signs every other browser out. This one stays signed in.">
          <Button variant="outline" onClick={() => setChanging(true)}>
            <KeyRoundIcon data-icon="inline-start" />
            Change password
          </Button>
        </Setting>
        <Setting
          title="Other browsers"
          note={others === undefined ? "Browsers that are signed in to this dashboard." : others === 0 ? "No other browser is signed in." : `${plural(others, "other browser")} ${others === 1 ? "is" : "are"} signed in.`}
        >
          <Button variant="outline" disabled={busy || !others} onClick={() => void signOutOthers()}>
            {busy ? <Spinner data-icon="inline-start" /> : <LogOutIcon data-icon="inline-start" />}
            Sign them out
          </Button>
        </Setting>
        <Setting title="Lock" note="Signs this browser out. Tunnels and backups go on.">
          <Button variant="outline" onClick={onLock}>
            <LockIcon data-icon="inline-start" />
            Lock dashboard
          </Button>
        </Setting>
      </div>
      {changing && <PasswordDialog onClose={() => setChanging(false)} />}
    </Section>
  )
}

const fields = [
  ["current", "Current password", "current-password"],
  ["new", "New password", "new-password"],
  ["again", "New password again", "new-password"],
] as const

type Passwords = Record<(typeof fields)[number][0], string>

// PasswordDialog changes the dashboard password. What is typed lives as long as
// it is open, and goes nowhere but to the daemon.
function PasswordDialog({ onClose }: { onClose: () => void }) {
  const [typed, setTyped] = React.useState<Passwords>({ current: "", new: "", again: "" })
  const [problem, setProblem] = React.useState<PasswordProblem>()
  const [busy, setBusy] = React.useState(false)
  const form = React.useRef<HTMLFormElement>(null)

  const wrong = (p: PasswordProblem) => {
    setProblem(p)
    form.current?.querySelector<HTMLInputElement>(`[name="${p.field}"]`)?.focus()
  }
  const submit = async (e: React.FormEvent) => {
    e.preventDefault()
    if (busy) return
    const p = newPasswordProblem(typed.new, typed.again)
    if (p) return wrong(p)
    setBusy(true)
    setProblem(undefined)
    const r = await runAction(() => changePassword(typed.current, typed.new), {
      success: ({ signed_out }) => ({ title: "Password changed", description: `${signedOutText(signed_out)}.` }),
      error: "Could not change the password",
      quiet: true, // the form says it
      // Whatever was refused while the session changed is asked again.
      invalidate: () => true,
    })
    setBusy(false)
    if (r.ok) return onClose()
    const answer = passwordAnswer(r.error)
    if (answer.field === "current") setTyped((t) => ({ ...t, current: "" }))
    wrong(answer)
  }

  return (
    <Dialog open onOpenChange={(open) => !open && !busy && onClose()}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>Change the dashboard password</DialogTitle>
          <DialogDescription>Other browsers are signed out. This one stays signed in.</DialogDescription>
        </DialogHeader>
        <form ref={form} onSubmit={(e) => void submit(e)} className="flex flex-col gap-5">
          <FieldGroup className="gap-4">
            {fields.map(([name, label, autoComplete], i) => {
              const bad = problem?.field === name
              return (
                <Field key={name} data-invalid={bad || undefined}>
                  <FieldLabel htmlFor={`password-${name}`}>{label}</FieldLabel>
                  <Input
                    id={`password-${name}`}
                    name={name}
                    type="password"
                    autoComplete={autoComplete}
                    autoFocus={i === 0}
                    required
                    readOnly={busy}
                    value={typed[name]}
                    onChange={(e) => {
                      setTyped((t) => ({ ...t, [name]: e.target.value }))
                      if (bad) setProblem(undefined)
                    }}
                    aria-invalid={bad || undefined}
                    aria-describedby={bad ? `password-${name}-wrong` : undefined}
                  />
                  {bad && <FieldError id={`password-${name}-wrong`}>{problem.text}</FieldError>}
                </Field>
              )
            })}
            {problem?.field === "form" && <FieldError>{problem.text}</FieldError>}
          </FieldGroup>
          <DialogFooter>
            <Button type="button" variant="outline" disabled={busy} onClick={onClose}>
              Cancel
            </Button>
            <Button type="submit" disabled={busy || !typed.current || !typed.new || !typed.again}>
              {busy && <Spinner data-icon="inline-start" />}
              Change password
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

function Installation({ settings: s }: { settings: Settings }) {
  const place = (text: string, what: string, link?: boolean) => (
    <span className="flex min-w-0 items-center gap-1">
      {link ? (
        <a href={text} className="font-mono text-xs wrap-anywhere underline underline-offset-4">
          {text}
        </a>
      ) : (
        <span className="font-mono text-xs wrap-anywhere">{text}</span>
      )}
      <CopyButton text={text} label={`Copy ${what}`} what={what} />
    </span>
  )
  return (
    <Section title="This installation" plain>
      <div>
        <Setting title="Workspace" note="ferrybox keeps its data and backups here.">
          {place(s.workspace, "the workspace folder")}
        </Setting>
        <Setting title="Dashboard address" note="Only this computer can open it.">
          <div className="flex flex-col">
            {s.https_url && place(s.https_url, "the https address", true)}
            {place(s.address, "the address", true)}
          </div>
        </Setting>
        {s.short_name && (
          <Setting title="Short name" note="Type it in a terminal instead of ferrybox.">
            <code className="font-mono text-xs">fbx</code>
          </Setting>
        )}
      </div>
    </Section>
  )
}

export function GeneralSettings({ onLock }: { onLock: () => void }) {
  const q = useQuery<Settings>(settingsKeys.settings, { pollMs: 30_000 })
  const s = q.data
  return (
    <div className="flex flex-col gap-9">
      {q.error && <Failed title="Could not read the settings" error={q.error} onRetry={() => void q.refresh()} />}
      {s?.problem && <Failed title="config.json has a mistake, so nothing can be saved to it" error={new Error(s.problem)} onRetry={() => void q.refresh()} />}
      <Appearance />
      {!s ? (
        !q.error && <Reading what="the settings" />
      ) : (
        <>
          <Terminal settings={s} />
          <SSH settings={s} />
        </>
      )}
      <Security onLock={onLock} />
      {s && <Installation settings={s} />}
    </div>
  )
}
