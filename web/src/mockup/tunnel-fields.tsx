import * as React from "react"
import { cn } from "cn"

import { Input } from "@/components/ui/input"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"

import { services, type TunnelDraft } from "./tunnel-draft"

export function Labelled({ label, help, problem, children }: { label: string; help?: React.ReactNode; problem?: string; children: (p: { id: string; "aria-invalid"?: true; "aria-describedby"?: string }) => React.ReactNode }) {
  const id = React.useId()
  const note = problem ?? help
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      <label htmlFor={id} className="text-sm font-medium">
        {label}
      </label>
      {children({ id, "aria-invalid": problem ? true : undefined, "aria-describedby": note ? `${id}-note` : undefined })}
      {note && (
        <p id={`${id}-note`} className={cn("text-sm", problem ? "text-bad-text" : "text-muted-foreground")}>
          {note}
        </p>
      )}
    </div>
  )
}

export function ServerField({ t, label }: { t: TunnelDraft; label: string }) {
  return (
    <Labelled label={label} help={t.names.length === 0 ? "Add a server first." : undefined} problem={t.problems.host}>
      {(p) => (
        <Select value={t.d.host} onValueChange={(host) => t.set({ host })}>
          <SelectTrigger {...p} className="w-full">
            <SelectValue placeholder="Pick a server" />
          </SelectTrigger>
          <SelectContent>
            {t.names.map((h) => (
              <SelectItem key={h.name} value={h.name}>
                {h.name}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      )}
    </Labelled>
  )
}

/** ServicePicks fills the port in for what people usually reach. */
export function ServicePicks({ t }: { t: TunnelDraft }) {
  return (
    <div role="group" aria-label="Usual ports" className="flex flex-wrap gap-1.5">
      {services.map((s) => (
        <button
          key={s.port}
          type="button"
          aria-pressed={t.service === s}
          onClick={() => t.set({ targetPort: String(s.port) })}
          className={cn("h-8 cursor-pointer rounded border border-input bg-card px-2.5 text-sm font-medium outline-none hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring", t.service === s && "border-foreground bg-foreground text-background hover:bg-foreground")}
        >
          {s.name}
        </button>
      ))}
    </div>
  )
}

const text = { autoComplete: "off", spellCheck: false } as const
export const PortThere = ({ t }: { t: TunnelDraft }) => (
  <Labelled label="Port there" problem={t.problems.targetPort}>
    {(p) => <Input {...p} {...text} inputMode="numeric" placeholder="5432" value={t.d.targetPort} onChange={(e) => t.set({ targetPort: e.target.value })} />}
  </Labelled>
)
export const PortHere = ({ t }: { t: TunnelDraft }) => (
  <Labelled label="Port on this Mac" help="Only this Mac can use it." problem={t.problems.bindPort}>
    {(p) => <Input {...p} {...text} inputMode="numeric" placeholder="Picked for you" value={t.d.bindPort} onChange={(e) => t.setBindPort(e.target.value)} />}
  </Labelled>
)
export const Machine = ({ t }: { t: TunnelDraft }) => (
  <Labelled label="Machine" help={`localhost is ${t.d.host || "the server"} itself.`} problem={t.problems.targetHost}>
    {(p) => <Input {...p} {...text} value={t.d.targetHost} onChange={(e) => t.set({ targetHost: e.target.value })} />}
  </Labelled>
)
