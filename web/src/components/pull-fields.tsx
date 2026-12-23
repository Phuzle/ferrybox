// The fields that say what a backup holds, shared by the job dialog and the
// "New backup" page.

import * as React from "react"
import { Trash2Icon } from "lucide-react"

import { Button } from "@/components/ui/button"
import { Field, FieldDescription, FieldError, FieldLabel, FieldLegend, FieldSet } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { isDatabase, sourceKinds, type DatabaseLogin, type PullJobForm, type SourceKind } from "@/lib/pulls"


// TextField is a labelled input with its problem, once there is one to
// show, or its help.
export function TextField({ id, label, problem, help, mono, ...props }: { id: string; label: string; problem?: string; help?: React.ReactNode; mono?: boolean } & React.ComponentProps<typeof Input>) {
  return (
    <Field data-invalid={!!problem}>
      <FieldLabel htmlFor={id}>{label}</FieldLabel>
      <Input id={id} autoComplete="off" spellCheck={false} aria-invalid={!!problem} className={mono ? "font-mono text-xs" : undefined} {...props} />
      {problem ? <FieldError>{problem}</FieldError> : help && <FieldDescription>{help}</FieldDescription>}
    </Field>
  )
}

export function PickOne<T extends string>({ id, value, onChange, options, label, className = "w-full", placeholder, invalid }: { id?: string; value: T; onChange: (v: T) => void; options: { value: T; label: string }[]; label?: string; className?: string; placeholder?: string; invalid?: boolean }) {
  return (
    <Select value={value} onValueChange={(v) => onChange(v as T)}>
      <SelectTrigger id={id} aria-label={label} aria-invalid={invalid || undefined} className={className}>
        <SelectValue placeholder={placeholder} />
      </SelectTrigger>
      <SelectContent position="popper" className="max-h-72">
        {options.map((o) => (
          <SelectItem key={o.value} value={o.value}>
            {o.label}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  )
}

export function SourceFields({
  n,
  inContainer,
  source: s,
  problem,
  onChange,
  onKind,
  onRemove,
}: {
  n: number
  // The app runs in a Docker container: paths are inside it.
  inContainer: boolean
  source: PullJobForm["sources"][number]
  problem?: string
  onChange: (x: Partial<PullJobForm["sources"][number]>) => void
  onKind: (k: SourceKind) => void
  onRemove?: () => void
}) {
  const db = isDatabase(s.kind)
  return (
    <div className="flex flex-col gap-2 rounded-lg border p-3" role="group" aria-label={`Source ${n + 1}`}>
      <div className="flex items-center gap-2">
        <PickOne label="Kind" className="min-w-0 flex-1" value={s.kind} onChange={onKind} options={(Object.keys(sourceKinds) as SourceKind[]).map((k) => ({ value: k, label: sourceKinds[k] }))} />
        <Input aria-label="Name in the backup" title="Its name in the backup" className="w-28 sm:w-36" spellCheck={false} autoComplete="off" value={s.name} onChange={(e) => onChange({ name: e.target.value })} />
        <Button type="button" variant="ghost" size="icon-sm" aria-label={`Remove source ${n + 1}`} disabled={!onRemove} onClick={onRemove}>
          <Trash2Icon />
        </Button>
      </div>
      {s.kind !== "redis" && (
        <Input
          aria-label={db ? "Database" : inContainer ? "Path in the container" : "Path on the host"}
          className="font-mono text-xs"
          spellCheck={false}
          autoComplete="off"
          placeholder={s.kind === "mongodb" ? "every database" : db ? "database name" : s.kind === "folder" ? "/srv/shop/uploads" : s.kind === "sqlite" ? "/srv/shop/data.db" : "/srv/shop/config.json"}
          value={s.what}
          aria-invalid={!!problem}
          onChange={(e) => onChange({ what: e.target.value })}
        />
      )}
      {problem ? (
        <FieldError>{problem}</FieldError>
      ) : (
        <FieldDescription className="text-xs">
          {s.kind === "redis" ? "The whole server, with redis-cli." : db ? "Dumped with the database's own tool, which must be there." : s.kind === "sqlite" ? "Copied safely while the app uses it." : inContainer ? "Inside the container, as the app sees it." : "On the host, as the app sees it."}
        </FieldDescription>
      )}
    </div>
  )
}

export function LoginFields({ login: l, problem, inContainer, onChange }: { login: DatabaseLogin; problem?: string; inContainer?: string; onChange: (x: Partial<DatabaseLogin>) => void }) {
  const field = (id: keyof DatabaseLogin, label: string, placeholder: string) => (
    <Field>
      <FieldLabel htmlFor={`db-${id}`}>{label}</FieldLabel>
      <Input id={`db-${id}`} className="font-mono text-xs" autoComplete="off" spellCheck={false} placeholder={placeholder} value={l[id]} onChange={(e) => onChange({ [id]: e.target.value })} />
    </Field>
  )
  return (
    <FieldSet>
      <FieldLegend variant="label">Database login (optional)</FieldLegend>
      <FieldDescription>
        {inContainer ? `The tools run in the container ${inContainer}. ` : ""}For all databases of this job. Leave it empty to use what the container's variables say.
      </FieldDescription>
      <div className="grid gap-4 sm:grid-cols-2">
        {inContainer === undefined && field("container", "Container", "the host itself")}
        {field("host", "Host", "localhost")}
        {field("port", "Port", "the usual one")}
        {field("user", "User", "backup")}
        {field("passwordEnv", "Password variable", "PGPASSWORD")}
      </div>
      {problem ? <FieldError>{problem}</FieldError> : <FieldDescription>The variable's name, where the tool runs. ferrybox never takes the password.</FieldDescription>}
    </FieldSet>
  )
}
